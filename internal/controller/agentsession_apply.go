// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	// SessionConditionApplied reports whether the session config has been applied live to the daemon.
	SessionConditionApplied = "Applied"

	// SessionReasonApplied indicates the session configuration was applied live.
	SessionReasonApplied = "Applied"
	// SessionReasonAppliedPendingRestart indicates a file-defined session is waiting for pod restart to migrate.
	SessionReasonAppliedPendingRestart = "AppliedPendingRestart"
	// SessionReasonRequiresPodRoll indicates a spec change requires an orchestrator pod roll.
	SessionReasonRequiresPodRoll = "RequiresPodRoll"
	// SessionReasonApplyFailed indicates applying the session configuration to the daemon failed.
	SessionReasonApplyFailed = "ApplyFailed"
	// SessionReasonDeleteWaitingForAgent indicates the deletion of the session
	// waits for the agent to confirm the removal of its session state.
	SessionReasonDeleteWaitingForAgent = "DeleteWaitingForAgent"

	// SessionConditionRepositoryInSync reports whether the repository of the
	// session (spec.repo) is in step with the spec.
	SessionConditionRepositoryInSync = "RepositoryInSync"
	// SessionReasonRepoInSync indicates the repository is in step with spec.repo.
	SessionReasonRepoInSync = "InSync"
	// SessionReasonRepoMovedAside indicates the session-clone init container
	// moved the previous clone aside because spec.repo.url changed; the message
	// names the kept folder.
	SessionReasonRepoMovedAside = "MovedAside"
	// SessionReasonRefChangeBlocked indicates a changed spec.repo.ref was not
	// checked out because it would have lost work; the message names the reason
	// and the way out.
	SessionReasonRefChangeBlocked = "RefChangeBlocked"

	sessionMinBackoff = 5 * time.Second
	sessionMaxBackoff = 2 * time.Minute
	// sessionDeleteWaitRequeue is how often a session being deleted is checked
	// while it waits for the agent to confirm the removal.
	sessionDeleteWaitRequeue = 30 * time.Second
)

func (r *AgentSessionReconciler) ensureSessionFinalizer(ctx context.Context, session *kubeadpv1alpha1.AgentSession) error {
	if controllerutil.ContainsFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer) {
		return nil
	}
	controllerutil.AddFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer)
	return r.Update(ctx, session)
}

func (r *AgentSessionReconciler) removeSessionFinalizer(ctx context.Context, session *kubeadpv1alpha1.AgentSession) error {
	if !controllerutil.ContainsFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer) {
		return nil
	}
	controllerutil.RemoveFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer)
	return r.Update(ctx, session)
}

func (r *AgentSessionReconciler) reconcileSessionDeletion(ctx context.Context, session *kubeadpv1alpha1.AgentSession) (ctrl.Result, error) {
	// The token and per-run credentials of a deleted run are removed with the access bindings.
	clearRunAccessToken(ctx, r.Client, sessionAccessTokenRun(session))
	clearRunCreds(ctx, r.Client, sessionRunCredsRun(session))
	// Clean up all access bindings and owned roles labeled for this session
	// before removing the access finalizer.
	if controllerutil.ContainsFinalizer(session, AccessFinalizer) {
		if err := reconcileAccessCleanup(ctx, r.Client, session, session.Spec.Access); err != nil {
			return ctrl.Result{}, err
		}
		controllerutil.RemoveFinalizer(session, AccessFinalizer)
		if err := r.Update(ctx, session); err != nil {
			return ctrl.Result{}, err
		}
	}

	if !controllerutil.ContainsFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer) {
		return ctrl.Result{}, nil
	}

	var agent kubeadpv1alpha1.Agent
	err := r.Get(ctx, client.ObjectKey{Namespace: session.Namespace, Name: session.Spec.AgentRef.Name}, &agent)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		// The agent is gone; the session (owned by the agent) cannot wait for it.
		return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
	}
	// An agent that is being deleted takes its sessions with it: the daemon dies
	// with it, so nothing can keep the session alive any more.
	if !agent.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
	}
	if !AgentHasFeature(&agent, kubeadp.FeatureSessionsApply) {
		// An old daemon holds no live session state; nothing to ask for.
		return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
	}
	// The session state is confirmed removed by the daemon before the session
	// object may go. While the worker is explicitly reported unreachable the
	// request would only hang until its timeout, so the wait starts without it.
	if meta.IsStatusConditionFalse(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable) {
		return r.reportSessionDeleteWaiting(ctx, session)
	}
	workerClient, clientErr := buildWorkerClientForAgent(ctx, r.Client, &agent)
	if clientErr == nil {
		if delErr := workerClient.DeleteSession(ctx, session.Name); delErr == nil || kubeadp.IsNotFound(delErr) {
			return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
		}
	}
	return r.reportSessionDeleteWaiting(ctx, session)
}

