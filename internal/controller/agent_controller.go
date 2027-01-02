// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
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

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	// AgentConditionServerReady indicates whether the OpenCode server is ready.
	AgentConditionServerReady = "ServerReady"

	// AgentConditionCompactionPartlySupported is True (reason naming the
	// fields) while the Agent's engine does not support every compaction field
	// the Agent sets; it is removed once the engine supports them all.
	AgentConditionCompactionPartlySupported = "CompactionPartlySupported"

	// AgentConditionEngineValid is False (reason EngineChanged) while an Agent
	// without spec.engine would change to another engine; its pod stays as it is.
	AgentConditionEngineValid = "EngineValid"

	// AgentConditionServerHealthy indicates whether the Agent is responding to health checks.
	// Based on Deployment readiness rather than HTTP health checks.
	AgentConditionServerHealthy = "ServerHealthy"

	// AgentConditionSuspended indicates whether the Agent is intentionally suspended.
	AgentConditionSuspended = "Suspended"

	// AgentConditionStandbyConfigWarning indicates a warning about standby configuration.
	AgentConditionStandbyConfigWarning = "StandbyConfigWarning"

	// AgentConditionUpdatePending reports a pod-template update the controller
	// is holding back while jobs run on the Agent (True) or that none is
	// pending (False).
	AgentConditionUpdatePending = "UpdatePending"

	// AgentConditionStorageExpansion reports the state of a requested PVC size
	// change on the Agent's session or workspace claim. It is removed once the
	// claim capacity reaches the wanted size and no filesystem resize is pending.
	AgentConditionStorageExpansion = "StorageExpansion"

	// AgentConditionRepositoriesReady is False (reason RepositoryUnavailable)
	// while one of the Agent's repositories has no checkout yet. Ready stays
	// True: the Agent runs, that Project is refused until its repository can be
	// cloned. It is removed once every repository is checked out.
	AgentConditionRepositoriesReady = "RepositoriesReady"

	// RepositoryUnavailable is the reason for AgentConditionRepositoriesReady
	// while a repository of the Agent has no checkout yet; the message is
	// "<project>/<repository>: <reason>".
	ReasonRepositoryUnavailable = "RepositoryUnavailable"

	// pvcExpansionRetryInterval is how long the controller waits before retrying
	// a refused PVC expansion (quota, admission policy, Forbidden on StorageClass)
	// so it does not loop tightly against the API server.
	pvcExpansionRetryInterval = 5 * time.Minute

	// PVCResizeAnnotationKey records the volume sizes that require a pod restart
	// to complete filesystem resizing (FileSystemResizePending). Updating it
	// triggers a deployment rollout through the existing update hold.
	PVCResizeAnnotationKey = "kubeadp.io/pvc-resize"

	// UpdateNowAnnotationKey forces the next reconcile to apply a pending
	// pod-template update even while jobs are running. Any value counts; the
	// controller removes the annotation after applying the update.
	UpdateNowAnnotationKey = "kubeadp.io/update-now"

	// DefaultUpdateMaxWait is how long the controller holds a pending
	// pod-template update while jobs run when spec.updatePolicy.maxWait is unset.
	DefaultUpdateMaxWait = 60 * time.Minute

	// AnnotationLastConnectionActive tracks the last time an active user connection
	// (web terminal or CLI attach) was observed. Value is an RFC3339 timestamp.
	// Used by reconcileStandby to prevent auto-suspend while users are connected.
	AnnotationLastConnectionActive = "kubeadp.io/last-connection-active"

	// ConnectionHeartbeatInterval is how often clients update the connection annotation.
	ConnectionHeartbeatInterval = 60 * time.Second

	// ConnectionHeartbeatStaleness is how long after the last heartbeat update
	// the connection is considered stale (no longer active).
	ConnectionHeartbeatStaleness = 2 * time.Minute

	// DefaultServerReconcileInterval is how often to reconcile Agents.
	DefaultServerReconcileInterval = 30 * time.Second

	// AgentFinalizer orders Agent teardown: the server pod (and with it the
	// worker) is ended first so running Jobs see their worker disappear and
	// converge, and only then is the finalizer released so the remaining owned
	// ConfigMaps, Secrets and ServiceAccounts are garbage collected.
	AgentFinalizer = "kubeadp.io/agent"

	// agentDeletionTimeout is how long a deletion waits for the server pod: its
	// termination grace period (30 s) plus a minute. After it a dead node no
	// longer blocks the deletion.
	agentDeletionTimeout = 90 * time.Second
)

// CountActiveJobsFunc is the function signature for counting active jobs.
type CountActiveJobsFunc func(ctx context.Context, agentName, namespace string) (int, error)

// errStatusConflict marks a status write that hit a Conflict: callers requeue
// quietly instead of returning an error, because the concurrent writer that
// caused the conflict also triggers a fresh reconcile that retries the write.
var errStatusConflict = errors.New("status update conflict")

// AgentReconciler reconciles Agent resources.
// It manages the Deployment and Service for each Agent.
type AgentReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder

	// CountActiveJobsFn counts active jobs. Defaults to r.countActiveJobs.
	CountActiveJobsFn CountActiveJobsFunc

	// APIReader reads directly from the API server, bypassing the informer
	// cache. Defaults to nil (cache-only reads); SetupWithManager wires it.
	// Used to confirm a Project is really absent before reporting
	// InvalidProjects — the cache can lag behind a Project create.
	APIReader client.Reader

	// Clock provides current time (defaults to clock.RealClock{}).
	Clock clock.PassiveClock

	pvcRefusalsMu sync.Mutex
	pvcRefusals   map[types.NamespacedName]pvcExpansionRefusal
}

type pvcExpansionRefusal struct {
	wantedSize  string
	attemptedAt time.Time
	message     string
}

func (r *AgentReconciler) getPVCRefusal(key types.NamespacedName, wantedSize string) (pvcExpansionRefusal, bool) {
	r.pvcRefusalsMu.Lock()
	defer r.pvcRefusalsMu.Unlock()
	if r.pvcRefusals == nil {
		return pvcExpansionRefusal{}, false
	}
	ref, ok := r.pvcRefusals[key]
	if !ok {
		return pvcExpansionRefusal{}, false
	}
	if ref.wantedSize != wantedSize {
		delete(r.pvcRefusals, key)
		return pvcExpansionRefusal{}, false
	}
	return ref, true
}

func (r *AgentReconciler) setPVCRefusal(key types.NamespacedName, ref pvcExpansionRefusal) {
	r.pvcRefusalsMu.Lock()
	defer r.pvcRefusalsMu.Unlock()
	if r.pvcRefusals == nil {
		r.pvcRefusals = make(map[types.NamespacedName]pvcExpansionRefusal)
	}
	r.pvcRefusals[key] = ref
}

func (r *AgentReconciler) clearPVCRefusal(key types.NamespacedName) {
	r.pvcRefusalsMu.Lock()
	defer r.pvcRefusalsMu.Unlock()
	delete(r.pvcRefusals, key)
}

