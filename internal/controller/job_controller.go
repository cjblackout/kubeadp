// Copyright Contributors to the kubeadp project

// Package controller implements Kubernetes controllers for kubeadp resources
package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

const (
	// ContextConfigMapSuffix is the suffix for ConfigMap names created for context
	ContextConfigMapSuffix = "-context"

	// AgentLabelKey is the label key used to identify which Agent a Job uses
	AgentLabelKey = "kubeadp.io/agent"

	// AgentTemplateLabelKey is the label key used to identify which AgentTemplate a Job uses
	AgentTemplateLabelKey = "kubeadp.io/agent-template"

	// JobLabelKey is the label key used to identify which Job a Pod or ConfigMap belongs to
	JobLabelKey = "kubeadp.io/job"

	// DefaultQueuedRequeueDelay is the default delay for requeuing queued Jobs
	DefaultQueuedRequeueDelay = 10 * time.Second

	// DefaultQuotaRequeueDelay is the minimum delay for requeuing quota-blocked Jobs
	DefaultQuotaRequeueDelay = 30 * time.Second

	// quotaStatusUpdateRetries is the number of retries for optimistic concurrency
	// conflicts when updating Agent status for quota tracking.
	quotaStatusUpdateRetries = 3

	// AnnotationStop is the annotation key for user-initiated job stop
	AnnotationStop = "kubeadp.io/stop"

	// KubeadpConfigName is the singleton name for the cluster-scoped KubeadpConfig.
	// Following OpenShift convention, cluster-wide config resources are named "cluster".
	KubeadpConfigName = "cluster"
	// ConditionReady is the condition type used across controllers to indicate
	// that a resource is ready for use.
	ConditionReady = "Ready"

	// RuntimeSystemPrompt is the system prompt injected when Runtime context is enabled.
	// It provides kubeadp platform awareness to the agent.
	RuntimeSystemPrompt = `## kubeadp Runtime Context

You are running as an AI agent inside a Kubernetes Pod, managed by kubeadp.

### Environment Variables
- JOB_NAME: Name of the current Job CR
- JOB_NAMESPACE: Namespace of the current Job CR
- WORKSPACE_DIR: Working directory where job.md and context files are mounted

### Getting More Information
To get full Job specification:
  kubectl get job ${JOB_NAME} -n ${JOB_NAMESPACE} -o yaml

To get Job status:
  kubectl get job ${JOB_NAME} -n ${JOB_NAMESPACE} -o jsonpath='{.status}'

### File Structure
- ${WORKSPACE_DIR}/job.md: Your job instructions (description only)
- ${WORKSPACE_DIR}/.kubeadp/context.md: kubeadp context (loaded via OpenCode instructions)
- Additional contexts may be mounted as separate files
- Note: Repository's AGENTS.md files are preserved and loaded by OpenCode automatically

### kubeadp Concepts
- Job: Single AI job execution (what you're running now)
- Agent: Configuration for how jobs are executed (image, credentials, etc.)
`
)

// isJobFinished returns true if the job phase is terminal (Completed or Failed).
func isJobFinished(phase kubeadpv1alpha1.JobPhase) bool {
	return phase == kubeadpv1alpha1.JobPhaseCompleted || phase == kubeadpv1alpha1.JobPhaseFailed
}

// isJobStoppedByUser returns true if the job has been marked for stopping via annotation.
func isJobStoppedByUser(job *kubeadpv1alpha1.Job) bool {
	return job.Annotations != nil && job.Annotations[AnnotationStop] == "true"
}

// jobTimeoutReference returns the time the timeout is measured from: status.startTime, when the Job
// entered the Running phase (queue time is excluded; submit and agent cold start are included, as
// documented). A retry sets it again.
func jobTimeoutReference(job *kubeadpv1alpha1.Job) *metav1.Time {
	return job.Status.StartTime
}

// isJobTimedOut returns true if the job's execution has exceeded its timeout.
// Returns false if no timeout is configured or if startTime is not set.
func isJobTimedOut(job *kubeadpv1alpha1.Job) bool {
	if job.Spec.Timeout == nil {
		return false
	}
	ref := jobTimeoutReference(job)
	if ref == nil {
		return false
	}
	elapsed := time.Since(ref.Time)
	return elapsed >= job.Spec.Timeout.Duration
}

// JobReconciler reconciles a Job object
type JobReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder

	// APIReader reads straight from the API server (not the cache). The scheduler counts the Jobs
	// of an Agent with it, so the Job that took the last slot a moment ago is seen. Optional.
	APIReader client.Reader

	// Gate evaluates provider-backed quota (when configured) before a Job is
	// admitted or retried.
	Gate *QuotaGate

	// AccessConfig controls what spec.access rights the operator may grant.
	AccessConfig AccessConfig

	// PodLogReader reads the head of a container's log. It lets the controller
	// learn the worker job id while the job-submit pod is still running (the
	// pod prints it right after the worker accepted the job). Optional.
	PodLogReader func(ctx context.Context, namespace, pod, container string, limitBytes int64) (string, error)

	// ReenqueueEvents receives periodic anti-entropy re-enqueue triggers. Optional.
	ReenqueueEvents <-chan event.GenericEvent

	// Clock provides current time (defaults to clock.RealClock{}).
	Clock clock.PassiveClock

	metaFetchMu   sync.Mutex
	lastMetaFetch map[types.UID]time.Time
}

const runningMetaFetchInterval = 15 * time.Second

func (r *JobReconciler) shouldFetchRunningMeta(uid types.UID, now time.Time) bool {
	if uid == "" {
		return true
	}
	r.metaFetchMu.Lock()
	defer r.metaFetchMu.Unlock()
	if r.lastMetaFetch == nil {
		r.lastMetaFetch = make(map[types.UID]time.Time)
	}
	if prev, ok := r.lastMetaFetch[uid]; ok && now.Sub(prev) < runningMetaFetchInterval {
		return false
	}
	r.lastMetaFetch[uid] = now
	return true
}

func (r *JobReconciler) clearRunningMetaFetch(uid types.UID) {
	if uid == "" {
		return
	}
	r.metaFetchMu.Lock()
	defer r.metaFetchMu.Unlock()
	delete(r.lastMetaFetch, uid)
}

func (r *JobReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return time.Now()
}

var workerJobCreatedRE = regexp.MustCompile(`job created: ([0-9A-Za-z_-]+)`)

// NewJobReconciler creates a new JobReconciler with all dependencies.
func NewJobReconciler(c client.Client, scheme *runtime.Scheme, recorder events.EventRecorder) *JobReconciler {
	return &JobReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: recorder,
		Gate:     NewQuotaGate(),
	}
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs/finalizers,verbs=update
// +kubebuilder:rbac:groups=kubeadp.io,resources=agents,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agents/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agenttemplates,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeadp.io,resources=kubeadpconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods/log,verbs=get
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile is part of the main kubernetes reconciliation loop
func (r *JobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return recoverReconcile(ctx, "Job", req, r.Client, &kubeadpv1alpha1.Job{}, func(obj client.Object, cond metav1.Condition) {
		setStatusConditionSanitized(&obj.(*kubeadpv1alpha1.Job).Status.Conditions, cond)
	}, r.Recorder, func() (ctrl.Result, error) {
		log := log.FromContext(ctx)

		// Get Job CR
		job := &kubeadpv1alpha1.Job{}
		if err := r.Get(ctx, req.NamespacedName, job); err != nil {
			if errors.IsNotFound(err) {
				// Job deleted, nothing to do
				return ctrl.Result{}, nil
			}
			log.Error(err, "unable to fetch Job")
			return ctrl.Result{}, err
		}

		res, err := r.reconcileJob(ctx, job)
		if err == nil && job.DeletionTimestamp.IsZero() && !isJobFinished(job.Status.Phase) {
			if !res.Requeue && res.RequeueAfter <= 0 {
				res.RequeueAfter = JobDefaultPollInterval
			} else if res.RequeueAfter > JobMaxRequeueInterval {
				res.RequeueAfter = JobMaxRequeueInterval
			}
		}
		return res, err
	})
}

func (r *JobReconciler) reconcileJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// A Job and its worker job share one lifecycle (see job_lifecycle.go).
	if !job.DeletionTimestamp.IsZero() {
		return r.handleJobDeletion(ctx, job)
	}
	if rootUID := string(job.UID); rootUID != "" && job.Labels[a2a.LabelLineage] == "" {
		if job.Labels == nil {
			job.Labels = make(map[string]string)
		}
		job.Labels[a2a.LabelLineage] = rootUID
		if err := r.Update(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		if err := a2a.ReconcileLineagePolicy(ctx, r.Client, r.Scheme, job, rootUID); err != nil {
			log.Error(err, "failed to reconcile lineage A2APolicy for Job")
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "LineagePolicyFailed", "ReconcileLineagePolicy", "Failed to reconcile lineage A2APolicy: %v", err)
			}
			return ctrl.Result{}, err
		}
	}
	if job.Spec.Attach != nil {
		return r.reconcileAttachedJob(ctx, job)
	}
	if err := r.ensureWorkerFinalizer(ctx, job); err != nil {
		return ctrl.Result{}, err
	}

	// If new, initialize status and create Pod
	// Also handle incomplete Running state (Running but no Pod created yet)
	// This can happen if context processing failed after Phase was set to Running
	// and the status update to Failed encountered a conflict
	if job.Status.Phase == "" ||
		(job.Status.Phase == kubeadpv1alpha1.JobPhasePending && job.Spec.AgentRef != nil && job.Status.JobID == "" && !r.isJobHeldForQuota(job)) ||
		(job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning && job.Status.PodName == "" && (job.Spec.AgentRef == nil || job.Status.JobID == "")) {
		return r.initializeJob(ctx, job)
	}

	// If queued, check if capacity is available
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseQueued {
		return r.handleQueuedJob(ctx, job)
	}

	// A Job held for provider quota (Warn mode) stays Pending until it is
	// overridden or re-applied. The override lets it proceed through normal
	// admission once; otherwise it is rechecked on a slow timer.
	if r.isJobHeldForQuota(job) {
		return r.reconcileHeldJob(ctx, job)
	}

	// Execute any pending declarative actionRequests (including retry on finished jobs)
	if changed, err := r.reconcileJobActions(ctx, job); err != nil {
		return ctrl.Result{}, err
	} else if changed && job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	// A finished Job whose retry waits for the Agent is neither cleaned up nor forgotten.
	if d := actionRequeueDelay(job); d > 0 && isJobFinished(job.Status.Phase) {
		return ctrl.Result{RequeueAfter: d}, nil
	}

	// A Job given up as lost, or whose retry seemed to fail, follows its worker job again.
	if reopened, err := r.reopenFinishedJob(ctx, job); err != nil {
		return ctrl.Result{}, err
	} else if reopened {
		return ctrl.Result{RequeueAfter: JobFastPollInterval}, nil
	}

	// If completed/failed, revoke any granted access immediately, then handle
	// cleanup based on KubeadpConfig.
	if isJobFinished(job.Status.Phase) {
		if err := r.cleanupFinishedJobAccess(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		return r.handleJobCleanup(ctx, job)
	}

	// For Running jobs: check timeout and user-initiated stop first. They must come before the worker
	// sync, which asks for a requeue while the worker job runs and would otherwise return early.
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
		// Check timeout before user stop — if both apply, timeout is the cause
		if isJobTimedOut(job) {
			return r.handleTimeout(ctx, job)
		}

		if isJobStoppedByUser(job) {
			return r.handleStop(ctx, job)
		}
	}

	// If job already has a job ID or pod published one, run jobSync
	if job.Status.JobID != "" {
		if res, err := r.syncWorkerJob(ctx, job); err != nil || res.RequeueAfter > 0 || res.Requeue {
			return res, err
		}
	}

	// Update job status from Pod status
	if err := r.updateJobStatusFromPod(ctx, job); err != nil {
		log.Error(err, "unable to update job status")
		return ctrl.Result{}, err
	}

	// Schedule requeue at timeout expiry for Running jobs with timeout
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning && job.Spec.Timeout != nil {
		if ref := jobTimeoutReference(job); ref != nil {
			remaining := job.Spec.Timeout.Duration - time.Since(ref.Time)
			if remaining > 0 {
				return ctrl.Result{RequeueAfter: capNonTerminalRequeue(remaining)}, nil
			}
		}
	}

	// While job is Running and submit pod is Running but JobID is not yet known,
	// requeue quickly so PodLogReader discovers the JobID promptly.
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning && job.Status.JobID == "" && job.Status.PodName != "" {
		return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
	}

	if !isJobFinished(job.Status.Phase) {
		return ctrl.Result{RequeueAfter: JobDefaultPollInterval}, nil
	}

	return ctrl.Result{}, nil
}

