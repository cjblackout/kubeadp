// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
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

	"github.com/go-logr/logr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// AgentSessionReconciler reconciles AgentSession resources.
type AgentSessionReconciler struct {
	client.Client
	Scheme          *runtime.Scheme
	Recorder        events.EventRecorder
	Gate            *QuotaGate
	ReenqueueEvents <-chan event.GenericEvent
	AccessConfig    AccessConfig
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=agentsessions,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=kubeadp.io,resources=agentsessions/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agentsessions/finalizers,verbs=update

// Conditions of an AgentSession.
const (
	// SessionConditionAgentReady reports whether the referenced Agent is an orchestrator that can run the session.
	SessionConditionAgentReady = "AgentReady"
	// SessionConditionConfigValid reports whether the session configuration is valid.
	SessionConditionConfigValid = "ConfigValid"
	// SessionConditionSupervised reports whether the supervisor of the orchestrator pod knows the session.
	SessionConditionSupervised = "Supervised"
	// SessionConditionMemory reports whether the turns of the session reach the memory.
	SessionConditionMemory = "Memory"
)

// Reconcile handles AgentSession reconciliation. The supervisor configuration of
// the orchestrator is rendered by the Agent reconciler; this reconciler only
// validates the session, mirrors the state the supervisor reports for it and
// applies spec.suspended through the supervisor sessions API.
func (r *AgentSessionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return recoverReconcile(ctx, "AgentSession", req, r.Client, &kubeadpv1alpha1.AgentSession{}, func(obj client.Object, cond metav1.Condition) {
		setStatusConditionSanitized(&obj.(*kubeadpv1alpha1.AgentSession).Status.Conditions, cond)
	}, r.Recorder, func() (ctrl.Result, error) {
		return r.reconcileAgentSession(ctx, req)
	})
}

func (r *AgentSessionReconciler) reconcileAgentSession(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var session kubeadpv1alpha1.AgentSession
	if err := r.Get(ctx, req.NamespacedName, &session); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// The phase read from storage; each successful writeStatus advances it, so a
	// transition line always compares the last stored phase with the new one.
	storedPhase := string(session.Status.Phase)
	if !session.DeletionTimestamp.IsZero() {
		return r.reconcileSessionDeletion(ctx, &session)
	}

	if rootUID := string(session.UID); rootUID != "" {
		if session.Labels[a2a.LabelLineage] != rootUID {
			if session.Labels == nil {
				session.Labels = make(map[string]string)
			}
			session.Labels[a2a.LabelLineage] = rootUID
			if err := r.Update(ctx, &session); err != nil {
				return ctrl.Result{}, err
			}
		}
		if err := a2a.ReconcileLineagePolicy(ctx, r.Client, r.Scheme, &session, rootUID); err != nil {
			logReconcileFailure(logger, err, "failed to reconcile lineage A2APolicy for AgentSession", &session)
			if !isHarmlessWriteError(err) && r.Recorder != nil {
				r.Recorder.Eventf(&session, nil, corev1.EventTypeWarning, "LineagePolicyFailed", "ReconcileLineagePolicy", "Failed to reconcile lineage A2APolicy: %v", err)
			}
			if isHarmlessWriteError(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
	}

	pending := func(cond string, status metav1.ConditionStatus, reason, msg string, requeue time.Duration) (ctrl.Result, error) {
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{Type: cond, Status: status, Reason: reason, Message: msg, ObservedGeneration: session.Generation})
		session.Status.Phase = kubeadpv1alpha1.AgentSessionPhasePending
		if err := r.writeStatus(ctx, &session, &storedPhase); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeue}, nil
	}

	var agent kubeadpv1alpha1.Agent
	if err := r.Get(ctx, client.ObjectKey{Namespace: session.Namespace, Name: session.Spec.AgentRef.Name}, &agent); err != nil {
		if apierrors.IsNotFound(err) {
			return pending(SessionConditionAgentReady, metav1.ConditionFalse, "AgentNotFound",
				fmt.Sprintf("Referenced Agent %s not found in namespace %s", session.Spec.AgentRef.Name, session.Namespace), 10*time.Second)
		}
		return ctrl.Result{}, err
	}
	// The Agent owns its AgentSessions: they disappear with it. Sessions created
	// before this was enforced carry no owner, so repair them here.
	if metav1.GetControllerOf(&session) == nil {
		if err := controllerutil.SetControllerReference(&agent, &session, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Update(ctx, &session); err != nil {
			return ctrl.Result{}, err
		}
		logger.V(1).Info("repaired AgentSession to be owned by its Agent", "session", session.Name)
	}
	if !HostsSessions(&agent) {
		return pending(SessionConditionAgentReady, metav1.ConditionFalse, "DoesNotHostSessions",
			fmt.Sprintf("Agent %s does not host sessions", agent.Name), 30*time.Second)
	}
	if agent.Spec.Suspend {
		return r.reportSessionOfSuspendedAgent(ctx, &session)
	}
	// The remote-control state is derived from the session spec and the agent's
	// engine (NotSupported for OpenCode, Off when switched off, On otherwise);
	// name and url are filled in later once the daemon reports them.
	session.Status.RemoteControl = sessionRemoteControlStatus(&agent, &session)
	if AgentHasFeature(&agent, kubeadp.FeatureSessionsApply) {
		// Ensure the finalizer BEFORE mutating session.Status: r.Update refreshes
		// session from the API server, which would otherwise wipe in-memory status changes.
		if err := r.ensureSessionFinalizer(ctx, &session); err != nil {
			return ctrl.Result{}, err
		}
	}
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{Type: SessionConditionAgentReady, Status: metav1.ConditionTrue, Reason: "HostsSessions", Message: "Agent hosts sessions", ObservedGeneration: session.Generation})

	if err := reconcilePrincipalSAAndSecret(ctx, r.Client, r.Scheme, &session, a2a.SessionSAName(session.Name)); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.reconcileSessionAccess(ctx, &session); err != nil {
		return ctrl.Result{}, err
	}

	// The Agent's WorkerReachable condition (owned by worker_sync) is the single
	// reachability source for the session controller. Until the Agent reports its
	// worker reachable, surface a clear status and requeue instead of hammering
	// the worker with live apply / start / stop calls. An absent condition is
	// treated as unknown so agent startup never regresses.
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		return pending(SessionConditionSupervised, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerUnreachable,
			"Agent worker is unreachable (WorkerReachable condition is False); retrying once the worker responds", 10*time.Second)
	}

	if err := ValidateSessionGrants(&session.Spec); err != nil {
		return pending(SessionConditionConfigValid, metav1.ConditionFalse, "InvalidGrants", err.Error(), 0)
	}
	if session.Spec.Project != "" && !agentHasProject(&agent, session.Spec.Project) {
		return pending(SessionConditionConfigValid, metav1.ConditionFalse, "InvalidProject",
			fmt.Sprintf("Project %s is not attached to Agent %s", session.Spec.Project, agent.Name), 0)
	}
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{Type: SessionConditionConfigValid, Status: metav1.ConditionTrue, Reason: "Valid", Message: "Session configuration is valid", ObservedGeneration: session.Generation})
	agentCfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, &agent)
	if err != nil {
		return ctrl.Result{}, err
	}
	workspaceDir := agentCfg.workspaceDir
	hindsightResolved, err := ResolveSessionHindsight(ctx, r.Client, &agent, &session)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return pending(SessionConditionConfigValid, metav1.ConditionFalse, "ProjectNotFound", err.Error(), 0)
		}
		return ctrl.Result{}, err
	}
	// A running session keeps the bank it started with until it ends or is retried.
	if session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseRunning && session.Status.HindsightBank != "" {
		hindsightResolved.Bank = session.Status.HindsightBank
	} else {
		session.Status.HindsightBank = hindsightResolved.Bank
	}
	// Set on every reconcile so that it also clears; it never blocks the session.
	setSessionMemoryCondition(logger, &session, &agent, hindsightResolved)
	if !sessionPlaced(&session) && session.Spec.Repo == nil && !AgentHasFeature(&agent, sessionRepositoryFeature) {
		return pending(SessionConditionSupervised, metav1.ConditionFalse, "AgentStarting",
			"The agent has not reported yet that it can create the repository of a session; the session starts once its pod is ready", 10*time.Second)
	}
	placed, err := placeSession(ctx, r.Client, &agent, &session, workspaceDir)
	if err != nil {
		if reason := projectErrorReason(err); reason != "" {
			return pending(SessionConditionConfigValid, metav1.ConditionFalse, reason, sessionPlaceMessage(err), 0)
		}
		return ctrl.Result{}, err
	}
	session.Status.SessionID = SessionID(&session)
	if placed {
		// Stored before the daemon hears of the session: a second id would give
		// the session a second folder.
		if err := r.writeStatus(ctx, &session, &storedPhase); err != nil {
			if isHarmlessWriteError(err) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, err
		}
	}
	session.Status.WorkDir, session.Status.ConfigHash = SessionWorkDir(workspaceDir, &session), SessionConfigHashWithHindsight(&agent, &session, workspaceDir, hindsightResolved)

	workerClient, err := buildWorkerClientForAgent(ctx, r.Client, &agent)
	if err != nil {
		return pending(SessionConditionSupervised, metav1.ConditionFalse, "ClientBuildFailed", err.Error(), 10*time.Second)
	}
	var wSession *kubeadp.Session
	if AgentHasFeature(&agent, kubeadp.FeatureSessionsApply) {
		var res ctrl.Result
		var handled bool
		wSession, res, handled, err = r.reconcileSessionLiveApply(ctx, &session, &agent, workerClient, workspaceDir, &storedPhase)
		if handled {
			return res, err
		}
	} else {
		wSession, err = workerClient.SessionGet(ctx, session.Name)
		if err != nil {
			logger.V(1).Info("Supervisor does not report the session yet", "session", session.Name, "error", err)
			return pending(SessionConditionSupervised, metav1.ConditionFalse, "NotReported",
				"The agent does not report this session; a new session reaches it when the agent pod restarts with the updated configuration", 10*time.Second)
		}
	}

	var suspendErr error
	var suspendAction string
	if session.Spec.Suspended && !wSession.Paused && wSession.Status != "stopped" {
		suspendAction = "Stop"
		if resp, err := workerClient.SessionStop(ctx, session.Name); err != nil {
			suspendErr = err
		} else if resp != nil {
			wSession = resp
		}
	} else if !session.Spec.Suspended && (wSession.Paused || wSession.Status == "stopped") {
		suspendAction = "Start"
		if agentCfg.quota != nil && agentCfg.quota.Provider != nil && r.Gate != nil {
			dec, err := r.Gate.Check(ctx, workerClient, &agent, agentCfg.quota.Provider, QuotaKindSession, r.Recorder)
			if err == nil {
				recordQuotaReadError(ctx, r.Client, &agent, dec.ReadError, time.Now())
			}
			if err != nil {
				logger.V(1).Info("cannot evaluate provider quota for session start, allowing", "session", session.Name, "error", err)
			} else if !dec.Allowed {
				if r.Recorder != nil {
					r.Recorder.Eventf(&session, nil, corev1.EventTypeWarning, "QuotaDenied", "ProviderQuotaDenied",
						"Provider quota denied starting session %q (can use %d%%): %s", session.Name, dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
				}
				meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
					Type:               kubeadpv1alpha1.ConditionTypeQuotaDenied,
					Status:             metav1.ConditionTrue,
					Reason:             kubeadpv1alpha1.ReasonProviderQuotaDenied,
					Message:            fmt.Sprintf("Provider quota denied starting session (can use %d%%): %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; ")),
					ObservedGeneration: session.Generation,
				})
				session.Status.Phase = kubeadpv1alpha1.AgentSessionPhasePending
				if err := r.writeStatus(ctx, &session, &storedPhase); err != nil {
					return ctrl.Result{}, err
				}
				return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
			}
		}
		if resp, err := workerClient.SessionStart(ctx, session.Name); err != nil {
			suspendErr = err
		} else if resp != nil {
			wSession = resp
		}
	}

	// Keep the session's own access token delivered and renewed (spec.access).
	if err := r.reconcileSessionAccessToken(ctx, &session, &agent, workerClient); err != nil {
		return ctrl.Result{}, err
	}

	// Keep the session's per-run credentials delivered and renewed.
	if err := reconcileRunCreds(ctx, r.Client, r.sessionPayloadRun(&session, &agent), &agent, workerClient, func() error {
		return r.writeStatus(ctx, &session, &storedPhase)
	}); err != nil {
		return ctrl.Result{}, err
	}

	r.mirrorSessionStatus(&session, wSession)
	if suspendErr != nil {
		logReconcileFailure(logger, suspendErr, "apply the session suspend state", &session, logging.Str("action", suspendAction), logging.Action("retry"), logging.NextRetry(10*time.Second))
		if r.Recorder != nil {
			r.Recorder.Eventf(&session, nil, corev1.EventTypeWarning, "Session"+suspendAction+"Failed", suspendAction,
				"Failed to %s session on the agent: %v", strings.ToLower(suspendAction), suspendErr)
		}
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionSupervised,
			Status:             metav1.ConditionFalse,
			Reason:             "Session" + suspendAction + "Failed",
			Message:            suspendErr.Error(),
			ObservedGeneration: session.Generation,
		})
	}
	if err := r.writeStatus(ctx, &session, &storedPhase); err != nil {
		if isHarmlessWriteError(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		logReconcileFailure(logger, err, "update the AgentSession status", &session)
		return ctrl.Result{}, err
	}
	requeueAfter := 10 * time.Second
	if session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseRunning {
		requeueAfter = 5 * time.Second
	}
	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// setSessionMemoryCondition reports whether the turns of a session reach the
// memory. What the agent observed counts: without a configured address it uses
// its built-in one, which exists in some clusters only. The condition never
// blocks the session; a failure is written to the log once until it ends.
func setSessionMemoryCondition(logger logr.Logger, session *kubeadpv1alpha1.AgentSession, agent *kubeadpv1alpha1.Agent, resolved SessionHindsightResolved) {
	key := "agentsession-memory:" + session.Namespace + "/" + session.Name
	field := fmt.Sprintf("spec.worker.hindsight.url of Agent %s or its template, or spec.workerDefaults.hindsight.url of KubeadpConfig", agent.Name)
	saved, lastError := "", ""
	if m := session.Status.HindsightMemory; m != nil {
		saved, lastError = m.LastSuccessfulSave, m.LastError
	}
	cond := metav1.Condition{Type: SessionConditionMemory, Status: metav1.ConditionTrue, ObservedGeneration: session.Generation}
	switch {
	case !resolved.Saves():
		cond.Reason, cond.Message = "NotEnabled", "The turns of this session are not saved to the memory"
	case lastError != "" && !recentMemorySave(saved, 10*time.Minute) && resolved.Address == "":
		cond.Status, cond.Reason = metav1.ConditionFalse, "AddressMissing"
		cond.Message = fmt.Sprintf("Turns are not saved: no memory address is configured and the built-in address of the agent fails; set %s", field)
	case lastError != "" && !recentMemorySave(saved, 10*time.Minute):
		cond.Status, cond.Reason = metav1.ConditionFalse, kubeadpv1alpha1.ReasonMemorySavesFailing
		cond.Message = "Turns are not saved; status.hindsightMemory.lastError names the cause"
	case resolved.Address == "" && saved == "":
		cond.Status, cond.Reason = metav1.ConditionUnknown, "NothingSavedYet"
		cond.Message = "Nothing has been saved yet: the first turn of this session is still to come. No memory address is configured, so the agent uses its built-in one"
	default:
		cond.Reason, cond.Message = "Configured", "The turns of this session are saved to the memory"
	}
	meta.SetStatusCondition(&session.Status.Conditions, cond)
	if cond.Status == metav1.ConditionFalse {
		logging.Fail(logger, logging.LevelWarn, key, "The turns of an AgentSession are not saved to the memory",
			fmt.Errorf("%s", lastError),
			logging.Object("AgentSession", session.Namespace, session.Name),
			logging.Hint("check the memory server and "+field))
	} else {
		logging.Succeeded(key)
	}
}

// writeStatus stores the status of a session. The share link follows the phase
// of every write, so it exists and ends also while the session does not run.
// After a successful write it reports a phase transition once, comparing the
// phase last stored in the cluster (storedPhase) with the phase that is now
// stored, and records the new phase as the last stored one.
func (r *AgentSessionReconciler) writeStatus(ctx context.Context, session *kubeadpv1alpha1.AgentSession, storedPhase *string) error {
	if err := r.reconcileShare(ctx, session); err != nil {
		logReconcileFailure(log.FromContext(ctx), err, "reconcile the share link of the session", session)
	}
	if err := r.Status().Update(ctx, session); err != nil {
		return err
	}
	if storedPhase != nil {
		logSessionPhaseChange(log.FromContext(ctx), *storedPhase, session)
		*storedPhase = string(session.Status.Phase)
	}
	return nil
}

// reportSessionOfSuspendedAgent: no process runs without the pod of the agent.
// The session starts again with the agent.
func (r *AgentSessionReconciler) reportSessionOfSuspendedAgent(ctx context.Context, session *kubeadpv1alpha1.AgentSession) (ctrl.Result, error) {
	storedPhase := string(session.Status.Phase)
	session.Status.Phase = kubeadpv1alpha1.AgentSessionPhaseStopped
	session.Status.PID = nil
	session.Status.UptimeSecs = 0
	for _, condition := range []string{SessionConditionAgentReady, SessionConditionSupervised} {
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               condition,
			Status:             metav1.ConditionFalse,
			Reason:             "AgentSuspended",
			Message:            fmt.Sprintf("Agent %s is suspended; the session starts again with it", session.Spec.AgentRef.Name),
			ObservedGeneration: session.Generation,
		})
	}
	if err := r.writeStatus(ctx, session, &storedPhase); err != nil {
		if isHarmlessWriteError(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

// reportSessionDeleteWaiting keeps a session being deleted in phase Pending with
// a condition that says its removal waits for the agent. One event is emitted
// when the wait starts. The session object is removed once the agent has
// confirmed the deletion, or at once when the agent is deleted.
func (r *AgentSessionReconciler) reportSessionDeleteWaiting(ctx context.Context, session *kubeadpv1alpha1.AgentSession) (ctrl.Result, error) {
	storedPhase := string(session.Status.Phase)
	session.Status.Phase = kubeadpv1alpha1.AgentSessionPhasePending
	changed := meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type:               SessionConditionSupervised,
		Status:             metav1.ConditionFalse,
		Reason:             SessionReasonDeleteWaitingForAgent,
		Message:            "Deletion waits for the agent; the session is removed once the agent confirms the removal",
		ObservedGeneration: session.Generation,
	})
	if changed && r.Recorder != nil {
		r.Recorder.Eventf(session, nil, corev1.EventTypeNormal, "SessionDeleteWaiting", "DeleteSession",
			"Deletion of session %s waits for agent %s to confirm the removal", session.Name, session.Spec.AgentRef.Name)
	}
	if err := r.writeStatus(ctx, session, &storedPhase); err != nil {
		if isHarmlessWriteError(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: sessionDeleteWaitRequeue}, nil
}

// agentWorkerReachable reports whether the WorkerReachable condition of the
// agent says the worker is reachable; an absent condition counts as not reachable.
func agentWorkerReachable(agent *kubeadpv1alpha1.Agent) bool {
	cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable)
	return cond != nil && cond.Status == metav1.ConditionTrue
}