func (r *AgentReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return time.Now()
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=agents,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agents/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeadp.io,resources=projects,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile handles Agent reconciliation.
// It ensures the Deployment and Service exist and are up-to-date.
func (r *AgentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return recoverReconcile(ctx, "Agent", req, r.Client, &kubeadpv1alpha1.Agent{}, func(obj client.Object, cond metav1.Condition) {
		setStatusConditionSanitized(&obj.(*kubeadpv1alpha1.Agent).Status.Conditions, cond)
	}, r.Recorder, func() (ctrl.Result, error) {
		return r.reconcileAgent(ctx, req)
	})
}

func (r *AgentReconciler) reconcileAgent(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Fetch the Agent
	var agent kubeadpv1alpha1.Agent
	if err := r.Get(ctx, req.NamespacedName, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			// Agent was deleted, nothing to do (Deployment/Service will be garbage collected)
			return ctrl.Result{}, nil
		}
		logReconcileFailure(logger, err, "get the Agent", &agent)
		return ctrl.Result{}, err
	}
	// The status as stored: the write at the end of the reconcile is skipped
	// when it is unchanged, so a reconcile that changes nothing writes no
	// status. Only the worker sync's timestamp drives a write beyond that, and
	// it does so on the sync cadence the staleness detection needs.
	statusBase := agent.Status.DeepCopy()

	if !agent.DeletionTimestamp.IsZero() {
		return r.finalizeAgent(ctx, &agent)
	}
	if controllerutil.AddFinalizer(&agent, AgentFinalizer) {
		if err := r.Update(ctx, &agent); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Manage agent-template label
	if err := r.reconcileTemplateLabel(ctx, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile template label", &agent)
		return ctrl.Result{}, err
	}

	// An Agent that may not use its template keeps running as it is.
	if ok, err := r.reconcileTemplate(ctx, &agent); err != nil || !ok {
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, err
	}

	// Resolve agent configuration (merge with template if referenced).
	agentCfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, &agent)
	if err != nil {
		logReconcileFailure(logger, err, "resolve the agent config", &agent)
		return ctrl.Result{}, err
	}

	logging.DebugChanged(logger, "reconciling:"+agent.Namespace+"/"+agent.Name, "Reconciling Agent",
		agentSpecSignature(&agent), logging.Object("Agent", agent.Namespace, agent.Name))
	sysCfg := r.getSystemConfig(ctx)
	// A CA that cannot be read ends the reconcile, so that no agent loses its
	// CA or is rolled without one.
	serverCA, err := serverCAFromSource(ctx, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	sysCfg.serverCA = serverCA

	// Apply cluster-level defaults where Agent doesn't specify its own
	agentCfg.applySystemDefaults(sysCfg)

	// Attach the configuration of the Agent's Projects (repositories, contexts, skills, plugins).
	if err := applyProjects(ctx, confirmMissingReader{Client: r.Client, APIReader: r.APIReader}, &agent, &agentCfg); err != nil {
		logReconcileFailure(logger, err, "apply the projects of the agent", &agent, logging.Action("retry"), logging.NextRetry(DefaultServerReconcileInterval))
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidProjects",
			Message: err.Error(),
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidProjects", "ConfigValidation", "%s", err.Error())
		if updateErr := r.Status().Update(ctx, &agent); updateErr != nil {
			logReconcileFailure(logger, updateErr, "update the Agent status", &agent, logging.Action("degraded"), logging.Hint("the project failure may be missing from the agent status"))
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	// Fetch template if referenced for worker config rendering
	var tmpl *kubeadpv1alpha1.AgentTemplate
	if agent.Spec.TemplateRef != nil {
		tmpl = &kubeadpv1alpha1.AgentTemplate{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Spec.TemplateRef.Name, Namespace: agent.Namespace}, tmpl); err != nil {
			logReconcileFailure(logger, err, "get the AgentTemplate for the worker config", &agent, logging.Str("template", agent.Spec.TemplateRef.Name), logging.Action("degraded"), logging.Hint("the worker config is rendered without the template"))
		}
	}

	// Render worker config and validate
	renderedWorker := RenderWorkerConfig(&agent, tmpl, sysCfg.clusterConfig)
	if len(renderedWorker.Errors) > 0 {
		var errMsgs []string
		for _, e := range renderedWorker.Errors {
			errMsgs = append(errMsgs, e.Error())
		}
		errMsg := strings.Join(errMsgs, "; ")
		logReconcileFailure(logger, fmt.Errorf("%s", errMsg), "validate the worker config", &agent, logging.Action("retry"), logging.NextRetry(DefaultServerReconcileInterval), logging.Hint("fix the configuration of the agent or its template"))
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidWorkerConfig",
			Message: errMsg,
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidWorkerConfig", "ConfigValidation", "%s", errMsg)
		if err := r.Status().Update(ctx, &agent); err != nil {
			logReconcileFailure(logger, err, "update the Agent status", &agent, logging.Action("degraded"), logging.Hint("the validation failure may be missing from the agent status"))
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
		Status:  metav1.ConditionTrue,
		Reason:  "ValidWorkerConfig",
		Message: "Agent settings rendered",
	})

	// Reconcile worker config ConfigMap (<agent>-worker-config)
	if err := r.reconcileWorkerConfigMap(ctx, &agent, renderedWorker.ConfigTOML); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile worker config ConfigMap", &agent)
		return ctrl.Result{}, err
	}

	// Reconcile the hot-reloaded compaction ConfigMap (<agent>-compaction).
	// Deliberately not hashed into the Pod template (compaction never lands in
	// config.toml either) so a compaction change does not restart the Pod: the
	// agent program reads compaction.toml fresh at each use. Applies to both a
	// worker and an orchestrator Agent.
	if err := r.reconcileCompactionConfigMap(ctx, &agent, renderedWorker.CompactionTOML); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile compaction ConfigMap", &agent)
		return ctrl.Result{}, err
	}

	// Reconcile hot-reloaded project-to-bank ConfigMap (<agent>-project-banks).
	// Deliberately not hashed into the Pod template so bank changes do not restart the Pod.
	if err := r.reconcileProjectBanksConfigMap(ctx, &agent, agentCfg.projectBanks); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile project banks ConfigMap", &agent)
		return ctrl.Result{}, err
	}

	// Process Agent contexts (Text, ConfigMap, Git, Runtime)
	contextConfigMap, fileMounts, dirMounts, gitMounts, err := r.processAgentContexts(ctx, &agent, agentCfg)
	if err != nil {
		logReconcileFailure(logger, err, "process the contexts of the agent", &agent, logging.Action("retry"), logging.NextRetry(DefaultServerReconcileInterval))
		// Show the reason on the Agent: the controller log is not where a user looks, and a rejected
		// configuration (for example two Secrets for one Git host) does not get better by retrying fast.
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidContexts",
			Message: err.Error(),
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidContexts", "ConfigValidation", "%s", err.Error())
		if updateErr := r.Status().Update(ctx, &agent); updateErr != nil {
			logReconcileFailure(logger, updateErr, "update the Agent status", &agent, logging.Action("degraded"), logging.Hint("the context failure may be missing from the agent status"))
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	// Verify the referenced Team exists before creating any shared Secret or Deployment.
	if agent.Spec.TeamRef == nil || agent.Spec.TeamRef.Name == "" {
		agent.Status.Ready = false
		setAgentCondition(&agent, AgentConditionTeamValid, metav1.ConditionFalse, TeamReasonNoTeam,
			"spec.teamRef.name is required")
		if updateErr := r.Status().Update(ctx, &agent); updateErr != nil && !apierrors.IsConflict(updateErr) {
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
	}
	var referencedTeam kubeadpv1alpha1.Team
	if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: agent.Spec.TeamRef.Name}, &referencedTeam); err != nil {
		if apierrors.IsNotFound(err) {
			agent.Status.Ready = false
			setAgentCondition(&agent, AgentConditionTeamValid, metav1.ConditionFalse, "TeamNotFound",
				fmt.Sprintf("referenced Team %q not found in namespace %q", agent.Spec.TeamRef.Name, agent.Namespace))
			r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "TeamNotFound", "TeamValidation",
				"referenced Team %q not found", agent.Spec.TeamRef.Name)
			if updateErr := r.Status().Update(ctx, &agent); updateErr != nil && !apierrors.IsConflict(updateErr) {
				return ctrl.Result{}, updateErr
			}
			return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
		}
		return ctrl.Result{}, err
	}

	// Upgrade safety guard: refuse to roll/start an Agent whose spec.engine is
	// unset when the engine it now resolves to differs from the engine previously
	// recorded in status.engine (e.g. after worker.defaultEngine was dropped).
	if changed, msg := engineChangedGuard(&agent, tmpl, sysCfg.clusterConfig); changed {
		logger.Info("Refusing to change Agent engine implicitly", "agent", agent.Name, "message", msg)
		setAgentCondition(&agent, AgentConditionEngineValid, metav1.ConditionFalse, "EngineChanged", msg)
		if err := r.Status().Update(ctx, &agent); err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionEngineValid)

	// Reconcile kubeadp auth Secret (<agent>-kubeadp)
	if err := r.reconcileKubeadpSecret(ctx, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile kubeadp secret", &agent)
		return ctrl.Result{}, err
	}

	// Reconcile context ConfigMap if there are any contexts to store
	if err := r.reconcileContextConfigMap(ctx, &agent, contextConfigMap); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile context ConfigMap", &agent)
		return ctrl.Result{}, err
	}

	// Reconcile the per-Agent operator server CA ConfigMap (created when the
	// operator serves HTTPS, removed when it does not).
	if err := r.reconcileServerCAConfigMap(ctx, &agent, sysCfg.serverCA); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile server CA ConfigMap", &agent)
		return ctrl.Result{}, err
	}

	// Handle standby lifecycle (auto-suspend/auto-resume).
	// If spec.suspend was patched, return early — the patch triggers a new reconcile.
	patched, err := r.reconcileStandby(ctx, &agent)
	if err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile standby", &agent)
		return ctrl.Result{}, err
	}
	if patched {
		return ctrl.Result{}, nil
	}

	// Ensure the operator-managed per-Agent ServiceAccount.
	if err := reconcileOwnedServiceAccount(ctx, r.Client, r.Scheme, &agent, agentCfg.serviceAccountName); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile Agent ServiceAccount", &agent)
		return ctrl.Result{}, err
	}

	// Upgrade cleanup: remove any RBAC bindings/roles left over from a prior
	// release's Agent spec.access (identified strictly by owner labels) and
	// drop the access finalizer once nothing is left.
	if err := r.reconcileAgentAccessCleanup(ctx, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to clean up legacy Agent access", &agent)
		return ctrl.Result{}, err
	}

	// Upgrade migration: if an existing Agent lost its removed spec.role and has
	// no spec.hosts, template hosts, or status.hosts yet, preserve the role from
	// its running Deployment's KUBEADP_ROLE env var once.
	if migratedHosts, legacyRole, migErr := r.migrateHostsFromDeployment(ctx, &agent, tmpl); migErr != nil {
		logReconcileFailure(logger, migErr, "read the Deployment to take over the hosts", &agent)
		return ctrl.Result{}, migErr
	} else if len(migratedHosts) > 0 {
		patch := client.MergeFrom(agent.DeepCopy())
		agent.Spec.Hosts = migratedHosts
		if err := r.Patch(ctx, &agent, patch); err != nil {
			logReconcileFailure(logger, err, "store the hosts taken over from the Deployment", &agent)
			return ctrl.Result{}, err
		}
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeNormal, "HostsMigrated", "Upgrade",
			"Migrated removed spec.role=%s from existing Deployment to spec.hosts=%v", legacyRole, migratedHosts)
		// The patch replaced the object in memory, and with it the merged
		// defaults: start again so that no pod is built from half a spec.
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// Resolve effective hosts (Agent wins over template; empty defaults to both
	// jobs and sessions so upgraded objects keep all workloads). Guard against
	// removing a host kind while matching workloads still exist.
	desiredHosts := resolveAgentHosts(&agent, tmpl)
	currentHosts := agent.Status.Hosts
	if len(currentHosts) == 0 {
		currentHosts = desiredHosts
	}
	if activeJobs, existingSessions, wlErr := activeWorkloadsForAgent(ctx, r.Client, &agent); wlErr != nil {
		logReconcileFailure(logger, wlErr, "list the jobs and sessions of the agent", &agent)
		return ctrl.Result{}, wlErr
	} else {
		effectiveHosts, blockedMsg := guardHostsChange(currentHosts, desiredHosts, activeJobs, existingSessions)
		agent.Status.Hosts = effectiveHosts
		if blockedMsg != "" {
			setAgentCondition(&agent, AgentConditionHostsChangeBlocked, metav1.ConditionTrue, "WorkloadsActive", blockedMsg)
		} else {
			meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionHostsChangeBlocked)
		}
	}
	if agent.Spec.Orchestrator != nil || (tmpl != nil && tmpl.Spec.Orchestrator != nil && agent.Spec.Sessions == nil) {
		setAgentCondition(&agent, AgentConditionDeprecatedOrchestrator, metav1.ConditionTrue, "DeprecatedField",
			"spec.orchestrator is deprecated; use spec.sessions instead")
	} else {
		meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionDeprecatedOrchestrator)
	}

	// Session hosting settings of the template are defaults for the Agent's own blocks.
	if tmpl != nil && HostsSessions(&agent) {
		agent.Spec.Sessions = MergeOrchestrator(agent.Spec.SessionsConfig(), tmpl.Spec.SessionsConfig())
	}

	// Reconcile persistence PVCs. The merged persistence (Agent over template,
	// field by field) from the resolved agentCfg carries the deletion policy and
	// the sizes/storage classes. An Agent that is suspended only skips the
	// *creation* of claims; the owner reference and policy of claims that already
	// exist are still corrected.
	persistence := agentCfg.persistence
	create := !agent.Spec.Suspend
	sessionPVC, err := r.reconcilePVCWithOutcome(ctx, &agent, persistence, "session", create)
	if err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile session PVC", &agent)
		return ctrl.Result{}, err
	}
	workspacePVC, err := r.reconcilePVCWithOutcome(ctx, &agent, persistence, "workspace", create)
	if err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile workspace PVC", &agent)
		return ctrl.Result{}, err
	}
	r.syncStorageExpansionCondition(&agent, sessionPVC, workspacePVC)

	annotations := map[string]string{}
	if resizeVal := r.pvcResizeAnnotationValue(ctx, &agent, sessionPVC, workspacePVC); resizeVal != "" {
		annotations[PVCResizeAnnotationKey] = resizeVal
	}
	// The compaction values are excluded from the hash on purpose: they live
	// in their own hot-reloaded ConfigMap (never in the subPath-mounted
	// config.toml, which the agent program reads once at start), so compaction
	// changes are taken over live and must not roll the Pod (see
	// workerConfigHashForPod).
	annotations[WorkerConfigHashAnnotationKey] = workerConfigHashForPod(renderedWorker.ConfigTOML)

	// The kubeadp Secret (api-token, jobset root key) is mounted into the pod, but a
	// Deployment does not roll on Secret content alone. Carrying its content hash in the
	// pod template makes the pod roll when the Secret content changes (for example after
	// a token replacement), so the new credentials are picked up without a manual rollout.
	secretHash, err := r.kubeadpSecretHash(ctx, &agent)
	if err != nil {
		logReconcileFailure(logger, err, "hash the kubeadp Secret", &agent, logging.Action("retry"))
		return ctrl.Result{}, err
	}
	if secretHash != "" {
		annotations[KubeadpSecretHashAnnotationKey] = secretHash
	}

	// repo-sync configuration (all Git contexts); a change rolls the Deployment
	// because the sidecar reads its configuration at start.
	repoSyncHash, err := r.reconcileRepoSync(ctx, &agent, agentCfg, gitMounts)
	if err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile repo-sync", &agent)
		return ctrl.Result{}, err
	}
	if repoSyncHash != "" {
		annotations[RepoSyncHashAnnotationKey] = repoSyncHash
	}

	// The set of Projects without repositories rolls the Pod: the server Pod
	// creates one empty repository per such Project on start.
	if len(agentCfg.emptyProjects) > 0 {
		annotations[EmptyProjectsHashAnnotationKey] = hashStringList(agentCfg.emptyProjects)
	}

	// Orchestrator components (supervisor config, instructions, preview Service)
	// or, for a worker Agent, the user-owned global instructions mount.
	var mutate func(*appsv1.Deployment)
	if IsOrchestrator(&agent) {
		if mutate, err = r.reconcileOrchestrator(ctx, &agent, agentCfg); err != nil {
			logReconcileFailure(logger, err, "Failed to reconcile orchestrator", &agent)
			return ctrl.Result{}, err
		}
	} else if agent.Spec.Instructions != nil && agent.Spec.Instructions.Global != nil {
		insHash, err := r.workerInstructionsHash(ctx, &agent)
		if err != nil {
			logReconcileFailure(logger, err, "hash the worker instructions", &agent, logging.Action("retry"))
			return ctrl.Result{}, err
		}
		annotations[InstructionsHashAnnotationKey] = insHash
		mutate = func(d *appsv1.Deployment) { applyWorkerInstructions(d, &agent) }
	}

	// Add context ConfigMap content hash to pod template annotations.
	// This triggers a Deployment rolling update when ConfigMap content changes
	// (e.g., skills.paths, config JSON, text context content) — changes that
	// don't affect the Deployment spec but require a Pod restart to take effect.
	if contextConfigMap != nil && len(contextConfigMap.Data) > 0 {
		annotations[ContextHashAnnotationKey] = hashConfigMapData(contextConfigMap.Data)
	}

	// Reconcile the Deployment (with context support)
	hold, err := r.reconcileDeployment(ctx, &agent, agentCfg, sysCfg, contextConfigMap, fileMounts, dirMounts, gitMounts, annotations, mutate)
	if err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile Deployment", &agent)
		orig := agent.DeepCopy()
		setStatusConditionSanitized(&agent.Status.Conditions, metav1.Condition{
			Type:               "DeploymentReady",
			Status:             metav1.ConditionFalse,
			ObservedGeneration: agent.Generation,
			Reason:             "DeploymentCreationFailed",
			Message:            err.Error(),
		})
		_ = updateStatusWithFallback(ctx, r.Client, orig, &agent, r.Recorder, nil)
		return ctrl.Result{}, err
	}
	setStatusConditionSanitized(&agent.Status.Conditions, metav1.Condition{
		Type:               "DeploymentReady",
		Status:             metav1.ConditionTrue,
		ObservedGeneration: agent.Generation,
		Reason:             "DeploymentReady",
		Message:            "Deployment reconciled",
	})

	// Reflect the pod-template update hold in the UpdatePending condition.
	// The message stays free of timestamps so the condition's LastTransitionTime
	// marks when the wait started; job counts change it only when a job starts
	// or finishes (which re-evaluates the hold anyway).
	if hold.Pending {
		message := fmt.Sprintf("An update waits for running jobs (%d) to finish, at most %s", hold.RunningJobs, hold.MaxWait)
		prev := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionUpdatePending)
		if prev == nil || prev.Status != metav1.ConditionTrue {
			r.Recorder.Eventf(&agent, nil, corev1.EventTypeNormal, "UpdateHeld", "Update", "%s", message)
		}
		setStatusConditionSanitized(&agent.Status.Conditions, metav1.Condition{
			Type:               AgentConditionUpdatePending,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: agent.Generation,
			Reason:             "JobsRunning",
			Message:            message,
		})
	} else {
		prev := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionUpdatePending)
		if prev != nil && prev.Status == metav1.ConditionTrue {
			setStatusConditionSanitized(&agent.Status.Conditions, metav1.Condition{
				Type:               AgentConditionUpdatePending,
				Status:             metav1.ConditionFalse,
				ObservedGeneration: agent.Generation,
				Reason:             "UpdateApplied",
				Message:            "The waiting update was applied",
			})
			r.Recorder.Eventf(&agent, nil, corev1.EventTypeNormal, "UpdateApplied", "Update",
				"Applied the waiting update")
		}
		// A force request only lives until the update it asked for is applied.
		if _, forced := agent.Annotations[UpdateNowAnnotationKey]; forced {
			// Patch a copy: the answer carries the stored status and would
			// overwrite the conditions set above.
			patched := agent.DeepCopy()
			delete(patched.Annotations, UpdateNowAnnotationKey)
			if err := r.Patch(ctx, patched, client.MergeFrom(&agent)); err != nil {
				return ctrl.Result{}, fmt.Errorf("remove the %s annotation: %w", UpdateNowAnnotationKey, err)
			}
			agent.Annotations = patched.Annotations
			agent.ResourceVersion = patched.ResourceVersion
		}
	}

	// Reconcile the Service
	if err := r.reconcileService(ctx, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile Service", &agent)
		return ctrl.Result{}, err
	}

	if err := r.reconcilePreviewService(ctx, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to reconcile preview Service", &agent)
		return ctrl.Result{}, err
	}

	// Update Agent status (needed before reconcileShare to have Ready status)
	if err := r.updateAgentStatus(ctx, &agent, statusBase); err != nil {
		if errors.Is(err, errStatusConflict) {
			return ctrl.Result{Requeue: true}, nil
		}
		logReconcileFailure(logger, err, "update the Agent status", &agent)
		return ctrl.Result{}, err
	}

	var workerSyncInterval time.Duration
	if !agent.Spec.Suspend {
		// Worker sync: sync info, capabilities, models, quota, projects, auth status
		var syncErr error
		workerSyncInterval, syncErr = r.syncAgentWorker(ctx, &agent)
		if syncErr != nil {
			logReconcileFailure(logger, syncErr, "Worker sync failed", &agent)
		}

		// If worker sync updated conditions or ready state, update Agent status again
		if err := r.updateAgentStatus(ctx, &agent, statusBase); err != nil {
			if errors.Is(err, errStatusConflict) {
				return ctrl.Result{Requeue: true}, nil
			}
			logReconcileFailure(logger, err, "update the Agent status after the worker sync", &agent)
			return ctrl.Result{}, err
		}
	}

	if err := cleanupLegacyAgentShareSecret(ctx, r.Client, &agent); err != nil {
		logReconcileFailure(logger, err, "Failed to clean up legacy Agent share Secret", &agent)
	}

	// Calculate optimal requeue interval.
	// Use the shortest of: default interval, standby idle timeout, worker sync interval.
	requeueAfter := DefaultServerReconcileInterval
	if workerSyncInterval > 0 && workerSyncInterval < requeueAfter {
		requeueAfter = workerSyncInterval
	}
	if agent.Spec.Standby != nil && !agent.Spec.Suspend && agent.Status.IdleSince != nil {
		remaining := time.Until(agent.Status.IdleSince.Add(agent.Spec.Standby.IdleTimeout.Duration))
		if remaining > 0 && remaining < requeueAfter {
			requeueAfter = remaining
		}
	}
	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// engineChangedGuard reports whether an Agent without spec.engine would