// initializeJob initializes a new Job and creates its Pod.
// Two paths:
//   - agentRef: connects to a running Agent via --attach
//   - templateRef: creates a standalone ephemeral Pod from template config
func (r *JobReconciler) initializeJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Determine which path: agentRef or templateRef
	isTemplateRef := job.Spec.TemplateRef != nil

	var cfg agentConfig
	var refName string // agent name or template name
	var serverURL string
	var agentForGates *kubeadpv1alpha1.Agent // agent fetched for the admission gates below

	if isTemplateRef {
		// templateRef path: resolve config from AgentTemplate
		var err error
		cfg, refName, err = r.resolveTemplateConfig(ctx, job)
		if err != nil {
			log.Error(err, "unable to get AgentTemplate")
			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentError, err)
		}
		// No serverURL for template-based jobs (standalone Pod)
	} else {
		// agentRef path: resolve config from Agent
		var err error
		cfg, refName, err = r.getAgentConfigWithName(ctx, job)
		if err != nil {
			log.Error(err, "unable to get Agent")
			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentError, err)
		}

		var agent kubeadpv1alpha1.Agent
		if err := r.Get(ctx, client.ObjectKey{Namespace: job.Namespace, Name: refName}, &agent); err == nil {
			if agent.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator {
				return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentIsOrchestrator,
					fmt.Errorf("agent %s is an orchestrator; jobs run on worker agents (use a session on an orchestrator)", refName))
			}
			agentForGates = &agent
		}

		// Agent always has a server — compute the URL for --attach
		port := cfg.port
		if port == 0 {
			port = DefaultServerPort
		}
		sysCfg := r.getSystemConfig(ctx)
		serverURL = ServerURL(refName, job.Namespace, port, sysCfg.clusterDomain)
	}

	// Add label to Job (agent or template label)
	needsUpdate := false
	if job.Labels == nil {
		job.Labels = make(map[string]string)
	}
	if isTemplateRef {
		if job.Labels[AgentTemplateLabelKey] != refName {
			job.Labels[AgentTemplateLabelKey] = refName
			needsUpdate = true
		}
	} else {
		if job.Labels[AgentLabelKey] != refName {
			job.Labels[AgentLabelKey] = refName
			needsUpdate = true
		}
	}

	if needsUpdate {
		if err := r.Update(ctx, job); err != nil {
			log.Error(err, "unable to update Job")
			return ctrl.Result{}, err
		}
		// Requeue to continue with updated job
		return ctrl.Result{Requeue: true}, nil
	}

	// For agentRef jobs: check suspend, capacity, and quota — but only for a
	// Job that has not been admitted yet. A pre-occupied Job (phase Running,
	// submit retrying) already holds its slot and lost its queuedAt at
	// admission; re-running the checks here would re-queue it behind younger
	// waiters, so it goes straight back to its (idempotent) submit below.
	if !isTemplateRef && job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		// Check if agent is suspended
		if cfg.suspend {
			log.Info("agent is suspended, queueing job", "agent", refName)
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Queued", "Queued", "Agent %q is suspended, job queued", refName)

			job.Status.ObservedGeneration = job.Generation
			job.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
			r.ensureQueuedAt(job)

			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeQueued,
				Status:  metav1.ConditionTrue,
				Reason:  kubeadpv1alpha1.ReasonAgentSuspended,
				Message: fmt.Sprintf("Agent %q is suspended", refName),
			})

			if err := r.Status().Update(ctx, job); err != nil {
				log.Error(err, "unable to update Job status")
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check if the agent takes no new jobs for now.
		if reason, message := agentHold(agentForGates); reason != "" {
			log.Info("agent takes no new jobs, queueing job", "agent", refName, "reason", reason)
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Queued", "Queued", "%s", message)

			job.Status.ObservedGeneration = job.Generation
			job.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
			r.ensureQueuedAt(job)

			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeQueued,
				Status:  metav1.ConditionTrue,
				Reason:  reason,
				Message: message,
			})

			if err := r.Status().Update(ctx, job); err != nil {
				log.Error(err, "unable to update Job status")
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check if agent server is ready (e.g., resuming from standby)
		if !cfg.serverReady {
			log.Info("agent server not ready, queueing job", "agent", refName)
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Queued", "Queued", "Agent %q server not ready, job queued", refName)

			job.Status.ObservedGeneration = job.Generation
			job.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
			r.ensureQueuedAt(job)

			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeQueued,
				Status:  metav1.ConditionTrue,
				Reason:  kubeadpv1alpha1.ReasonAgentServerNotReady,
				Message: fmt.Sprintf("Agent %q server is not ready", refName),
			})

			if err := r.Status().Update(ctx, job); err != nil {
				log.Error(err, "unable to update Job status")
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check agent capacity if MaxConcurrentJobs is set. The Job's established
		// wait start (status.queuedAt, or now for a Job that never waited) decides
		// its queue place: checking against now would let the Job lose its place
		// every time it re-enters initialization from the dequeue.
		if cfg.maxConcurrentJobs != nil && *cfg.maxConcurrentJobs > 0 {
			since := r.now()
			if t, ok := waiterSince(job); ok {
				since = t
			}
			hasCapacity, err := r.checkAgentCapacity(ctx, job.Namespace, refName, job.Name, since, job.CreationTimestamp.Time, *cfg.maxConcurrentJobs)
			if err != nil {
				log.Error(err, "unable to check agent capacity")
				return ctrl.Result{}, err
			}

			if !hasCapacity {
				log.Info("agent at capacity, queueing job", "agent", refName, "maxConcurrent", *cfg.maxConcurrentJobs)
				r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Queued", "Queued", "Agent %q at capacity (max: %d), job queued", refName, *cfg.maxConcurrentJobs)

				job.Status.ObservedGeneration = job.Generation
				job.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
				job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{
					Name: refName,
				}
				r.ensureQueuedAt(job)

				meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
					Type:    kubeadpv1alpha1.ConditionTypeQueued,
					Status:  metav1.ConditionTrue,
					Reason:  kubeadpv1alpha1.ReasonAgentAtCapacity,
					Message: fmt.Sprintf("Waiting for agent %q capacity (max: %d)", refName, *cfg.maxConcurrentJobs),
				})

				if err := r.Status().Update(ctx, job); err != nil {
					log.Error(err, "unable to update Job status")
					return ctrl.Result{}, err
				}

				return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
			}
		}

		// Check agent quota if configured
		if cfg.quota != nil {
			agent, err := r.getAgentForQuota(ctx, refName, job.Namespace)
			if err != nil {
				log.Error(err, "unable to get Agent for quota check")
				return ctrl.Result{}, err
			}

			hasQuota, requeueDelay, err := r.checkAgentQuota(ctx, agent, cfg.quota)
			if err != nil {
				log.Error(err, "unable to check agent quota")
				return ctrl.Result{}, err
			}

			if !hasQuota {
				log.Info("agent quota exceeded, queueing job",
					"agent", refName,
					"maxJobStarts", *cfg.quota.MaxJobStarts,
					"windowSeconds", *cfg.quota.WindowSeconds)
				r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "QuotaExceeded", "Queued", "Agent %q quota exceeded (max: %d per %ds), job queued", refName, *cfg.quota.MaxJobStarts, *cfg.quota.WindowSeconds)

				job.Status.ObservedGeneration = job.Generation
				job.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
				job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{
					Name: refName,
				}
				r.ensureQueuedAt(job)

				meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
					Type:   kubeadpv1alpha1.ConditionTypeQueued,
					Status: metav1.ConditionTrue,
					Reason: kubeadpv1alpha1.ReasonQuotaExceeded,
					Message: fmt.Sprintf("Waiting for agent %q quota (max: %d per %ds)",
						refName, *cfg.quota.MaxJobStarts, *cfg.quota.WindowSeconds),
				})

				if err := r.Status().Update(ctx, job); err != nil {
					log.Error(err, "unable to update Job status")
					return ctrl.Result{}, err
				}

				return ctrl.Result{RequeueAfter: requeueDelay}, nil
			}

			// Provider-backed quota (if configured): refresh, evaluate and apply
			// the enforcement mode. This is independent of the start-rate limit
			// checked above.
			if cfg.quota.Provider != nil {
				if res, err := r.admitJobProviderQuota(ctx, job, refName, agent, cfg.quota.Provider); err != nil {
					return res, err
				} else if job.Status.Phase == kubeadpv1alpha1.JobPhasePending || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
					// Held (Warn) or denied (Strict): stop admission here and do
					// NOT create a Pod. Audit (and Off, Warn-with-room) leave the
					// phase empty and fall through to normal pod creation.
					return res, nil
				}
			}
		}
	}

	if job.Spec.AgentRef != nil {
		// Keep the Job in Pending (without StartTime) until the worker accepts
		// it and returns a job ID; Pending direct-submit Jobs still count
		// toward concurrency slots in agentLoad.
		if job.Status.Phase != kubeadpv1alpha1.JobPhasePending || job.Status.AgentRef == nil {
			job.Status.ObservedGeneration = job.Generation
			job.Status.Phase = kubeadpv1alpha1.JobPhasePending
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
			job.Status.QueuedAt = nil
			job.Status.StartTime = nil
			if serverURL != "" {
				job.Status.Session = &kubeadpv1alpha1.SessionInfo{
					Title: sessionTitle(job),
				}
			}
			if err := r.Status().Update(ctx, job); err != nil {
				if errors.IsConflict(err) {
					log.V(1).Info("conflict setting pending phase before direct submit, requeuing")
					return ctrl.Result{Requeue: true}, nil
				}
				log.Error(err, "unable to set pending phase before direct submit")
				return ctrl.Result{}, err
			}
			if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
				log.Error(err, "unable to refresh job before direct submit")
				return ctrl.Result{}, err
			}
		}

		agent := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, types.NamespacedName{Name: job.Spec.AgentRef.Name, Namespace: job.Namespace}, agent); err != nil {
			return ctrl.Result{}, err
		}
		if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
			if err := reconcilePrincipalSAAndSecret(ctx, r.Client, r.Scheme, job, a2a.JobSAName(job.Name)); err != nil {
				log.Error(err, "unable to reconcile per-Job A2A ServiceAccount and bound Secret")
				return ctrl.Result{}, err
			}
		}
		// Reconcile the Job's own access bindings and gate submission until they
		// exist. A Job with access starts only after the bindings are in place.
		if err := r.reconcileJobAccess(ctx, job); err != nil {
			log.Error(err, "unable to reconcile Job access")
			return ctrl.Result{}, err
		}
		if job.Spec.Access != nil && job.Spec.Access.HasAccess() && !accessAllGranted(job.Status.Access) {
			if reason := firstRefusedAccessReason(job.Status.Access); reason != "" {
				log.Info("Job access refused; failing Job", "job", job.Name, "reason", reason)
				return r.failJobForRefusedAccess(ctx, job, reason)
			}
			log.Info("Job access bindings not yet granted; delaying submission", "job", job.Name)
			if err := r.Status().Update(ctx, job); err != nil {
				if errors.IsConflict(err) {
					return ctrl.Result{Requeue: true}, nil
				}
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		return r.submitJobToWorker(ctx, job, cfg)
	}

	// TemplateRef (ephemeral) jobs have their own per-run ServiceAccount and may
	// also request access. Reconcile the bindings and delay Pod creation until
	// they are granted.
	if err := r.reconcileJobAccess(ctx, job); err != nil {
		log.Error(err, "unable to reconcile Job access")
		return ctrl.Result{}, err
	}
	if job.Spec.Access != nil && job.Spec.Access.HasAccess() && !accessAllGranted(job.Status.Access) {
		if reason := firstRefusedAccessReason(job.Status.Access); reason != "" {
			log.Info("Job access refused; failing Job", "job", job.Name, "reason", reason)
			return r.failJobForRefusedAccess(ctx, job, reason)
		}
		log.Info("Job access bindings not yet granted; delaying Pod creation", "job", job.Name)
		if err := r.Status().Update(ctx, job); err != nil {
			if errors.IsConflict(err) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}

	// Pre-occupy capacity slot by setting Job status to Running BEFORE creating Pod.
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
		if isTemplateRef {
			job.Status.TemplateRef = &kubeadpv1alpha1.AgentTemplateReference{Name: refName}
		} else {
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
		}
		now := metav1.Now()
		job.Status.StartTime = &now
		job.Status.QueuedAt = nil // admitted: the Job no longer waits for the Agent

		// Store session title for agentRef Jobs (used to look up session later).
		// The same title is passed to `opencode run --title` in the Pod command.
		if serverURL != "" {
			job.Status.Session = &kubeadpv1alpha1.SessionInfo{
				Title: sessionTitle(job),
			}
		}

		if err := r.Status().Update(ctx, job); err != nil {
			if errors.IsConflict(err) {
				log.V(1).Info("conflict pre-occupying capacity slot, requeuing")
				return ctrl.Result{Requeue: true}, nil
			}
			log.Error(err, "unable to pre-occupy capacity slot")
			return ctrl.Result{}, err
		}

		// Refresh job to get updated version
		if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
			log.Error(err, "unable to refresh job after pre-occupying slot")
			return ctrl.Result{}, err
		}

		log.Info("pre-occupied capacity slot", "job", job.Name, "ref", refName)
	}

	// Generate Pod name
	podName := fmt.Sprintf("%s-pod", job.Name)

	// Check if Pod already exists
	existingPod := &corev1.Pod{}
	podKey := types.NamespacedName{Name: podName, Namespace: job.Namespace}
	if err := r.Get(ctx, podKey, existingPod); err == nil {
		// Pod already exists, update status with Pod info
		job.Status.PodName = podName
		if updateErr := r.Status().Update(ctx, job); updateErr != nil {
			if errors.IsConflict(updateErr) {
				log.V(1).Info("conflict updating existing Pod status, requeuing")
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{}, nil
	}

	// Process all contexts using priority-based resolution
	// Priority (lowest to highest):
	//   1. Agent/Template contexts (defaults)
	//   2. Job.contexts (Job-specific contexts)
	//   3. Job.description (highest, becomes ${WORKSPACE_DIR}/job.md)
	contextConfigMap, fileMounts, dirMounts, gitMounts, err := r.processAllContexts(ctx, job, cfg)
	if err != nil {
		log.Error(err, "unable to process contexts")

		// Refresh job to get latest version before updating status
		if refreshErr := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); refreshErr != nil {
			log.Error(refreshErr, "unable to refresh job for context error status update")
			return ctrl.Result{}, refreshErr
		}

		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonContextError, err)
	}

	// Create ConfigMap in Job's namespace (where Pod runs)
	if contextConfigMap != nil {
		if err := r.Create(ctx, contextConfigMap); err != nil {
			if !errors.IsAlreadyExists(err) {
				log.Error(err, "unable to create context ConfigMap")

				// Refresh job to get latest version before updating status
				if refreshErr := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); refreshErr != nil {
					log.Error(refreshErr, "unable to refresh job for ConfigMap error status update")
					return ctrl.Result{}, refreshErr
				}

				return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonConfigMapCreationError, err)
			}
		}
	}

	// Get system configuration (image, pull policies, proxy) from cluster-scoped KubeadpConfig
	sysCfg := r.getSystemConfig(ctx)

	// Apply cluster-level defaults where Agent/Template doesn't specify its own
	cfg.applySystemDefaults(sysCfg)

	// Create Pod with configuration and context mounts
	// For agentRef, serverURL is passed to generate --attach command
	pod := buildPod(job, podName, cfg, contextConfigMap, fileMounts, dirMounts, gitMounts, sysCfg, serverURL)

	// Record job start for quota tracking BEFORE creating Pod (agentRef only).
	var quotaAgent *kubeadpv1alpha1.Agent
	if !isTemplateRef && cfg.quota != nil {
		var err error
		quotaAgent, err = r.getAgentForQuota(ctx, refName, job.Namespace)
		if err != nil {
			log.Error(err, "unable to get Agent for quota recording")

			// Refresh job to get latest version before updating status
			if refreshErr := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); refreshErr != nil {
				log.Error(refreshErr, "unable to refresh job for quota error status update")
				return ctrl.Result{}, refreshErr
			}

			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentError, fmt.Errorf("failed to get Agent for quota: %v", err))
		}

		if err := r.recordJobStart(ctx, quotaAgent, job, cfg.quota); err != nil {
			log.Error(err, "failed to record job start for quota")

			// Refresh job to get latest version before updating status
			if refreshErr := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); refreshErr != nil {
				log.Error(refreshErr, "unable to refresh job for quota record error status update")
				return ctrl.Result{}, refreshErr
			}

			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentError, fmt.Errorf("failed to record quota: %v", err))
		}
		log.V(1).Info("recorded job start for quota", "job", job.Name, "agent", refName)
	}

	if err := r.Create(ctx, pod); err != nil {
		log.Error(err, "unable to create Pod", "pod", podName, "namespace", job.Namespace)
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "PodCreationFailed", "CreatePod", "Failed to create pod: %v", err)

		// Rollback quota record if it was recorded
		if quotaAgent != nil {
			if rollbackErr := r.removeJobStart(ctx, quotaAgent, job, cfg.quota); rollbackErr != nil {
				log.Error(rollbackErr, "failed to rollback quota record after Pod creation failure")
			} else {
				log.V(1).Info("rolled back quota record", "job", job.Name, "agent", refName)
			}
		}

		// Refresh job to get latest version before updating status
		if refreshErr := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); refreshErr != nil {
			log.Error(refreshErr, "unable to refresh job for Pod creation error status update")
			return ctrl.Result{}, refreshErr
		}

		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonPodCreationError, err)
	}

	// Refresh job to get latest version before final status update
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		log.Error(err, "unable to refresh job for final status update")
		return ctrl.Result{}, err
	}

	// Update status with Pod info (Job is already Running from pre-occupation)
	job.Status.PodName = podName

	if err := r.Status().Update(ctx, job); err != nil {
		if errors.IsConflict(err) {
			log.V(1).Info("conflict updating final status, requeuing")
			return ctrl.Result{Requeue: true}, nil
		}
		log.Error(err, "unable to update Job status")
		return ctrl.Result{}, err
	}

	log.Info("initialized Job", "pod", podName, "image", cfg.kubeadpImage)
	r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "PodCreated", "CreatePod", "Created pod %s", podName)
	return ctrl.Result{}, nil
}

