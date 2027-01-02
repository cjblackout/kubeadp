// Copyright Contributors to the kubeadp project

// Package controller implements Kubernetes controllers for kubeadp resources
package controller

import (
	"context"
	stderrors "errors"
	"fmt"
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
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	// AgentLabelKey is the label key used to identify which Agent a Job uses
	AgentLabelKey = "kubeadp.io/agent"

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

- An Agent is a running instance of an engine with its configuration, credentials and workspace.
- A job is one task on an Agent. It works in a git worktree of its own, on its own branch.
- Contexts of a job are files in its worktree, or part of its instructions.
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

// trackPausedTime keeps the time a Job spends paused out of its timeout: the pause is recorded when
// the worker first reports it, and status.startTime moves forward by its length when it ends.
func trackPausedTime(job *kubeadpv1alpha1.Job, w *kubeadpv1alpha1.WorkerJobStatus, now metav1.Time) {
	switch {
	case w.Status == workerStatusPaused:
		if w.PausedAt == nil {
			w.PausedAt = &now
		}
	case w.PausedAt != nil:
		if job.Status.StartTime != nil && now.After(w.PausedAt.Time) {
			shifted := metav1.NewTime(job.Status.StartTime.Add(now.Sub(w.PausedAt.Time)))
			job.Status.StartTime = &shifted
		}
		w.PausedAt = nil
	}
}

// isJobTimedOut returns true if the job's execution has exceeded its timeout.
// Returns false if no timeout is configured or if startTime is not set.
func isJobTimedOut(job *kubeadpv1alpha1.Job) bool {
	if job.Spec.Timeout == nil {
		return false
	}
	if job.Status.Worker != nil && job.Status.Worker.Status == workerStatusPaused {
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

	// ReenqueueEvents receives periodic anti-entropy re-enqueue triggers. Optional.
	ReenqueueEvents <-chan event.GenericEvent

	// Clock provides current time (defaults to clock.RealClock{}).
	Clock clock.PassiveClock

	metaFetchMu   sync.Mutex
	lastMetaFetch map[types.UID]time.Time
}

// workerStatusPaused is the worker status of a job whose engine is stopped until it is resumed.
const workerStatusPaused = "paused"

// workerStatusInterrupted is the worker status of a job whose running turn was
// cut short by an interrupt: the worktree and conversation are preserved and the
// job keeps its slot until it is continued with a message or a retry. Unlike the
// other terminal worker statuses, the operator keeps the Job in its Running
// phase (it does not free the slot or end the job).
const workerStatusInterrupted = "interrupted"

// workerStatusWaiting is the worker status of a job that is waiting for its
// per-run credentials to be (re-)delivered after a restart of the agent pod: the
// job has not ended, it resumes in the same conversation and worktree once the
// credentials arrive. Unlike the other terminal worker statuses, the operator
// keeps the Job in its Running phase and re-delivers the credentials instead of
// freeing the slot or ending the job.
const workerStatusWaiting = "waiting"

const (
	runningMetaFetchInterval = 15 * time.Second
	// runningMetaFetchStale bounds how long a throttle entry of a Job that is no
	// longer synced (deleted or terminal) may stay in the map. A running Job is
	// re-queued at most every 30s plus the periodic re-enqueue, so a live entry
	// never reaches this age; evicting it costs at most one extra meta fetch.
	runningMetaFetchStale = 5 * time.Minute

	// legacyAdoptedLabel marks a Job object that the (removed) adoption
	// reconciler created for a worker job with no Job object. The upgrade keeps
	// such objects as history and removes only the ones whose worker job now
	// also belongs to a normal Job, without touching the worker job.
	legacyAdoptedLabel = "kubeadp.io/adopted"
)

func (r *JobReconciler) shouldFetchRunningMeta(uid types.UID, now time.Time) bool {
	if uid == "" {
		return true
	}
	r.metaFetchMu.Lock()
	defer r.metaFetchMu.Unlock()
	if r.lastMetaFetch == nil {
		r.lastMetaFetch = make(map[types.UID]time.Time)
	}
	for k, v := range r.lastMetaFetch {
		if now.Sub(v) >= runningMetaFetchStale {
			delete(r.lastMetaFetch, k)
		}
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
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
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
			logReconcileFailure(log, err, "unable to fetch Job", job)
			return ctrl.Result{}, err
		}

		started := job.Status.StartTime != nil && !isJobFinished(job.Status.Phase)
		origPhase := job.Status.Phase
		res, err := r.reconcileJob(ctx, job)
		if err == nil && started && isJobFinished(job.Status.Phase) {
			r.recordJobDuration(job)
		}
		// One info line per stored phase transition, wherever in this reconcile
		// the phase was set (Pending, Queued, submit, a failure, stop or
		// timeout): compares the phase read from storage with the phase now
		// stored, so a phase that did not change is silent and a transition
		// that happened is reported exactly once. The empty phase between the
		// queue and the start is not a state of its own.
		if err == nil && job.Status.Phase != origPhase && job.Status.Phase != "" {
			logJobPhaseChange(log, string(origPhase), job)
		}
		if err == nil && job.DeletionTimestamp.IsZero() && !isJobFinished(job.Status.Phase) {
			if !res.Requeue && res.RequeueAfter <= 0 {
				res.RequeueAfter = JobDefaultPollInterval
			} else if res.RequeueAfter > JobMaxRequeueInterval {
				res.RequeueAfter = JobMaxRequeueInterval
			}
		}
		// The end of a Job is followed by its clean-up, and a status change alone
		// does not start another reconcile.
		if err == nil && started && isJobFinished(job.Status.Phase) && !res.Requeue && res.RequeueAfter <= 0 {
			res.RequeueAfter = JobDefaultPollInterval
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
	// A Job object created by the (now removed) adoption reconciler is kept as
	// history; the upgrade removes it (without touching the worker job) once its
	// worker job also belongs to a normal Job.
	if job.Labels[legacyAdoptedLabel] == "true" {
		return r.reconcileUpgradeAdoptedJob(ctx, job)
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
			logReconcileFailure(log, err, "failed to reconcile lineage A2APolicy for Job", job)
			if !isHarmlessWriteError(err) && r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "LineagePolicyFailed", "ReconcileLineagePolicy", "Failed to reconcile lineage A2APolicy: %v", err)
			}
			if isHarmlessWriteError(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}
	if err := r.ensureWorkerFinalizer(ctx, job); err != nil {
		return ctrl.Result{}, err
	}

	if job.Status.JobID == "" && !isJobFinished(job.Status.Phase) &&
		(isJobStoppedByUser(job) || takeKillBeforeStart(job)) {
		return r.handleStop(ctx, job)
	}

	// A new Job, or one the worker has not accepted yet.
	if job.Status.JobID == "" && (job.Status.Phase == "" || job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning ||
		(job.Status.Phase == kubeadpv1alpha1.JobPhasePending && !r.isJobHeldForQuota(job))) {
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
	// cleanup based on KubeadpConfig and poll unsettled memory status.
	if isJobFinished(job.Status.Phase) {
		if err := r.cleanupFinishedJobAccess(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		cleanupRes, err := r.handleJobCleanup(ctx, job)
		if err != nil {
			return cleanupRes, err
		}
		memRes := r.syncFinishedJobMemory(ctx, job)
		return earlierRequeue(cleanupRes, memRes), nil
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

	// Access and credentials of the run are delivered on every pass. A failure
	// (for example a Project that no longer exists) must not keep the Job from
	// following its worker job: it would stay Running after the run has ended.
	deliverErr := r.deliverToStartedJob(ctx, job)
	if errors.IsConflict(deliverErr) {
		return ctrl.Result{Requeue: true}, nil
	}
	if job.Status.JobID == "" && deliverErr != nil {
		return ctrl.Result{}, deliverErr
	}
	if deliverErr != nil {
		logReconcileFailure(log, deliverErr, "access or credentials of the running job are not up to date", job)
	}

	if job.Status.JobID != "" {
		if res, err := r.syncWorkerJob(ctx, job); err != nil || res.RequeueAfter > 0 || res.Requeue {
			return res, err
		}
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

	if !isJobFinished(job.Status.Phase) {
		return ctrl.Result{RequeueAfter: JobDefaultPollInterval}, nil
	}

	return ctrl.Result{}, nil
}

// deliverToStartedJob keeps the access rights, the access token and the
// credentials of a started run up to date.
func (r *JobReconciler) deliverToStartedJob(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if err := r.reconcileStartedJobAccess(ctx, job); err != nil {
		return err
	}
	if err := r.reconcileJobAccessToken(ctx, job); err != nil {
		return err
	}
	if job.Status.JobID == "" {
		return nil
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: jobAgentName(job), Namespace: job.Namespace}, agent); err != nil {
		return nil // syncWorkerJob reports a missing Agent
	}
	worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		worker = nil
	}
	return reconcileRunCreds(ctx, r.Client, jobRunCredsRun(job), agent, worker, func() error {
		return r.Status().Update(ctx, job)
	})
}

// reconcileUpgradeAdoptedJob resolves the one-time upgrade of adopted Job
// objects left by the (removed) adoption reconciler. Such an object has the
// label kubeadp.io/adopted=true and mirrors a worker job that the worker then
// also bound to a normal Job (for example after a restart or a server-created
// Job). Once another Job in the namespace owns the same worker job
// (status.jobId) and is not itself adopted, this adopted object is redundant:
// it is deleted WITHOUT killing or cleaning the worker job, which the normal
// Job keeps. An adopted object whose worker job no normal Job owns is instead
// promoted to an ordinary Job: the adopted label is removed once (its status is
// then followed and the usual cleanup applies), so a running object no longer
// holds a slot forever and a finished one is collected.
//
// The deletion is idempotent and safe if the controller restarts mid-way:
// deleting the object again is a no-op after it is gone, and the worker job is
// never killed or cleaned from this path (see handleJobDeletion, which also
// skips it for adopted objects).
func (r *JobReconciler) reconcileUpgradeAdoptedJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	if job.Status.JobID == "" {
		// No worker job to be redundant with; keep it as history.
		return ctrl.Result{RequeueAfter: JobDefaultPollInterval}, nil
	}

	var jobs kubeadpv1alpha1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(job.Namespace)); err != nil {
		logReconcileFailure(log, err, "unable to list Jobs to resolve adopted object", job)
		return ctrl.Result{}, err
	}

	for i := range jobs.Items {
		other := &jobs.Items[i]
		if other.Name == job.Name {
			continue
		}
		if other.Labels[legacyAdoptedLabel] == "true" {
			// Another adopted object is not a normal owner; keep looking.
			continue
		}
		if other.Status.JobID == job.Status.JobID && other.Status.JobID != "" {
			// A normal Job owns the worker job. Remove this adopted object
			// without killing or cleaning the worker job. First drop the
			// worker-job finalizer (this adopted object no longer claims the
			// worker job), then delete: the finalizer would otherwise hold the
			// object until a kill/clean that we deliberately do not do here.
			log.Info("removing adopted Job object whose worker job belongs to a normal Job",
				"adopted", job.Name, "owner", other.Name, "jobId", job.Status.JobID)
			if controllerutil.RemoveFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer) {
				// The Update can fail on a conflict when a competing reconcile
				// touched the object; requeue so the delete is retried rather
				// than failing the run.
				if err := r.Update(ctx, job); err != nil && !errors.IsNotFound(err) {
					return ctrl.Result{}, err
				}
			}
			// Drop the finalizer and delete in the same pass: the worker job is
			// never killed or cleaned from this path (the finalizer is removed
			// directly, not via handleJobDeletion), so the normal Job keeps the
			// worker job. Safe if the controller restarts in between — deleting
			// an already-gone object is a no-op.
			if err := r.Delete(ctx, job); err != nil && !errors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
	}

	// No normal Job owns the worker job. Promote the object to an ordinary Job
	// by removing the adopted label once; the normal reconcile then follows its
	// status and applies the usual cleanup, so a running object keeps running (and
	// no longer holds a slot forever) and a finished one is collected. Idempotent
	// and safe on restart: once the label is gone this branch is never entered
	// again, and the worker job is never killed or cleaned from here.
	if job.Labels != nil {
		delete(job.Labels, legacyAdoptedLabel)
		if err := r.Update(ctx, job); err != nil && !errors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{Requeue: true}, nil
}

// initializeJob admits a new Job (or queues it) and submits it to the worker of its Agent.
func (r *JobReconciler) initializeJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// A Job stored by an earlier version may name a template instead of an Agent.
	if job.Spec.AgentRef == nil {
		return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentRequired,
			fmt.Errorf("a job runs on an Agent; create the job again with spec.agentRef"))
	}

	cfg, refName, err := r.getAgentConfigWithName(ctx, job)
	if err != nil {
		logReconcileFailure(log, err, "unable to get Agent", job)
		return r.updateJobFailed(ctx, job, agentErrorReason(err), err)
	}

	var agentForGates *kubeadpv1alpha1.Agent // agent fetched for the admission gates below
	var fetched kubeadpv1alpha1.Agent
	if err := r.Get(ctx, client.ObjectKey{Namespace: job.Namespace, Name: refName}, &fetched); err == nil {
		if !HostsJobs(&fetched) {
			return r.updateJobFailed(ctx, job, kubeadpv1alpha1.ReasonAgentDoesNotHostJobs,
				fmt.Errorf("Agent %s does not host jobs", refName))
		}
		agentForGates = &fetched
	}

	if job.Labels[AgentLabelKey] != refName {
		if job.Labels == nil {
			job.Labels = make(map[string]string)
		}
		job.Labels[AgentLabelKey] = refName
		if err := r.Update(ctx, job); err != nil {
			logReconcileFailure(log, err, "unable to update Job", job)
			return ctrl.Result{}, err
		}
		// Requeue to continue with updated job
		return ctrl.Result{Requeue: true}, nil
	}

	// Capacity, quota and update holds are checked once. An admitted Job (Pending
	// or Running without a worker job id yet) holds its slot, and the worker may
	// already run it when the write of the id failed: it goes straight back to its
	// (idempotent) submit below. Only a suspended or unready Agent queues it again.
	admitted := job.Status.Phase == kubeadpv1alpha1.JobPhasePending && job.Status.AgentRef != nil
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		// Check if agent is suspended
		if cfg.suspend {
			log.V(1).Info("agent is suspended, queueing job", "agent", refName)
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
				logReconcileFailure(log, err, "unable to update Job status", job)
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check if the agent takes no new jobs for now.
		if reason, message := agentHold(agentForGates); !admitted && reason != "" {
			log.V(1).Info("agent takes no new jobs, queueing job", "agent", refName, "reason", reason)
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
				logReconcileFailure(log, err, "unable to update Job status", job)
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check if agent server is ready (e.g., resuming from standby)
		if !cfg.serverReady {
			log.V(1).Info("agent server not ready, queueing job", "agent", refName)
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
				logReconcileFailure(log, err, "unable to update Job status", job)
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
		}

		// Check agent capacity if MaxConcurrentJobs is set. The Job's established
		// wait start (status.queuedAt, or now for a Job that never waited) decides
		// its queue place: checking against now would let the Job lose its place
		// every time it re-enters initialization from the dequeue.
		if !admitted && cfg.maxConcurrentJobs != nil && *cfg.maxConcurrentJobs > 0 {
			since := r.now()
			if t, ok := waiterSince(job); ok {
				since = t
			}
			hasCapacity, err := r.checkAgentCapacity(ctx, job.Namespace, refName, job.Name, since, job.CreationTimestamp.Time, *cfg.maxConcurrentJobs)
			if err != nil {
				logReconcileFailure(log, err, "unable to check agent capacity", job)
				return ctrl.Result{}, err
			}

			if !hasCapacity {
				log.V(1).Info("agent at capacity, queueing job", "agent", refName, "maxConcurrent", *cfg.maxConcurrentJobs)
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
					logReconcileFailure(log, err, "unable to update Job status", job)
					return ctrl.Result{}, err
				}

				return ctrl.Result{RequeueAfter: DefaultQueuedRequeueDelay}, nil
			}
		}

		// Check agent quota if configured
		if !admitted && cfg.quota != nil {
			agent, err := r.getAgentForQuota(ctx, refName, job.Namespace)
			if err != nil {
				logReconcileFailure(log, err, "unable to get Agent for quota check", job)
				return ctrl.Result{}, err
			}

			hasQuota, requeueDelay, err := r.checkAgentQuota(ctx, agent, cfg.quota)
			if err != nil {
				logReconcileFailure(log, err, "unable to check agent quota", job)
				return ctrl.Result{}, err
			}

			if !hasQuota {
				log.V(1).Info("agent quota exceeded, queueing job",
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
					logReconcileFailure(log, err, "unable to update Job status", job)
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
					// NOT start the job. Audit (and Off, Warn-with-room) leave the
					// phase empty and fall through to the submit.
					return res, nil
				}
			}
		}
	}

	// Keep the Job in Pending (without StartTime) until the worker accepts
	// it and returns a job ID; Pending direct-submit Jobs still count
	// toward concurrency slots in agentLoad.
	if job.Status.Phase != kubeadpv1alpha1.JobPhasePending || job.Status.AgentRef == nil {
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhasePending
		job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
		job.Status.QueuedAt = nil
		job.Status.StartTime = nil
		job.Status.Session = &kubeadpv1alpha1.SessionInfo{Title: sessionTitle(job)}

		if err := r.Status().Update(ctx, job); err != nil {
			if errors.IsConflict(err) {
				log.V(1).Info("conflict setting pending phase before direct submit, requeuing")
				return ctrl.Result{Requeue: true}, nil
			}
			logReconcileFailure(log, err, "unable to set pending phase before direct submit", job)
			return ctrl.Result{}, err
		}
		if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
			logReconcileFailure(log, err, "unable to refresh job before direct submit", job)
			return ctrl.Result{}, err
		}
	}

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Spec.AgentRef.Name, Namespace: job.Namespace}, agent); err != nil {
		return ctrl.Result{}, err
	}
	// Report the Job's effective Hindsight memory bank (always from its Project)
	// so the Job page shows what the worker sees without a second round trip.
	// A Job keeps the bank it started with until it ends or is retried.
	if job.Status.HindsightBank == "" && job.Spec.Project != "" {
		bank, memory, err := resolveProjectHindsight(ctx, r.Client, job.Namespace, job.Spec.Project)
		if err != nil {
			if !errors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			// A missing Project is handled by resolveJobRepository / projectErrorReason below.
		} else if enabled := jobHindsightEnabled(job, memory); enabled == nil || *enabled {
			job.Status.HindsightBank = bank
		}
	}
	if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
		if err := reconcilePrincipalSAAndSecret(ctx, r.Client, r.Scheme, job, a2a.JobSAName(job.Name)); err != nil {
			logReconcileFailure(log, err, "unable to reconcile per-Job A2A ServiceAccount and bound Secret", job)
			return ctrl.Result{}, err
		}
	}
	// Reconcile the Job's own access bindings and gate submission until they
	// exist. A Job with access starts only after the bindings are in place.
	if err := r.reconcileJobAccess(ctx, job); err != nil {
		logReconcileFailure(log, err, "unable to reconcile Job access", job)
		return ctrl.Result{}, err
	}
	if job.Spec.Access != nil && job.Spec.Access.HasAccess() && !accessAllGranted(job.Status.Access) {
		if reason := firstRefusedAccessReason(job.Status.Access); reason != "" {
			log.V(1).Info("Job access refused; failing Job", "job", job.Name, "reason", reason)
			return r.failJobForRefusedAccess(ctx, job, reason)
		}
		log.V(1).Info("Job access bindings not yet granted; delaying submission", "job", job.Name)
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
		logReconcileFailure(log, updateErr, "unable to update Job status to Failed", job)
		return ctrl.Result{}, updateErr
	}

	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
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
// when one of that Agent's server Pods changes (e.g. restart/eviction), plus
// finished Jobs whose worker job may run again (mayRunAgain): a pod change is
// the restart signal that a self-terminated or lost job must be compared with
// its worker job, so the resume is picked up without waiting for the periodic
// re-enqueue.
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
	now := time.Now()
	var reqs []reconcile.Request
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if isJobFinished(j.Status.Phase) && !mayRunAgain(j, now) {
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
		logReconcileFailure(log, err, "unable to get Agent", job)
		if errors.IsNotFound(err) {
			return agentConfig{}, "", fmt.Errorf("%w: agent %q does not exist in namespace %q", errAgentNotFound, agentName, job.Namespace)
		}
		return agentConfig{}, "", fmt.Errorf("get agent %q in namespace %q: %w", agentName, job.Namespace, err)
	}

	// Resolve config, merging with template if referenced
	cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
	if err != nil {
		logReconcileFailureFrom(ctx, err, "resolve the agent config", agent)
		return agentConfig{}, "", err
	}

	return cfg, agentName, nil
}