// silently switch from status.engine to a different engine (for example when
// worker.defaultEngine was dropped during an upgrade).
func engineChangedGuard(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate, clusterCfg *kubeadpv1alpha1.KubeadpConfig) (bool, string) {
	if agent == nil || (agent.Spec.Engine != nil && *agent.Spec.Engine != "") || agent.Status.Engine == "" {
		return false, ""
	}
	resolved := ResolveEffectiveEngine(agent, tmpl, clusterCfg)
	if resolved == agent.Status.Engine {
		return false, ""
	}
	return true, fmt.Sprintf(
		"status.engine is %q but spec.engine is unset and now resolves to %q; set spec.engine: %s to keep the existing engine (or explicitly set spec.engine: %s to switch)",
		agent.Status.Engine, resolved, agent.Status.Engine, resolved,
	)
}

// deploymentUpdateHold describes a pod-template update the controller is
// holding back while jobs run on the Agent.
type deploymentUpdateHold struct {
	// Pending is true when an update is being held back.
	Pending bool
	// RunningJobs is the number of running jobs the update waits for.
	RunningJobs int
	// MaxWait is the effective maximum wait for the held update.
	MaxWait time.Duration
}

// updateHoldStateKey is the logging state key of an Agent's held pod-template
// update.
func updateHoldStateKey(agent *kubeadpv1alpha1.Agent) string {
	return "agent-update-hold:" + agent.Namespace + "/" + agent.Name
}

// agentSpecSignature is a short digest of the Agent's spec, used to tell
// whether a reconcile of an unchanged object reads the same result twice.
func agentSpecSignature(a *kubeadpv1alpha1.Agent) string {
	b, err := json.Marshal(a.Spec)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum[:8])
}

// reconcileDeployment ensures the Deployment exists and is up-to-date.
// It returns the pending update hold (zero value when nothing is held back).
func (r *AgentReconciler) reconcileDeployment(ctx context.Context, agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sysCfg systemConfig, contextConfigMap *corev1.ConfigMap, fileMounts []fileMount, dirMounts []dirMount, gitMounts []gitMount, annotations map[string]string, mutate func(*appsv1.Deployment)) (deploymentUpdateHold, error) {
	logger := log.FromContext(ctx)

	desired := BuildServerDeployment(agent, agentCfg, sysCfg, contextConfigMap, fileMounts, dirMounts, gitMounts, annotations)
	if mutate != nil {
		mutate(desired)
	}

	// Scale to 0 replicas when suspended
	if agent.Spec.Suspend {
		replicas := int32(0)
		desired.Spec.Replicas = &replicas
	}

	// Set owner reference for garbage collection
	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return deploymentUpdateHold{}, fmt.Errorf("failed to set owner reference: %w", err)
	}

	specHash := deploymentSpecHash(desired)
	if desired.Annotations == nil {
		desired.Annotations = make(map[string]string, 1)
	}
	desired.Annotations[DeploymentSpecHashAnnotationKey] = specHash
	desired.Annotations[PodTemplateHashAnnotationKey] = podTemplateHash(&desired.Spec.Template)

	// Check if Deployment exists
	var existing appsv1.Deployment
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			// Create the Deployment
			logger.Info("Creating Deployment for Agent", "deployment", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "DeploymentCreationFailed", "CreateDeployment", "Failed to create deployment: %v", err)
				return deploymentUpdateHold{}, fmt.Errorf("failed to create Deployment: %w", err)
			}
			r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "DeploymentCreated", "CreateDeployment", "Created deployment %s", desired.Name)
			return deploymentUpdateHold{}, nil
		}
		return deploymentUpdateHold{}, fmt.Errorf("failed to get Deployment: %w", err)
	}

	// Skip the update when the controller's desired spec and replicas already
	// match what was last applied. Updating unconditionally on every reconcile
	// conflicts with the Deployment controller's status updates and triggers
	// unnecessary reconcile churn.
	if existing.Annotations[DeploymentSpecHashAnnotationKey] == specHash &&
		replicasEqual(existing.Spec.Replicas, desired.Spec.Replicas) {
		// Nothing is held back now; close an open hold so one end line marks
		// the transition back. The change was not applied: the desired state
		// already matches, so the end line says what actually happened.
		logging.State(logger, updateHoldStateKey(agent), false,
			"", "Held pod-template update no longer needed; the desired state already matches", "")
		return deploymentUpdateHold{}, nil
	}

	// Hold a pod-template update while jobs run on the Agent so the rolling
	// update does not interrupt them (see evaluateUpdateHold).
	hold, err := r.evaluateUpdateHold(ctx, agent, agentCfg, desired, &existing)
	if err != nil {
		return deploymentUpdateHold{}, err
	}
	if hold.Pending {
		logging.State(logger, updateHoldStateKey(agent), true,
			"Holding pod-template update while jobs run",
			"Applying held pod-template update",
			"the last running job finished or the maximum wait elapsed",
			logging.Str("deployment", desired.Name),
			logging.Int("runningJobs", hold.RunningJobs),
			logging.Duration("maxWait", hold.MaxWait))
		return hold, nil
	}
	logging.State(logger, updateHoldStateKey(agent), false, "", "", "")

	key := client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var current appsv1.Deployment
		if err := r.Get(ctx, key, &current); err != nil {
			return err
		}
		if current.Annotations[DeploymentSpecHashAnnotationKey] == specHash &&
			replicasEqual(current.Spec.Replicas, desired.Spec.Replicas) {
			return nil
		}
		// Preserve unmanaged pod-template annotations (e.g. kubectl.kubernetes.io/restartedAt)
		// while still updating and removing controller-managed annotations.
		desiredSpec := *desired.Spec.DeepCopy()
		desiredSpec.Template.Annotations = mergePodTemplateAnnotations(
			current.Spec.Template.Annotations,
			desiredSpec.Template.Annotations,
		)
		current.Spec = desiredSpec
		current.Labels = desired.Labels
		if current.Annotations == nil {
			current.Annotations = make(map[string]string, 1)
		}
		current.Annotations[DeploymentSpecHashAnnotationKey] = specHash
		current.Annotations[PodTemplateHashAnnotationKey] = desired.Annotations[PodTemplateHashAnnotationKey]
		return r.Update(ctx, &current)
	}); err != nil {
		return deploymentUpdateHold{}, fmt.Errorf("failed to update Deployment: %w", err)
	}

	return deploymentUpdateHold{}, nil
}

// evaluateUpdateHold decides whether a changed pod template should be applied
// now or held back while jobs run on the Agent. The hold applies to worker
// Agents only: orchestrator sessions survive pod restarts. Updates are applied
// anyway when the pods are not running (ReadyReplicas 0), when replicas change
// (suspend/resume/standby transitions), when the kubeadp.io/update-now
// annotation forces them, when maxWait is 0 or already elapsed, when the agent
// refuses the token of its Secret, and when no jobs are running.
func (r *AgentReconciler) evaluateUpdateHold(ctx context.Context, agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, desired *appsv1.Deployment, existing *appsv1.Deployment) (deploymentUpdateHold, error) {
	hold := deploymentUpdateHold{MaxWait: effectiveUpdateMaxWait(agentCfg.updatePolicy)}

	if desired.Annotations[PodTemplateHashAnnotationKey] == existing.Annotations[PodTemplateHashAnnotationKey] {
		return hold, nil
	}
	if hold.MaxWait == 0 || agent.Spec.Suspend ||
		!replicasEqual(existing.Spec.Replicas, desired.Spec.Replicas) ||
		existing.Status.ReadyReplicas == 0 {
		// Nothing to protect: apply the update immediately.
		return hold, nil
	}
	if _, forced := agent.Annotations[UpdateNowAnnotationKey]; forced {
		return hold, nil
	}

	// An agent that refuses the token cannot be read or controlled before it
	// restarts: its jobs would never be seen to finish.
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil &&
		cond.Status == metav1.ConditionFalse && cond.Reason == workerTokenRefusedReason {
		return hold, nil
	}

	runningJobs, err := r.runningJobsCount(ctx, agent)
	if err != nil {
		return deploymentUpdateHold{}, err
	}
	if runningJobs == 0 {
		return hold, nil
	}

	// The wait started when the UpdatePending condition first turned True;
	// its LastTransitionTime survives as long as the condition message is stable.
	if cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionUpdatePending); cond != nil &&
		cond.Status == metav1.ConditionTrue {
		if waited := time.Since(cond.LastTransitionTime.Time); waited >= hold.MaxWait {
			return hold, nil
		}
	}

	hold.Pending = true
	hold.RunningJobs = runningJobs
	return hold, nil
}

// effectiveUpdateMaxWait resolves the update hold duration for an Agent:
// spec.updatePolicy.maxWait when set, otherwise DefaultUpdateMaxWait.
// Zero means updates are never held.
func effectiveUpdateMaxWait(policy *kubeadpv1alpha1.UpdatePolicy) time.Duration {
	if policy == nil || policy.MaxWait == nil {
		return DefaultUpdateMaxWait
	}
	return policy.MaxWait.Duration
}

// runningJobsCount returns the number of jobs currently running on the Agent:
// the larger of the Running-phase Jobs in the namespace and the worker's own
// running count.
func (r *AgentReconciler) runningJobsCount(ctx context.Context, agent *kubeadpv1alpha1.Agent) (int, error) {
	jobList := &kubeadpv1alpha1.JobList{}
	if err := r.List(ctx, jobList,
		client.InNamespace(agent.Namespace),
		client.MatchingLabels{AgentLabelKey: agent.Name},
	); err != nil {
		return 0, fmt.Errorf("failed to list jobs for agent %q: %w", agent.Name, err)
	}
	count := 0
	for i := range jobList.Items {
		if jobList.Items[i].Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
			count++
		}
	}
	if agent.Status.Worker != nil && agent.Status.Worker.Capacity != nil &&
		int(agent.Status.Worker.Capacity.Running) > count {
		count = int(agent.Status.Worker.Capacity.Running)
	}
	return count, nil
}

// PodTemplateHashAnnotationKey records the hash of the pod template the
// controller last applied. The stored template itself cannot be compared: the
// API server fills in defaults.
const PodTemplateHashAnnotationKey = "kubeadp.io/pod-template-hash"