// updateJobFailed updates the Job status to Failed with a reason and error message.
// This is used for terminal configuration errors where requeuing is not appropriate.
func (r *JobReconciler) updateJobFailed(ctx context.Context, job *kubeadpv1alpha1.Job, reason string, err error) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	job.Status.ObservedGeneration = job.Generation
	job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	now := metav1.Now()
	job.Status.CompletionTime = &now
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeReady,
		Status:  metav1.ConditionFalse,
		Reason:  reason,
		Message: err.Error(),
	})

	if updateErr := r.Status().Update(ctx, job); updateErr != nil {
		if errors.IsConflict(updateErr) {
			log.V(1).Info("conflict updating failed status, requeuing")
			return ctrl.Result{Requeue: true}, nil
		}
		log.Error(updateErr, "unable to update Job status to Failed")
		return ctrl.Result{}, updateErr
	}

	return ctrl.Result{}, nil
}

// updateJobStatusFromPod syncs job status from Pod status
func (r *JobReconciler) updateJobStatusFromPod(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	log := log.FromContext(ctx)

	if job.Status.PodName == "" {
		return nil
	}

	// Get Pod status (Pod is always in same namespace as Job)
	pod := &corev1.Pod{}
	podKey := types.NamespacedName{Name: job.Status.PodName, Namespace: job.Namespace}
	if err := r.Get(ctx, podKey, pod); err != nil {
		if errors.IsNotFound(err) {
			log.Error(err, "Pod not found", "pod", job.Status.PodName)
			if job.Status.JobID == "" && job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
				job.Status.ObservedGeneration = job.Generation
				job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
				now := metav1.Now()
				if job.Status.CompletionTime == nil {
					job.Status.CompletionTime = &now
				}
				meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
					Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
					Status:  metav1.ConditionFalse,
					Reason:  kubeadpv1alpha1.ReasonPodNotFound,
					Message: fmt.Sprintf("submit pod %s was not found while job was running", job.Status.PodName),
				})
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "PodNotFound", "Failed", "Submit pod %s not found", job.Status.PodName)
				return r.Status().Update(ctx, job)
			}
			return nil
		}
		return err
	}

	// Learn the worker job id as soon as the job-submit pod has started the job,
	// so the Job is bound to the real worker job (and actions and mirroring
	// work) while it runs, not only after it has finished.
	if job.Status.JobID == "" && r.PodLogReader != nil && pod.Status.Phase == corev1.PodRunning {
		if logs, err := r.PodLogReader(ctx, job.Namespace, pod.Name, jobSubmitContainerName, 8192); err == nil {
			if m := workerJobCreatedRE.FindStringSubmatch(logs); m != nil {
				job.Status.JobID = m[1]
				if job.Status.Worker == nil {
					job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: "running"}
				}
				if err := r.Status().Update(ctx, job); err != nil {
					return err
				}
				return r.ensureWorkerFinalizer(ctx, job)
			}
		}
	}

	// Tell why a Pod that has not started yet has not (a Job would otherwise sit Running with no hint).
	if changed := syncPodPendingCondition(job, pod); changed {
		if err := r.Status().Update(ctx, job); err != nil {
			return err
		}
	}

	// Check Pod phase
	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		now := metav1.Now()
		job.Status.CompletionTime = &now
		log.Info("job completed", "pod", job.Status.PodName)
		r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Completed", "Completed", "Job completed successfully")
		r.recordJobDuration(job)
		// Resolve session info and job ID from the Agent's kubeadp-agent worker (best-effort)
		if id := jobIDFromPod(pod); id != "" {
			job.Status.JobID = id
			if job.Status.Worker == nil {
				job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: "running"}
			}
		}
		r.resolveSessionInfo(ctx, job, pod)
		if job.Status.JobID != "" {
			if _, err := r.syncWorkerJob(ctx, job); err == nil {
				return nil
			}
		}
		return r.Status().Update(ctx, job)
	case corev1.PodFailed:
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		now := metav1.Now()
		job.Status.CompletionTime = &now

		// Extract container failure details for better diagnostics
		failureDetail := getPodFailureDetail(pod)
		if failureDetail != "" {
			log.Info("job failed", "pod", job.Status.PodName, "detail", failureDetail)
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "Failed", "Failed", "Job failed: %s", failureDetail)
		} else {
			log.Info("job failed", "pod", job.Status.PodName)
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "Failed", "Failed", "Job failed")
		}
		r.recordJobDuration(job)
		// Resolve session info and job ID from the Agent's kubeadp-agent worker (best-effort)
		if id := jobIDFromPod(pod); id != "" {
			job.Status.JobID = id
			if job.Status.Worker == nil {
				job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: "running"}
			}
		} else if job.Status.JobID == "" {
			// Submit pod failed before JobID learned -> Failed (reason: SubmitFailed, last log lines in msg)
			msg := failureDetail
			if r.PodLogReader != nil {
				if logs, err := r.PodLogReader(ctx, job.Namespace, pod.Name, jobSubmitContainerName, 4096); err == nil && strings.TrimSpace(logs) != "" {
					lines := strings.Split(strings.TrimSpace(logs), "\n")
					if len(lines) > 5 {
						lines = lines[len(lines)-5:]
					}
					logMsg := strings.Join(lines, "; ")
					if msg != "" {
						msg = msg + ": " + logMsg
					} else {
						msg = logMsg
					}
				}
			}
			if msg == "" {
				msg = fmt.Sprintf("submit pod %s failed before reporting job ID", pod.Name)
			}
			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
				Status:  metav1.ConditionFalse,
				Reason:  kubeadpv1alpha1.ReasonSubmitFailed,
				Message: msg,
			})
		}
		r.resolveSessionInfo(ctx, job, pod)
		if job.Status.JobID != "" {
			if _, err := r.syncWorkerJob(ctx, job); err == nil {
				return nil
			}
		}
		return r.Status().Update(ctx, job)
	}

	return nil
}