// errAgentNotFound marks a Job whose Agent does not exist.
var errAgentNotFound = stderrors.New("agent not found")

// agentErrorReason returns the condition reason of a Job whose Agent cannot be used.
func agentErrorReason(err error) string {
	if stderrors.Is(err, errAgentNotFound) {
		return kubeadpv1alpha1.ReasonAgentNotFound
	}
	return kubeadpv1alpha1.ReasonAgentError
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
			logReconcileFailure(log, err, "unable to update stopped job status", job)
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
		logReconcileFailure(log, err, "unable to get Agent for queued job", job)
		// Agent might be deleted, fail the job
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		now := metav1.Now()
		job.Status.CompletionTime = &now
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeReady,
			Status:  metav1.ConditionFalse,
			Reason:  agentErrorReason(err),
			Message: err.Error(),
		})
		if updateErr := r.Status().Update(ctx, job); updateErr != nil {
			logReconcileFailure(log, updateErr, "unable to update Job status", job)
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
		log.V(1).Info("no limits configured, proceeding with job", "agent", agentName)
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
			logReconcileFailure(log, err, "unable to check agent capacity", job)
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
			logReconcileFailure(log, err, "unable to get Agent for quota check", job)
			return ctrl.Result{}, err
		}

		hasQuota, requeueDelay, err := r.checkAgentQuota(ctx, agent, agentCfg.quota)
		if err != nil {
			logReconcileFailure(log, err, "unable to check agent quota", job)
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
				logReconcileFailure(log, err, "unable to update queued job status", job)
				return ctrl.Result{}, err
			}

			return ctrl.Result{RequeueAfter: requeueDelay}, nil
		}
	}

	// Capacity available, transition to empty phase to trigger initializeJob
	log.V(1).Info("agent capacity available, transitioning to initialize", "agent", agentName)
	job.Status.Phase = ""
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeQueued,
		Status:  metav1.ConditionFalse,
		Reason:  kubeadpv1alpha1.ReasonCapacityAvailable,
		Message: fmt.Sprintf("Agent %q capacity now available", agentName),
	})

	if err := r.Status().Update(ctx, job); err != nil {
		logReconcileFailure(log, err, "unable to update queued job status", job)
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

	worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		logReconcileFailure(log, err, "unable to build worker client for provider quota check", job)
		return ctrl.Result{}, err
	}

	dec, err := r.Gate.Check(ctx, worker, agent, provider, QuotaKindJob, r.Recorder)
	if err != nil {
		logReconcileFailure(log, err, "unable to evaluate provider quota", job)
		return ctrl.Result{}, err
	}
	recordQuotaReadError(ctx, r.Client, agent, dec.ReadError, r.now())

	// The override annotation forces a start in Warn mode only (in Strict
	// mode it has no effect). It is recorded as an event and counted on the
	// Agent when the start actually happens (submitJobToWorker), so each
	// start is recorded once and only when the quota would have blocked it.
	if job.Annotations[kubeadpv1alpha1.AnnotationQuotaOverride] == "true" &&
		dec.WouldDeny && dec.Mode == kubeadpv1alpha1.QuotaEnforcementWarn {
		job.Status.QuotaOverridePending = true
		return ctrl.Result{}, nil
	}
	job.Status.QuotaOverridePending = false

	switch {
	case dec.Held:
		log.V(1).Info("provider quota warning, holding job", "agent", refName, "reasons", dec.Reasons)
		// The override annotation releases a held Job in Warn mode only.
		overrideNote := ""
		if dec.Mode == kubeadpv1alpha1.QuotaEnforcementWarn {
			overrideNote = " Set the annotation kubeadp.io/quota-override=true to start it anyway."
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaHeld", "HeldForQuota",
				"Provider quota would deny this job (can use %d%%): %s%s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "), overrideNote)
		}
		if job.Labels == nil {
			job.Labels = map[string]string{}
		}
		firstWindow := firstViolatingWindow(dec.Reasons)
		if firstWindow == "" {
			firstWindow = string(kubeadpv1alpha1.QuotaWindowFiveHour)
		}
		// An unreadable quota violates no window: name that in the label so
		// the console can show the real cause.
		if dec.Unreadable {
			firstWindow = kubeadpv1alpha1.LabelQuotaWarningUnreadable
		}
		job.Labels[kubeadpv1alpha1.LabelQuotaWarning] = firstWindow
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhasePending
		job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: refName}
		nextCheck := r.now().Add(heldQuotaRefreshInterval)
		job.Status.QuotaNextCheck = &metav1.Time{Time: nextCheck}
		var holdMsg string
		if dec.Unreadable {
			// The reasons already carry the full "cannot be read" explanation.
			holdMsg = strings.Join(dec.Reasons, "; ")
		} else {
			holdMsg = fmt.Sprintf("Provider quota warning: can use %d%%, reasons: %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
			if agent.Status.Quota != nil && agent.Status.Quota.BlockedMessage != "" {
				holdMsg = agent.Status.Quota.BlockedMessage
			}
		}
		holdMsg += overrideNote
		reason := kubeadpv1alpha1.ReasonHeldForQuota
		if dec.Unreadable {
			reason = kubeadpv1alpha1.ReasonQuotaUnreadable
		}
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQuotaWarning,
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: holdMsg,
		})
		meta.RemoveStatusCondition(&job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
		// The Job has a status subresource: metadata (label) and status
		// (phase/condition) persist through separate write channels. Write
		// each from its own copy, re-fetching between to avoid a stale
		// resourceVersion conflict, and leave the caller-visible object fully
		// populated.
		metaJob := job.DeepCopy()
		if err := r.Update(ctx, metaJob); err != nil {
			logReconcileFailure(log, err, "unable to update held job", job)
			return ctrl.Result{}, err
		}
		statusJob := &kubeadpv1alpha1.Job{}
		if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, statusJob); err != nil {
			logReconcileFailure(log, err, "unable to refresh held job for status update", job)
			return ctrl.Result{}, err
		}
		statusJob.Status = *job.Status.DeepCopy()
		if err := r.Status().Update(ctx, statusJob); err != nil {
			logReconcileFailure(log, err, "unable to update held job status", job)
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: heldQuotaRefreshInterval}, nil
	case !dec.Allowed:
		log.V(1).Info("provider quota denied, failing job", "agent", refName, "reasons", dec.Reasons)
		detail := fmt.Sprintf("Provider quota denied: can use %d%%, window %q resets, reasons: %s", dec.CanUsePercent, firstDeniedWindow(dec), strings.Join(dec.Reasons, "; "))
		if agent.Status.Quota != nil && agent.Status.Quota.BlockedMessage != "" {
			detail = agent.Status.Quota.BlockedMessage
		}
		detail = asSentence(detail) + nextStartSuffix(provider, dec.Snapshot, r.now())
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaDenied", "ProviderQuotaDenied",
				"Provider quota denied job start (can use %d%%): %s", dec.CanUsePercent, detail)
		}
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		now := metav1.Now()
		job.Status.CompletionTime = &now
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeQuotaDenied,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonProviderQuotaDenied,
			Message: detail,
		})
		if err := r.Status().Update(ctx, job); err != nil {
			logReconcileFailure(log, err, "unable to update denied job status", job)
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
				logReconcileFailure(log, err, "unable to annotate audited job", job)
				return ctrl.Result{}, err
			}
		}
		// Proceed: the Job is scheduled anyway (Audit/Off semantics). The
		// caller falls through to normal pod creation in the same pass.
		return ctrl.Result{}, nil
	}
}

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
//
//   - An override annotation (kubeadp.io/quota-override=true) releases the
//     hold so the Job proceeds through normal admission once (the override is
//     recorded as an event and a counter at admission).
//   - Removing the quota label or re-applying the Job also releases it.
//   - Otherwise the Job starts by itself as soon as the quota allows again:
//     the stored snapshot is re-evaluated on every pass, so the decision also
//     changes when only time has passed (the pace grows daily, windows reset).
//     While the snapshot still shows a violation, a provider refresh is
//     issued at most once per account per heldQuotaRefreshInterval (shared
//     across all Jobs and Agents of the account, surviving restarts via the
//     mirrored snapshot fetch times) and never before the snapshot's own next
//     window reset or pace step. Released Jobs start one after another,
//     oldest first. status.quotaNextCheck reports the next check.
func (r *JobReconciler) reconcileHeldJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	now := r.now()

	override := job.Annotations[kubeadpv1alpha1.AnnotationQuotaOverride] == "true"
	release := override
	if !release && (job.Labels[kubeadpv1alpha1.LabelQuotaWarning] == "" ||
		!meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning)) {
		// Label removed or condition cleared (re-applied): release.
		release = true
	}

	if !release {
		if job.Status.AgentRef == nil {
			// No Agent at all: nothing provider-quota blocks the Job anymore.
			release = true
		} else {
			agent := &kubeadpv1alpha1.Agent{}
			err := r.Get(ctx, types.NamespacedName{Name: job.Status.AgentRef.Name, Namespace: job.Namespace}, agent)
			if errors.IsNotFound(err) {
				// The Agent is gone: nothing blocks the Job anymore, so
				// release it (admission fails it properly).
				release = true
			} else if err != nil {
				// The Agent cannot be read right now: retry, do not release
				// on a transient error.
				logReconcileFailure(log, err, "unable to read the held job's Agent, retrying", job)
				return ctrl.Result{}, err
			} else {
				provider, perr := r.heldJobProvider(ctx, agent)
				if perr != nil {
					// The Agent's template cannot be resolved right now:
					// retry, the quota may still block the start.
					logReconcileFailure(log, perr, "unable to resolve the held job's provider quota, retrying", job)
					return ctrl.Result{}, perr
				}
				if provider == nil {
					// The Agent really has no provider quota: nothing blocks
					// the Job anymore, so release it.
					release = true
				} else if rel, next, err := r.heldJobMayRelease(ctx, job, agent, provider, now); err != nil {
					logReconcileFailure(log, err, "unable to re-evaluate provider quota for held job", job)
					return ctrl.Result{}, err
				} else if rel {
					release = true
				} else {
					// Only persist a changed next-check (rounded to the minute)
					// to avoid a status write on every requeue.
					if stored := job.Status.QuotaNextCheck; stored == nil ||
						!stored.Time.Round(time.Minute).UTC().Equal(next.Round(time.Minute).UTC()) {
						job.Status.QuotaNextCheck = &metav1.Time{Time: next}
						if err := r.Status().Update(ctx, job); err != nil {
							logReconcileFailure(log, err, "unable to update held job quota next check", job)
							return ctrl.Result{}, err
						}
					}
					log.V(1).Info("job still held for provider quota", "job", job.Name, "nextCheck", next.UTC().Format(time.RFC3339))
					wait := next.Sub(now)
					if wait > heldQuotaRefreshInterval {
						wait = heldQuotaRefreshInterval
					}
					if wait < 0 {
						wait = 0
					}
					return ctrl.Result{RequeueAfter: wait}, nil
				}
			}
		}
	}

	if job.Labels != nil {
		delete(job.Labels, kubeadpv1alpha1.LabelQuotaWarning)
	}
	meta.RemoveStatusCondition(&job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning)
	job.Status.ObservedGeneration = job.Generation
	// Reset to empty phase so the Job re-runs normal admission (initializeJob)
	// once; the gate then refreshes and decides again.
	job.Status.Phase = ""
	job.Status.QuotaNextCheck = nil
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
		logReconcileFailure(log, err, "unable to update released job", job)
		return ctrl.Result{}, err
	}
	statusJob := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, statusJob); err != nil {
		logReconcileFailure(log, err, "unable to refresh released job for status update", job)
		return ctrl.Result{}, err
	}
	statusJob.Status = *job.Status.DeepCopy()
	if err := r.Status().Update(ctx, statusJob); err != nil {
		logReconcileFailure(log, err, "unable to update released job status", job)
		return ctrl.Result{}, err
	}
	return ctrl.Result{Requeue: true}, nil
}

