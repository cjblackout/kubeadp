// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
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

	sessionMinBackoff = 5 * time.Second
	sessionMaxBackoff = 2 * time.Minute
)

var sessionDeleteTimeout = 2 * time.Minute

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
	if !controllerutil.ContainsFinalizer(session, kubeadpv1alpha1.AgentSessionFinalizer) {
		return ctrl.Result{}, nil
	}

	var agent kubeadpv1alpha1.Agent
	err := r.Get(ctx, client.ObjectKey{Namespace: session.Namespace, Name: session.Spec.AgentRef.Name}, &agent)
	if err == nil && AgentHasFeature(&agent, kubeadp.FeatureSessionsApply) {
		workerClient, clientErr := buildWorkerClientForAgent(ctx, r.Client, &agent)
		if clientErr == nil {
			delErr := workerClient.DeleteSession(ctx, session.Name)
			if delErr == nil || kubeadp.IsNotFound(delErr) {
				return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
			}
		}
		if session.DeletionTimestamp != nil && time.Since(session.DeletionTimestamp.Time) >= sessionDeleteTimeout {
			if r.Recorder != nil {
				r.Recorder.Eventf(session, nil, corev1.EventTypeWarning, "DeleteSessionTimeout", "DeleteSession",
					"Timed out waiting to delete session %s from daemon after %s; removing finalizer", session.Name, sessionDeleteTimeout)
			}
			return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
		}
		return ctrl.Result{RequeueAfter: sessionMinBackoff}, nil
	}

	return ctrl.Result{}, r.removeSessionFinalizer(ctx, session)
}

func (r *AgentSessionReconciler) reconcileSessionLiveApply(
	ctx context.Context,
	session *kubeadpv1alpha1.AgentSession,
	agent *kubeadpv1alpha1.Agent,
	workerClient *kubeadp.Client,
	workspaceDir string,
) (*kubeadp.Session, ctrl.Result, bool, error) {
	if err := r.ensureSessionFinalizer(ctx, session); err != nil {
		return nil, ctrl.Result{}, true, err
	}

	hindsightBank, _ := ResolveSessionHindsightBank(ctx, r.Client, agent, session)
	desiredHash := SessionConfigHashWithBank(agent, session, workspaceDir, hindsightBank)
	wSession, getErr := workerClient.SessionGet(ctx, session.Name)
	if getErr != nil && !kubeadp.IsNotFound(getErr) {
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionApplied,
			Status:             metav1.ConditionFalse,
			Reason:             SessionReasonApplyFailed,
			Message:            getErr.Error(),
			ObservedGeneration: session.Generation,
		})
		_ = r.Status().Update(ctx, session)
		return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, nil
	}

	needsApply := kubeadp.IsNotFound(getErr) || wSession == nil || wSession.ConfigHash != desiredHash || session.Status.ConfigHash != desiredHash
	if !needsApply {
		if wSession.Source != "" {
			session.Status.Source = wSession.Source
		}
		meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
			Type:               SessionConditionApplied,
			Status:             metav1.ConditionTrue,
			Reason:             SessionReasonApplied,
			Message:            "Session configuration is up to date on daemon",
			ObservedGeneration: session.Generation,
		})
		return wSession, ctrl.Result{}, false, nil
	}

	if session.Spec.Repo != nil {
		hasClone, err := r.orchestratorPodHasCloneInit(ctx, agent, "session-clone-"+session.Name)
		if err != nil {
			return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, err
		}
		if !hasClone {
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonRequiresPodRoll,
				Message:            "Waiting for orchestrator pod to roll with session-clone init container",
				ObservedGeneration: session.Generation,
			})
			_ = r.Status().Update(ctx, session)
			return nil, ctrl.Result{RequeueAfter: sessionMinBackoff}, true, nil
		}
	}

	res, applyErr := workerClient.ApplySession(ctx, session.Name, RenderSupervisorSessionWithBank(agent, session, workspaceDir, hindsightBank))
	if applyErr != nil {
		switch {
		case kubeadp.IsSessionDefinedInFile(applyErr):
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonAppliedPendingRestart,
				Message:            "Waiting for orchestrator pod restart to remove file-defined session before live apply",
				ObservedGeneration: session.Generation,
			})
			_ = r.Status().Update(ctx, session)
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
			_ = r.Status().Update(ctx, session)
			return nil, ctrl.Result{}, true, nil
		default:
			meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
				Type:               SessionConditionApplied,
				Status:             metav1.ConditionFalse,
				Reason:             SessionReasonApplyFailed,
				Message:            fmt.Sprintf("Failed to apply session: %v", applyErr),
				ObservedGeneration: session.Generation,
			})
			_ = r.Status().Update(ctx, session)
			return nil, ctrl.Result{RequeueAfter: sessionApplyBackoff(session)}, true, nil
		}
	}

	now := metav1.Now()
	session.Status.ConfigHash = res.ConfigHash
	session.Status.AppliedAt = &now
	session.Status.Source = "api"
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type:               SessionConditionApplied,
		Status:             metav1.ConditionTrue,
		Reason:             SessionReasonApplied,
		Message:            "Session configuration applied live to daemon",
		ObservedGeneration: session.Generation,
	})
	return &res.Session, ctrl.Result{}, false, nil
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