// podPendingReason says why a Pending Pod has not started: a container that cannot start (image pull,
// bad config), else an unschedulable Pod, else just that it is Pending. The reason is always a token the
// API server accepts as a condition reason.
func podPendingReason(pod *corev1.Pod) (reason, message string) {
	statuses := append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...)
	for _, cs := range statuses {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "PodInitializing" && w.Reason != "ContainerCreating" {
			return w.Reason, fmt.Sprintf("container %s: %s", cs.Name, strings.TrimSpace(w.Message))
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason != "" {
			return c.Reason, c.Message
		}
	}
	return "Pending", fmt.Sprintf("pod %s is Pending (not scheduled or not started yet)", pod.Name)
}

// syncPodPendingCondition sets PodPending=True with the reason while the Pod is Pending, and PodPending=False
// once it is not (only if the condition was set before). It reports whether the Job changed.
func syncPodPendingCondition(job *kubeadpv1alpha1.Job, pod *corev1.Pod) bool {
	cur := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypePodPending)
	if pod.Status.Phase == corev1.PodPending {
		reason, message := podPendingReason(pod)
		reason = workerStatusReason(reason) // a valid condition reason whatever the Pod reported
		if cur != nil && cur.Status == metav1.ConditionTrue && cur.Reason == reason && cur.Message == message {
			return false
		}
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type: kubeadpv1alpha1.ConditionTypePodPending, Status: metav1.ConditionTrue, Reason: reason, Message: message,
		})
		return true
	}
	if cur != nil && cur.Status == metav1.ConditionTrue {
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type: kubeadpv1alpha1.ConditionTypePodPending, Status: metav1.ConditionFalse, Reason: "PodStarted", Message: "the Pod has started",
		})
		return true
	}
	return false
}

// getPodFailureDetail extracts a human-readable failure reason from a failed Pod.
// It inspects init container and container termination states to find the first
// non-zero exit code or OOM/Signal reason.
func getPodFailureDetail(pod *corev1.Pod) string {
	// Check init containers first (they run before the main container)
	for i := range pod.Status.InitContainerStatuses {
		term := pod.Status.InitContainerStatuses[i].State.Terminated
		if term != nil && term.ExitCode != 0 {
			return formatTerminationDetail(pod.Status.InitContainerStatuses[i].Name, term)
		}
	}
	// Check main containers
	for i := range pod.Status.ContainerStatuses {
		term := pod.Status.ContainerStatuses[i].State.Terminated
		if term != nil && term.ExitCode != 0 {
			return formatTerminationDetail(pod.Status.ContainerStatuses[i].Name, term)
		}
	}
	return ""
}

// formatTerminationDetail creates a human-readable string from a container termination state.
func formatTerminationDetail(containerName string, term *corev1.ContainerStateTerminated) string {
	switch {
	case term.Reason == "OOMKilled":
		return fmt.Sprintf("container %s: OOMKilled", containerName)
	case term.ExitCode != 0 && term.Message != "":
		return fmt.Sprintf("container %s: exit code %d (%s: %s)", containerName, term.ExitCode, term.Reason, term.Message)
	case term.ExitCode != 0:
		return fmt.Sprintf("container %s: exit code %d (%s)", containerName, term.ExitCode, term.Reason)
	case term.Message != "":
		return fmt.Sprintf("container %s: %s", containerName, term.Message)
	default:
		return fmt.Sprintf("container %s: %s", containerName, term.Reason)
	}
}

// jobSubmitContainerName is the name of the Job Pod container that runs
// `kubeadp job-submit`; its termination message carries the job ID.
const jobSubmitContainerName = "agent"

// jobIDFromPod reads the kubeadp-agent job ID that `kubeadp job-submit`
// published through the termination message of the agent container
// ({"jobId":"<id>"}). It returns "" when the container has not terminated or
// published no ID.
func jobIDFromPod(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	for i := range pod.Status.ContainerStatuses {
		cs := pod.Status.ContainerStatuses[i]
		if cs.Name != jobSubmitContainerName || cs.State.Terminated == nil || cs.State.Terminated.Message == "" {
			continue
		}
		var msg struct {
			JobID string `json:"jobId"`
		}
		if err := json.Unmarshal([]byte(cs.State.Terminated.Message), &msg); err == nil && msg.JobID != "" {
			return msg.JobID
		}
	}
	return ""
}

// bindJobIDFromPod attempts to determine the worker job ID from the submit pod
// (termination message first, then container log) and records it in job.Status.JobID.
func (r *JobReconciler) bindJobIDFromPod(ctx context.Context, job *kubeadpv1alpha1.Job, pod *corev1.Pod) string {
	if job.Status.JobID != "" {
		return job.Status.JobID
	}
	if pod == nil {
		return ""
	}
	if id := jobIDFromPod(pod); id != "" {
		job.Status.JobID = id
		return id
	}
	if r.PodLogReader != nil {
		if logs, err := r.PodLogReader(ctx, job.Namespace, pod.Name, jobSubmitContainerName, 8192); err == nil {
			if m := workerJobCreatedRE.FindStringSubmatch(logs); m != nil {
				job.Status.JobID = m[1]
				return m[1]
			}
		}
	}
	return ""
}

// resolveSessionInfo resolves the kubeadp-agent job that ran this Job and
// populates job.Status.Session: the ID is the job ID (published by the Job
// Pod through its termination message) and the summary carries token usage and
// cost when the worker reports them in the job result.
// This is best-effort: failures are logged but do not block Job completion.
func (r *JobReconciler) resolveSessionInfo(ctx context.Context, job *kubeadpv1alpha1.Job, pod *corev1.Pod) {
	log := log.FromContext(ctx)

	// Only resolve for agentRef Jobs that have a session title
	if job.Status.Session == nil || job.Status.Session.Title == "" {
		return
	}
	if job.Status.AgentRef == nil {
		return
	}

	jobID := jobIDFromPod(pod)
	if jobID == "" {
		log.V(1).Info("cannot resolve session: the Pod published no job ID", "pod", job.Status.PodName)
		return
	}
	job.Status.Session.ID = jobID
	agentName := job.Status.AgentRef.Name
	log.Info("resolved session for job", "jobID", jobID, "agent", agentName)

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		log.V(1).Info("cannot read job usage: agent not found", "agent", agentName, "error", err)
		return
	}
	if agent.Status.URL == "" {
		log.V(1).Info("cannot read job usage: agent has no URL", "agent", agentName)
		return
	}

	// The API bearer token lives in the Agent's kubeadp Secret. It is read here
	// only to authenticate the request and is never logged.
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	if err := r.Get(ctx, secretKey, secret); err != nil {
		log.V(1).Info("cannot read job usage: kubeadp secret unavailable", "secret", secretKey.Name, "error", err)
		return
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))

	client, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		log.V(1).Info("cannot initialize kubeadp client", "error", err)
		return
	}
	result, err := client.Result(ctx, jobID)
	if err != nil {
		log.V(1).Info("cannot read job result", "jobID", jobID, "error", err)
		return
	}
	if result.Usage == nil {
		return
	}
	job.Status.Session.Summary = &kubeadpv1alpha1.SessionSummary{
		Cost: fmt.Sprintf("%.6f", result.Usage.Cost),
		TokenUsage: &kubeadpv1alpha1.TokenUsage{
			Input:     result.Usage.InputTokens,
			Output:    result.Usage.OutputTokens,
			Reasoning: result.Usage.ReasoningTokens,
			Cache:     result.Usage.CacheTokens,
		},
	}
	job.Status.JobID = jobID
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: result.Status}
	} else {
		job.Status.Worker.Status = result.Status
	}
}

// SetupWithManager sets up the controller with the Manager.
// Pods have OwnerReferences to Jobs (same namespace), so we use Owns for automatic mapping.
const jobAgentRefIndexField = "spec.agentRef.name"

func (r *JobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &kubeadpv1alpha1.Job{}, jobAgentRefIndexField, func(obj client.Object) []string {
		j, ok := obj.(*kubeadpv1alpha1.Job)
		if !ok || j.Spec.AgentRef == nil || j.Spec.AgentRef.Name == "" {
			return nil
		}
		return []string{j.Spec.AgentRef.Name}
	}); err != nil {
		return fmt.Errorf("indexing Job %s: %w", jobAgentRefIndexField, err)
	}

	b := ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.Job{}, builder.WithPredicates(specOrMetaChangedPredicate())).
		Owns(&corev1.Pod{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.enqueueJobsForAgentPod), builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: 4,
			// A rejected or conflicting status write is retried with backoff. The default backoff grows to
			// about 16 minutes, which makes a Job look stuck Running (holding its concurrency slot) long
			// after the worker finished; cap it.
			RateLimiter: workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](time.Second, 30*time.Second),
		})
	if r.ReenqueueEvents != nil {
		b = b.WatchesRawSource(source.Channel(r.ReenqueueEvents, &handler.EnqueueRequestForObject{}))
	}
	return b.Complete(r)
}

// enqueueJobsForAgentPod enqueues all non-terminal Jobs referencing an Agent
// when one of that Agent's server Pods changes (e.g. restart/eviction).
func (r *JobReconciler) enqueueJobsForAgentPod(ctx context.Context, obj client.Object) []reconcile.Request {
	labels := obj.GetLabels()
	if labels == nil || labels["app.kubernetes.io/component"] != "server" {
		return nil
	}
	agentName := labels[AgentLabelKey]
	if agentName == "" {
		return nil
	}
	var jobs kubeadpv1alpha1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(obj.GetNamespace()), client.MatchingFields{jobAgentRefIndexField: agentName}); err != nil {
		// Fallback for unit-test fake clients without a field index registered.
		if err := r.List(ctx, &jobs, client.InNamespace(obj.GetNamespace())); err != nil {
			return nil
		}
	}
	var reqs []reconcile.Request
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if isJobFinished(j.Status.Phase) {
			continue
		}
		if j.Spec.AgentRef != nil && j.Spec.AgentRef.Name == agentName {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: j.Namespace, Name: j.Name}})
		}
	}
	return reqs
}

// getAgentConfigWithName retrieves the agent configuration and returns the agent name.
// Agent must be in the same namespace as the Job.
// Returns: agentConfig, agentName, error
func (r *JobReconciler) getAgentConfigWithName(ctx context.Context, job *kubeadpv1alpha1.Job) (agentConfig, string, error) {
	log := log.FromContext(ctx)

	// AgentRef is required - Job must specify which Agent to use
	if job.Spec.AgentRef == nil {
		return agentConfig{}, "", fmt.Errorf("agentRef is required: Job %q does not specify agentRef", job.Name)
	}

	agentName := job.Spec.AgentRef.Name

	// Get Agent from Job's namespace
	agent := &kubeadpv1alpha1.Agent{}
	agentKey := types.NamespacedName{
		Name:      agentName,
		Namespace: job.Namespace,
	}

	if err := r.Get(ctx, agentKey, agent); err != nil {
		log.Error(err, "unable to get Agent", "agent", agentName, "namespace", job.Namespace)
		return agentConfig{}, "", fmt.Errorf("agent %q not found in namespace %q: %w", agentName, job.Namespace, err)
	}

	// Resolve config, merging with template if referenced
	cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
	if err != nil {
		log.Error(err, "unable to resolve agent config", "agent", agentName)
		return agentConfig{}, "", err
	}

	return cfg, agentName, nil
}