// reconcileSessionAccess reconciles the session's own access bindings, prunes
// revoked entries, manages the access finalizer, and reports state in status.access.
func (r *AgentSessionReconciler) reconcileSessionAccess(ctx context.Context, session *kubeadpv1alpha1.AgentSession) error {
	hasFinalizer := controllerutil.ContainsFinalizer(session, AccessFinalizer)
	if !accessEnabled(session.Spec.Access) && !hasFinalizer && !hasExistingAccessStatus(session.Status.Access) {
		return nil
	}
	needsFinalizer := accessSpecNeedsFinalizer(session.Spec.Access, session.Namespace)
	// Add the finalizer before mutating status, because r.Update refreshes the
	// object from the API server and would otherwise wipe in-memory status.
	if needsFinalizer && !hasFinalizer {
		controllerutil.AddFinalizer(session, AccessFinalizer)
		if err := r.Update(ctx, session); err != nil {
			return err
		}
		hasFinalizer = true
	}
	status, err := reconcileAccess(ctx, r.Client, r.Scheme, r.AccessConfig, session, session.Spec.Access, a2a.SessionSAName(session.Name))
	if err != nil {
		return err
	}
	if !needsFinalizer && hasFinalizer {
		controllerutil.RemoveFinalizer(session, AccessFinalizer)
		if err := r.Update(ctx, session); err != nil {
			return err
		}
	}
	session.Status.Access = status
	setStatusConditionSanitized(&session.Status.Conditions, AccessGrantedCondition(status, session.Generation))
	return nil
}