// sessionHealthNotSignedIn is the health result of a session that waits for the
// sign-in of its engine.
const sessionHealthNotSignedIn = "not-logged-in"

// SessionConditionEngineSignedOut reports whether the session is signed out of its engine.
const SessionConditionEngineSignedOut = "EngineSignedOut"

func (r *AgentSessionReconciler) mirrorSessionStatus(session *kubeadpv1alpha1.AgentSession, wSession *kubeadp.Session) {
	if wSession == nil {
		return
	}
	session.Status.PID = wSession.PID
	session.Status.UptimeSecs = int64(wSession.UptimeSecs)
	session.Status.RestartCount = wSession.RestartCount
	session.Status.LastExitReason = wSession.LastExitReason
	session.Status.LastHealthResult = wSession.LastHealthResult
	session.Status.Paused = wSession.Paused
	session.Status.Controlled = wSession.Controlled
	if wSession.Engine != nil {
		session.Status.Engine = *wSession.Engine
	}
	session.Status.EngineReady = wSession.EngineReady
	session.Status.HindsightMemory = hindsightMemoryStatus(wSession.HindsightMemory)
	if wSession.RemoteControl != nil {
		// The program reports the remote control (state, name and URL) from
		// the engine output; copy it over the static state set earlier.
		rc := wSession.RemoteControl
		status := &kubeadpv1alpha1.AgentSessionRemoteControlStatus{State: rc.State}
		if rc.Name != nil {
			status.Name = *rc.Name
		}
		if rc.URL != nil {
			status.URL = *rc.URL
		}
		if rc.Message != nil {
			status.Message = *rc.Message
		}
		session.Status.RemoteControl = status
	} else if session.Status.RemoteControl != nil &&
		session.Status.RemoteControl.State == kubeadpv1alpha1.RemoteControlStatePending {
		if wSession.Status == "running" {
			// An older program does not report the remote control at all; the
			// state stays Pending with a message that says so.
			session.Status.RemoteControl.Message = "The agent program does not report remote control"
		} else {
			session.Status.RemoteControl.Message = "The session is not running"
		}
	}

	if wSession.StartTime != "" {
		if t, err := time.Parse(time.RFC3339, wSession.StartTime); err == nil {
			mTime := metav1.NewTime(t)
			session.Status.StartTime = &mTime
		}
	}

	switch wSession.Status {
	case "running":
		session.Status.Phase = kubeadpv1alpha1.AgentSessionPhaseRunning
	case "stopped":
		session.Status.Phase = kubeadpv1alpha1.AgentSessionPhaseStopped
	case "failed":
		session.Status.Phase = kubeadpv1alpha1.AgentSessionPhaseFailed
	default:
		session.Status.Phase = kubeadpv1alpha1.AgentSessionPhasePending
	}

	reason := "Synchronized"
	message := fmt.Sprintf("Session status mirrored: %s", wSession.Status)
	if wSession.Status == "restarting" {
		reason = "Restarting"
		message = "Session is restarting"
	} else if wSession.Status == "starting" && wSession.LastHealthResult == sessionHealthNotSignedIn {
		message = "The session starts when the engine is signed in on the Agent"
	}
	if wSession.LastHealthResult == sessionHealthNotSignedIn {
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionEngineSignedOut,
			Status:             metav1.ConditionTrue,
			Reason:             "NotSignedIn",
			Message:            "The session is signed out; sign in on the Auth tab of the Agent.",
			ObservedGeneration: session.Generation,
		})
	} else {
		meta.RemoveStatusCondition(&session.Status.Conditions, SessionConditionEngineSignedOut)
	}
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type:               SessionConditionSupervised,
		Status:             metav1.ConditionTrue,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: session.Generation,
	})
	r.applySessionRepoNote(session, wSession)
}