// resolveTemplateConfig resolves configuration from an AgentTemplate for templateRef-based Jobs.
func (r *JobReconciler) resolveTemplateConfig(ctx context.Context, job *kubeadpv1alpha1.Job) (agentConfig, string, error) {
	log := log.FromContext(ctx)

	if job.Spec.TemplateRef == nil {
		return agentConfig{}, "", fmt.Errorf("templateRef is nil for Job %q", job.Name)
	}

	templateName := job.Spec.TemplateRef.Name

	tmpl := &kubeadpv1alpha1.AgentTemplate{}
	tmplKey := types.NamespacedName{
		Name:      templateName,
		Namespace: job.Namespace,
	}

	if err := r.Get(ctx, tmplKey, tmpl); err != nil {
		log.Error(err, "unable to get AgentTemplate", "template", templateName, "namespace", job.Namespace)
		return agentConfig{}, "", fmt.Errorf("agent template %q not found in namespace %q: %w", templateName, job.Namespace, err)
	}

	cfg := ResolveTemplateToConfig(tmpl)

	// WorkspaceDir is required
	if cfg.workspaceDir == "" {
		return agentConfig{}, "", fmt.Errorf("agent template %q has empty workspaceDir", templateName)
	}

	// Validate mutual exclusivity of config and configRef.
	// Since config is Schemaless, this cannot be enforced via CEL XValidation.
	if err := validateConfigMutualExclusion(&cfg); err != nil {
		return agentConfig{}, "", err
	}

	// Resolve configRef into inline config if set (configRef → config).
	if err := resolveAgentConfigRef(ctx, r.Client, job.Namespace, &cfg); err != nil {
		return agentConfig{}, "", err
	}

	return cfg, templateName, nil
}

// getAgentForQuota fetches the Agent object for quota operations.
// This is separate from getAgentConfigWithName to allow quota status updates
// while minimizing changes to existing code paths.
func (r *JobReconciler) getAgentForQuota(ctx context.Context, agentName, agentNamespace string) (*kubeadpv1alpha1.Agent, error) {
	agent := &kubeadpv1alpha1.Agent{}
	agentKey := types.NamespacedName{
		Name:      agentName,
		Namespace: agentNamespace,
	}

	if err := r.Get(ctx, agentKey, agent); err != nil {
		return nil, err
	}

	return agent, nil
}

// processAllContexts processes all contexts from Agent and Job
// and returns the ConfigMap, file mounts, directory mounts, and git mounts for the Pod.
//
// Content order in job.md (top to bottom):
//  1. Job.description (appears first in job.md)
//  2. Agent.contexts (Agent-level contexts)
//  3. Job.contexts (Job-specific contexts, appears last)
func (r *JobReconciler) processAllContexts(ctx context.Context, job *kubeadpv1alpha1.Job, cfg agentConfig) (*corev1.ConfigMap, []fileMount, []dirMount, []gitMount, error) {
	var resolved []resolvedContext
	var dirMounts []dirMount
	var gitMounts []gitMount

	// 1. Resolve Agent.contexts (appears after description in job.md)
	agentResolved, agentDirMounts, agentGitMounts, err := processContextItems(r.Client, ctx, cfg.contexts, job.Namespace, cfg.workspaceDir)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to resolve Agent contexts: %w", err)
	}
	resolved = append(resolved, agentResolved...)
	dirMounts = append(dirMounts, agentDirMounts...)
	gitMounts = append(gitMounts, agentGitMounts...)

	// 2. Resolve Job.contexts (appears last in job.md)
	jobResolved, jobDirMounts, jobGitMounts, err := processContextItems(r.Client, ctx, job.Spec.Contexts, job.Namespace, cfg.workspaceDir)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("failed to resolve Job contexts: %w", err)
	}
	resolved = append(resolved, jobResolved...)
	dirMounts = append(dirMounts, jobDirMounts...)
	gitMounts = append(gitMounts, jobGitMounts...)

	// 3. Handle Job.description (highest priority, becomes ${WORKSPACE_DIR}/job.md)
	var jobDescription string
	if job.Spec.Description != nil && *job.Spec.Description != "" {
		jobDescription = *job.Spec.Description
	}

	// Build the final content
	// - Separate contexts with mountPath (independent files)
	// - Contexts without mountPath are written to .kubeadp/context.md with XML tags
	//   (loaded via OpenCode's instructions config, avoiding conflicts with repo's AGENTS.md)
	// - job.md contains only the description
	configMapData := make(map[string]string)
	var fileMounts []fileMount

	// Build job.md content: description only
	var jobMdParts []string
	if jobDescription != "" {
		jobMdParts = append(jobMdParts, jobDescription)
	}

	// Build context file content: contexts without mountPath
	// Context is written to .kubeadp/context.md to avoid conflicts with repository's AGENTS.md
	var contextParts []string

	for _, rc := range resolved {
		if rc.mountPath != "" {
			// Context has explicit mountPath - create separate file
			configMapKey := sanitizeConfigMapKey(rc.mountPath)
			configMapData[configMapKey] = rc.content
			fileMounts = append(fileMounts, fileMount{filePath: rc.mountPath, fileMode: rc.fileMode})
		} else {
			// No mountPath - append to .kubeadp/context.md with XML tags
			// OpenCode loads this via OPENCODE_CONFIG_CONTENT instructions injection
			xmlTag := fmt.Sprintf("<context name=%q namespace=%q type=%q>\n%s\n</context>",
				rc.name, rc.namespace, rc.ctxType, rc.content)
			contextParts = append(contextParts, xmlTag)
		}
	}

	// Create job.md if there's any content (description only)
	// Mount at the configured workspace directory
	jobMdPath := cfg.workspaceDir + "/job.md"
	if len(jobMdParts) > 0 {
		jobMdContent := strings.Join(jobMdParts, "\n\n")
		configMapData[sanitizeConfigMapKey(jobMdPath)] = jobMdContent
		fileMounts = append(fileMounts, fileMount{filePath: jobMdPath})
	}

	// Create context file if there's any context content
	// Written to .kubeadp/context.md to avoid conflicts with repository's AGENTS.md
	// OpenCode loads this via OPENCODE_CONFIG_CONTENT env var with instructions config
	contextFilePath := cfg.workspaceDir + "/" + ContextFileRelPath
	if len(contextParts) > 0 {
		contextContent := strings.Join(contextParts, "\n\n")
		configMapData[sanitizeConfigMapKey(contextFilePath)] = contextContent
		fileMounts = append(fileMounts, fileMount{filePath: contextFilePath})
	}

	// Validate JSON syntax of user-provided config before processing
	if !configIsEmpty(cfg.config) {
		var jsonCheck interface{}
		if err := json.Unmarshal(cfg.config.Raw, &jsonCheck); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("invalid JSON in Agent config: %w", err)
		}
	}

	// Process skills/plugins and inject config (skills.paths + plugins + user config → opencode.json)
	skillGitMounts, fileMounts, err := processSkillsPluginsAndInjectConfig(cfg.skills, cfg.plugins, cfg.config, configMapData, fileMounts)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	gitMounts = append(gitMounts, skillGitMounts...)

	// Create ConfigMap if there's any content
	// ConfigMap is created in Agent's namespace (where Pod runs)
	var configMap *corev1.ConfigMap
	if len(configMapData) > 0 {
		configMapName := job.Name + ContextConfigMapSuffix
		configMap = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      configMapName,
				Namespace: job.Namespace,
				Labels: map[string]string{
					"app":       "kubeadp",
					JobLabelKey: job.Name,
				},
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(job, kubeadpv1alpha1.SchemeGroupVersion.WithKind("Job")),
				},
			},
			Data: configMapData,
		}
	}

	// Log all resolved git contexts for debugging
	logger := log.FromContext(ctx)
	for _, gm := range gitMounts {
		logger.Info("Resolved git context for Job",
			"job", job.Name,
			"context", gm.contextName,
			"repository", gm.repository,
			"ref", gm.ref,
			"depth", gm.depth,
			"mountPath", gm.mountPath,
			"syncEnabled", gm.syncEnabled,
		)
	}

	// Validate mount path conflicts
	// Multiple contexts mounting to the same path would silently overwrite each other,
	// so we detect and report conflicts explicitly.
	if err := validateMountPathConflicts(fileMounts, dirMounts, gitMounts); err != nil {
		return nil, nil, nil, nil, err
	}

	return configMap, fileMounts, dirMounts, gitMounts, nil
}

// validateMountPathConflicts checks for duplicate mount paths across all mount types.
// Returns an error if any two mounts target the same path.
func validateMountPathConflicts(fileMounts []fileMount, dirMounts []dirMount, gitMounts []gitMount) error {
	mountPaths := make(map[string]string) // path -> source description

	for _, fm := range fileMounts {
		if existing, ok := mountPaths[fm.filePath]; ok {
			return fmt.Errorf("mount path conflict: %q is used by both %s and a file mount", fm.filePath, existing)
		}
		mountPaths[fm.filePath] = "file mount"
	}

	for _, dm := range dirMounts {
		if existing, ok := mountPaths[dm.dirPath]; ok {
			return fmt.Errorf("mount path conflict: %q is used by both %s and directory mount (ConfigMap: %s)", dm.dirPath, existing, dm.configMapName)
		}
		mountPaths[dm.dirPath] = fmt.Sprintf("directory mount (ConfigMap: %s)", dm.configMapName)
	}

	for _, gm := range gitMounts {
		if existing, ok := mountPaths[gm.mountPath]; ok {
			return fmt.Errorf("mount path conflict: %q is used by both %s and git mount (%s)", gm.mountPath, existing, gm.contextName)
		}
		mountPaths[gm.mountPath] = fmt.Sprintf("git mount (%s)", gm.contextName)
	}

	return nil
}

// resolveMountPath converts relative paths to absolute paths based on workspaceDir.
// Paths starting with "/" are treated as absolute and returned as-is.
// Paths NOT starting with "/" are treated as relative and prefixed with workspaceDir.
// This follows Tekton conventions for workspace path resolution.
func resolveMountPath(mountPath, workspaceDir string) string {
	if mountPath == "" {
		return ""
	}
	if strings.HasPrefix(mountPath, "/") {
		return mountPath
	}
	return workspaceDir + "/" + mountPath
}

// checkAgentCapacity checks whether a Job that started to wait at `since` (created at `selfCreated`)
// may start now: the running Jobs of the Agent plus the waiters that started to wait before it (new
// Jobs and retries of finished Jobs, see job_scheduling.go) must be fewer than maxConcurrent.
func (r *JobReconciler) checkAgentCapacity(ctx context.Context, namespace, agentName, self string, since, selfCreated time.Time, maxConcurrent int32) (bool, error) {
	log := log.FromContext(ctx)

	running, ahead, err := r.agentLoad(ctx, namespace, agentName, self, since, selfCreated)
	if err != nil {
		return false, err
	}
	log.V(1).Info("agent capacity check", "agent", agentName, "running", running, "ahead", ahead, "max", maxConcurrent)

	// Record capacity metric
	AgentCapacity.WithLabelValues(agentName, namespace).Set(float64(maxConcurrent - int32(running))) //nolint:gosec // small counts
	AgentQueueLength.WithLabelValues(agentName, namespace).Set(float64(ahead))

	return int32(running+ahead) < maxConcurrent, nil //nolint:gosec // small counts
}

// ensureQueuedAt fixes up status.queuedAt on the way to a queue: it records
// when the Job first started to wait (kept stable while the Job keeps waiting,
// so its place in the FIFO queue survives queue-reason and status changes).
// Jobs that were already waiting before this field existed fall back to the
// Queued condition's last transition time, which is their original wait start.
func (r *JobReconciler) ensureQueuedAt(job *kubeadpv1alpha1.Job) {
	if job.Status.QueuedAt != nil {
		return
	}
	t := r.now()
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseQueued {
		if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued); c != nil && c.Status == metav1.ConditionTrue {
			t = c.LastTransitionTime.Time
		}
	}
	now := metav1.NewTime(t)
	job.Status.QueuedAt = &now
}