// heldJobProvider returns the effective provider quota of an Agent (its own,
// else the template-resolved one). A nil provider means the Agent really has
// no provider quota; an error means it cannot be resolved right now.
func (r *JobReconciler) heldJobProvider(ctx context.Context, agent *kubeadpv1alpha1.Agent) (*kubeadpv1alpha1.QuotaProvider, error) {
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		return agent.Spec.Quota.Provider, nil
	}
	if agent.Spec.TemplateRef != nil {
		cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
		if err != nil {
			return nil, err
		}
		if cfg.quota != nil {
			return cfg.quota.Provider, nil
		}
	}
	return nil, nil
}

// heldJobMayRelease re-evaluates the stored provider snapshot of the Job's
// Agent and reports whether the held Job may be released now. The second
// return value is when the next check should happen when the Job stays held.
//
// Only the stored snapshot is used between refreshes (no provider request is
// added by the hold). A refresh is issued when the snapshot still shows a
// violation, only when it can possibly change the answer (not before the
// snapshot's next window reset or pace step) and only at most once per
// account per heldQuotaRefreshInterval.
func (r *JobReconciler) heldJobMayRelease(ctx context.Context, job *kubeadpv1alpha1.Job, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) (bool, time.Time, error) {
	log := log.FromContext(ctx)
	accountKey := provider.AccountKey
	if accountKey == "" {
		accountKey = "default"
	}
	engine := agentEngineString(agent)
	// The provider account is shared per engine and key: two Agents on
	// different engines with the same key are different accounts.
	account := engine + "/" + accountKey

	snap := heldQuotaSnapshotFromStatus(agent, engine, accountKey)
	// Re-evaluate the stored snapshot (windows past their reset are skipped).
	// This also changes the answer when only time has passed: the pace grows
	// daily and windows reset.
	// A snapshot without windows means the engine has no provider quota:
	// nothing can be violated, so its age does not keep the Job held.
	// Without any snapshot the quota was never readable: only a new reading
	// can release the Job, and nothing else asks for one.
	staleByAge := snap == nil || len(snap.Windows) > 0 && snapshotFetchedStale(snap, quotaStaleAfter(provider), now)
	// A stale stored snapshot must not release the Job: its numbers may be
	// out of date, and only a fresh reading can allow the start.
	evals, _, violations := EvaluateQuota(provider, snap, now)
	if len(violations) == 0 && !staleByAge {
		// The quota allows the start again. Release one Job at a time,
		// oldest first, so a backlog of held Jobs does not start at once.
		if r.heldJobAhead(ctx, job, agent) ||
			!r.Gate.mayReleaseHeldJob(agent.Namespace+"/"+agent.Name, now) {
			return false, now.Add(JobMaxRequeueInterval), nil
		}
		return true, now, nil
	}

	// The snapshot still blocks the start (violation or stale); only a
	// refresh can change the answer. A fresh snapshot only when it can
	// improve: not before the violated windows' own next reset or pace step.
	if !staleByAge && len(violations) > 0 {
		if _, refresh := violatedWindowTimes(evals, now); !refresh.IsZero() && refresh.After(now) {
			// Do not refresh before the violated windows' next reset or pace
			// step: it cannot improve before that time.
			return false, refresh, nil
		}
	}

	// At most one provider refresh per account per heldQuotaRefreshInterval,
	// no matter how many held Jobs or Agents share the account. The floor
	// comes from the mirrored snapshot fetch times, so the bound survives
	// controller restarts.
	floor := r.heldAccountRefreshFloor(ctx, engine, accountKey)
	lastRefresh := r.Gate.lastHeldRefresh(account, floor)
	if now.Sub(lastRefresh) < heldQuotaRefreshInterval {
		return false, lastRefresh.Add(heldQuotaRefreshInterval), nil
	}
	// Record the attempt before the call: a failed refresh must count
	// against the per-account bound too, otherwise every held Job would
	// hit a failing worker again and again.
	r.Gate.rememberHeldRefresh(account, now)

	worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
	if err != nil {
		log.V(1).Info("held job quota refresh skipped, worker unavailable", "agent", agent.Name, "error", err)
	} else if out, rerr := worker.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{Engine: engine, AccountKey: accountKey}); rerr != nil || out == nil {
		log.V(1).Info("held job quota refresh failed", "agent", agent.Name, "error", rerr)
	} else {
		if fresh := selectQuotaSnapshot(out.Snapshots, engine, accountKey); fresh != nil &&
			!snapshotFetchedStale(fresh, quotaStaleAfter(provider), now) {
			if _, _, v2 := EvaluateQuota(provider, fresh, now); len(v2) == 0 &&
				!r.heldJobAhead(ctx, job, agent) &&
				r.Gate.mayReleaseHeldJob(agent.Namespace+"/"+agent.Name, now) {
				return true, now, nil
			}
		}
		return false, now.Add(heldQuotaRefreshInterval), nil
	}

	// The refresh could not be issued or failed: the Job stays held until a
	// fresh reading succeeds and allows the start.
	return false, now.Add(heldQuotaRefreshInterval), nil
}