// applySessionRepoNote mirrors the note the session-clone init container
// left next to the session workdir (the daemon reports it as
// session.repo_note) into the session's own condition RepositoryInSync:
// True/InSync while the repository is in step with spec.repo,
// True/MovedAside (the message names the kept folder) after a changed
// address, and False/RefChangeBlocked (the message names the reason and the
// way out) while a ref change is blocked. The condition is set once from the
// final value: while the note does not change it, nothing is written and no
// event is raised. The Supervised and Applied conditions are left alone. A
// blocked note only counts while it refers to the ref the session still
// asks for; a session without a repository has no condition.
func (r *AgentSessionReconciler) applySessionRepoNote(session *kubeadpv1alpha1.AgentSession, wSession *kubeadp.Session) {
	if session.Spec.Repo == nil {
		meta.RemoveStatusCondition(&session.Status.Conditions, SessionConditionRepositoryInSync)
		return
	}
	status := metav1.ConditionTrue
	reason := SessionReasonRepoInSync
	message := "The repository of the session is in step with its spec"
	var movedAside, refBlocked string
	if wSession.RepoNote != nil {
		for _, fact := range strings.Split(strings.TrimSpace(*wSession.RepoNote), "; ") {
			switch {
			case strings.HasPrefix(fact, "moved-aside "):
				movedAside = fact
			case strings.HasPrefix(fact, "ref-blocked "):
				refBlocked = fact
			case strings.HasPrefix(fact, "ref-applied "):
				refBlocked = ""
			}
		}
		if refBlocked != "" {
			// The note names the ref it blocked ("ref-blocked <ref>: ..."); a git
			// ref cannot contain ':'. Ignore a note of a ref the session no
			// longer asks for.
			rest := strings.TrimPrefix(refBlocked, "ref-blocked ")
			ref := rest
			if i := strings.Index(rest, ":"); i >= 0 {
				ref = rest[:i]
			}
			if ref != session.Spec.Repo.Ref {
				refBlocked = ""
			}
		}
	}
	switch {
	case refBlocked != "":
		status = metav1.ConditionFalse
		reason = SessionReasonRefChangeBlocked
		message = strings.TrimPrefix(refBlocked, "ref-blocked ")
	case movedAside != "":
		reason = SessionReasonRepoMovedAside
		fields := strings.Fields(strings.TrimPrefix(movedAside, "moved-aside "))
		kept := ""
		if len(fields) > 0 {
			kept = fields[0]
		}
		oldURL := strings.Join(fields[1:], " ")
		message = "The repository address of the session changed; the previous clone is kept at " + kept
		if oldURL != "" {
			message += " (was " + oldURL + ")"
		}
	}
	condition := metav1.Condition{
		Type:               SessionConditionRepositoryInSync,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: session.Generation,
	}
	current := meta.FindStatusCondition(session.Status.Conditions, SessionConditionRepositoryInSync)
	if current != nil && current.Status == condition.Status && current.Reason == condition.Reason && current.Message == condition.Message {
		return
	}
	meta.SetStatusCondition(&session.Status.Conditions, condition)
	if r.Recorder != nil {
		switch reason {
		case SessionReasonRepoMovedAside:
			r.Recorder.Eventf(session, nil, corev1.EventTypeNormal, "RepoMovedAside", "SessionCloneInit", message)
		case SessionReasonRefChangeBlocked:
			r.Recorder.Eventf(session, nil, corev1.EventTypeWarning, "RefChangeBlocked", "SessionCloneInit", message)
		}
	}
}