func (r *AgentSessionReconciler) reconcileSessionLiveApply(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	workerClient *kubeadp.Client,
	workspaceDir string,
	storedPhase *string,
) (*kubeadp.Session, ctrl.Result, bool, error) {
	if err := r.ensureSessionFinalizer(ctx, session); err != nil {
		return nil, ctrl.Result{}, true, err
	}

	hindsightResolved, err := ResolveSessionHindsight(ctx, r.Client, agent, session)
	if err != nil {
		return nil, ctrl.Result{}, true, err
	}
	if session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseRunning && session.Status.HindsightBank != "" {
		hindsightResolved.Bank = session.Status.HindsightBank
	}
	desiredHash := SessionConfigHashWithHindsight(agent, session, workspaceDir, hindsightResolved)

	// A change to spec.repo or spec.instructions requires the orchestrator pod to
	// roll (the clone init container / the instructions volume), so it can never be
	// applied live. Detect it against the spec the pod last rolled with and surface
	// a clear status until the roll has happened, instead of the "up to date" fast
	// path below (which would hide the pending roll because ConfigHash ignores both).
	if change, changed := classifyPendingSessionRoll(session); change.RequiresPodRoll {
		rolled, res, err := r.waitForSessionPodRoll(ctx, session, agent, changed, storedPhase)
		if err != nil {
			return nil, res, true, err
		}
		if !rolled {
			return nil, res, true, nil
		}
		// Rolled: fall through to the live apply below.
	}

	wSession, getErr := workerClient.SessionGet(ctx, session.Name)
	if getErr != nil && !kubeadp.IsNotFound(getErr) {
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionApplied,
			Status:             metav1.ConditionFalse,
			Reason:             SessionReasonApplyFailed,
			Message:            getErr.Error(),
			ObservedGeneration: session.Generation,
		})
		if err := r.writeStatus(ctx, session, storedPhase); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, nil
	}

	contexts, _, err := r.sessionContexts(ctx, session, agent, workspaceDir)
	if err != nil {
		sessionRunCredsRun(session).setCondition(metav1.ConditionFalse, runCredsReasonSettingsInvalid, err.Error())
		logReconcileFailureFrom(ctx, err, "resolve the contexts of the session", session, logging.Action("retry"), logging.NextRetry(accessTokenRetryBackoff))
		if err := r.writeStatus(ctx, session, storedPhase); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		return nil, ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, true, nil
	}
	applied := appliedSessionRecord(desiredHash, contexts, agentBootID(agent))
	needsApply := kubeadp.IsNotFound(getErr) || wSession == nil || session.Annotations[appliedSessionAnnotation] != applied+wSession.ConfigHash
	if !needsApply {
		if wSession.Source != "" {
			session.Status.Source = wSession.Source
		}
		// The ConfigHash ignores spec.repo and spec.instructions, so a roll for
		// them just completed with no hash change: record the rolled spec now,
		// otherwise the pending-roll detection would re-trigger on every reconcile.
		session.Status.LastAppliedRepo, session.Status.LastAppliedInstructions = encodeSessionRollSpec(session.Spec.Repo, session.Spec.Instructions)
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionApplied,
			Status:             metav1.ConditionTrue,
			Reason:             SessionReasonApplied,
			Message:            "Session configuration is up to date on the agent",
			ObservedGeneration: session.Generation,
		})
		return wSession, ctrl.Result{}, false, nil
	}

	if session.Spec.Repo != nil {
		hasClone, err := r.orchestratorPodRepoRolled(ctx, agent, session)
		if err != nil {
			return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, err
		}
		if !hasClone {
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonRequiresPodRoll,
				Message:            "Waiting for the agent pod to roll with the session-clone init container",
				ObservedGeneration: session.Generation,
			})
			if err := r.writeStatus(ctx, session, storedPhase); err != nil {
				return nil, ctrl.Result{}, true, err
			}
			return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, nil
		}
	}

	applyBody, tokenErr := r.sessionApplyBody(ctx, session, agent, contexts, workspaceDir, hindsightResolved)
	if tokenErr != nil {
		logReconcileFailureFrom(ctx, tokenErr, "request the access token of the session", session, logging.Action("retry"), logging.NextRetry(accessTokenRetryBackoff))
		if err := r.writeStatus(ctx, session, storedPhase); err != nil {
			return nil, ctrl.Result{}, true, err
		}
		return nil, ctrl.Result{RequeueAfter: accessTokenRetryBackoff}, true, nil
	}
	res, applyErr := workerClient.ApplySession(ctx, session.Name, applyBody)
	if applyErr != nil {
		switch {
		case kubeadp.IsSessionDefinedInFile(applyErr):
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonAppliedPendingRestart,
				Message:            "Waiting for the agent pod restart to remove the file-defined session before live apply",
				ObservedGeneration: session.Generation,
			})
			if err := r.writeStatus(ctx, session, storedPhase); err != nil {
				return nil, ctrl.Result{}, true, err
			}
			return nil, ctrl.Result{RequeueAfter: 10 * time.Second}, true, nil
		case kubeadp.IsInvalidConfig(applyErr):
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionConfigValid,
				Status:             metav1.ConditionFalse,
				Reason:             "InvalidConfig",
				Message:            applyErr.Error(),
				ObservedGeneration: session.Generation,
			})
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonApplyFailed,
				Message:            applyErr.Error(),
				ObservedGeneration: session.Generation,
			})
			if err := r.writeStatus(ctx, session, storedPhase); err != nil {
				return nil, ctrl.Result{}, true, err
			}
			return nil, ctrl.Result{}, true, nil
		default:
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonApplyFailed,
				Message:            fmt.Sprintf("Failed to apply session: %v", applyErr),
				ObservedGeneration: session.Generation,
			})
			if err := r.writeStatus(ctx, session, storedPhase); err != nil {
				return nil, ctrl.Result{}, true, err
			}
			return nil, ctrl.Result{RequeueAfter: sessionApplyBackoff(session)}, true, nil
		}
	}

	now := metav1.Now()
	if err := r.recordAppliedSession(ctx, session, applied+res.ConfigHash); err != nil {
		// Without the record the next reconcile applies the same configuration
		// again, which the agent answers without touching the session.
		log.FromContext(ctx).V(1).Info("recording the applied session failed", "error", err)
	}
	session.Status.AppliedAt = &now
	session.Status.Source = "api"
	session.Status.LastAppliedRepo, session.Status.LastAppliedInstructions = encodeSessionRollSpec(session.Spec.Repo, session.Spec.Instructions)
	// Stored on AgentSession.status.effective only after the daemon confirms apply.
	if applyBody.effectiveStatus != nil {
		session.Status.Effective = applyBody.effectiveStatus
	}
	if applyBody.AccessToken != nil {
		// The apply carried a fresh token; without its record the next
		// reconcile delivers a new one. The caller persists the condition.
		run := sessionAccessTokenRun(session)
		withAccess := accessEnabled(session.Spec.Access) &&
			firstRefusedAccessReason(session.Status.Access) == "" &&
			accessAllGranted(session.Status.Access)
		run.setIssued(withAccess)
		if err := run.record(ctx, r.Client, applyBody.AccessToken, withAccess, agentBootID(agent)); err != nil {
			log.FromContext(ctx).V(1).Info("recording the access token annotations failed", "error", err)
		}
	}
	if applyBody.Credentials != nil {
		run := sessionRunCredsRun(session)
		run.setCondition(metav1.ConditionTrue, runCredsReasonDelivered, "Per-run credentials were delivered")
		if err := run.record(ctx, r.Client, applyBody.credsHash, agentBootID(agent)); err != nil {
			log.FromContext(ctx).V(1).Info("recording the per-run credential annotations failed", "error", err)
		}
	}
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type:               SessionConditionApplied,
		Status:             metav1.ConditionTrue,
		Reason:             SessionReasonApplied,
		Message:            "Session configuration applied live to the agent",
		ObservedGeneration: session.Generation,
	})
	return &res.Session, ctrl.Result{}, false, nil
}