// refreshQueuedCondition restates the Queued condition's reason while the Job
// stays queued, so the reported reason always matches why it is waiting now
// (initializeJob queued it, handleQueuedJob keeps it queued). SetStatusCondition
// keeps the lastTransitionTime while the status does not change, so the Job's
// queue place (ordered by its wait start) is unaffected. Reports whether the
// condition changed and a status write is needed.
func refreshQueuedCondition(job *kubeadpv1alpha1.Job, reason, message string) bool {
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued); c != nil &&
		c.Status == metav1.ConditionTrue && c.Reason == reason && c.Message == message {
		return false
	}
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeQueued,
		Status:  metav1.ConditionTrue,
		Reason:  reason,
		Message: message,
	})
	return true
}

// agentHold says why an Agent takes no new jobs for now: its sandbox cannot
// start, or it holds a pod-template update while jobs run (new jobs would
// extend that wait). An empty reason means it takes jobs; so does a nil Agent
// (not fetched).
func agentHold(agent *kubeadpv1alpha1.Agent) (reason, message string) {
	if agent == nil {
		return "", ""
	}
	switch conditions := agent.Status.Conditions; {
	case meta.IsStatusConditionFalse(conditions, kubeadpv1alpha1.ConditionTypeSandboxReady):
		return kubeadpv1alpha1.ReasonAgentSandboxNotReady,
			fmt.Sprintf("The sandbox of Agent %q cannot start; the job starts when it can", agent.Name)
	case meta.IsStatusConditionTrue(conditions, AgentConditionUpdatePending):
		return kubeadpv1alpha1.ReasonUpdatePending,
			fmt.Sprintf("Agent %q finishes its running jobs, then updates; the job starts afterwards", agent.Name)
	}
	return "", ""
}

// handleQueuedJob checks if a queued job can now be started
func (r *JobReconciler) handleQueuedJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Check for user-initiated stop (Queued jobs can also be stopped)
	if isJobStoppedByUser(job) {
		log.Info("user-initiated stop detected for queued job", "job", job.Name)

		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		now := metav1.Now()
		job.Status.CompletionTime = &now
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonUserStopped,
			Message: "Job was stopped while queued",
		})

		if err := r.Status().Update(ctx, job); err != nil {
			log.Error(err, "unable to update stopped job status")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// templateRef jobs should never be queued — they skip suspend/capacity/quota checks.
	// Guard defensively in case a future change or manual status patch causes this.
	if job.Spec.AgentRef == nil {
		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentError,
			fmt.Errorf("queued job %q has no agentRef (templateRef jobs cannot be queued)", job.Name))
	}

	// Get agent configuration with name
	agentCfg, agentName, err := r.getAgentConfigWithName(ctx, job)
	if err != nil {
		log.Error(err, "unable to get Agent for queued job")
		// Agent might be deleted, fail the job
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		now := metav1.Now()
		job.Status.CompletionTime = &now
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeReady,
			Status:  metav1.ConditionFalse,
			Reason:  kubeadpv1alpha1.ReasonAgentError,
			Message: err.Error(),
		})
		if updateErr := r.Status().Update(ctx, job); updateErr != nil {
			log.Error(updateErr, "unable to update Job status")
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{}, nil
	}

	// Check if agent is still suspended
	if agentCfg.suspend {
		log.V(1).Info("agent still suspended, remaining queued", "agent", agentName)
		if refreshQueuedCondition(job, kubeadpv1alpha1.ReasonAgentSuspended,
			fmt.Sprintf("Agent %q is suspended", agentName)) {
			if err := r.Status().Update(ctx, job); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
	}

	// Check if the agent takes no new jobs for now
	var agent kubeadpv1alpha1.Agent
	if err := r.Get(ctx, client.ObjectKey{Namespace: job.Namespace, Name: agentName}, &agent); err == nil {
		if reason, message := agentHold(&agent); reason != "" {
			log.V(1).Info("agent takes no new jobs, remaining queued", "agent", agentName, "reason", reason)
			if refreshQueuedCondition(job, reason, message) {
				if err := r.Status().Update(ctx, job); err != nil {
					return ctrl.Result{}, err
				}
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}
	}

	// Check if agent server is ready
	if !agentCfg.serverReady {
		log.V(1).Info("agent server not ready, remaining queued", "agent", agentName)
		if refreshQueuedCondition(job, kubeadpv1alpha1.ReasonAgentServerNotReady,
			fmt.Sprintf("Agent %q server is not ready", agentName)) {
			if err := r.Status().Update(ctx, job); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
	}

	// Check if agent still has MaxConcurrentJobs set
	hasCapacityLimit := agentCfg.maxConcurrentJobs != nil && *agentCfg.maxConcurrentJobs > 0
	hasQuotaLimit := agentCfg.quota != nil

	// If neither limit is configured, proceed to initialize
	if !hasCapacityLimit && !hasQuotaLimit {
		log.Info("no limits configured, proceeding with job", "agent", agentName)
		job.Status.Phase = ""
		job.Status.QueuedAt = nil // admitted: the Job no longer waits for the Agent
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQueued,
			Status:  metav1.ConditionFalse,
			Reason:  kubeadpv1alpha1.ReasonNoLimits,
			Message: fmt.Sprintf("Agent %q has no capacity or quota limits", agentName),
		})
		if err := r.Status().Update(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// Check capacity if limit is set. The Job's established wait start (not
	// now) decides its queue place, so the same Job re-checked later keeps its
	// position.
	if hasCapacityLimit {
		since, _ := waiterSince(job)
		hasCapacity, err := r.checkAgentCapacity(ctx, job.Namespace, agentName, job.Name, since, job.CreationTimestamp.Time, *agentCfg.maxConcurrentJobs)
		if err != nil {
			log.Error(err, "unable to check agent capacity")
			return ctrl.Result{}, err
		}

		if !hasCapacity {
			// Still at capacity, requeue. Restate why the Job waits so the
			// condition never shows a stale reason from its first queueing.
			log.V(1).Info("agent still at capacity, remaining queued", "agent", agentName)
			if refreshQueuedCondition(job, kubeadpv1alpha1.ReasonAgentAtCapacity,
				fmt.Sprintf("Waiting for agent %q capacity (max: %d)", agentName, *agentCfg.maxConcurrentJobs)) {
				if err := r.Status().Update(ctx, job); err != nil {
					return ctrl.Result{}, err
				}
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}
	}

	// Check agent quota if configured
	if agentCfg.quota != nil {
		agent, err := r.getAgentForQuota(ctx, agentName, job.Namespace)
		if err != nil {
			log.Error(err, "unable to get Agent for quota check")
			return ctrl.Result{}, err
		}

		hasQuota, requeueDelay, err := r.checkAgentQuota(ctx, agent, agentCfg.quota)
		if err != nil {
			log.Error(err, "unable to check agent quota")
			return ctrl.Result{}, err
		}

		if !hasQuota {
			// Quota still exceeded, update condition and requeue
			log.V(1).Info("agent quota still exceeded, remaining queued",
				"agent", agentName,
				"maxJobStarts", *agentCfg.quota.MaxJobStarts,
				"windowSeconds", *agentCfg.quota.WindowSeconds)

			// Ensure AgentRef is set (may be missing from older jobs)
			if job.Status.AgentRef == nil {
				job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{
					Name: agentName,
				}
			}
			r.ensureQueuedAt(job)

			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:   kubeadpv1alpha1.ConditionTypeQueued,
				Status: metav1.ConditionTrue,
				Reason: kubeadpv1alpha1.ReasonQuotaExceeded,
				Message: fmt.Sprintf("Waiting for agent %q quota (max: %d per %ds)",
					agentName, *agentCfg.quota.MaxJobStarts, *agentCfg.quota.WindowSeconds),
			})

			if err := r.Status().Update(ctx, job); err != nil {
				log.Error(err, "unable to update queued job status")
				return ctrl.Result{}, err
			}

			return ctrl.Result{RequeueAfter: requeueDelay}, nil
		}
	}

	// Capacity available, transition to empty phase to trigger initializeJob
	log.Info("agent capacity available, transitioning to initialize", "agent", agentName)
	job.Status.Phase = ""
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeQueued,
		Status:  metav1.ConditionFalse,
		Reason:  kubeadpv1alpha1.ReasonCapacityAvailable,
		Message: fmt.Sprintf("Agent %q capacity now available", agentName),
	})

	if err := r.Status().Update(ctx, job); err != nil {
		log.Error(err, "unable to update queued job status")
		return ctrl.Result{}, err
	}

	// Requeue immediately to trigger initializeJob
	return ctrl.Result{Requeue: true}, nil
}

// admitJobProviderQuota runs the provider-backed quota gate for a first-time
// Job start. Returned non-empty (res, err) means the reconcile should stop:
// the Job was held (Warn), denied (Strict) or the admission failed.
func (r *JobReconciler) admitJobProviderQuota(ctx context.Context, job *kubeadpv1alpha1.Job, refName string, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	if provider == nil || r.Gate == nil {
		return ctrl.Result{}, nil
	}
	if job.Annotations[kubeadpv1alpha1.AnnotationQuotaOverride] == "true" &&
		effectiveEnforcement(provider) == kubeadpv1alpha1.QuotaEnforcementWarn {
		return ctrl.Result{}, nil
	}

	worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		log.Error(err, "unable to build worker client for provider quota check")
		return ctrl.Result{}, err
	}

	dec, err := r.Gate.Check(ctx, worker, agent, provider, QuotaKindJob, r.Recorder)
	if err != nil {
		log.Error(err, "unable to evaluate provider quota")
		return ctrl.Result{}, err
	}

	switch {
	case dec.Held:
		log.Info("provider quota warning, holding job", "agent", refName, "reasons", dec.Reasons)
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaHeld", "HeldForQuota",
				"Provider quota would deny this job (can use %d%%): %s; patching kubeadp.io/quota-override=true lets it proceed", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
		}
		if job.Labels == nil {
			job.Labels = map[string]string{}
		}
		firstWindow := firstViolatingWindow(dec.Reasons)
		if firstWindow == "" {
			firstWindow = string(kubeadpv1alpha1.QuotaWindowFiveHour)
		}
		job.Labels[kubeadpv1alpha1.LabelQuotaWarning] = firstWindow
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhasePending
		job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQuotaWarning,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonHeldForQuota,
			Message: fmt.Sprintf("Provider quota warning: can use %d%%, reasons: %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; ")),
		})
		meta.RemoveStatusCondition(&job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
		// The Job has a status subresource: metadata (label) and status
		// (phase/condition) persist through separate write channels. Write
		// each from its own copy, re-fetching between to avoid a stale
		// resourceVersion conflict, and leave the caller-visible object fully
		// populated.
		metaJob := job.DeepCopy()
		if err := r.Update(ctx, metaJob); err != nil {
			log.Error(err, "unable to update held job")
			return ctrl.Result{}, err
		}
		statusJob := &kubeadpv1alpha1.Job{}
		if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, statusJob); err != nil {
			log.Error(err, "unable to refresh held job for status update")
			return ctrl.Result{}, err
		}
		statusJob.Status = *job.Status.DeepCopy()
		if err := r.Status().Update(ctx, statusJob); err != nil {
			log.Error(err, "unable to update held job status")
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: heldQuotaRecheckInterval}, nil
	case !dec.Allowed:
		log.Info("provider quota denied, failing job", "agent", refName, "reasons", dec.Reasons)
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaDenied", "ProviderQuotaDenied",
				"Provider quota denied job start (can use %d%%): %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
		}
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		now := metav1.Now()
		job.Status.CompletionTime = &now
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQuotaDenied,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonProviderQuotaDenied,
			Message: fmt.Sprintf("Provider quota denied: can use %d%%, window %q resets, reasons: %s", dec.CanUsePercent, firstDeniedWindow(dec), strings.Join(dec.Reasons, "; ")),
		})
		if err := r.Status().Update(ctx, job); err != nil {
			log.Error(err, "unable to update denied job status")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	default:
		// Audit (or Off) and Warn-with-room: the Job proceeds. An Audit
		// would-deny is stamped as an annotation so it is visible.
		if dec.WouldDeny && dec.Mode == kubeadpv1alpha1.QuotaEnforcementAudit {
			if job.Annotations == nil {
				job.Annotations = map[string]string{}
			}
			job.Annotations[kubeadpv1alpha1.AnnotationQuotaAudit] = strings.Join(dec.Reasons, "; ")
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaAuditWouldDeny", "Audit",
					"Provider quota would deny this job (can use %d%%): %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
			}
			if err := r.Update(ctx, job); err != nil {
				log.Error(err, "unable to annotate audited job")
				return ctrl.Result{}, err
			}
		}
		// Proceed: the Job is scheduled anyway (Audit/Off semantics). The
		// caller falls through to normal pod creation in the same pass.
		return ctrl.Result{}, nil
	}
}