func podTemplateHash(t *corev1.PodTemplateSpec) string {
	b, _ := json.Marshal(t)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// DeploymentSpecHashAnnotationKey records the hash of the controller's desired
// Deployment spec and labels on the Deployment metadata so unchanged reconciles
// skip redundant Update calls.
const DeploymentSpecHashAnnotationKey = "kubeadp.io/deployment-spec-hash"

func deploymentSpecHash(d *appsv1.Deployment) string {
	payload := struct {
		Labels map[string]string     `json:"labels,omitempty"`
		Spec   appsv1.DeploymentSpec `json:"spec"`
	}{
		Labels: d.Labels,
		Spec:   d.Spec,
	}
	b, _ := json.Marshal(payload)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func replicasEqual(a, b *int32) bool {
	av := int32(1)
	if a != nil {
		av = *a
	}
	bv := int32(1)
	if b != nil {
		bv = *b
	}
	return av == bv
}

// preservedPodTemplateAnnotations lists pod-template annotations owned by
// external tools (e.g. kubectl rollout restart) that must survive reconcile
// when not explicitly set by the controller.
var preservedPodTemplateAnnotations = []string{
	"kubectl.kubernetes.io/restartedAt",
}

// mergePodTemplateAnnotations preserves external-tool annotations from existing
// when desired does not set them; all other annotations follow desired.
func mergePodTemplateAnnotations(existing, desired map[string]string) map[string]string {
	var merged map[string]string
	for k, v := range desired {
		if merged == nil {
			merged = make(map[string]string, len(desired))
		}
		merged[k] = v
	}
	for _, k := range preservedPodTemplateAnnotations {
		if _, set := merged[k]; set {
			continue
		}
		if v, ok := existing[k]; ok {
			if merged == nil {
				merged = make(map[string]string, 1)
			}
			merged[k] = v
		}
	}
	return merged
}

// reconcileService ensures the Service exists and is up-to-date.
func (r *AgentReconciler) reconcileService(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	logger := log.FromContext(ctx)

	desired := BuildServerService(agent)

	// Set owner reference for garbage collection
	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference: %w", err)
	}

	// Check if Service exists
	var existing corev1.Service
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			// Create the Service
			logger.Info("Creating Service for Agent", "service", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create Service: %w", err)
			}
			r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "ServiceCreated", "CreateService", "Created service %s", desired.Name)
			return nil
		}
		return fmt.Errorf("failed to get Service: %w", err)
	}

	// Update the Service if needed
	// Preserve ClusterIP as it's immutable
	desired.Spec.ClusterIP = existing.Spec.ClusterIP
	if equality.Semantic.DeepDerivative(desired.Spec, existing.Spec) && equality.Semantic.DeepEqual(desired.Labels, existing.Labels) {
		return nil
	}
	existing.Spec = desired.Spec
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update Service: %w", err)
	}

	return nil
}

// updateAgentStatus updates the Agent's status with deployment information.
// Health is determined by Deployment readiness (liveness/readiness probes on the Deployment
// already check the server's /session/status endpoint).
// base is the status as stored at the start of the reconcile; when the recomputed
// status equals it the write is skipped, so an unchanged reconcile writes nothing.
func (r *AgentReconciler) updateAgentStatus(ctx context.Context, agent *kubeadpv1alpha1.Agent, base *kubeadpv1alpha1.AgentStatus) error {
	deploymentName := ServerDeploymentName(agent.Name)
	sysCfg := r.getSystemConfig(ctx)
	agent.Status.DeploymentName = deploymentName
	agent.Status.ServiceName = ServerServiceName(agent.Name)
	agent.Status.URL = ServerURL(agent.Name, agent.Namespace, GetServerPort(agent), sysCfg.clusterDomain)
	var tmpl *kubeadpv1alpha1.AgentTemplate
	if agent.Spec.TemplateRef != nil {
		t := &kubeadpv1alpha1.AgentTemplate{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Spec.TemplateRef.Name, Namespace: agent.Namespace}, t); err == nil {
			tmpl = t
		}
	}
	if len(agent.Status.Hosts) == 0 {
		agent.Status.Hosts = resolveAgentHosts(agent, tmpl)
	}
	agent.Status.Engine = ResolveEffectiveEngine(agent, tmpl, sysCfg.clusterConfig)

	// Report compaction fields the Agent's engine does not support. The merged
	// compaction mirrors the engine's actual surface; when every set field is
	// supported the condition is removed, so a stale warning never lingers.
	{
		merged := mergeCompaction(agent.Spec.Compaction, func() *kubeadpv1alpha1.CompactionConfig {
			if tmpl != nil {
				return tmpl.Spec.Compaction
			}
			return nil
		}(), func() *kubeadpv1alpha1.CompactionConfig {
			if sysCfg.clusterConfig != nil && sysCfg.clusterConfig.Spec.AgentDefaults != nil {
				return sysCfg.clusterConfig.Spec.AgentDefaults.Compaction
			}
			return nil
		}())
		if unsupported := compactionUnsupportedFields(string(agent.Status.Engine), merged); len(unsupported) > 0 {
			setAgentCondition(agent, AgentConditionCompactionPartlySupported, metav1.ConditionTrue,
				"CompactionPartlySupported",
				fmt.Sprintf("The %s engine does not support the compaction fields: %s", agent.Status.Engine, strings.Join(unsupported, ", ")))
		} else {
			meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionCompactionPartlySupported)
		}
	}

	// Refresh the peer-group team status (informational only, never blocks).
	if _, err := r.reconcileTeamStatus(ctx, agent); err != nil {
		logReconcileFailure(log.FromContext(ctx), err, "Failed to reconcile team status", agent)
	}

	// Capture previous state for event emission
	wasSuspended := agent.Status.Suspended
	wasReady := agent.Status.Ready

	// status.Suspended mirrors spec.suspend
	if agent.Spec.Suspend {
		agent.Status.Suspended = true
		agent.Status.Ready = false

		if IsOrchestrator(agent) {
			r.reconcileOrchestratorComponentStatus(ctx, agent, false)
		}

		// Determine suspend reason
		reason := "UserRequested"
		message := "Agent is suspended"
		if agent.Spec.Standby != nil {
			reason = "Standby"
			message = fmt.Sprintf("Agent is suspended (standby configured with %s idle timeout)", agent.Spec.Standby.IdleTimeout.Duration)
		}
		setAgentCondition(agent, AgentConditionSuspended, metav1.ConditionTrue, reason, message)
		setAgentCondition(agent, AgentConditionReady, metav1.ConditionFalse, "Suspended", message)
		setAgentCondition(agent, AgentConditionServerReady, metav1.ConditionFalse, "Suspended", message)
		// Without a pod nothing answers: the last reading says nothing now.
		for _, condition := range []string{AgentConditionServerHealthy, kubeadpv1alpha1.ConditionTypeWorkerReachable} {
			setAgentCondition(agent, condition, metav1.ConditionUnknown, "Suspended", message)
		}
	} else {
		agent.Status.Suspended = false
		setAgentCondition(agent, AgentConditionSuspended, metav1.ConditionFalse, "Active", "Agent is active")

		var deployment appsv1.Deployment
		err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: deploymentName}, &deployment)
		if err != nil {
			if !apierrors.IsNotFound(err) {
				return fmt.Errorf("failed to get Deployment: %w", err)
			}
			agent.Status.Ready = false
			setAgentCondition(agent, AgentConditionReady, metav1.ConditionFalse, "DeploymentNotFound", "Agent deployment not found")
			setAgentCondition(agent, AgentConditionServerHealthy, metav1.ConditionFalse, "DeploymentNotFound", "Agent deployment not found")
			if IsOrchestrator(agent) {
				r.reconcileOrchestratorComponentStatus(ctx, agent, false)
			}
		} else {
			deploymentReady := deploymentRolledOut(&deployment)
			// Gate Agent readiness on deployment ready AND worker readiness if worker status is present
			workerReady := true
			if agent.Status.Worker != nil {
				workerReady = agent.Status.Worker.Ready
			}
			agent.Status.Ready = deploymentReady && workerReady

			if IsOrchestrator(agent) {
				r.reconcileOrchestratorComponentStatus(ctx, agent, deploymentReady)
			}

			// Observe the server pod for out-of-memory kills of the main
			// container: each distinct kill is recorded on the Agent status
			// (count, last time) and warned once.
			oom := r.observeServerOOM(ctx, agent)

			// The Ready condition follows status.ready. A current init
			// container failure (context-init, url-fetch, plugin-init,
			// repo-sync clone) overrides it with reason InitFailed and its
			// termination message, so the administrator sees the cause
			// without reading the pod.
			serverPod := r.currentServerPod(ctx, agent)
			var initFail initFailureObservation
			if serverPod != nil {
				initFail = observeInitContainerFailure(serverPod)
			}
			if initFail.ContainerName != "" {
				reportInitFailure(ctx, agent, initFail)
			} else {
				status, reason, message := readyConditionFor(agent.Status.Ready, deploymentReady, workerReady, podStartProblem(serverPod))
				setAgentCondition(agent, AgentConditionReady, status, reason, message)
			}

			if deploymentReady {
				if oom.Active {
					setAgentCondition(agent, AgentConditionServerHealthy, metav1.ConditionFalse, "OOMKilled",
						"The server container was killed by the kernel out-of-memory killer and restarts automatically")
				} else {
					setAgentCondition(agent, AgentConditionServerHealthy, metav1.ConditionTrue, "DeploymentHealthy", "Agent deployment is ready")
				}
			} else {
				setAgentCondition(agent, AgentConditionServerHealthy, metav1.ConditionFalse, "DeploymentNotReady", "Agent deployment is not ready (starting or rolling out)")
			}
		}

		// Set ServerReady condition
		if agent.Status.Ready {
			setAgentCondition(agent, AgentConditionServerReady, metav1.ConditionTrue, "DeploymentReady", "Agent deployment is ready and worker is responding")
		} else {
			setAgentCondition(agent, AgentConditionServerReady, metav1.ConditionFalse, "DeploymentNotReady", "Agent deployment is not ready or worker is not responding")
		}
	}

	// Emit events for state transitions
	if !wasSuspended && agent.Status.Suspended {
		// Distinguish user-initiated suspend from standby auto-suspend by
		// checking the condition reason we just set above.
		cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionSuspended)
		if cond != nil && cond.Reason == "Standby" {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "StandbySuspended", "Suspend",
				"Agent auto-suspended after idle timeout (%s)", agent.Spec.Standby.IdleTimeout.Duration)
		} else {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "UserSuspended", "Suspend", "Agent suspended by user")
		}
	} else if wasSuspended && !agent.Status.Suspended {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "Resumed", "Resume", "Agent resumed")
	}
	if !wasReady && agent.Status.Ready {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "Ready", "Ready", "Agent deployment is ready and accepting jobs")
	} else if wasReady && !agent.Status.Ready && !agent.Status.Suspended {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "NotReady", "Ready", "Agent deployment is no longer ready")
	}

	// Update observed generation
	agent.Status.ObservedGeneration = agent.Generation

	// A reconcile that changed nothing writes no status: the recomputed status
	// equals the stored one (the worker sync's timestamp changes on the sync
	// cadence, so a reachable worker still advances staleness as usual).
	if base != nil && equality.Semantic.DeepEqual(base, &agent.Status) {
		return nil
	}

	// Update the status
	if err := r.Status().Update(ctx, agent); err != nil {
		if apierrors.IsConflict(err) {
			return errStatusConflict
		}
		return fmt.Errorf("failed to update Agent status: %w", err)
	}

	// The base now tracks what was stored, so a second call in the same
	// reconcile that recomputes the same status skips its write instead of
	// comparing against the stale pre-write snapshot.
	if base != nil {
		logAgentStateChanges(log.FromContext(ctx), base, agent)
		*base = *agent.Status.DeepCopy()
	}

	return nil
}

// deploymentRolledOut reports whether a Deployment has fully rolled out its current spec, as
// `kubectl rollout status` does: the controller has seen the latest generation, every replica is on the
// new spec and ready, and no replica of an older spec is left. A Deployment that still serves from an old
// pod while a new one starts (or before the change is even observed) is NOT ready: work submitted to
// that pod can be lost when it is replaced, since worker state lives in the pod unless persistence is on.
func deploymentRolledOut(d *appsv1.Deployment) bool {
	if d.Status.ObservedGeneration < d.Generation {
		return false
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	if want == 0 {
		return false
	}
	return d.Status.UpdatedReplicas >= want &&
		d.Status.Replicas == d.Status.UpdatedReplicas &&
		d.Status.ReadyReplicas >= want &&
		d.Status.AvailableReplicas >= want
}

// processAgentContexts resolves Agent-level contexts into a ConfigMap, file mounts, dir mounts, and git mounts.
// This is similar to JobReconciler.processAllContexts but only handles Agent.contexts (no Job description).
func (r *AgentReconciler) processAgentContexts(ctx context.Context, agent *kubeadpv1alpha1.Agent, cfg agentConfig) (*corev1.ConfigMap, []fileMount, []dirMount, []gitMount, error) {
	logger := log.FromContext(ctx)
	if len(cfg.contexts) == 0 && len(cfg.skills) == 0 && len(cfg.plugins) == 0 && configIsEmpty(cfg.config) {
		return nil, nil, nil, nil, nil
	}

	var resolved []resolvedContext
	var dirMounts []dirMount
	var gitMounts []gitMount
	configMapData := make(map[string]string)
	var fileMounts []fileMount

	// Resolve all context items
	if len(cfg.contexts) > 0 {
		ctxResolved, ctxDirMounts, ctxGitMounts, err := processContextItems(r.Client, ctx, cfg.contexts, agent.Namespace, cfg.workspaceDir)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("failed to resolve Agent contexts: %w", err)
		}
		resolved = append(resolved, ctxResolved...)
		dirMounts = append(dirMounts, ctxDirMounts...)
		gitMounts = append(gitMounts, ctxGitMounts...)
	}

	// Build ConfigMap data from resolved contexts
	if len(resolved) > 0 {
		ctxData, ctxFileMounts := buildContextConfigMapData(resolved, cfg.workspaceDir)
		for k, v := range ctxData {
			configMapData[k] = v
		}
		fileMounts = append(fileMounts, ctxFileMounts...)
	}

	// Process skills/plugins and inject config (skills.paths + plugins + user config → opencode.json)
	skillGitMounts, fileMounts, err := processSkillsPluginsAndInjectConfig(cfg.skills, cfg.plugins, cfg.config, configMapData, fileMounts)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	gitMounts = append(gitMounts, skillGitMounts...)

	// Log the resolved git contexts at debug, once when the set changes.
	if len(gitMounts) > 0 {
		names := make([]string, 0, len(gitMounts))
		for _, gm := range gitMounts {
			names = append(names, gm.contextName+"="+gm.repository+"@"+gm.ref)
		}
		sort.Strings(names)
		logging.DebugChanged(logger, "git-contexts:"+agent.Namespace+"/"+agent.Name, "Resolved git context for Agent",
			strings.Join(names, ","), logging.Int("count", len(gitMounts)))
	}

	// Validate mount path conflicts
	if err := validateMountPathConflicts(fileMounts, dirMounts, gitMounts); err != nil {
		return nil, nil, nil, nil, err
	}
	if err := validateRepoSync(cfg.workspaceDir, gitMounts); err != nil {
		return nil, nil, nil, nil, err
	}

	// Build ConfigMap
	var contextConfigMap *corev1.ConfigMap
	if len(configMapData) > 0 {
		contextConfigMap = BuildServerContextConfigMap(agent, configMapData)
	}

	return contextConfigMap, fileMounts, dirMounts, gitMounts, nil
}

