// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

const (
	// AgentConditionServerReady indicates whether the OpenCode server is ready.
	AgentConditionServerReady = "ServerReady"

	// AgentConditionServerHealthy indicates whether the Agent is responding to health checks.
	// Based on Deployment readiness rather than HTTP health checks.
	AgentConditionServerHealthy = "ServerHealthy"

	// AgentConditionSuspended indicates whether the Agent is intentionally suspended.
	AgentConditionSuspended = "Suspended"

	// AgentConditionStandbyConfigWarning indicates a warning about standby configuration.
	AgentConditionStandbyConfigWarning = "StandbyConfigWarning"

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

	// AnnotationRotateGroupToken, set on any Agent of a peer group to a caller-generated
	// nonce, makes the controller re-issue the shared api-token in the group Secret
	// (kubeadp-group-<group>). Each nonce is acted on exactly once: the handled value is
	// recorded on the Secret, so a reconcile that re-reads the same annotation is a no-op.
	AnnotationRotateGroupToken = "kubeadp.io/rotate-group-token"

	// AnnotationRotateGroupJobsetKey, set on an Agent of a peer group, also re-issues the
	// shared jobset root key of the group Secret. Only the literal value JobsetKeyRotationValue
	// is honoured, so the api-token can be rotated without ever touching the root key.
	AnnotationRotateGroupJobsetKey = "kubeadp.io/rotate-group-jobset-key"

	// JobsetKeyRotationValue is the only value of AnnotationRotateGroupJobsetKey that is
	// honoured. Rotating the jobset root key is disruptive (every member's A2A credentials
	// change), so it requires an explicit, fixed opt-in value once per Secret.
	JobsetKeyRotationValue = "jobset-key"

	// SecretAnnotationRotatedTokenNonce records on the group Secret the last api-token
	// rotation nonce that was acted on, so each nonce is handled exactly once.
	SecretAnnotationRotatedTokenNonce = "kubeadp.io/rotated-token-nonce"

	// SecretAnnotationRotatedJobsetKeyNonce records on the group Secret the last jobset root
	// key rotation value that was acted on (JobsetKeyRotationValue), so it is handled exactly once.
	SecretAnnotationRotatedJobsetKeyNonce = "kubeadp.io/rotated-jobset-key-nonce"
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
	// InvalidProjects — the cache can lag behind an ensureDefaultProject
	// create by a moment.
	APIReader client.Reader

	// Clock provides current time (defaults to clock.RealClock{}).
	Clock clock.PassiveClock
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
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;delete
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
		logger.Error(err, "Failed to get Agent")
		return ctrl.Result{}, err
	}

	// Manage agent-template label
	if err := r.reconcileTemplateLabel(ctx, &agent); err != nil {
		logger.Error(err, "Failed to reconcile template label")
		return ctrl.Result{}, err
	}

	// Resolve agent configuration (merge with template if referenced).
	agentCfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, &agent)
	if err != nil {
		logger.Error(err, "Failed to resolve agent config")
		return ctrl.Result{}, err
	}

	// A workspaceDir is required to build the server Deployment (it is the
	// volume mount path). Without it the Deployment is rejected with
	// "volumeMounts[]: mountPath: Required value" forever. Guard here so the
	// Agent shows a clear ConfigValid=False reason instead of looping.
	if agentCfg.workspaceDir == "" {
		logger.Info("Agent has no workspaceDir", "agent", agent.Name, "namespace", agent.Namespace)
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidWorkspaceDir",
			Message: "spec.workspaceDir is required (it must resolve to a non-empty path, either on the Agent or its AgentTemplate)",
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidWorkspaceDir", "ConfigValidation", "spec.workspaceDir is required")
		if updateErr := r.Status().Update(ctx, &agent); updateErr != nil {
			if errors.Is(updateErr, errStatusConflict) {
				return ctrl.Result{Requeue: true}, nil
			}
			logger.Error(updateErr, "Failed to update Agent status after workspaceDir validation failure")
			return ctrl.Result{}, updateErr
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	logger.Info("Reconciling Agent", "agent", agent.Name)
	sysCfg := r.getSystemConfig(ctx)

	// Apply cluster-level defaults where Agent doesn't specify its own
	agentCfg.applySystemDefaults(sysCfg)

	// Attach the configuration of the Agent's Projects (repositories, contexts, skills, plugins).
	if err := ensureDefaultProject(ctx, r.Client, &agent); err != nil {
		return ctrl.Result{}, err
	}
	if err := applyProjects(ctx, confirmMissingReader{Client: r.Client, APIReader: r.APIReader}, &agent, &agentCfg); err != nil {
		logger.Error(err, "Failed to apply Agent projects")
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidProjects",
			Message: err.Error(),
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidProjects", "ConfigValidation", "%s", err.Error())
		if updateErr := r.Status().Update(ctx, &agent); updateErr != nil {
			logger.Error(updateErr, "Failed to update Agent status after a project error")
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	// Fetch template if referenced for worker config rendering
	var tmpl *kubeadpv1alpha1.AgentTemplate
	if agent.Spec.TemplateRef != nil {
		tmpl = &kubeadpv1alpha1.AgentTemplate{}
		if err := r.Get(ctx, types.NamespacedName{Name: agent.Spec.TemplateRef.Name, Namespace: agent.Namespace}, tmpl); err != nil {
			logger.Error(err, "Failed to get AgentTemplate for worker config", "template", agent.Spec.TemplateRef.Name)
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
		logger.Error(fmt.Errorf("%s", errMsg), "Worker config validation failed")
		meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
			Status:  metav1.ConditionFalse,
			Reason:  "InvalidWorkerConfig",
			Message: errMsg,
		})
		r.Recorder.Eventf(&agent, nil, corev1.EventTypeWarning, "InvalidWorkerConfig", "ConfigValidation", errMsg)
		if err := r.Status().Update(ctx, &agent); err != nil {
			logger.Error(err, "Failed to update Agent status after config validation failure")
		}
		return ctrl.Result{RequeueAfter: DefaultServerReconcileInterval}, nil
	}

	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeConfigValid,
		Status:  metav1.ConditionTrue,
		Reason:  "ValidWorkerConfig",
		Message: "Worker configuration rendered successfully",
	})

	// Reconcile worker config ConfigMap (<agent>-worker-config)
	if err := r.reconcileWorkerConfigMap(ctx, &agent, renderedWorker.ConfigTOML); err != nil {
		logger.Error(err, "Failed to reconcile worker config ConfigMap")
		return ctrl.Result{}, err
	}

	// Process Agent contexts (Text, ConfigMap, Git, Runtime)
	contextConfigMap, fileMounts, dirMounts, gitMounts, err := r.processAgentContexts(ctx, &agent, agentCfg)
	if err != nil {
		logger.Error(err, "Failed to process Agent contexts")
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
			logger.Error(updateErr, "Failed to update Agent status after a context error")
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

	// Reconcile kubeadp auth Secret (<agent>-kubeadp)
	if err := r.reconcileKubeadpSecret(ctx, &agent); err != nil {
		logger.Error(err, "Failed to reconcile kubeadp secret")
		return ctrl.Result{}, err
	}

	// Reconcile context ConfigMap if there are any contexts to store
	if err := r.reconcileContextConfigMap(ctx, &agent, contextConfigMap); err != nil {
		logger.Error(err, "Failed to reconcile context ConfigMap")
		return ctrl.Result{}, err
	}

	// Handle standby lifecycle (auto-suspend/auto-resume).
	// If spec.suspend was patched, return early — the patch triggers a new reconcile.
	patched, err := r.reconcileStandby(ctx, &agent)
	if err != nil {
		logger.Error(err, "Failed to reconcile standby")
		return ctrl.Result{}, err
	}
	if patched {
		return ctrl.Result{}, nil
	}

	// Ensure per-Agent ServiceAccount when serviceAccountName is not explicitly set.
	if !agentCfg.explicitServiceAccount {
		agentCfg.serviceAccountName = a2a.AgentSAName(agent.Name)
		if err := reconcileOwnedServiceAccount(ctx, r.Client, r.Scheme, &agent, agentCfg.serviceAccountName); err != nil {
			logger.Error(err, "Failed to reconcile Agent ServiceAccount")
			return ctrl.Result{}, err
		}
	}

	// Orchestrator settings of the template are defaults for the Agent's own blocks.
	if tmpl != nil && IsOrchestrator(&agent) {
		agent.Spec.Orchestrator = MergeOrchestrator(agent.Spec.Orchestrator, tmpl.Spec.Orchestrator)
	}

	// Reconcile persistence PVCs if configured
	if err := r.reconcilePVC(ctx, &agent, BuildServerSessionPVC, "session"); err != nil {
		logger.Error(err, "Failed to reconcile session PVC")
		return ctrl.Result{}, err
	}
	if err := r.reconcilePVC(ctx, &agent, BuildServerWorkspacePVC, "workspace"); err != nil {
		logger.Error(err, "Failed to reconcile workspace PVC")
		return ctrl.Result{}, err
	}

	annotations := map[string]string{}
	workerConfigHash := sha256.Sum256(renderedWorker.ConfigTOML)
	annotations[WorkerConfigHashAnnotationKey] = fmt.Sprintf("%x", workerConfigHash)

	// The kubeadp Secret (api-token, jobset root key) is mounted into the pod, but a
	// Deployment does not roll on Secret content alone. Carrying its content hash in the
	// pod template makes the member pods roll when the shared group Secret is rotated, so
	// they pick up the new credentials without a manual rollout.
	secretHash, err := r.kubeadpSecretHash(ctx, &agent)
	if err != nil {
		logger.Error(err, "Failed to hash kubeadp Secret")
		return ctrl.Result{}, err
	}
	if secretHash != "" {
		annotations[KubeadpSecretHashAnnotationKey] = secretHash
	}

	// repo-sync configuration (all Git contexts); a change rolls the Deployment
	// because the sidecar reads its configuration at start.
	repoSyncHash, err := r.reconcileRepoSync(ctx, &agent, agentCfg, gitMounts)
	if err != nil {
		logger.Error(err, "Failed to reconcile repo-sync")
		return ctrl.Result{}, err
	}
	if repoSyncHash != "" {
		annotations[RepoSyncHashAnnotationKey] = repoSyncHash
	}

	// Orchestrator components (supervisor config, instructions, preview Service)
	// or, for a worker Agent, the user-owned global instructions mount.
	var mutate func(*appsv1.Deployment)
	if IsOrchestrator(&agent) {
		if mutate, err = r.reconcileOrchestrator(ctx, &agent, agentCfg); err != nil {
			logger.Error(err, "Failed to reconcile orchestrator")
			return ctrl.Result{}, err
		}
	} else if agent.Spec.Instructions != nil && agent.Spec.Instructions.Global != nil {
		insHash, err := r.workerInstructionsHash(ctx, &agent)
		if err != nil {
			logger.Error(err, "Failed to hash worker instructions")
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
	if err := r.reconcileDeployment(ctx, &agent, agentCfg, sysCfg, contextConfigMap, fileMounts, dirMounts, gitMounts, annotations, mutate); err != nil {
		logger.Error(err, "Failed to reconcile Deployment")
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

	// Reconcile the Service
	if err := r.reconcileService(ctx, &agent); err != nil {
		logger.Error(err, "Failed to reconcile Service")
		return ctrl.Result{}, err
	}

	if err := r.reconcilePreviewService(ctx, &agent); err != nil {
		logger.Error(err, "Failed to reconcile preview Service")
		return ctrl.Result{}, err
	}

	// Update Agent status (needed before reconcileShare to have Ready status)
	if err := r.updateAgentStatus(ctx, &agent); err != nil {
		if errors.Is(err, errStatusConflict) {
			return ctrl.Result{Requeue: true}, nil
		}
		logger.Error(err, "Failed to update Agent status")
		return ctrl.Result{}, err
	}

	var workerSyncInterval time.Duration
	if !agent.Spec.Suspend {
		// Worker sync: sync info, capabilities, models, quota, projects, auth status, remote-control status
		var syncErr error
		workerSyncInterval, syncErr = r.syncAgentWorker(ctx, &agent)
		if syncErr != nil {
			logger.Error(syncErr, "Worker sync failed")
		}

		// If worker sync updated conditions or ready state, update Agent status again
		if err := r.updateAgentStatus(ctx, &agent); err != nil {
			if errors.Is(err, errStatusConflict) {
				return ctrl.Result{Requeue: true}, nil
			}
			logger.Error(err, "Failed to update Agent status after worker sync")
			return ctrl.Result{}, err
		}
	}

	// Reconcile share token Secret (after status update to check Ready).
	// Capture previous share status to detect changes and avoid redundant updates.
	prevShareStatus := agent.Status.Share
	shareRequeueAfter, err := r.reconcileShare(ctx, &agent)
	if err != nil {
		logger.Error(err, "Failed to reconcile share")
		return ctrl.Result{}, err
	}

	// Re-update status only if share reconciliation actually changed it
	shareChanged := (prevShareStatus == nil) != (agent.Status.Share == nil) ||
		(prevShareStatus != nil && agent.Status.Share != nil &&
			(prevShareStatus.Active != agent.Status.Share.Active ||
				prevShareStatus.SecretName != agent.Status.Share.SecretName))
	if shareChanged {
		if err := r.Status().Update(ctx, &agent); err != nil {
			if errors.Is(err, errStatusConflict) {
				return ctrl.Result{Requeue: true}, nil
			}
			logger.Error(err, "Failed to update Agent status after share reconciliation")
			return ctrl.Result{}, err
		}
	}

	// Calculate optimal requeue interval.
	// Use the shortest of: default interval, standby idle timeout, share expiry, worker sync interval.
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
	if shareRequeueAfter > 0 && shareRequeueAfter < requeueAfter {
		requeueAfter = shareRequeueAfter
	}
	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// reconcileDeployment ensures the Deployment exists and is up-to-date.
func (r *AgentReconciler) reconcileDeployment(ctx context.Context, agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sysCfg systemConfig, contextConfigMap *corev1.ConfigMap, fileMounts []fileMount, dirMounts []dirMount, gitMounts []gitMount, annotations map[string]string, mutate func(*appsv1.Deployment)) error {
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
		return fmt.Errorf("failed to set owner reference: %w", err)
	}

	// Check if Deployment exists
	var existing appsv1.Deployment
	err := r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			// Create the Deployment
			logger.Info("Creating Deployment for Agent", "deployment", desired.Name)
			if err := r.Create(ctx, desired); err != nil {
				r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "DeploymentCreationFailed", "CreateDeployment", "Failed to create deployment: %v", err)
				return fmt.Errorf("failed to create Deployment: %w", err)
			}
			r.Recorder.Eventf(agent, nil, corev1.EventTypeNormal, "DeploymentCreated", "CreateDeployment", "Created deployment %s", desired.Name)
			return nil
		}
		return fmt.Errorf("failed to get Deployment: %w", err)
	}

	// Preserve unmanaged pod-template annotations (e.g. kubectl.kubernetes.io/restartedAt)
	// while still updating and removing controller-managed annotations.
	desired.Spec.Template.Annotations = mergePodTemplateAnnotations(
		existing.Spec.Template.Annotations,
		desired.Spec.Template.Annotations,
	)
	existing.Spec = desired.Spec
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update Deployment: %w", err)
	}

	return nil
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
func (r *AgentReconciler) updateAgentStatus(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	deploymentName := ServerDeploymentName(agent.Name)
	sysCfg := r.getSystemConfig(ctx)
	agent.Status.DeploymentName = deploymentName
	agent.Status.ServiceName = ServerServiceName(agent.Name)
	agent.Status.URL = ServerURL(agent.Name, agent.Namespace, GetServerPort(agent), sysCfg.clusterDomain)
	agent.Status.Role = agentRole(agent)
	agent.Status.HindsightBank, agent.Status.HindsightBankSource = ResolveAgentHindsightBank(ctx, r.Client, agent)

	// Refresh the peer-group team status (informational only, never blocks).
	if _, err := r.reconcileTeamStatus(ctx, agent); err != nil {
		log.FromContext(ctx).Error(err, "Failed to reconcile team status", "agent", agent.Name)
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
		setAgentCondition(agent, AgentConditionServerReady, metav1.ConditionFalse, "Suspended", message)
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

			if deploymentReady {
				setAgentCondition(agent, AgentConditionServerHealthy, metav1.ConditionTrue, "DeploymentHealthy", "Agent deployment is ready")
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

	// Update the status
	if err := r.Status().Update(ctx, agent); err != nil {
		if apierrors.IsConflict(err) {
			return errStatusConflict
		}
		return fmt.Errorf("failed to update Agent status: %w", err)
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

	// Log all resolved git contexts for debugging
	for _, gm := range gitMounts {
		logger.Info("Resolved git context for Agent",
			"context", gm.contextName,
			"repository", gm.repository,
			"ref", gm.ref,
			"depth", gm.depth,
			"mountPath", gm.mountPath,
			"syncEnabled", gm.syncEnabled,
		)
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

	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update worker config ConfigMap: %w", err)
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
	existing.Data = desired.Data
	existing.Labels = desired.Labels
	if err := r.Update(ctx, &existing); err != nil {
		return fmt.Errorf("failed to update context ConfigMap: %w", err)
	}

	return nil
}

// reconcilePVC ensures a PVC exists when the build function returns a desired PVC.
// PVCs are immutable after creation, so we only create — never update.
func (r *AgentReconciler) reconcilePVC(ctx context.Context, agent *kubeadpv1alpha1.Agent, buildFn func(*kubeadpv1alpha1.Agent) (*corev1.PersistentVolumeClaim, error), label string) error {
	logger := log.FromContext(ctx)

	desired, err := buildFn(agent)
	if err != nil {
		return fmt.Errorf("failed to build %s PVC: %w", label, err)
	}
	if desired == nil {
		// Persistence not configured for this volume type.
		// Stale PVCs are cleaned up by cleanupServerResources (on mode switch)
		// and by OwnerReference GC (on Agent deletion).
		return nil
	}

	// Set owner reference for garbage collection
	if err := controllerutil.SetControllerReference(agent, desired, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on %s PVC: %w", label, err)
	}

	// Check if PVC already exists
	var existing corev1.PersistentVolumeClaim
	err = r.Get(ctx, client.ObjectKey{Namespace: desired.Namespace, Name: desired.Name}, &existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logger.Info("Creating PVC for Agent", "pvc", desired.Name, "type", label)
			if err := r.Create(ctx, desired); err != nil {
				return fmt.Errorf("failed to create %s PVC: %w", label, err)
			}
			return nil
		}
		return fmt.Errorf("failed to get %s PVC: %w", label, err)
	}

	// PVC already exists — no update needed (PVC spec is immutable)
	return nil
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

	activeConnection := hasActiveConnection(agent, staleness)

	switch {
	case activeJobs > 0:
		// Jobs are active — clear idle timer
		if agent.Status.IdleSince != nil {
			logger.Info("Jobs active, clearing idle timer", "agent", agent.Name, "activeJobs", activeJobs)
			agent.Status.IdleSince = nil
		}

		// Auto-resume: if agent is suspended and jobs are waiting, unsuspend
		if agent.Spec.Suspend {
			logger.Info("Standby auto-resume: active jobs detected, unsuspending agent", "agent", agent.Name, "activeJobs", activeJobs)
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

// findAgentForJob returns a reconcile request for the Agent referenced by a Job.
// This enables the agent controller to react immediately when Jobs are created or updated,
// supporting fast auto-resume via standby.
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

// findAgentsForTemplate returns reconcile requests for all Agents referencing
// the given AgentTemplate. Used to re-reconcile Agents when a template changes.
// findAgentsForProject enqueues the Agents a Project is attached to.
func (r *AgentReconciler) findAgentsForProject(ctx context.Context, obj client.Object) []reconcile.Request {
	var agents kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(obj.GetNamespace())); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list Agents for project", "project", obj.GetName())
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
		logger.Error(err, "Failed to list Agents for template", "template", tmpl.Name)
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

// findAgentsForGroupSecret returns reconcile requests for every Agent of a namespace whose
// peer-group Secret is the given one. The group Secret is owned non-controller-wise by every
// member, so the stock Owns() handler (OnlyControllerOwner) never enqueues on its rotation;
// this map func makes the whole group reconcile when one member rotates the shared credentials.
func (r *AgentReconciler) findAgentsForGroupSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	secret, ok := obj.(*corev1.Secret)
	if !ok {
		return nil
	}
	var agents kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(secret.Namespace)); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list Agents for group Secret", "secret", secret.Name)
		return nil
	}
	var reqs []reconcile.Request
	for i := range agents.Items {
		a := &agents.Items[i]
		if a.Spec.TeamRef != nil && a.Spec.TeamRef.Name != "" && KubeadpSecretNameFor(a) == secret.Name {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: a.Name}})
		}
	}
	return reqs
}

// reconcileKubeadpSecret ensures the Secret with the Agent's api-token and jobset-root-key exists: its
// own "<agent>-kubeadp" Secret, or, for an Agent with a teamRef, the Secret "kubeadp-group-<team>" that all
// members of the group share (created by the first member, owned by every member so that it is deleted
// with the last one).
func (r *AgentReconciler) reconcileKubeadpSecret(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	logger := log.FromContext(ctx)
	secretName := KubeadpSecretNameFor(agent)
	grouped := agent.Spec.TeamRef != nil && agent.Spec.TeamRef.Name != ""

	var existing corev1.Secret
	err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: secretName}, &existing)
	if err == nil {
		if !grouped {
			// Secret already exists, do not overwrite keys
			return nil
		}
		// A rotation request: re-issue the shared api-token (and optionally the jobset root
		// key) when an Agent of the group carries a new nonce. Each nonce is acted on exactly
		// once — the handled value is recorded on the Secret, not in controller memory.
		if err := r.rotateGroupSecret(ctx, agent, &existing); err != nil {
			return err
		}
		// A member joins an existing group Secret: make it an owner so the Secret outlives the others.
		before := len(existing.OwnerReferences)
		if err := controllerutil.SetOwnerReference(agent, &existing, r.Scheme); err != nil {
			return fmt.Errorf("failed to add owner reference on group Secret: %w", err)
		}
		if len(existing.OwnerReferences) != before {
			if err := r.Update(ctx, &existing); err != nil {
				return fmt.Errorf("failed to update group Secret owners: %w", err)
			}
		}
		return r.deleteIfExists(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName(agent.Name), Namespace: agent.Namespace}})
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to get kubeadp Secret: %w", err)
	}

	apiToken, err := generateShareToken()
	if err != nil {
		return fmt.Errorf("failed to generate api token: %w", err)
	}
	jobsetRootKey, err := generateShareToken()
	if err != nil {
		return fmt.Errorf("failed to generate jobset root key: %w", err)
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey:      []byte(apiToken),
			KubeadpJobsetRootKeyKey: []byte(jobsetRootKey),
		},
	}
	teamName := ""
	if agent.Spec.TeamRef != nil {
		teamName = agent.Spec.TeamRef.Name
	}
	if grouped {
		secret.Labels = map[string]string{"kubeadp.io/team": teamName}
		if err := controllerutil.SetOwnerReference(agent, secret, r.Scheme); err != nil {
			return fmt.Errorf("failed to set owner reference on group Secret: %w", err)
		}
	} else if err := controllerutil.SetControllerReference(agent, secret, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference on kubeadp Secret: %w", err)
	}

	logger.Info("Creating kubeadp Secret", "secret", secretName, "team", teamName)
	if err := r.Create(ctx, secret); err != nil {
		if apierrors.IsAlreadyExists(err) {
			if !grouped {
				return nil
			}
			// Another member created the group Secret concurrently; re-fetch and attach our OwnerReference.
			var existing corev1.Secret
			if getErr := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: secretName}, &existing); getErr != nil {
				return fmt.Errorf("failed to re-fetch group Secret after conflict: %w", getErr)
			}
			before := len(existing.OwnerReferences)
			if ownerErr := controllerutil.SetOwnerReference(agent, &existing, r.Scheme); ownerErr != nil {
				return fmt.Errorf("failed to add owner reference on group Secret: %w", ownerErr)
			}
			if len(existing.OwnerReferences) != before {
				if updErr := r.Update(ctx, &existing); updErr != nil {
					return fmt.Errorf("failed to update group Secret owners: %w", updErr)
				}
			}
			return r.deleteIfExists(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName(agent.Name), Namespace: agent.Namespace}})
		}
		return fmt.Errorf("failed to create kubeadp Secret: %w", err)
	}
	if grouped {
		return r.deleteIfExists(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName(agent.Name), Namespace: agent.Namespace}})
	}
	return nil
}