const heldQuotaRecheckInterval = 10 * time.Minute

// firstViolatingWindow extracts the first window name from a violation reason
// string ("five_hour remaining 12% below minimum 10%").
func firstViolatingWindow(reasons []string) string {
	for _, r := range reasons {
		for _, w := range []string{string(kubeadpv1alpha1.QuotaWindowFiveHour), string(kubeadpv1alpha1.QuotaWindowWeekly)} {
			if strings.HasPrefix(r, w) {
				return w
			}
		}
	}
	return ""
}

func firstDeniedWindow(dec QuotaDecision) string {
	return firstViolatingWindow(dec.Reasons)
}

// isJobHeldForQuota reports whether the Job is currently held for provider
// quota: it carries the quota-warning label or a QuotaWarning condition. An
// override annotation does NOT clear the hold here — reconcileHeldJob routes
// held jobs (including override pending) so the release is processed.
func (r *JobReconciler) isJobHeldForQuota(job *kubeadpv1alpha1.Job) bool {
	if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != "" {
		return true
	}
	return meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning)
}

// reconcileHeldJob handles a Job held for provider quota in Warn mode.
//   - An override annotation releases the hold so the Job proceeds through
//     normal admission once (the override is recorded as an event + counter).
//   - Removing the label or re-applying the Job also releases it.
//   - Otherwise it is rechecked on a slow 10 minute interval.
func (r *JobReconciler) reconcileHeldJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	release := false
	override := job.Annotations[kubeadpv1alpha1.AnnotationQuotaOverride] == "true"
	if override {
		release = true
	} else if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] == "" ||
		!meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning) {
		// Label removed or condition cleared (re-applied): release.
		release = true
	}

	if !release {
		log.V(1).Info("job still held for provider quota, rechecking", "job", job.Name)
		return ctrl.Result{RequeueAfter: heldQuotaRecheckInterval}, nil
	}

	if job.Labels != nil {
		delete(job.Labels, kubeadpv1alpha1.LabelQuotaWarning)
	}
	meta.RemoveStatusCondition(&job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning)
	job.Status.ObservedGeneration = job.Generation
	// Reset to empty phase so the Job re-runs normal admission (initializeJob)
	// once; the gate then refreshes and decides again.
	job.Status.Phase = ""
	if r.Recorder != nil {
		if override {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "QuotaOverride", "HeldForQuota",
				"Provider quota overridden, job proceeds")
		} else {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "QuotaReleased", "HeldForQuota",
				"Job released from provider quota hold, admission re-evaluated")
		}
	}
	// The Job has a status subresource: metadata (label removal) and status
	// (condition removal, phase reset) persist through separate channels.
	// Re-fetch between the writes to avoid a stale resourceVersion conflict.
	metaJob := job.DeepCopy()
	if err := r.Update(ctx, metaJob); err != nil {
		log.Error(err, "unable to update released job")
		return ctrl.Result{}, err
	}
	statusJob := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, statusJob); err != nil {
		log.Error(err, "unable to refresh released job for status update")
		return ctrl.Result{}, err
	}
	statusJob.Status = *job.Status.DeepCopy()
	if err := r.Status().Update(ctx, statusJob); err != nil {
		log.Error(err, "unable to update released job status")
		return ctrl.Result{}, err
	}
	return ctrl.Result{Requeue: true}, nil
}