// reconcileWorkerConfigMap ensures the worker config ConfigMap exists and is up-to-date.
func (r *AgentReconciler) reconcileWorkerConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, configTOML []byte) error {
	logger := log.FromContext(ctx)
	desired := BuildServerWorkerConfigMap(agent, configTOML)

	// Set owner reference for garbage collection
	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on worker config ConfigMap: %w", err)
	}

	var existing corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Creating worker config ConfigMap for Agent", "configmap", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create worker config ConfigMap: %w", err)
			}
			return nil
		}
		return fmt.Errorf("failed to get worker config ConfigMap: %w", err)
	}

	if equality.Semantic.DeepEqual(desired.Data, existing.Data) && equality.Semantic.DeepEqual(desired.Labels, existing.Labels) {
		return nil
	}
	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update worker config ConfigMap: %w", err)
	}

	return nil
}

// reconcileProjectBanksConfigMap ensures the hot-reloaded project-to-bank
// ConfigMap (<agent>-project-banks) exists and matches the Agent's Projects.
// Updating this ConfigMap does not trigger a Pod restart.
func (r *AgentReconciler) reconcileProjectBanksConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, banks map[string]string) error {
	logger := log.FromContext(ctx)
	desired := BuildServerProjectBanksConfigMap(agent, banks)

	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on project banks ConfigMap: %w", err)
	}

	var existing corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Creating project banks ConfigMap for Agent", "configmap", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create project banks ConfigMap: %w", err)
			}
			return nil
		}
		return fmt.Errorf("failed to get project banks ConfigMap: %w", err)
	}

	if existing.Data[ProjectBanksFileName] == desired.Data[ProjectBanksFileName] {
		return nil
	}
	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update project banks ConfigMap: %w", err)
	}
	return nil
}

// reconcileCompactionConfigMap ensures the hot-reloaded compaction ConfigMap
// (<agent>-compaction) exists and matches the Agent, its template and
// cluster-agent-defaults. Updating this ConfigMap does not trigger a Pod
// restart: the agent program reads compaction.toml fresh at each use.
func (r *AgentReconciler) reconcileCompactionConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, compactionTOML []byte) error {
	logger := log.FromContext(ctx)
	desired := BuildServerCompactionConfigMap(agent, compactionTOML)

	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on compaction ConfigMap: %w", err)
	}

	var existing corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Creating compaction ConfigMap for Agent", "configmap", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create compaction ConfigMap: %w", err)
			}
			return nil
		}
		return fmt.Errorf("failed to get compaction ConfigMap: %w", err)
	}

	if existing.Data[CompactionFileName] == desired.Data[CompactionFileName] {
		return nil
	}
	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update compaction ConfigMap: %w", err)
	}
	return nil
}

// reconcileContextConfigMap ensures the context ConfigMap exists and is up-to-date.
func (r *AgentReconciler) reconcileContextConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, desired *corev1.ConfigMap) error {
	logger := log.FromContext(ctx)
	configMapName := ServerContextConfigMapName(agent.Name)

	if desired == nil {
		// No contexts — clean up existing ConfigMap if present
		var existing corev1.ConfigMap
		if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: configMapName}, &existing); err == nil {
			logger.Info("Cleaning up stale context ConfigMap", "configmap", configMapName)
			if err := r.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("failed to delete context ConfigMap: %w", err)
			}
		}
		return nil
	}

	// Set owner reference for garbage collection
	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on context ConfigMap: %w", err)
	}

	// Check if ConfigMap exists
	var existing corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Creating context ConfigMap for Agent", "configmap", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create context ConfigMap: %w", err)
			}
			return nil
		}
		return fmt.Errorf("failed to get context ConfigMap: %w", err)
	}

	// Update ConfigMap data
	if equality.Semantic.DeepEqual(desired.Data, existing.Data) && equality.Semantic.DeepEqual(desired.Labels, existing.Labels) {
		return nil
	}
	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update context ConfigMap: %w", err)
	}

	return nil
}

// reconcileServerCAConfigMap ensures the per-Agent operator server CA ConfigMap
// matches the operator's current server CA. When the operator serves HTTPS the
// ConfigMap holds the certificate (never a private key); when it does not the
// ConfigMap is removed.
func (r *AgentReconciler) reconcileServerCAConfigMap(ctx context.Context, agent *kubeadpv1alpha1.Agent, caPEM []byte) error {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerCAConfigMapName(agent.Name),
			Namespace: agent.Namespace,
		},
	}
	if len(caPEM) == 0 {
		// TLS not configured: remove any leftover CA ConfigMap so disabling TLS
		// cleans up after itself. It is owned by the Agent, so it disappears with
		// the Agent anyway; deleting here also covers TLS being turned off.
		if err := r.deleteIfExists(ctx, cm); err != nil {
			return fmt.Errorf("failed to delete server CA ConfigMap: %w", err)
		}
		return nil
	}
	return r.upsertConfigMap(ctx, agent, BuildServerCAConfigMap(agent, caPEM))
}

// finalizeAgent tears an Agent down in order: its access bindings go first, then
// the server pod, so that running Jobs see their worker disappear, and only when
// no pod is left is the Agent released and the rest garbage collected.
func (r *AgentReconciler) finalizeAgent(ctx context.Context, agent *kubeadpv1alpha1.Agent) (ctrl.Result, error) {
	if err := r.reconcileAgentAccessCleanup(ctx, agent); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !controllerutil.ContainsFinalizer(agent, AgentFinalizer) {
		return ctrl.Result{}, nil
	}
	if err := r.endServerPod(ctx, agent); err != nil {
		return ctrl.Result{}, fmt.Errorf("end the server pod: %w", err)
	}

	persistence, err := r.mergedPersistence(ctx, agent)
	if err != nil {
		return ctrl.Result{}, err
	}
	retained, err := r.retainExistingClaims(ctx, agent, persistence)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Terminating pods count: the worker runs until its pod is gone.
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels(getServerLabels(agent.Name))); err != nil {
		return ctrl.Result{}, err
	}
	if len(pods.Items) > 0 {
		if r.now().Before(agent.DeletionTimestamp.Add(agentDeletionTimeout)) {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
		r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "AgentDeletionDeadline", "Deletion",
			"The pod %s did not end in time; the agent is deleted anyway", pods.Items[0].Name)
	}
	controllerutil.RemoveFinalizer(agent, AgentFinalizer)
	if err := r.Update(ctx, agent); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if len(retained) > 0 {
		r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "VolumesRetained", "Persistence",
			"The volumes %s are kept after the deletion", strings.Join(retained, ", "))
	}
	return ctrl.Result{}, nil
}

// mergedPersistence returns the persistence configuration for an Agent that is
// being deleted, merged over its template. When its template is already gone (both
// deleted together, or the whole namespace) the claims stay as the last reconcile
// left them, which has applied the policy: the Agent must not wait for a template
// that never returns.
func (r *AgentReconciler) mergedPersistence(ctx context.Context, agent *kubeadpv1alpha1.Agent) (*kubeadpv1alpha1.PersistenceConfig, error) {
	persistence := agent.Spec.Persistence
	if agent.Spec.TemplateRef != nil {
		var tmpl kubeadpv1alpha1.AgentTemplate
		err := r.Get(ctx, types.NamespacedName{Name: agent.Spec.TemplateRef.Name, Namespace: agent.Namespace}, &tmpl)
		if client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf("resolve AgentTemplate %q: %w", agent.Spec.TemplateRef.Name, err)
		}
		if err == nil {
			persistence = mergePersistence(persistence, tmpl.Spec.Persistence)
		}
	}
	return persistence, nil
}

// endServerPod ends the Agent's server Deployment during deletion, which stops the
// worker pod. Ending the pod first ensures running Jobs observe their worker disappear
// (and converge through the Job state machine) before the remaining owned resources are
// garbage collected after the finalizer is released. A missing Deployment is not an
// error; there may be nothing to stop (e.g. a suspended or never-started Agent).
func (r *AgentReconciler) endServerPod(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	var dep appsv1.Deployment
	err := r.Get(ctx, types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}, &dep)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !metav1.IsControlledBy(&dep, agent) {
		// Not our Deployment; leave it alone.
		return nil
	}
	if err := r.Delete(ctx, &dep); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// DeletionPolicyOf returns the effective deletion policy of a (merged) persistence
// config, defaulting to Delete when the config is nil or does not set one. The default
// is applied here, in code, and never by a CRD default, so a Retain set on an
// AgentTemplate is never masked by an API-server-injected Delete.
func DeletionPolicyOf(p *kubeadpv1alpha1.PersistenceConfig) kubeadpv1alpha1.DeletionPolicy {
	if p != nil && p.DeletionPolicy != "" {
		return p.DeletionPolicy
	}
	return kubeadpv1alpha1.DeletionPolicyDelete
}

// VolumeDeletionPolicyOf returns the effective deletion policy for one volume
// ("session" or "workspace") of a (merged) persistence config: the volume's own
// policy, falling back to the deprecated top-level DeletionPolicy, then Delete.
func VolumeDeletionPolicyOf(p *kubeadpv1alpha1.PersistenceConfig, label string) kubeadpv1alpha1.DeletionPolicy {
	if vol := persistenceVol(p, label); vol.DeletionPolicy != "" {
		return vol.DeletionPolicy
	}
	return DeletionPolicyOf(p)
}

// retainExistingClaims applies the per-volume Retain policy to the Agent's existing
// claims during deletion: for each volume whose effective policy is Retain, it
// removes the Agent as controller owner from the claim that still carries it, so the
// claim survives the deletion with its data. It returns the names of all claims that
// stay. Only claims carrying this Agent's labels are touched.
func (r *AgentReconciler) retainExistingClaims(ctx context.Context, agent *kubeadpv1alpha1.Agent, persistence *kubeadpv1alpha1.PersistenceConfig) ([]string, error) {
	var retained []string
	vols := []struct {
		label string
		name  string
	}{
		{"session", ServerSessionPVCName(agent.Name)},
		{"workspace", ServerWorkspacePVCName(agent.Name)},
	}
	for _, v := range vols {
		if VolumeDeletionPolicyOf(persistence, v.label) != kubeadpv1alpha1.DeletionPolicyRetain {
			continue
		}
		var existing corev1.PersistentVolumeClaim
		err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: v.name}, &existing)
		if err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return retained, fmt.Errorf("failed to get PVC %s during deletion: %w", v.name, err)
		}
		if !labelsMatchAgent(&existing, agent.Name) {
			continue
		}
		changed := false
		for i := range existing.OwnerReferences {
			if existing.OwnerReferences[i].UID == agent.UID {
				existing.OwnerReferences = append(existing.OwnerReferences[:i], existing.OwnerReferences[i+1:]...)
				changed = true
				break
			}
		}
		if changed {
			if err := r.Update(ctx, &existing); err != nil {
				return retained, fmt.Errorf("failed to remove owner from PVC %s during deletion: %w", v.name, err)
			}
		}
		retained = append(retained, v.name)
	}
	return retained, nil
}

// pvcVolumeOutcome reports the size-expansion state of one Agent PVC.
type pvcVolumeOutcome struct {
	label         string
	claimName     string
	resizePending bool
	resizeKey     string
	resizing      bool
	blocked       bool
	reason        string
	message       string
}

// reconcilePVC ensures a PVC exists when persistence is configured for the given
// volume type, repairs its owner reference to match the deletion policy, and
// expands the claim when the wanted size is larger and the StorageClass allows
// volume expansion.
//
// It takes the *merged* persistence config (Agent over AgentTemplate, field by field)
// so that sizes, storage classes and the deletion policy come from one resolved value.
// The deletion policy decides the owner of the claims:
//   - Delete (default): the desired PVC carries the Agent as its controller owner
//     (for garbage collection on Agent deletion), and any matching existing claim of
//     this Agent that is missing that owner reference is repaired to carry it.
//   - Retain: the claims carry no owner reference; an existing matching claim of this
//     Agent that was owner-managed has its owner reference removed so it survives the
//     Agent with the data intact.
//
// Only claims carrying this Agent's labels are ever touched. When create is false
// (a suspended Agent) the owner reference and policy of claims that already exist are
// still corrected, but no new claim is created. A missing template or an error
// resolving the policy never changes an owner reference (the caller resolves it first).
func (r *AgentReconciler) reconcilePVC(ctx context.Context, agent *kubeadpv1alpha1.Agent, persistence *kubeadpv1alpha1.PersistenceConfig, label string, create bool) error {
	_, err := r.reconcilePVCWithOutcome(ctx, agent, persistence, label, create)
	return err
}