// rotateGroupSecret re-issues the shared api-token (and, when requested, the jobset root key)
// of an existing group Secret when its Agent carries a rotation annotation with a nonce that
// has not been acted on yet. The handled nonce is recorded on the Secret, so each nonce is
// acted on exactly once regardless of which member reconciles or how often the controller runs.
func (r *AgentReconciler) rotateGroupSecret(ctx context.Context, agent *kubeadpv1alpha1.Agent, secret *corev1.Secret) error {
	rotateToken, wantJobsetKey := rotationRequested(agent, secret)
	if !rotateToken && !wantJobsetKey {
		return nil
	}

	rotated := false
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	if rotateToken {
		token, err := generateShareToken()
		if err != nil {
			return fmt.Errorf("failed to generate new api token: %w", err)
		}
		secret.Data[KubeadpAPITokenKey] = []byte(token)
		if secret.Annotations == nil {
			secret.Annotations = map[string]string{}
		}
		secret.Annotations[SecretAnnotationRotatedTokenNonce] = agent.Annotations[AnnotationRotateGroupToken]
		rotated = true
	}
	if wantJobsetKey {
		jobsetRootKey, err := generateShareToken()
		if err != nil {
			return fmt.Errorf("failed to generate new jobset root key: %w", err)
		}
		secret.Data[KubeadpJobsetRootKeyKey] = []byte(jobsetRootKey)
		if secret.Annotations == nil {
			secret.Annotations = map[string]string{}
		}
		secret.Annotations[SecretAnnotationRotatedJobsetKeyNonce] = JobsetKeyRotationValue
		rotated = true
	}
	if !rotated {
		return nil
	}
	if err := r.Update(ctx, secret); err != nil {
		return fmt.Errorf("failed to update group Secret after rotation: %w", err)
	}
	log.FromContext(ctx).Info("Rotated group Secret",
		"secret", secret.Name, "team", agent.Spec.TeamRef.Name,
		"token", rotateToken, "jobsetRootKey", wantJobsetKey)
	return nil
}