// heldJobAhead reports whether another held Job of the same Agent is ahead of
// job in the FIFO order (QueuedAt, then creation time, then name). Only Jobs
// that are really still held count: a Job that is finished, failed, stopped
// or being deleted never starts through the held path, so it must not block
// the Jobs behind it for good.
func (r *JobReconciler) heldJobAhead(ctx context.Context, job *kubeadpv1alpha1.Job, agent *kubeadpv1alpha1.Agent) bool {
	list := &kubeadpv1alpha1.JobList{}
	if err := r.List(ctx, list, client.InNamespace(job.Namespace)); err != nil {
		return false
	}
	for i := range list.Items {
		cand := &list.Items[i]
		if cand.UID == job.UID {
			continue
		}
		if cand.Labels[kubeadpv1alpha1.LabelQuotaWarning] == "" {
			continue
		}
		if !cand.DeletionTimestamp.IsZero() {
			continue
		}
		if isJobFinished(cand.Status.Phase) || isJobStoppedByUser(cand) {
			continue
		}
		if !meta.IsStatusConditionTrue(cand.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning) {
			continue
		}
		if cand.Status.AgentRef == nil || cand.Status.AgentRef.Name != agent.Name {
			continue
		}
		if heldJobBefore(cand, job) {
			return true
		}
	}
	return false
}