func (r *AgentReconciler) reconcilePVCWithOutcome(ctx context.Context, agent *kubeadpv1alpha1.Agent, persistence *kubeadpv1alpha1.PersistenceConfig, label string, create bool) (pvcVolumeOutcome, error) {
	logger := log.FromContext(ctx)
	outcome := pvcVolumeOutcome{label: label}

	policy := VolumeDeletionPolicyOf(persistence, label)

	var desired *corev1.PersistentVolumeClaim
	var err error
	switch label {
	case "session":
		desired, err = buildServerPVCFrom(agent, persistenceVol(persistence, "session"), ServerSessionPVCName(agent.Name), DefaultSessionPVCSize, "session")
	case "workspace":
		desired, err = buildServerPVCFrom(agent, persistenceVol(persistence, "workspace"), ServerWorkspacePVCName(agent.Name), DefaultWorkspacePVCSize, "workspace")
	default:
		return outcome, fmt.Errorf("unknown PVC label %q", label)
	}
	if err != nil {
		return outcome, fmt.Errorf("failed to build %s PVC: %w", label, err)
	}
	outcome.claimName = desired.Name

	var existing corev1.PersistentVolumeClaim
	err = r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			r.clearPVCRefusal(client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name})
			if !create {
				// Suspended Agent: do not create new claims.
				return outcome, nil
			}
			switch policy {
			case kubeadpv1alpha1.DeletionPolicyRetain:
				logger.Info("Creating PVC for Agent without owner reference (retain policy)", "pvc", desired.Name, "type", label)
				if err := r.Create(ctx, desired); err != nil {
					return outcome, fmt.Errorf("failed to create %s PVC: %w", label, err)
				}
			default:
				// Set owner reference for garbage collection
				if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
					return outcome, fmt.Errorf("failed to set owner reference on %s PVC: %w", label, err)
				}
				logger.Info("Creating PVC for Agent", "pvc", desired.Name, "type", label)
				if err := r.Create(ctx, desired); err != nil {
					return outcome, fmt.Errorf("failed to create %s PVC: %w", label, err)
				}
			}
			return outcome, nil
		}
		return outcome, fmt.Errorf("failed to get %s PVC: %w", label, err)
	}

	// PVC already exists. Repair the owner reference to match the deletion policy,
	// but only for claims that carry this Agent's labels.
	if !labelsMatchAgent(&existing, agent.Name) {
		return outcome, nil
	}

	if policy == kubeadpv1alpha1.DeletionPolicyRetain {
		if err := controllerutil.RemoveOwnerReference(agent, &existing, r.Scheme); err == nil {
			logger.Info("Removing owner reference from retained PVC", "pvc", existing.Name, "type", label)
			if err := r.Update(ctx, &existing); err != nil {
				return outcome, fmt.Errorf("failed to update %s PVC owner reference: %w", label, err)
			}
		}
	} else if !controllerutil.HasControllerReference(&existing) {
		// Delete policy: ensure the Agent is the controller owner.
		if err := controllerutil.SetControllerReference(agent, &existing, r.Scheme); err != nil {
			return outcome, fmt.Errorf("failed to set owner reference on existing %s PVC: %w", label, err)
		}
		logger.Info("Repairing owner reference on existing PVC", "pvc", existing.Name, "type", label)
		if err := r.Update(ctx, &existing); err != nil {
			return outcome, fmt.Errorf("failed to update %s PVC owner reference: %w", label, err)
		}
	}

	return r.reconcilePVCSize(ctx, agent, &existing, desired, label)
}

// isExpansionRefusalError reports whether an error from reading a StorageClass
// or patching a PVC is a refusal or configuration error that should be surfaced
// on the StorageExpansion condition instead of failing the Agent reconcile.
// Transient errors that say nothing about the claim (timeouts, conflicts,
// connection failures) return false so they remain retryable reconcile errors.
func isExpansionRefusalError(err error) bool {
	return apierrors.IsForbidden(err) ||
		apierrors.IsInvalid(err) ||
		apierrors.IsBadRequest(err) ||
		apierrors.IsMethodNotSupported(err) ||
		apierrors.IsUnauthorized(err)
}

// reconcilePVCSize compares the claim's requested storage size and capacity with
// the desired size. When the desired size is larger, the claim is Bound, and its
// StorageClass allows volume expansion, it patches only
// spec.resources.requests.storage. In every other mismatch case (or when the API
// server refuses the expansion or reading the StorageClass) it leaves the claim
// unchanged and returns a blocked outcome naming the claim, current size, wanted
// size, class, and remedy.
func (r *AgentReconciler) reconcilePVCSize(ctx context.Context, agent *kubeadpv1alpha1.Agent, existing, desired *corev1.PersistentVolumeClaim, label string) (pvcVolumeOutcome, error) {
	logger := log.FromContext(ctx)
	outcome := pvcVolumeOutcome{label: label, claimName: existing.Name}

	specVolName := label
	if label == "session" {
		specVolName = "sessions"
	}

	wantedQty := desired.Spec.Resources.Requests[corev1.ResourceStorage]
	currentQty := existing.Spec.Resources.Requests[corev1.ResourceStorage]
	capacityQty, hasCapacity := existing.Status.Capacity[corev1.ResourceStorage]
	capacitySmaller := hasCapacity && capacityQty.Value() > 0 && capacityQty.Cmp(currentQty) < 0

	scName := ""
	if existing.Spec.StorageClassName != nil {
		scName = *existing.Spec.StorageClassName
	}
	scDisplay := scName
	if scDisplay == "" {
		scDisplay = "<unset>"
	}

	// Report resize progress on the claim: FileSystemResizePending takes
	// precedence, followed by the driver's Resizing condition or capacity
	// still being smaller than the request.
	for _, cond := range existing.Status.Conditions {
		if cond.Type == corev1.PersistentVolumeClaimFileSystemResizePending && cond.Status == corev1.ConditionTrue {
			outcome.resizePending = true
			outcome.resizeKey = fmt.Sprintf("%s=%s", existing.Name, currentQty.String())
			outcome.reason = "FileSystemResizePending"
			outcome.message = fmt.Sprintf("claim %s filesystem resize to %s is pending (class %s); restarting the Agent pod completes it", existing.Name, currentQty.String(), scDisplay)
		}
		if cond.Type == corev1.PersistentVolumeClaimResizing && cond.Status == corev1.ConditionTrue && !outcome.resizePending {
			outcome.resizing = true
			outcome.reason = "Resizing"
			if hasCapacity && capacityQty.Value() > 0 {
				outcome.message = fmt.Sprintf("claim %s is resizing from %s to %s (class %s)", existing.Name, capacityQty.String(), currentQty.String(), scDisplay)
			} else {
				outcome.message = fmt.Sprintf("claim %s is resizing to %s (class %s)", existing.Name, currentQty.String(), scDisplay)
			}
		}
	}
	if !outcome.resizePending && !outcome.resizing && capacitySmaller {
		outcome.resizing = true
		outcome.reason = "Resizing"
		outcome.message = fmt.Sprintf("claim %s is resizing from %s to %s (class %s)", existing.Name, capacityQty.String(), currentQty.String(), scDisplay)
	}

	claimKey := types.NamespacedName{Namespace: existing.Namespace, Name: existing.Name}
	cmp := wantedQty.Cmp(currentQty)
	if cmp == 0 {
		r.clearPVCRefusal(claimKey)
		return outcome, nil
	}

	if cmp < 0 {
		r.clearPVCRefusal(claimKey)
		outcome.blocked = true
		outcome.reason = "ShrinkNotSupported"
		outcome.message = fmt.Sprintf("claim %s has size %s, larger than wanted %s (class %s); Kubernetes cannot shrink claims, so keep the current size, revert spec.persistence.%s.size to %s, or move the data to a new claim manually", existing.Name, currentQty.String(), wantedQty.String(), scDisplay, specVolName, currentQty.String())
		return outcome, nil
	}

	// cmp > 0: Kubernetes requires a claim to be Bound before expanding it.
	if existing.Status.Phase != corev1.ClaimBound {
		r.clearPVCRefusal(claimKey)
		phase := string(existing.Status.Phase)
		if phase == "" {
			phase = "Unknown"
		}
		outcome.blocked = true
		outcome.reason = "ClaimNotBound"
		outcome.message = fmt.Sprintf("claim %s (%s, wanted %s, class %s) is %s and must be Bound before it can be expanded; wait until the claim binds", existing.Name, currentQty.String(), wantedQty.String(), scDisplay, phase)
		return outcome, nil
	}

	if scName == "" {
		r.clearPVCRefusal(claimKey)
		outcome.blocked = true
		outcome.reason = "StorageClassNotFound"
		outcome.message = fmt.Sprintf("claim %s (%s, wanted %s) has no StorageClass set; move the data to a new claim on an expandable StorageClass or revert spec.persistence.%s.size to %s", existing.Name, currentQty.String(), wantedQty.String(), specVolName, currentQty.String())
		return outcome, nil
	}

	// Back off after a recent refusal for this exact claim and wanted size,
	// using per-claim state stored in the reconciler (never parsed back from
	// the combined StorageExpansion condition text).
	now := r.now()
	if ref, ok := r.getPVCRefusal(claimKey, wantedQty.String()); ok && now.Sub(ref.attemptedAt) < pvcExpansionRetryInterval {
		outcome.blocked = true
		outcome.reason = "ExpansionFailed"
		outcome.message = ref.message
		return outcome, nil
	}

	// Read StorageClass directly via APIReader (not the informer cache) so the
	// controller only needs the get verb on storageclasses and never blocks on
	// an unsynced list/watch cache.
	scReader := r.APIReader
	if scReader == nil {
		scReader = r.Client
	}
	var sc storagev1.StorageClass
	if err := scReader.Get(ctx, types.NamespacedName{Name: scName}, &sc); err != nil {
		if apierrors.IsNotFound(err) {
			r.clearPVCRefusal(claimKey)
			outcome.blocked = true
			outcome.reason = "StorageClassNotFound"
			outcome.message = fmt.Sprintf("claim %s (%s, wanted %s) uses missing StorageClass %s; restore the StorageClass, move the data to a new claim on an expandable StorageClass, or revert spec.persistence.%s.size to %s", existing.Name, currentQty.String(), wantedQty.String(), scName, specVolName, currentQty.String())
			return outcome, nil
		}
		if isExpansionRefusalError(err) {
			msg := fmt.Sprintf("claim %s (%s, wanted %s) cannot read StorageClass %s: %v; grant get on storageclasses or revert spec.persistence.%s.size to %s", existing.Name, currentQty.String(), wantedQty.String(), scName, err, specVolName, currentQty.String())
			r.setPVCRefusal(claimKey, pvcExpansionRefusal{
				wantedSize:  wantedQty.String(),
				attemptedAt: now,
				message:     msg,
			})
			outcome.blocked = true
			outcome.reason = "ExpansionFailed"
			outcome.message = msg
			return outcome, nil
		}
		return outcome, fmt.Errorf("failed to get StorageClass %s for PVC %s: %w", scName, existing.Name, err)
	}

	if sc.AllowVolumeExpansion == nil || !*sc.AllowVolumeExpansion {
		r.clearPVCRefusal(claimKey)
		outcome.blocked = true
		outcome.reason = "ExpansionNotAllowed"
		outcome.message = fmt.Sprintf("claim %s (%s, wanted %s) uses StorageClass %s with allowVolumeExpansion disabled; move the data to a new claim manually or revert spec.persistence.%s.size to %s", existing.Name, currentQty.String(), wantedQty.String(), scName, specVolName, currentQty.String())
		return outcome, nil
	}

	patchData := []byte(fmt.Sprintf(`{"spec":{"resources":{"requests":{"storage":%q}}}}`, wantedQty.String()))
	logger.Info("Expanding PVC storage request", "pvc", existing.Name, "type", label, "from", currentQty.String(), "to", wantedQty.String(), "storageClass", scName)
	if err := r.Patch(ctx, existing, client.RawPatch(types.MergePatchType, patchData)); err != nil {
		if isExpansionRefusalError(err) {
			msg := fmt.Sprintf("claim %s expansion from %s to %s (class %s) was refused: %v; resolve the quota or policy error, move the data to a new claim manually, or revert spec.persistence.%s.size to %s", existing.Name, currentQty.String(), wantedQty.String(), scName, err, specVolName, currentQty.String())
			r.setPVCRefusal(claimKey, pvcExpansionRefusal{
				wantedSize:  wantedQty.String(),
				attemptedAt: now,
				message:     msg,
			})
			outcome.blocked = true
			outcome.reason = "ExpansionFailed"
			outcome.message = msg
			return outcome, nil
		}
		return outcome, fmt.Errorf("failed to expand %s PVC %s: %w", label, existing.Name, err)
	}
	r.clearPVCRefusal(claimKey)

	outcome.resizing = true
	if !outcome.resizePending {
		outcome.reason = "Resizing"
		outcome.message = fmt.Sprintf("claim %s is resizing from %s to %s (class %s)", existing.Name, currentQty.String(), wantedQty.String(), scName)
	}
	return outcome, nil
}