// rotationRequested reports whether the Agent asks to rotate the group Secret's api-token
// (a nonce annotation not yet recorded on the Secret) and/or the jobset root key (only the
// literal JobsetKeyRotationValue is honoured, once per Secret).
func rotationRequested(agent *kubeadpv1alpha1.Agent, secret *corev1.Secret) (rotateToken, rotateJobsetKey bool) {
	if nonce := agent.Annotations[AnnotationRotateGroupToken]; nonce != "" && secret.Annotations[SecretAnnotationRotatedTokenNonce] != nonce {
		rotateToken = true
	}
	if agent.Annotations[AnnotationRotateGroupJobsetKey] == JobsetKeyRotationValue && secret.Annotations[SecretAnnotationRotatedJobsetKeyNonce] != JobsetKeyRotationValue {
		rotateJobsetKey = true
	}
	return rotateToken, rotateJobsetKey
}

// kubeadpSecretHash returns a fingerprint of the Agent's kubeadp Secret content (the
// api-token and the jobset root key when present). It is stored on the pod template so the
// member pods roll whenever the Secret is rotated. An empty string is returned when the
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
	for _, k := range []string{KubeadpAPITokenKey, KubeadpJobsetRootKeyKey} {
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
// APIReader is available) before reporting it. ensureDefaultProject creates the
// default Project right before applyProjects reads it; the informer cache can
// lag behind that create, which would otherwise mark the Agent InvalidProjects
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
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForGroupSecret), builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Watches(&kubeadpv1alpha1.AgentTemplate{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForTemplate)).
		Watches(&kubeadpv1alpha1.Project{}, handler.EnqueueRequestsFromMapFunc(r.findAgentsForProject)).
		Watches(&kubeadpv1alpha1.Job{}, handler.EnqueueRequestsFromMapFunc(r.findAgentForJob)).
		Watches(&kubeadpv1alpha1.AgentSession{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.(*kubeadpv1alpha1.AgentSession).Spec.AgentRef.Name}}}
		})).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.findOrchestratorsForConfigMap)).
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