// heldJobBefore reports whether a is ahead of b in the held-Job FIFO order.
func heldJobBefore(a, b *kubeadpv1alpha1.Job) bool {
	if a.Status.QueuedAt != nil && b.Status.QueuedAt != nil && !a.Status.QueuedAt.Time.Equal(b.Status.QueuedAt.Time) {
		return a.Status.QueuedAt.Time.Before(b.Status.QueuedAt.Time)
	}
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Time.Before(b.CreationTimestamp.Time)
	}
	return a.Name < b.Name
}

// heldQuotaSnapshotFromStatus picks the stored snapshot for engine and
// accountKey from the Agent's mirrored status.
func heldQuotaSnapshotFromStatus(agent *kubeadpv1alpha1.Agent, engine, accountKey string) *kubeadp.QuotaSnapshot {
	if agent.Status.Quota == nil {
		return nil
	}
	snaps := make([]kubeadp.QuotaSnapshot, 0, len(agent.Status.Quota.Snapshots))
	for _, s := range agent.Status.Quota.Snapshots {
		conv := kubeadp.QuotaSnapshot{
			Engine:     s.Engine,
			AccountKey: s.AccountKey,
			Provider:   s.Provider,
			Source:     s.Source,
			Via:        s.Via,
			Note:       s.Note,
		}
		if !s.FetchedAt.IsZero() {
			conv.FetchedAt = s.FetchedAt.Time.UTC().Format(time.RFC3339)
		}
		for _, w := range s.Windows {
			ws := kubeadp.QuotaWindow{
				Name:             string(w.Name),
				Group:            w.Group,
				UsedPercent:      float64(w.UsedPercent),
				RemainingPercent: float64(w.RemainingPercent),
				ProviderStatus:   kubeadp.QuotaProviderStatus(w.ProviderStatus),
			}
			if w.ResetsAt != nil {
				ws.ResetsAt = w.ResetsAt.Time.UTC().Format(time.RFC3339)
			}
			conv.Windows = append(conv.Windows, ws)
		}
		snaps = append(snaps, conv)
	}
	return selectQuotaSnapshot(snaps, engine, accountKey)
}