// appliedSessionAnnotation records what the agent last accepted: the
// configuration and the contexts the operator sent, the start of the agent that
// received them and the hash the agent reports for them. The agent hashes the
// configuration with its own defaults, so its hash never equals the operator's
// and only a change of it says something.
const appliedSessionAnnotation = "kubeadp.io/applied-session"

// appliedSessionRecord is the part of the record known before the apply; the
// hash of the agent follows it.
func appliedSessionRecord(configHash string, contexts any, bootID string) string {
	raw, _ := json.Marshal(contexts)
	return fmt.Sprintf("%x/%s/", sha256.Sum256(append([]byte(configHash+"\x00"), raw...)), bootID)
}

func (r *AgentSessionReconciler) recordAppliedSession(ctx context.Context, session *kubeadpv1alpha1.AgentSession, record string) error {
	if session.Annotations[appliedSessionAnnotation] == record {
		return nil
	}
	updated := session.DeepCopy()
	metav1.SetMetaDataAnnotation(&updated.ObjectMeta, appliedSessionAnnotation, record)
	if err := r.Patch(ctx, updated, client.MergeFrom(session)); err != nil {
		return err
	}
	session.Annotations = updated.Annotations
	session.ResourceVersion = updated.ResourceVersion
	return nil
}

func sessionApplyBackoff(session *kubeadpv1alpha1.AgentSession) time.Duration {
	cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied)
	if cond == nil || cond.Status == metav1.ConditionTrue {
		return sessionMinBackoff
	}
	elapsed := time.Since(cond.LastTransitionTime.Time)
	if elapsed <= 0 {
		return sessionMinBackoff
	}
	d := sessionMinBackoff
	for d < sessionMaxBackoff && d < elapsed {
		d *= 2
	}
	if d > sessionMaxBackoff {
		return sessionMaxBackoff
	}
	return d
}

// orchestratorPodHasCloneInit reports whether at least one non-terminating
// pod for agent has the named session-clone init container.
func (r *AgentSessionReconciler) orchestratorPodHasCloneInit(ctx context.Context, agent *kubeadpv1alpha1.Agent, initName string) (bool, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels{
		"kubeadp.io/agent": agent.Name,
	}); err != nil {
		return false, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil {
			continue
		}
		for _, ic := range pod.Spec.InitContainers {
			if ic.Name == initName {
				return true, nil
			}
		}
	}
	return false, nil
}

// classifyPendingSessionRoll reports whether spec.repo or spec.instructions
// changed relative to what the orchestrator pod last rolled with (recorded in
// status), and names the changed dimension. A session that has never been
// applied live (no recorded spec) never counts as a pending roll: the current
// spec is what the pod rolled with in the first place.
func classifyPendingSessionRoll(session *kubeadpv1alpha1.AgentSession) (SessionChangeClass, []string) {
	prev := session.DeepCopy()
	prevRepo, prevInstructions := decodeSessionRollSpec(session.Status.LastAppliedRepo, session.Status.LastAppliedInstructions)
	if prevRepo == nil && prevInstructions == nil {
		return SessionChangeClass{Live: true}, nil
	}
	prev.Spec.Repo = prevRepo
	prev.Spec.Instructions = prevInstructions
	change := ClassifySessionChange(prev, session)
	var changed []string
	if change.RequiresPodRoll {
		if !reflect.DeepEqual(prev.Spec.Repo, session.Spec.Repo) {
			changed = append(changed, "repo")
		}
		if !reflect.DeepEqual(prev.Spec.Instructions, session.Spec.Instructions) {
			changed = append(changed, "instructions")
		}
	}
	return change, changed
}