func buildWorkerClientForAgent(ctx context.Context, c client.Client, agent *kubeadpv1alpha1.Agent) (*kubeadp.Client, error) {
	if agent.Status.URL == "" {
		return nil, fmt.Errorf("agent %q has no URL in status", agent.Name)
	}
	secret := &corev1.Secret{}
	secretKey := client.ObjectKey{Name: KubeadpSecretNameFor(agent), Namespace: agent.Namespace}
	if err := c.Get(ctx, secretKey, secret); err != nil {
		return nil, fmt.Errorf("reading worker token secret %s: %w", secretKey.Name, err)
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	return kubeadp.New(agent.Status.URL, token)
}

const sessionAgentRefIndexField = "spec.agentRef.name"

func (r *AgentSessionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &kubeadpv1alpha1.AgentSession{}, sessionAgentRefIndexField, func(obj client.Object) []string {
		s, ok := obj.(*kubeadpv1alpha1.AgentSession)
		if !ok || s.Spec.AgentRef.Name == "" {
			return nil
		}
		return []string{s.Spec.AgentRef.Name}
	}); err != nil {
		return fmt.Errorf("indexing AgentSession %s: %w", sessionAgentRefIndexField, err)
	}

	b := ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.AgentSession{}, builder.WithPredicates(specOrMetaChangedPredicate())).
		Owns(&corev1.ServiceAccount{}).
		Owns(&corev1.Secret{}).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.enqueueSessionsForAgentPod), builder.WithPredicates(predicate.ResourceVersionChangedPredicate{})).
		Watches(&kubeadpv1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.enqueueSessionsForAgent), builder.WithPredicates(agentSessionRelevantPredicate())).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: 4,
			RateLimiter:             workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](time.Second, 30*time.Second),
		})
	if r.ReenqueueEvents != nil {
		b = b.WatchesRawSource(source.Channel(r.ReenqueueEvents, &handler.EnqueueRequestForObject{}))
	}
	return b.Complete(r)
}