// heldAccountRefreshFloor returns the newest mirrored snapshot fetch time
// among all Agents whose provider quota uses the engine and account,
// cluster-wide. The mirrored fetch time is the worker's real
// provider-probe time, so the per-account held-refresh bound survives
// controller restarts.
func (r *JobReconciler) heldAccountRefreshFloor(ctx context.Context, engine, accountKey string) time.Time {
	agents := &kubeadpv1alpha1.AgentList{}
	if err := r.List(ctx, agents); err != nil {
		return time.Time{}
	}
	var floor time.Time
	for i := range agents.Items {
		a := &agents.Items[i]
		p := a.Spec.Quota
		if p == nil || p.Provider == nil {
			if a.Spec.TemplateRef != nil {
				if cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, a); err == nil && cfg.quota != nil {
					p = &kubeadpv1alpha1.QuotaConfig{Provider: cfg.quota.Provider}
				}
			}
			// No (resolvable) provider quota: the Agent cannot set the floor.
			if p == nil || p.Provider == nil {
				continue
			}
		}
		key := p.Provider.AccountKey
		if key == "" {
			key = "default"
		}
		if agentEngineString(a)+"/"+key != engine+"/"+accountKey {
			continue
		}
		if a.Status.Quota == nil {
			continue
		}
		for _, s := range a.Status.Quota.Snapshots {
			if s.FetchedAt.Time.After(floor) {
				floor = s.FetchedAt.Time
			}
		}
	}
	return floor
}