// syncStorageExpansionCondition updates the StorageExpansion condition on the
// Agent from the reconciled session and workspace PVC outcomes. The condition
// is removed once both claims match their spec sizes and no resize is pending.
func (r *AgentReconciler) syncStorageExpansionCondition(agent *kubeadpv1alpha1.Agent, outcomes ...pvcVolumeOutcome) {
	var blocked, pending, resizing []pvcVolumeOutcome
	for _, o := range outcomes {
		switch {
		case o.blocked:
			blocked = append(blocked, o)
		case o.resizePending:
			pending = append(pending, o)
		case o.resizing:
			resizing = append(resizing, o)
		}
	}

	var cond *metav1.Condition
	eventType := corev1.EventTypeNormal
	switch {
	case len(blocked) > 0:
		msgs := make([]string, 0, len(blocked))
		for _, o := range blocked {
			msgs = append(msgs, o.message)
		}
		cond = &metav1.Condition{
			Type:               AgentConditionStorageExpansion,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: agent.Generation,
			Reason:             blocked[0].reason,
			Message:            strings.Join(msgs, "; "),
		}
		eventType = corev1.EventTypeWarning
	case len(pending) > 0:
		msgs := make([]string, 0, len(pending))
		for _, o := range pending {
			msgs = append(msgs, o.message)
		}
		cond = &metav1.Condition{
			Type:               AgentConditionStorageExpansion,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: agent.Generation,
			Reason:             "FileSystemResizePending",
			Message:            strings.Join(msgs, "; "),
		}
	case len(resizing) > 0:
		msgs := make([]string, 0, len(resizing))
		for _, o := range resizing {
			msgs = append(msgs, o.message)
		}
		cond = &metav1.Condition{
			Type:               AgentConditionStorageExpansion,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: agent.Generation,
			Reason:             "Resizing",
			Message:            strings.Join(msgs, "; "),
		}
	}

	if cond == nil {
		meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionStorageExpansion)
		return
	}

	prev := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionStorageExpansion)
	// Emit one event per expansion while in progress (True/Resizing ->
	// True/FileSystemResizePending stays one event) and one event whenever a
	// blocked condition begins or changes reason/message.
	emitEvent := prev == nil || prev.Status != cond.Status ||
		(cond.Status == metav1.ConditionFalse && (prev.Reason != cond.Reason || prev.Message != cond.Message))
	setStatusConditionSanitized(&agent.Status.Conditions, *cond)
	if emitEvent && r.Recorder != nil {
		r.Recorder.Eventf(agent, nil, eventType, cond.Reason, "StorageExpansion", "%s", cond.Message)
	}
}

// pvcResizeAnnotationValue returns the pod-template annotation value used to
// restart the Agent pod when a claim reports FileSystemResizePending. When no
// claim currently needs a filesystem resize restart, the existing Deployment
// annotation is carried forward so clearing FileSystemResizePending after the
// restart does not trigger a second unnecessary rollout.
func (r *AgentReconciler) pvcResizeAnnotationValue(ctx context.Context, agent *kubeadpv1alpha1.Agent, outcomes ...pvcVolumeOutcome) string {
	var keys []string
	for _, o := range outcomes {
		if o.resizePending && o.resizeKey != "" {
			keys = append(keys, o.resizeKey)
		}
	}
	if len(keys) > 0 {
		return strings.Join(keys, ",")
	}
	if r.Client == nil {
		return ""
	}
	var deployment appsv1.Deployment
	if err := r.Get(ctx, types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}, &deployment); err != nil {
		return ""
	}
	return deployment.Spec.Template.Annotations[PVCResizeAnnotationKey]
}

// buildServerPVCFrom builds a PVC from a resolved (merged) VolumePersistence.
func buildServerPVCFrom(agent *kubeadpv1alpha1.Agent, vol *kubeadpv1alpha1.VolumePersistence, pvcName, defaultSize, label string) (*corev1.PersistentVolumeClaim, error) {
	size := vol.Size
	if size == "" {
		size = defaultSize
	}
	qty, err := resource.ParseQuantity(size)
	if err != nil {
		return nil, fmt.Errorf("invalid %s PVC size %q: %w", label, size, err)
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      pvcName,
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				corev1.ReadWriteOnce,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: qty,
				},
			},
		},
	}
	if vol.StorageClassName != nil {
		pvc.Spec.StorageClassName = vol.StorageClassName
	}
	return pvc, nil
}

// labelsMatchAgent reports whether a claim carries the labels of the given Agent.
func labelsMatchAgent(claim *corev1.PersistentVolumeClaim, agentName string) bool {
	if claim == nil {
		return false
	}
	return claim.Labels[AgentLabelKey] == agentName
}

// countActiveJobs counts Jobs targeting this Agent that are in Running, Queued, or Pending phase.
func (r *AgentReconciler) countActiveJobs(ctx context.Context, agentName, namespace string) (int, error) {
	jobList := &kubeadpv1alpha1.JobList{}
	if err := r.List(ctx, jobList,
		client.InNamespace(namespace),
		client.MatchingLabels{AgentLabelKey: agentName},
	); err != nil {
		return 0, fmt.Errorf("failed to list jobs for agent %q: %w", agentName, err)
	}

	count := 0
	for i := range jobList.Items {
		phase := jobList.Items[i].Status.Phase
		// A finished Job whose retry waits for the Agent needs the server too (standby resume).
		if actionQueued(&jobList.Items[i]) {
			count++
			continue
		}
		if phase == kubeadpv1alpha1.JobPhaseRunning ||
			phase == kubeadpv1alpha1.JobPhaseQueued ||
			phase == kubeadpv1alpha1.JobPhasePending ||
			phase == "" {
			count++
		}
	}
	return count, nil
}

// hasActiveConnection checks whether the Agent has a recent connection heartbeat annotation.
// Returns true if the annotation exists and is within the given staleness threshold.
func hasActiveConnection(agent *kubeadpv1alpha1.Agent, staleness time.Duration) bool {
	if agent.Annotations == nil {
		return false
	}
	val, ok := agent.Annotations[AnnotationLastConnectionActive]
	if !ok || val == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, val)
	if err != nil {
		return false
	}
	return time.Since(t) < staleness
}

// reconcileHeartbeatStaleness returns the effective staleness threshold for the Agent
// and reconciles the StandbyConfigWarning condition as a side effect.
// If idleTimeout < ConnectionHeartbeatStaleness, it degrades to idleTimeout/2 and sets
// a warning condition. Enforces a minimum floor of ConnectionHeartbeatInterval to ensure
// the heartbeat has a chance to update before staleness expires.
func reconcileHeartbeatStaleness(agent *kubeadpv1alpha1.Agent) time.Duration {
	if agent.Spec.Standby == nil {
		return ConnectionHeartbeatStaleness
	}

	staleness := ConnectionHeartbeatStaleness
	if agent.Spec.Standby.IdleTimeout.Duration < staleness {
		staleness = agent.Spec.Standby.IdleTimeout.Duration / 2
		// Enforce minimum floor: staleness must be at least the heartbeat interval,
		// otherwise the heartbeat will always be stale by the time the controller checks.
		if staleness < ConnectionHeartbeatInterval {
			staleness = ConnectionHeartbeatInterval
		}
		setAgentCondition(agent, AgentConditionStandbyConfigWarning, metav1.ConditionTrue,
			"IdleTimeoutTooShort",
			fmt.Sprintf("idleTimeout (%s) is less than connection heartbeat staleness (%s); "+
				"connection-aware detection may be degraded",
				agent.Spec.Standby.IdleTimeout.Duration, ConnectionHeartbeatStaleness))
	} else {
		// Clear warning if previously set
		meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionStandbyConfigWarning)
	}
	return staleness
}

// reconcileStandby manages the standby lifecycle (auto-suspend/auto-resume).
// When standby is configured, the controller patches spec.suspend:
//   - Sets spec.suspend=true when idle timeout expires (no active Jobs and no active connections)
//   - Sets spec.suspend=false when a new Job arrives on a suspended Agent
//
// Returns true if spec.suspend was patched (caller should return early since
// the patch triggers a new reconcile via the watch).
func (r *AgentReconciler) reconcileStandby(ctx context.Context, agent *kubeadpv1alpha1.Agent) (bool, error) {
	logger := log.FromContext(ctx)

	if agent.Spec.Standby == nil {
		// Standby not configured — clear idle tracking if leftover
		agent.Status.IdleSince = nil
		return false, nil
	}

	// Compute effective staleness threshold (may degrade if idleTimeout is too short)
	staleness := reconcileHeartbeatStaleness(agent)

	// Detect resume transition: spec says active but status still shows suspended.
	// Reset idle timer so the agent gets a full idle timeout period after resume.
	if !agent.Spec.Suspend && agent.Status.Suspended && agent.Status.IdleSince != nil {
		logger.Info("Agent just resumed, resetting idle timer", "agent", agent.Name)
		agent.Status.IdleSince = nil
	}

	activeJobs, err := r.CountActiveJobsFn(ctx, agent.Name, agent.Namespace)
	if err != nil {
		return false, err
	}

	activeSessions, err := activeSessionsCount(ctx, r.Client, agent)
	if err != nil {
		return false, err
	}

	activeConnection := hasActiveConnection(agent, staleness)

	switch {
	case activeJobs > 0 || activeSessions > 0:
		// Jobs or non-paused sessions are active — clear idle timer
		if agent.Status.IdleSince != nil {
			logger.Info("Workloads active, clearing idle timer", "agent", agent.Name, "activeJobs", activeJobs, "activeSessions", activeSessions)
			agent.Status.IdleSince = nil
		}

		// Auto-resume: if agent is suspended and jobs or active sessions are waiting, unsuspend
		if agent.Spec.Suspend {
			logger.Info("Standby auto-resume: active workloads detected, unsuspending agent", "agent", agent.Name, "activeJobs", activeJobs, "activeSessions", activeSessions)
			patch := client.MergeFrom(agent.DeepCopy())
			agent.Spec.Suspend = false
			if err := r.Patch(ctx, agent, patch); err != nil {
				return false, fmt.Errorf("failed to patch spec.suspend=false for auto-resume: %w", err)
			}
			return true, nil
		}
	case activeConnection:
		// No active jobs but active connection — defer idle timer
		if agent.Status.IdleSince != nil {
			logger.Info("Active connection detected, clearing idle timer", "agent", agent.Name)
			agent.Status.IdleSince = nil
		}
	default:
		// No active jobs and no active connection
		if agent.Status.IdleSince == nil {
			now := metav1.Now()
			agent.Status.IdleSince = &now
			logger.Info("No active jobs or connections, starting idle timer", "agent", agent.Name)
		} else if !agent.Spec.Suspend && time.Since(agent.Status.IdleSince.Time) >= agent.Spec.Standby.IdleTimeout.Duration {
			// Idle timeout expired — auto-suspend
			logger.Info("Standby auto-suspend: idle timeout expired", "agent", agent.Name, "idleTimeout", agent.Spec.Standby.IdleTimeout.Duration)
			patch := client.MergeFrom(agent.DeepCopy())
			agent.Spec.Suspend = true
			if err := r.Patch(ctx, agent, patch); err != nil {
				return false, fmt.Errorf("failed to patch spec.suspend=true for auto-suspend: %w", err)
			}
			return true, nil
		}
	}

	return false, nil
}

// agentJobChangedPredicate passes the Job events the Agent reconciler actually
// reads, and nothing else. The Agent derives only two quantities from Jobs:
// the number with a Running phase (evaluateUpdateHold) and the number that are
// active, meaning Running, Queued, Pending, unresolved, or held for a retry by
// the ActionQueued condition (countActiveJobs). A Job whose phase, Agent
// reference or action-queued condition did not change (for example a status
// write that only advances the worker mirror) does not re-enqueue the Agent;
// without the predicate every status write of every Job would reconcile its
// Agent, about every two seconds. Create, delete and generic events always
// pass: adding or removing a Job changes every count. The Agent reference is
// the AgentLabelKey label, read by findAgentForJob.
func agentJobChangedPredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return false
			}
			oldJob, oldOK := e.ObjectOld.(*kubeadpv1alpha1.Job)
			newJob, newOK := e.ObjectNew.(*kubeadpv1alpha1.Job)
			if !oldOK || !newOK {
				return false
			}
			if e.ObjectOld.GetLabels()[AgentLabelKey] != e.ObjectNew.GetLabels()[AgentLabelKey] {
				return true
			}
			if oldJob.Status.Phase != newJob.Status.Phase {
				return true
			}
			return actionQueued(oldJob) != actionQueued(newJob)
		},
	}
}

// findAgentForJob returns a reconcile request for the Agent referenced by a Job.
// This enables the agent controller to react immediately when Jobs are created
// or updated, supporting fast auto-resume via standby.
func (r *AgentReconciler) findAgentForJob(ctx context.Context, obj client.Object) []reconcile.Request {
	job, ok := obj.(*kubeadpv1alpha1.Job)
	if !ok {
		return nil
	}

	agentName := job.Labels[AgentLabelKey]
	if agentName == "" {
		return nil
	}

	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{
			Name:      agentName,
			Namespace: job.Namespace,
		},
	}}
}

// setAgentCondition sets a condition on the Agent.
func setAgentCondition(agent *kubeadpv1alpha1.Agent, conditionType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:               conditionType,
		Status:             status,
		ObservedGeneration: agent.Generation,
		Reason:             reason,
		Message:            message,
	})
}

// getSystemConfig retrieves the system configuration from KubeadpConfig.
func (r *AgentReconciler) getSystemConfig(ctx context.Context) systemConfig {
	return resolveSystemConfig(ctx, r.Client)
}