// handleStop handles user-initiated job stop via annotation.
// It deletes the Pod which triggers graceful termination via SIGTERM.
// The Pod is deleted but logs may remain accessible for a short period via kubectl logs.
func (r *JobReconciler) handleStop(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	log.Info("user-initiated stop detected", "job", job.Name)

	var pod *corev1.Pod
	if job.Status.PodName != "" {
		p := &corev1.Pod{}
		podKey := types.NamespacedName{Name: job.Status.PodName, Namespace: job.Namespace}
		if err := r.Get(ctx, podKey, p); err == nil {
			pod = p
		}
	}

	if job.Status.JobID == "" && pod != nil {
		if r.bindJobIDFromPod(ctx, job, pod) == "" &&
			pod.Status.Phase == corev1.PodRunning &&
			pod.DeletionTimestamp.IsZero() &&
			r.PodLogReader != nil &&
			pod.Status.StartTime != nil &&
			time.Since(pod.Status.StartTime.Time) < 10*time.Second {
			return ctrl.Result{RequeueAfter: 500 * time.Millisecond}, nil
		}
	}

	r.killWorkerJob(ctx, job)

	// Delete the Pod if it exists
	if pod != nil {
		// Delete the Pod - Kubernetes will automatically:
		// 1. Send SIGTERM to the Pod
		// 2. Wait for graceful termination period (default 30s)
		// 3. Forcefully kill if still running
		if err := r.Delete(ctx, pod); err != nil {
			log.Error(err, "failed to delete pod")
			return ctrl.Result{}, err
		}
		log.Info("deleted pod for stopped job", "pod", job.Status.PodName)
	} else if job.Spec.AgentRef != nil && job.Status.JobID != "" {
		r.killWorkerJob(ctx, job)
	}

	// Update Job status to Completed with Stopped condition
	job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	job.Status.ObservedGeneration = job.Generation
	now := metav1.Now()
	job.Status.CompletionTime = &now

	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeStopped,
		Status:  metav1.ConditionTrue,
		Reason:  kubeadpv1alpha1.ReasonUserStopped,
		Message: "Job stopped by user via kubeadp.io/stop annotation",
	})

	// A stopped Pod is deleted before the kubelet reports its termination
	// message, so the job ID is not available here; the session stays unresolved.
	r.resolveSessionInfo(ctx, job, nil)

	r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Stopped", "Stopped", "Job stopped by user")

	if err := r.Status().Update(ctx, job); err != nil {
		log.Error(err, "failed to update job status")
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// handleTimeout handles automatic job stop when the execution timeout is exceeded.
// It reuses the same Pod deletion and status update logic as handleStop,
// but with reason "Timeout" instead of "UserStopped".
func (r *JobReconciler) handleTimeout(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	timeoutDuration := job.Spec.Timeout.Duration
	log.Info("job timeout exceeded", "job", job.Name, "timeout", timeoutDuration)

	var pod *corev1.Pod
	if job.Status.PodName != "" {
		p := &corev1.Pod{}
		podKey := types.NamespacedName{Name: job.Status.PodName, Namespace: job.Namespace}
		if err := r.Get(ctx, podKey, p); err == nil {
			pod = p
		}
	}

	if job.Status.JobID == "" && pod != nil {
		if r.bindJobIDFromPod(ctx, job, pod) == "" &&
			pod.Status.Phase == corev1.PodRunning &&
			pod.DeletionTimestamp.IsZero() &&
			r.PodLogReader != nil &&
			job.Status.StartTime != nil &&
			time.Since(job.Status.StartTime.Time) < timeoutDuration+10*time.Second {
			return ctrl.Result{RequeueAfter: 500 * time.Millisecond}, nil
		}
	}

	r.killWorkerJob(ctx, job)

	// Delete the Pod if it exists
	if pod != nil {
		if err := r.Delete(ctx, pod); err != nil {
			log.Error(err, "failed to delete pod")
			return ctrl.Result{}, err
		}
		log.Info("deleted pod for timed out job", "pod", job.Status.PodName)
	} else if job.Spec.AgentRef != nil && job.Status.JobID != "" {
		r.killWorkerJob(ctx, job)
	}

	// Update Job status to Completed with Stopped condition (reason: Timeout)
	job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	job.Status.ObservedGeneration = job.Generation
	now := metav1.Now()
	job.Status.CompletionTime = &now

	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeStopped,
		Status:  metav1.ConditionTrue,
		Reason:  kubeadpv1alpha1.ReasonTimeout,
		Message: fmt.Sprintf("Job timed out after %s", timeoutDuration),
	})

	// A stopped Pod is deleted before the kubelet reports its termination
	// message, so the job ID is not available here; the session stays unresolved.
	r.resolveSessionInfo(ctx, job, nil)

	r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Timeout", "Timeout",
		"Job timed out after %s", timeoutDuration)

	if err := r.Status().Update(ctx, job); err != nil {
		log.Error(err, "failed to update job status")
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// getSystemConfig retrieves the system configuration from KubeadpConfig.
func (r *JobReconciler) getSystemConfig(ctx context.Context) systemConfig {
	return resolveSystemConfig(ctx, r.Client)
}

// operatorURLOverride is the A2A operator control-plane URL configured on the
// controller command line (--a2a-operator-url) and applied to every resolved
// systemConfig. It is set once at controller startup (cmd/kubeadp/controller.go).
var operatorURLOverride string

// SetOperatorURL configures the operator control-plane URL used for A2A
// directory discovery. It is called by the controller binary with the value of
// its --a2a-operator-url flag (the Helm chart passes the actual server Service
// URL; empty means fall back to the well-known default).
func SetOperatorURL(url string) {
	operatorURLOverride = url
}

// resolveSystemConfig retrieves system-level configuration from the cluster-scoped
// KubeadpConfig singleton. Returns defaults if no config is found.
// Shared by JobReconciler and AgentReconciler.
func resolveSystemConfig(ctx context.Context, reader client.Reader) systemConfig {
	logger := log.FromContext(ctx)

	cfg := systemConfig{
		systemImage:           DefaultOperatorImage,
		systemImagePullPolicy: corev1.PullIfNotPresent,
		clusterDomain:         DefaultClusterDomain,
		operatorURL:           operatorURLOverride,
	}

	config := &kubeadpv1alpha1.KubeadpConfig{}
	configKey := types.NamespacedName{Name: KubeadpConfigName}

	if err := reader.Get(ctx, configKey, config); err != nil {
		if !errors.IsNotFound(err) {
			logger.Error(err, "unable to get KubeadpConfig for system config, using defaults")
		}
		return cfg
	}

	if config.Spec.SystemImage != nil {
		if config.Spec.SystemImage.Image != "" {
			cfg.systemImage = config.Spec.SystemImage.Image
		}
		if config.Spec.SystemImage.ImagePullPolicy != "" {
			cfg.systemImagePullPolicy = config.Spec.SystemImage.ImagePullPolicy
		}
	}

	if config.Spec.ClusterDomain != "" {
		cfg.clusterDomain = config.Spec.ClusterDomain
	}

	cfg.proxy = config.Spec.Proxy

	cfg.observability = config.Spec.Observability

	cfg.clusterConfig = config

	return cfg
}

// handleJobCleanup handles automatic cleanup of completed/failed Jobs based on KubeadpConfig.
// It checks both TTL-based and retention-based cleanup policies.
// Returns a Result with RequeueAfter if TTL cleanup is scheduled for the future.
func (r *JobReconciler) handleJobCleanup(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Get cleanup configuration from cluster-scoped KubeadpConfig
	cleanupConfig := r.getCleanupConfig(ctx)
	if cleanupConfig == nil {
		// No cleanup configured, nothing to do
		return ctrl.Result{}, nil
	}

	// Check TTL-based cleanup
	if cleanupConfig.TTLSecondsAfterFinished != nil {
		result, deleted, err := r.checkTTLCleanup(ctx, job, *cleanupConfig.TTLSecondsAfterFinished)
		if err != nil {
			log.Error(err, "failed to check TTL cleanup")
			return ctrl.Result{}, err
		}
		if deleted {
			// Job was deleted, nothing more to do
			return result, nil
		}
		// If TTL is set but not expired, we need to requeue
		// Continue to check retention limit
		if result.RequeueAfter > 0 {
			// Schedule requeue for TTL expiration
			// Also check retention cleanup before returning
			if cleanupConfig.MaxRetainedJobs != nil {
				if err := r.checkRetentionCleanup(ctx, job.Namespace, *cleanupConfig.MaxRetainedJobs); err != nil {
					log.Error(err, "failed to check retention cleanup")
					return ctrl.Result{}, err
				}
			}
			return result, nil
		}
	}

	// Check retention-based cleanup
	if cleanupConfig.MaxRetainedJobs != nil {
		if err := r.checkRetentionCleanup(ctx, job.Namespace, *cleanupConfig.MaxRetainedJobs); err != nil {
			log.Error(err, "failed to check retention cleanup")
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
}

// getCleanupConfig retrieves cleanup configuration from cluster-scoped KubeadpConfig.
// Returns nil if no cleanup is configured.
func (r *JobReconciler) getCleanupConfig(ctx context.Context) *kubeadpv1alpha1.CleanupConfig {
	log := log.FromContext(ctx)

	// Try to get cluster-scoped KubeadpConfig
	config := &kubeadpv1alpha1.KubeadpConfig{}
	configKey := types.NamespacedName{Name: KubeadpConfigName}

	if err := r.Get(ctx, configKey, config); err != nil {
		if !errors.IsNotFound(err) {
			log.Error(err, "unable to get KubeadpConfig for cleanup config")
		}
		// Config not found, no cleanup configured
		return nil
	}

	return config.Spec.Cleanup
}

// checkTTLCleanup checks if the Job should be deleted based on TTL.
// Returns (result, deleted, error) where deleted is true if the Job was deleted.
func (r *JobReconciler) checkTTLCleanup(ctx context.Context, job *kubeadpv1alpha1.Job, ttlSeconds int32) (ctrl.Result, bool, error) {
	log := log.FromContext(ctx)

	// CompletionTime must be set for TTL calculation
	if job.Status.CompletionTime == nil {
		// This shouldn't happen for completed/failed jobs, but handle gracefully
		return ctrl.Result{}, false, nil
	}

	// Calculate elapsed time since completion
	elapsed := time.Since(job.Status.CompletionTime.Time)
	ttlDuration := time.Duration(ttlSeconds) * time.Second

	if elapsed >= ttlDuration {
		// TTL expired, delete the Job
		log.Info("deleting Job due to TTL expiration",
			"job", job.Name,
			"ttlSeconds", ttlSeconds,
			"elapsedSeconds", int(elapsed.Seconds()))

		if err := r.Delete(ctx, job); err != nil {
			if errors.IsNotFound(err) {
				// Already deleted, that's fine
				return ctrl.Result{}, true, nil
			}
			return ctrl.Result{}, false, err
		}
		return ctrl.Result{}, true, nil
	}

	// TTL not expired yet, schedule requeue for when it expires
	remaining := ttlDuration - elapsed
	log.V(1).Info("scheduling TTL cleanup",
		"job", job.Name,
		"remainingSeconds", int(remaining.Seconds()))

	return ctrl.Result{RequeueAfter: remaining}, false, nil
}

// checkRetentionCleanup checks if any Jobs should be deleted based on retention count.
// Deletes the oldest completed/failed Jobs (by CompletionTime) if count exceeds limit.
func (r *JobReconciler) checkRetentionCleanup(ctx context.Context, namespace string, maxRetained int32) error {
	log := log.FromContext(ctx)

	// List all Jobs in the namespace
	jobList := &kubeadpv1alpha1.JobList{}
	if err := r.List(ctx, jobList, client.InNamespace(namespace)); err != nil {
		return err
	}

	// Filter completed/failed Jobs with CompletionTime set
	var completedJobs []kubeadpv1alpha1.Job
	for _, job := range jobList.Items {
		if isJobFinished(job.Status.Phase) &&
			job.Status.CompletionTime != nil && !actionQueued(&job) {
			completedJobs = append(completedJobs, job)
		}
	}

	// Check if we're over the limit
	excess := len(completedJobs) - int(maxRetained)
	if excess <= 0 {
		// Under limit, nothing to delete
		return nil
	}

	// Sort by CompletionTime (oldest first), then by name for deterministic order
	sort.Slice(completedJobs, func(i, j int) bool {
		ti := completedJobs[i].Status.CompletionTime.Time
		tj := completedJobs[j].Status.CompletionTime.Time
		if ti.Equal(tj) {
			return completedJobs[i].Name < completedJobs[j].Name
		}
		return ti.Before(tj)
	})

	// Delete excess Jobs (oldest first)
	log.Info("deleting Jobs due to retention limit",
		"namespace", namespace,
		"count", len(completedJobs),
		"maxRetained", maxRetained,
		"toDelete", excess)

	for i := 0; i < excess; i++ {
		jobToDelete := &completedJobs[i]
		log.Info("deleting Job due to retention limit",
			"job", jobToDelete.Name,
			"completionTime", jobToDelete.Status.CompletionTime.Time)

		if err := r.Delete(ctx, jobToDelete); err != nil {
			if errors.IsNotFound(err) {
				// Already deleted, continue
				continue
			}
			return err
		}
	}

	return nil
}

// pruneJobStartHistory removes expired records from JobStartHistory.
// Records older than the quota window are removed.
func pruneJobStartHistory(history []kubeadpv1alpha1.JobStartRecord, windowSeconds int32) []kubeadpv1alpha1.JobStartRecord {
	windowStart := time.Now().Add(-time.Duration(windowSeconds) * time.Second)
	var pruned []kubeadpv1alpha1.JobStartRecord
	for _, record := range history {
		if record.StartTime.Time.After(windowStart) { //nolint:staticcheck // Using embedded time.Time's After method
			pruned = append(pruned, record)
		}
	}
	return pruned
}

// calculateQuotaRequeueDelay calculates when the next quota slot becomes available.
// Returns the time until the oldest record in the window expires, with a minimum
// of DefaultQuotaRequeueDelay.
func calculateQuotaRequeueDelay(history []kubeadpv1alpha1.JobStartRecord, windowSeconds int32) time.Duration {
	if len(history) == 0 {
		return DefaultQuotaRequeueDelay
	}

	// Find the oldest record in the window
	activeRecords := pruneJobStartHistory(history, windowSeconds)
	if len(activeRecords) == 0 {
		return DefaultQuotaRequeueDelay
	}

	// Sort by StartTime to find the oldest
	sort.Slice(activeRecords, func(i, j int) bool {
		return activeRecords[i].StartTime.Time.Before(activeRecords[j].StartTime.Time) //nolint:staticcheck // Using embedded time.Time's Before method
	})

	// Calculate when the oldest record expires
	oldestRecord := activeRecords[0]
	windowDuration := time.Duration(windowSeconds) * time.Second
	expiresAt := oldestRecord.StartTime.Time.Add(windowDuration) //nolint:staticcheck // Using embedded time.Time's Add method
	delay := time.Until(expiresAt)

	// Ensure minimum delay
	if delay < DefaultQuotaRequeueDelay {
		delay = DefaultQuotaRequeueDelay
	}

	return delay
}

// checkAgentQuota checks if a new Job can start based on the Agent's quota.
// Returns (hasQuota, requeueAfter, error):
//   - hasQuota=true: Job can start immediately
//   - hasQuota=false: Job should be queued, requeueAfter is the suggested delay
func (r *JobReconciler) checkAgentQuota(ctx context.Context, agent *kubeadpv1alpha1.Agent, quota *kubeadpv1alpha1.QuotaConfig) (bool, time.Duration, error) {
	log := log.FromContext(ctx)

	// A provider-only quota (no start-rate pair) does not rate-limit job starts.
	if quota == nil || !hasStartRateQuota(quota) {
		return true, 0, nil
	}

	activeRecords := pruneJobStartHistory(agent.Status.JobStartHistory, *quota.WindowSeconds)
	currentCount := int32(len(activeRecords)) //nolint:gosec // len() is always non-negative and bounded by slice capacity

	log.V(1).Info("quota check",
		"agent", agent.Name,
		"activeCount", currentCount,
		"maxJobStarts", *quota.MaxJobStarts,
		"windowSeconds", *quota.WindowSeconds)

	if currentCount >= *quota.MaxJobStarts {
		requeueDelay := calculateQuotaRequeueDelay(agent.Status.JobStartHistory, *quota.WindowSeconds)
		return false, requeueDelay, nil
	}

	return true, 0, nil
}

// hasStartRateQuota reports whether the quota configures a start-rate window,
// which requires both MaxJobStarts and WindowSeconds. A provider-only quota has
// no start-rate limit.
func hasStartRateQuota(q *kubeadpv1alpha1.QuotaConfig) bool {
	return q != nil && q.MaxJobStarts != nil && q.WindowSeconds != nil
}

// recordJobStart adds a JobStartRecord to the Agent's status.
// Uses retry logic for optimistic concurrency conflicts in HA mode.
func (r *JobReconciler) recordJobStart(ctx context.Context, agent *kubeadpv1alpha1.Agent, job *kubeadpv1alpha1.Job, quota *kubeadpv1alpha1.QuotaConfig) error {
	log := log.FromContext(ctx)

	// Nothing to record for a provider-only quota: the start-rate window tracks
	// history only when both MaxJobStarts and WindowSeconds are configured.
	if quota == nil || !hasStartRateQuota(quota) {
		return nil
	}

	for i := 0; i < quotaStatusUpdateRetries; i++ {
		// Fetch fresh Agent
		freshAgent := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, freshAgent); err != nil {
			return err
		}

		// Prune old records and add new one
		freshAgent.Status.JobStartHistory = pruneJobStartHistory(
			freshAgent.Status.JobStartHistory,
			*quota.WindowSeconds,
		)
		freshAgent.Status.JobStartHistory = append(freshAgent.Status.JobStartHistory, kubeadpv1alpha1.JobStartRecord{
			JobName:      job.Name,
			JobNamespace: job.Namespace,
			StartTime:    metav1.Now(),
		})

		// Update status
		if err := r.Status().Update(ctx, freshAgent); err != nil {
			if errors.IsConflict(err) {
				log.V(1).Info("conflict updating agent status, retrying", "retry", i+1)
				continue
			}
			return err
		}

		log.V(1).Info("recorded job start for quota",
			"agent", agent.Name,
			"job", job.Name,
			"historySize", len(freshAgent.Status.JobStartHistory))
		return nil
	}

	return fmt.Errorf("failed to record job start after %d retries", quotaStatusUpdateRetries)
}

// removeJobStart removes a job start record from Agent status.
// This is used to rollback quota recording when Pod creation fails.
func (r *JobReconciler) removeJobStart(ctx context.Context, agent *kubeadpv1alpha1.Agent, job *kubeadpv1alpha1.Job, quota *kubeadpv1alpha1.QuotaConfig) error {
	log := log.FromContext(ctx)

	// Provider-only quota records no start-rate history, so there is nothing to remove.
	if quota == nil || !hasStartRateQuota(quota) {
		return nil
	}

	for i := 0; i < quotaStatusUpdateRetries; i++ {
		// Fetch fresh Agent
		freshAgent := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, freshAgent); err != nil {
			return err
		}

		// Filter out the record for this job
		var filtered []kubeadpv1alpha1.JobStartRecord
		for _, record := range freshAgent.Status.JobStartHistory {
			if record.JobName != job.Name || record.JobNamespace != job.Namespace {
				filtered = append(filtered, record)
			}
		}
		freshAgent.Status.JobStartHistory = filtered

		// Update status
		if err := r.Status().Update(ctx, freshAgent); err != nil {
			if errors.IsConflict(err) {
				log.V(1).Info("conflict removing job start, retrying", "retry", i+1)
				continue
			}
			return err
		}

		log.V(1).Info("removed job start record",
			"agent", agent.Name,
			"job", job.Name,
			"historySize", len(freshAgent.Status.JobStartHistory))
		return nil
	}

	return fmt.Errorf("failed to remove job start after %d retries", quotaStatusUpdateRetries)
}

// recordJobDuration records the job duration in the Prometheus histogram.
func (r *JobReconciler) recordJobDuration(job *kubeadpv1alpha1.Job) {
	if job.Status.StartTime == nil || job.Status.CompletionTime == nil {
		return
	}
	duration := job.Status.CompletionTime.Time.Sub(job.Status.StartTime.Time).Seconds()
	agentName := ""
	if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	JobDurationSeconds.WithLabelValues(job.Namespace, agentName).Observe(duration)
}