func (r *AgentSessionReconciler) enqueueSessionsForAgentPod(ctx context.Context, obj client.Object) []reconcile.Request {
	labels := obj.GetLabels()
	if labels == nil || labels["app.kubernetes.io/component"] != "server" {
		return nil
	}
	agentName := labels[AgentLabelKey]
	if agentName == "" {
		return nil
	}
	var sessions kubeadpv1alpha1.AgentSessionList
	if err := r.List(ctx, &sessions, client.InNamespace(obj.GetNamespace()), client.MatchingFields{sessionAgentRefIndexField: agentName}); err != nil {
		if err := r.List(ctx, &sessions, client.InNamespace(obj.GetNamespace())); err != nil {
			return nil
		}
	}
	var reqs []reconcile.Request
	for i := range sessions.Items {
		s := &sessions.Items[i]
		if s.Spec.AgentRef.Name == agentName {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: s.Namespace, Name: s.Name}})
		}
	}
	return reqs
}

// enqueueSessionsForAgent returns the reconcile requests of all sessions of an
// agent; their deletion waits on the suspend state, the reachability and the
// deletion of the agent.
func (r *AgentSessionReconciler) enqueueSessionsForAgent(ctx context.Context, obj client.Object) []reconcile.Request {
	agent, ok := obj.(*kubeadpv1alpha1.Agent)
	if !ok {
		return nil
	}
	var sessions kubeadpv1alpha1.AgentSessionList
	if err := r.List(ctx, &sessions, client.InNamespace(agent.Namespace), client.MatchingFields{sessionAgentRefIndexField: agent.Name}); err != nil {
		if err := r.List(ctx, &sessions, client.InNamespace(agent.Namespace)); err != nil {
			return nil
		}
	}
	var reqs []reconcile.Request
	for i := range sessions.Items {
		s := &sessions.Items[i]
		if s.Spec.AgentRef.Name == agent.Name {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: s.Namespace, Name: s.Name}})
		}
	}
	return reqs
}

// agentSessionRelevantPredicate reports the agent updates that warrant a
// reconcile of its sessions: the suspend state changed, the worker reachability
// changed, or the agent is deleted.
func agentSessionRelevantPredicate() predicate.Funcs {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldAgent, ok := e.ObjectOld.(*kubeadpv1alpha1.Agent)
			if !ok {
				return false
			}
			newAgent, ok := e.ObjectNew.(*kubeadpv1alpha1.Agent)
			if !ok {
				return false
			}
			if oldAgent.Spec.Suspend != newAgent.Spec.Suspend {
				return true
			}
			if oldAgent.DeletionTimestamp.IsZero() != newAgent.DeletionTimestamp.IsZero() {
				return true
			}
			return agentWorkerReachable(oldAgent) != agentWorkerReachable(newAgent)
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			return true
		},
	}
}