// reconcileTemplate checks the Agent against its template and records the result: the condition
// TemplateValid and the values it inherits. An Agent without a role of its own takes the one of
// the template (immutable from then on). It returns false when the Agent must stay as it is.
func (r *AgentReconciler) reconcileTemplate(ctx context.Context, agent *kubeadpv1alpha1.Agent) (bool, error) {
	var tmpl *kubeadpv1alpha1.AgentTemplate
	defaults, err := agentDefaults(ctx, r.Client)
	if err != nil {
		return false, err
	}
	if ref := agent.Spec.TemplateRef; ref != nil {
		tmpl = &kubeadpv1alpha1.AgentTemplate{}
		var problem *templateProblem
		if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: ref.Name}, tmpl); apierrors.IsNotFound(err) {
			problem = &templateProblem{"TemplateNotFound", fmt.Sprintf("template %q does not exist in the namespace %q", ref.Name, agent.Namespace)}
		} else if err != nil {
			return false, err
		} else {
			problem = checkTemplate(agent, tmpl, r.getSystemConfig(ctx).clusterConfig)
		}
		if problem != nil {
			r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, problem.Reason, "TemplateValidation", "%s", problem.Message)
			setAgentCondition(agent, AgentConditionTemplateValid, metav1.ConditionFalse, problem.Reason, problem.Message)
			return false, r.updateAgentStatus(ctx, agent, nil)
		}
	}
	if tmpl != nil {
		setAgentCondition(agent, AgentConditionTemplateValid, metav1.ConditionTrue, "Valid", fmt.Sprintf("The Agent uses template %q", tmpl.Name))
	} else {
		meta.RemoveStatusCondition(&agent.Status.Conditions, AgentConditionTemplateValid)
	}
	agent.Status.Inherited = inheritedValues(agent, tmpl, defaults)
	return true, nil
}

// LabelAgentTemplate is the label key used to track which AgentTemplate an Agent references.
const LabelAgentTemplate = "kubeadp.io/agent-template"

// reconcileTemplateLabel ensures the agent-template label is consistent with the templateRef.
// Uses Patch instead of Update to avoid unnecessary reconciliation loops.
func (r *AgentReconciler) reconcileTemplateLabel(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	if agent.Labels == nil {
		agent.Labels = make(map[string]string)
	}

	var desiredValue string
	if agent.Spec.TemplateRef != nil {
		desiredValue = agent.Spec.TemplateRef.Name
	}

	currentValue := agent.Labels[LabelAgentTemplate]
	if desiredValue == currentValue {
		return nil
	}

	patch := client.MergeFrom(agent.DeepCopy())

	if desiredValue == "" {
		delete(agent.Labels, LabelAgentTemplate)
	} else {
		agent.Labels[LabelAgentTemplate] = desiredValue
	}

	if err := r.Patch(ctx, agent, patch); err != nil {
		return fmt.Errorf("failed to patch template label: %w", err)
	}
	return nil
}

// findAllAgents enqueues every Agent, for a change of the platform configuration.
func (r *AgentReconciler) findAllAgents(ctx context.Context, _ client.Object) []reconcile.Request {
	var agents kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agents); err != nil {
		logReconcileFailureFrom(ctx, err, "list the agents for the platform configuration", nil, logging.Object("Agent", "", ""), logging.Action("degraded"), logging.Hint("agents are not re-enqueued until the next event"))
		return nil
	}
	requests := make([]reconcile.Request, 0, len(agents.Items))
	for i := range agents.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&agents.Items[i])})
	}
	return requests
}

// findAgentsForServerCA enqueues every Agent when the Secret with the CA of the
// kubeadp server changes.
func (r *AgentReconciler) findAgentsForServerCA(ctx context.Context, obj client.Object) []reconcile.Request {
	if configuredServerCASource.secretName == "" || client.ObjectKeyFromObject(obj) != configuredServerCASource.secret() {
		return nil
	}
	return r.findAllAgents(ctx, obj)
}

// findAgentsForProject enqueues the Agents a Project is attached to.
func (r *AgentReconciler) findAgentsForProject(ctx context.Context, obj client.Object) []reconcile.Request {
	var agents kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(obj.GetNamespace())); err != nil {
		logReconcileFailureFrom(ctx, err, "list the agents for the project", obj, logging.Action("degraded"), logging.Hint("agents of the project are not re-enqueued until the next event"))
		return nil
	}
	var reqs []reconcile.Request
	for i := range agents.Items {
		if agentHasProject(&agents.Items[i], obj.GetName()) {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: agents.Items[i].Namespace, Name: agents.Items[i].Name}})
		}
	}
	return reqs
}

func (r *AgentReconciler) findAgentsForTemplate(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := log.FromContext(ctx)
	tmpl, ok := obj.(*kubeadpv1alpha1.AgentTemplate)
	if !ok {
		return nil
	}

	var agentList kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agentList,
		client.InNamespace(tmpl.Namespace),
		client.MatchingLabels{LabelAgentTemplate: tmpl.Name},
	); err != nil {
		logReconcileFailure(logger, err, "list the agents for the template", tmpl, logging.Action("degraded"), logging.Hint("agents of the template are not re-enqueued until the next event"))
		return nil
	}

	requests := make([]reconcile.Request, len(agentList.Items))
	for i, agent := range agentList.Items {
		requests[i] = reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      agent.Name,
				Namespace: agent.Namespace,
			},
		}
	}
	return requests
}

// reconcileKubeadpSecret ensures the Agent's own "<agent>-kubeadp" Secret with its api-token exists
// (KubeadpSecretNameFor). It is created once and owned by the Agent; an existing Secret is never
// modified here. To rotate the api-token, delete the Secret and reconcile recreates it with a new token.
func (r *AgentReconciler) reconcileKubeadpSecret(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	logger := log.FromContext(ctx)
	secretName := KubeadpSecretNameFor(agent)

	var existing corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: secretName}, &existing)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get kubeadp Secret: %w", err)
	}

	apiToken, err := generateShareToken()
	if err != nil {
		return fmt.Errorf("failed to generate api token: %w", err)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey: []byte(apiToken),
		},
	}
	if err := controllerutil.SetControllerReference(agent, secret, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on kubeadp Secret: %w", err)
	}

	logger.Info("Creating kubeadp Secret", "secret", secretName)
	if err := r.Create(ctx, secret); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("failed to create kubeadp Secret: %w", err)
	}
	// Upgrade: an older release shared one Secret per team, "kubeadp-group-<team>"
	// (API token and jobset root key). That Secret no longer exists; the token now
	// lives only in each Agent's own "<agent>-kubeadp" Secret. Delete a leftover
	// group Secret once no Deployment of this namespace refers to it any more. It
	// is only ever removed when it carries the marker the old release set on it
	// (the peer-group label or an owner reference to a kubeadp Agent), so a user
	// Secret that happens to carry the same name is never touched. Idempotent and
	// safe if the controller restarts mid-way: a missing Secret is a no-op.
	if agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != "" {
		groupSecretName := "kubeadp-group-" + agent.Spec.TeamRef.Name
		if err := r.cleanupLeftoverGroupSecret(ctx, agent, groupSecretName); err != nil {
			return err
		}
	}
	return nil
}

// legacyPeerGroupLabel is the label the old peerGroup-based release stamped on the
// shared team Secret "kubeadp-group-<team>". Together with an owner reference to a
// kubeadp Agent it is what tells a leftover Secret apart from a user Secret that
// merely carries the same name.
const legacyPeerGroupLabel = "kubeopencode.io/peer-group"

// cleanupLeftoverGroupSecret removes the old "kubeadp-group-<team>" Secret once no
// Deployment of the namespace refers to it any more (volumes, envFrom or env
// secretKeyRef). It is only deleted when it still carries the marker the old release
// set on it (the peer-group label or an owner reference to a kubeadp Agent), so a
// user Secret with the same name is never touched. It returns early while a
// Deployment still references the Secret, when it is not ours, or when no such
// Secret exists, so it is safe to call on every reconcile and across a controller
// restart.
func (r *AgentReconciler) cleanupLeftoverGroupSecret(ctx context.Context, agent *kubeadpv1alpha1.Agent, groupSecretName string) error {
	var deployments appsv1.DeploymentList
	if err := r.List(ctx, &deployments, client.InNamespace(agent.Namespace)); err != nil {
		return fmt.Errorf("failed to list Deployments to clean leftover group Secret: %w", err)
	}
	for i := range deployments.Items {
		if deploymentReferencesSecret(&deployments.Items[i], groupSecretName) {
			return nil
		}
	}

	var existing corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: groupSecretName}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get leftover group Secret: %w", err)
	}
	if !isLegacyGroupSecret(&existing) {
		return nil
	}
	logger := log.FromContext(ctx)
	logger.Info("Deleting leftover team group Secret", "secret", groupSecretName)
	if err := r.Delete(ctx, &existing); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete leftover group Secret: %w", err)
	}
	return nil
}

// deploymentReferencesSecret reports whether the Deployment's pod template refers to
// the named Secret through a volume, an envFrom source or an env valueFrom source.
func deploymentReferencesSecret(dep *appsv1.Deployment, name string) bool {
	for _, vol := range dep.Spec.Template.Spec.Volumes {
		if vol.Secret != nil && vol.Secret.SecretName == name {
			return true
		}
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if containerReferencesSecret(&c, name) {
			return true
		}
	}
	for _, c := range dep.Spec.Template.Spec.InitContainers {
		if containerReferencesSecret(&c, name) {
			return true
		}
	}
	return false
}

// containerReferencesSecret reports whether a (init) container refers to the named
// Secret through an envFrom source or an env valueFrom source.
func containerReferencesSecret(c *corev1.Container, name string) bool {
	for _, e := range c.EnvFrom {
		if e.SecretRef != nil && e.SecretRef.Name == name {
			return true
		}
	}
	for _, e := range c.Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == name {
			return true
		}
	}
	return false
}

// isLegacyGroupSecret reports whether a Secret carries the marker the old
// peerGroup-based release set on the shared team Secret: the peer-group label or an
// owner reference to a kubeadp Agent.
func isLegacyGroupSecret(secret *corev1.Secret) bool {
	if _, ok := secret.Labels[legacyPeerGroupLabel]; ok {
		return true
	}
	for _, ref := range secret.OwnerReferences {
		if ref.APIVersion == kubeadpv1alpha1.GroupVersion.String() && ref.Kind == "Agent" {
			return true
		}
	}
	return false
}

// kubeadpSecretHash returns a fingerprint of the Agent's kubeadp Secret content (the
// api-token). It is stored on the pod template so the pod rolls whenever the Secret content
// changes (for example after a token replacement). An empty string is returned when the
// Secret does not exist yet (the caller omits the annotation in that case).
func (r *AgentReconciler) kubeadpSecretHash(ctx context.Context, agent *kubeadpv1alpha1.Agent) (string, error) {
	secret := &corev1.Secret{}
	key := client.ObjectKey{Name: KubeadpSecretNameFor(agent), Namespace: agent.Namespace}
	if err := r.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("failed to get kubeadp Secret for hash: %w", err)
	}
	h := sha256.New()
	for _, k := range []string{KubeadpAPITokenKey} {
		if v, ok := secret.Data[k]; ok {
			if _, err := h.Write(append([]byte(k+":"), v...)); err != nil {
				return "", fmt.Errorf("failed to hash kubeadp Secret: %w", err)
			}
		}
	}
	sum := h.Sum(nil)
	return fmt.Sprintf("%x", sum[:8]), nil
}

// confirmMissingReader re-checks a NotFound Get against the API server (when an
// APIReader is available) before reporting it. The informer cache can lag behind a
// Project create by a moment, which would otherwise mark the Agent InvalidProjects
// for a Project that exists.
type confirmMissingReader struct {
	client.Client
	APIReader client.Reader
}

func (r confirmMissingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := r.Client.Get(ctx, key, obj, opts...)
	if apierrors.IsNotFound(err) && r.APIReader != nil {
		if directErr := r.APIReader.Get(ctx, key, obj, opts...); directErr == nil {
			return nil
		}
	}
	return err
}

func (r confirmMissingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return r.Client.List(ctx, list, opts...)
}

// SetupWithManager sets up the controller with the Manager.
func (r *AgentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.CountActiveJobsFn == nil {
		r.CountActiveJobsFn = r.countActiveJobs
	}
	r.APIReader = mgr.GetAPIReader()
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.Agent{}, builder.WithPredicates(specOrMetaChangedPredicate())).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Watches(&kubeadpv1alpha1.AgentTemplate{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForTemplate)).
		Watches(&kubeadpv1alpha1.KubeadpConfig{}, handler.EnqueueRequestsFromMapFunc(r.findAllAgents)).
		Watches(&kubeadpv1alpha1.Project{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForProject)).
		Watches(&kubeadpv1alpha1.Job{}, handler.EnqueueRequestsFromMapFunc(r.findAgentForJob), builder.WithPredicates(agentJobChangedPredicate())).
		Watches(&kubeadpv1alpha1.AgentSession{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.(*kubeadpv1alpha1.AgentSession).Spec.AgentRef.Name}}}
		})).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.findOrchestratorsForConfigMap)).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForServerCA)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			labels := obj.GetLabels()
			if labels == nil || labels["app.kubernetes.io/component"] != "server" {
				return nil
			}
			if name := labels[AgentLabelKey]; name != "" {
				return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
			}
			return nil
		}), builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: 2,
			RateLimiter:             workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](time.Second, 30*time.Second),
		}).
		Complete(r)
}