// recordQuotaOverrideStart records a start that went through via the
// override annotation although the provider quota would have blocked it:
// one event on the Job and one increment of the Agent's override counter,
// exactly once per start. Admission sets the flag when the start would be
// blocked and the override annotation is present in Warn mode; the flag is
// consumed here, when the start (first submit or retry) actually happens.
func (r *JobReconciler) recordQuotaOverrideStart(ctx context.Context, job *kubeadpv1alpha1.Job) {
	if !job.Status.QuotaOverridePending {
		return
	}
	job.Status.QuotaOverridePending = false
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "QuotaOverride", "StartJob",
			"Start admitted with kubeadp.io/quota-override=true despite a provider quota violation")
	}
	agentName := jobAgentName(job)
	if agentName == "" {
		return
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		return
	}
	r.incrAgentQuotaOverride(ctx, agent)
}

// incrAgentQuotaOverride increments the Agent's override counter (a start
// went through despite a provider quota violation via the override
// annotation). A failure to record the counter never blocks the start.
func (r *JobReconciler) incrAgentQuotaOverride(ctx context.Context, agent *kubeadpv1alpha1.Agent) {
	if agent == nil {
		return
	}
	for i := 0; i < quotaStatusUpdateRetries; i++ {
		fresh := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, fresh); err != nil {
			return
		}
		if fresh.Status.Quota == nil {
			fresh.Status.Quota = &kubeadpv1alpha1.QuotaStatus{}
		}
		fresh.Status.Quota.OverrideCount++
		if err := r.Status().Update(ctx, fresh); err != nil {
			if errors.IsConflict(err) {
				continue
			}
			log.FromContext(ctx).V(1).Info("unable to record quota override counter", "agent", agent.Name, "error", err)
			return
		}
		return
	}
}

