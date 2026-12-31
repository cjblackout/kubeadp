// Copyright Contributors to the kubeadp project

package controller

import (
	"errors"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// logJobPhaseChange reports a stored phase transition of a Job. It is called
// once per reconcile from Reconcile, after the reconcile completed without an
// error (so the phase assigned anywhere in that reconcile is now stored),
// comparing the phase read from storage (from) with the phase now stored
// (job.Status.Phase). The line uses the condition reason for the new phase,
// not an internal state-machine decision, and carries the actor and identity
// of the job.
func logJobPhaseChange(logger logr.Logger, from string, job *kubeadpv1alpha1.Job) {
	logging.LogPhaseChange(logger, from, string(job.Status.Phase), jobPhaseReason(job), logJobTransitionFields(job)...)
}

// logSessionPhaseChange reports a stored phase transition of an AgentSession
// after a status write succeeded, comparing the phase read from storage (from)
// with the phase that is now stored. The line names the agent, project,
// session id, model, the previous and new phase, the reason and the duration
// of the session.
func logSessionPhaseChange(logger logr.Logger, from string, session *kubeadpv1alpha1.AgentSession) {
	// The last exit explains only a session that does not run.
	reason := ""
	if session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseStopped || session.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseFailed {
		reason = session.Status.LastExitReason
	}
	logging.LogPhaseChange(logger, from, string(session.Status.Phase), reason, sessionTransitionFields(session)...)
}

// jobPhaseReasonTypes are the conditions that explain each phase, the most
// specific first.
var jobPhaseReasonTypes = map[kubeadpv1alpha1.JobPhase][]string{
	kubeadpv1alpha1.JobPhaseQueued:    {kubeadpv1alpha1.ConditionTypeQueued},
	kubeadpv1alpha1.JobPhasePending:   {kubeadpv1alpha1.ConditionTypeQuotaWarning, kubeadpv1alpha1.ConditionTypeReady},
	kubeadpv1alpha1.JobPhaseRunning:   {kubeadpv1alpha1.ConditionTypeReady},
	kubeadpv1alpha1.JobPhaseCompleted: {kubeadpv1alpha1.ConditionTypeStopped, kubeadpv1alpha1.ConditionTypeSucceeded},
	kubeadpv1alpha1.JobPhaseFailed: {
		kubeadpv1alpha1.ConditionTypeJobLost, kubeadpv1alpha1.ConditionTypeJobStalled,
		kubeadpv1alpha1.ConditionTypeQuotaDenied, kubeadpv1alpha1.ConditionTypeStopped,
		kubeadpv1alpha1.ConditionTypeSucceeded, kubeadpv1alpha1.ConditionTypeReady,
	},
}

// jobPhaseReason is the reason of the condition that explains the phase the job
// is in. A condition other than Succeeded and Ready counts only while it is true.
func jobPhaseReason(job *kubeadpv1alpha1.Job) string {
	for _, t := range jobPhaseReasonTypes[job.Status.Phase] {
		c := meta.FindStatusCondition(job.Status.Conditions, t)
		if c == nil {
			continue
		}
		if c.Status == metav1.ConditionTrue || t == kubeadpv1alpha1.ConditionTypeSucceeded || t == kubeadpv1alpha1.ConditionTypeReady {
			return c.Reason
		}
	}
	return ""
}

// logAgentStateChanges reports the lasting states of an Agent after its status
// was stored: one line when it stops being ready, reachable or able to start its
// sandbox, and one when that ends.
func logAgentStateChanges(logger logr.Logger, before *kubeadpv1alpha1.AgentStatus, agent *kubeadpv1alpha1.Agent) {
	object := logging.Object("Agent", agent.Namespace, agent.Name)
	if before.Ready != agent.Status.Ready {
		msg := "the agent is ready"
		if !agent.Status.Ready {
			msg = "the agent is not ready"
		}
		logging.Log(logger, logging.LevelInfo, msg, nil, object)
	}
	for _, t := range []string{kubeadpv1alpha1.ConditionTypeWorkerReachable, kubeadpv1alpha1.ConditionTypeSandboxReady} {
		old, now := meta.FindStatusCondition(before.Conditions, t), meta.FindStatusCondition(agent.Status.Conditions, t)
		if now == nil || (old == nil && now.Status == metav1.ConditionTrue) || (old != nil && old.Status == now.Status) {
			continue
		}
		var cause error
		if now.Status != metav1.ConditionTrue {
			cause = errors.New(now.Message)
		}
		logging.Log(logger, logging.LevelInfo, "agent condition changed", cause, object,
			logging.Str("condition", t), logging.Str("status", string(now.Status)), logging.Str("reason", now.Reason))
	}
}

// sessionTransitionFields names the actor and identity of a session on its
// life-cycle line: the agent that hosts it, its project, session id and model,
// plus the duration of the session.
func sessionTransitionFields(session *kubeadpv1alpha1.AgentSession) []logging.Field {
	fields := []logging.Field{
		logging.Object("AgentSession", session.Namespace, session.Name),
	}
	if session.Spec.AgentRef.Name != "" {
		fields = append(fields, logging.Str("agent", session.Spec.AgentRef.Name))
	}
	if session.Spec.Project != "" {
		fields = append(fields, logging.Str("project", session.Spec.Project))
	}
	if session.Spec.SessionID != "" {
		fields = append(fields, logging.Str("sessionId", session.Spec.SessionID))
	}
	if session.Spec.Model != "" {
		fields = append(fields, logging.Str("model", session.Spec.Model))
	}
	if session.Status.StartTime != nil {
		fields = append(fields, logging.Duration("duration", time.Since(session.Status.StartTime.Time)))
	}
	return fields
}