// waitForSessionPodRoll surfaces the RequiresPodRoll state until the orchestrator
// pod has actually rolled with the session's updated build inputs (its clone init
// container for a repo change, the instructions volume hash for an instructions
// change). It returns rolled=true (with an empty result) once the roll is observed,
// letting the caller proceed to the live apply; rolled=false means the pending-roll
// condition was surfaced and the session should be requeued.
func (r *AgentSessionReconciler) waitForSessionPodRoll(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	changed []string,
	storedPhase *string,
) (bool, ctrl.Result, error) {
	rolled := true
	for _, what := range changed {
		switch what {
		case "repo":
			ok, err := r.orchestratorPodRepoRolled(ctx, agent, session)
			if err != nil {
				return false, ctrl.Result{RequeueAfter: sessionMinBackoff}, err
			}
			if !ok {
				rolled = false
			}
		case "instructions":
			ok, err := r.orchestratorRolledForInstructions(ctx, session, agent)
			if err != nil {
				return false, ctrl.Result{RequeueAfter: sessionMinBackoff}, err
			}
			if !ok {
				rolled = false
			}
		}
	}
	if !rolled {
		message := "Waiting for orchestrator pod to roll before live apply: session " +
			strings.Join(changed, " and ") + " changed"
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionApplied,
			Status:             metav1.ConditionFalse,
			Reason:             SessionReasonRequiresPodRoll,
			Message:            message,
			ObservedGeneration: session.Generation,
		})
		if err := r.writeStatus(ctx, session, storedPhase); err != nil {
			return false, ctrl.Result{}, err
		}
		return false, ctrl.Result{RequeueAfter: sessionMinBackoff}, nil
	}
	return true, ctrl.Result{}, nil
}

// orchestratorPodRepoRolled reports whether the orchestrator Deployment pod
// template has rolled so that the session repo is built now as the spec requires:
// a session that selects a repo must have a session-clone init container whose
// inputs (REPO_URL/REPO_REF and the credentials secret) match spec.repo, while a
// session that dropped its repo must have no such clone init container at all.
// The Deployment pod template (not the running pods) is checked so the signal is
// deterministic mid-rollout and consistent with how the instructions change is
// detected (the template's instructions-hash annotation).
func (r *AgentSessionReconciler) orchestratorPodRepoRolled(ctx context.Context, agent *kubeadpv1alpha1.Agent, session *kubeadpv1alpha1.AgentSession) (bool, error) {
	var dep appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: ServerDeploymentName(agent.Name)}, &dep); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	repo := session.Spec.Repo
	initName := sessionCloneInitName(session.Name)
	envMatches := func(env []corev1.EnvVar, name, want string) bool {
		for _, e := range env {
			if e.Name == name {
				return e.Value == want
			}
		}
		return want == ""
	}
	cloneMatches := func(ic corev1.Container) bool {
		if repo == nil {
			return false
		}
		wantSecret := ""
		if repo.SecretRef != nil {
			wantSecret = repo.SecretRef.Name
		}
		got := ""
		for _, e := range ic.Env {
			if e.Name == "GIT_USERNAME" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				got = e.ValueFrom.SecretKeyRef.Name
			}
		}
		return envMatches(ic.Env, "REPO_URL", repo.URL) &&
			envMatches(ic.Env, "REPO_REF", repo.Ref) &&
			got == wantSecret
	}
	for _, ic := range dep.Spec.Template.Spec.InitContainers {
		if ic.Name != initName {
			continue
		}
		if repo == nil {
			return false, nil // repo was dropped but a clone init is still on the template
		}
		return cloneMatches(ic), nil
	}
	return repo == nil, nil // no clone init on the template: rolled only when the spec has no repo
}

// orchestratorRolledForInstructions reports whether the orchestrator Deployment
// pod template is stamped with the instructions hash the Agent reconciler computes
// for the current session set, i.e. the roll carrying this session's instructions
// change has happened. When there is nothing to roll (no instructions volume) it
// reports true.
func (r *AgentSessionReconciler) orchestratorRolledForInstructions(ctx context.Context, session *kubeadpv1alpha1.AgentSession, agent *kubeadpv1alpha1.Agent) (bool, error) {
	sessions, err := listSessionsForAgent(ctx, r.Client, agent)
	if err != nil {
		return false, err
	}
	desired, err := computeInstructionsHash(ctx, r.Client, agent, sessions)
	if err != nil {
		return false, err
	}
	if desired == "" {
		// No instructions volume at all: nothing to roll for.
		return true, nil
	}
	var dep appsv1.Deployment
	if err := r.Get(ctx, client.ObjectKey{Namespace: agent.Namespace, Name: ServerDeploymentName(agent.Name)}, &dep); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return dep.Spec.Template.Annotations[InstructionsHashAnnotationKey] == desired, nil
}