// handleStop handles user-initiated job stop via annotation.
// The worker ends the job; its worktree and log stay.
func (r *JobReconciler) handleStop(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	log.Info("user-initiated stop detected", "job", job.Name)

	r.killWorkerJob(ctx, job)

	// Update Job status to Completed with Stopped condition
	job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	job.Status.ObservedGeneration = job.Generation
	now := metav1.Now()
	job.Status.CompletionTime = &now

	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeStopped,
		Status:  metav1.ConditionTrue,
		Reason:  kubeadpv1alpha1.ReasonUserStopped,
		Message: "Job stopped by user",
	})

	r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Stopped", "Stopped", "Job stopped by user")

	if err := r.Status().Update(ctx, job); err != nil {
		logReconcileFailure(log, err, "failed to update job status", job)
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// handleTimeout handles automatic job stop when the execution timeout is exceeded.
func (r *JobReconciler) handleTimeout(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	log := log.FromContext(ctx)
	timeoutDuration := job.Spec.Timeout.Duration
	log.Info("job timeout exceeded", "job", job.Name, "timeout", timeoutDuration)

	r.killWorkerJob(ctx, job)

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

	r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "Timeout", "Timeout",
		"Job timed out after %s", timeoutDuration)

	if err := r.Status().Update(ctx, job); err != nil {
		logReconcileFailure(log, err, "failed to update job status", job)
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

// serverCASource describes where the operator server CA certificate lives.
type serverCASource struct {
	secretName string
	namespace  string
	key        string
}

// configuredServerCASource holds the --server-ca-secret flags set once at
// controller startup. Empty secretName means the operator serves plain HTTP
// (no per-Agent CA injection).
var configuredServerCASource serverCASource

// SetServerCA configures the Kubernetes Secret the controller reads the
// operator server CA certificate from (set by the --server-ca-secret /
// --server-ca-secret-key / --server-ca-secret-namespace flags; the Helm chart
// passes the server TLS/CA Secret). An empty secretName keeps agents on the
// plain-HTTP path.
func SetServerCA(secretName, secretKey, secretNamespace string) {
	configuredServerCASource = serverCASource{
		secretName: secretName,
		key:        secretKey,
		namespace:  secretNamespace,
	}
}

// secret names the Secret that holds the CA certificate.
func (s serverCASource) secret() types.NamespacedName {
	ns := s.namespace
	if ns == "" {
		ns = operatorNamespace()
	}
	return types.NamespacedName{Namespace: ns, Name: s.secretName}
}

// serverCAFromSource reads the configured operator server CA certificate from
// its Secret. Only two states mean "no CA object": TLS off (no source
// configured) and a Secret that was read but has no entry under the key (agents
// then fall back to the system roots, as documented, with no error and no log
// line on every reconcile). A genuine read error (API error, Secret missing for
// a moment) is returned as an error so the caller fails the reconcile and
// retries; nothing is deleted or rolled in that case.
func serverCAFromSource(ctx context.Context, reader client.Reader) ([]byte, error) {
	if configuredServerCASource.secretName == "" {
		return nil, nil
	}
	name := configuredServerCASource.secret()
	key := configuredServerCASource.key
	if key == "" {
		key = ServerCAKey
	}
	sec := &corev1.Secret{}
	if err := reader.Get(ctx, name, sec); err != nil {
		return nil, fmt.Errorf("read server CA Secret %s: %w", name, err)
	}
	return sec.Data[key], nil
}

// resolveSystemConfig retrieves system-level configuration from the cluster-scoped
// KubeadpConfig singleton. Returns defaults if no config is found.
// Shared by JobReconciler and AgentReconciler.
func resolveSystemConfig(ctx context.Context, reader client.Reader) systemConfig {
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
			logReconcileFailureFrom(ctx, err, "read the system configuration", nil, logging.Object("KubeadpConfig", "", KubeadpConfigName), logging.Action("degraded"), logging.Hint("the built-in defaults are used instead"))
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
			logReconcileFailure(log, err, "check the TTL cleanup of the job", job, logging.Action("retry"))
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
					logReconcileFailure(log, err, "check the retention cleanup of the namespace", job, logging.Action("retry"))
					return ctrl.Result{}, err
				}
			}
			return result, nil
		}
	}

	// Check retention-based cleanup
	if cleanupConfig.MaxRetainedJobs != nil {
		if err := r.checkRetentionCleanup(ctx, job.Namespace, *cleanupConfig.MaxRetainedJobs); err != nil {
			logReconcileFailure(log, err, "check the retention cleanup of the namespace", job, logging.Action("retry"))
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
			logReconcileFailure(log, err, "unable to get KubeadpConfig for cleanup config", nil)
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

// recordJobDuration records how long a finished job ran in the Prometheus histogram.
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
