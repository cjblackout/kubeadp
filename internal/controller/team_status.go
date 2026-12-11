// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/teams"
)

// Team condition and reason constants.
const (
	// AgentConditionTeamValid reports whether the Agent's peer group has at least
	// one orchestrator and one worker. It is informational only and never gated.
	AgentConditionTeamValid = "TeamValid"

	// TeamReasonValid is the reason set when the team is valid.
	TeamReasonValid = "Valid"
	// TeamReasonNoOrchestrator is set when the team has no orchestrator member.
	TeamReasonNoOrchestrator = "NoOrchestrator"
	// TeamReasonNoWorker is set when the team has no worker member.
	TeamReasonNoWorker = "NoWorker"
	// TeamReasonListError is set when namespace Agents could not be listed.
	TeamReasonListError = "TeamListError"
	// TeamReasonSingleMember is set when the team has a single member.
	TeamReasonSingleMember = "SingleMember"
	// TeamReasonNoTeam is set when the Agent has no teamRef.
	TeamReasonNoTeam = "NoTeam"
)

// reconcileTeamStatus refreshes agent.Status.Team and the TeamValid condition from the
// informer cache. It returns true when the in-memory status changed (the caller
// persists it with the next Status update). It is intentionally cheap: it only
// lists Agents of the same namespace, never the worker API.
func (r *AgentReconciler) reconcileTeamStatus(ctx context.Context, agent *kubeadpv1alpha1.Agent) (bool, error) {
	prevTeam := agent.Status.Team

	teamName := ""
	if agent.Spec.TeamRef != nil {
		teamName = agent.Spec.TeamRef.Name
	}
	if teamName == "" {
		agent.Status.Team = nil
		setAgentCondition(agent, AgentConditionTeamValid, metav1.ConditionFalse, TeamReasonNoTeam,
			"Agent has no teamRef")
		return teamChanged(prevTeam, agent.Status.Team), nil
	}

	team, reason, message := r.computeTeam(ctx, agent)

	agent.Status.Team = team
	if reason == TeamReasonValid {
		setAgentCondition(agent, AgentConditionTeamValid, metav1.ConditionTrue, reason, message)
	} else {
		setAgentCondition(agent, AgentConditionTeamValid, metav1.ConditionFalse, reason, message)
	}

	return teamChanged(prevTeam, agent.Status.Team), nil
}

// computeTeam builds the TeamStatus for the given agent from the cached list of Agents
// in the namespace sharing the same teamRef, and derives the TeamValid verdict.
func (r *AgentReconciler) computeTeam(ctx context.Context, agent *kubeadpv1alpha1.Agent) (*kubeadpv1alpha1.TeamStatus, string, string) {
	teamName := ""
	if agent.Spec.TeamRef != nil {
		teamName = agent.Spec.TeamRef.Name
	}
	var all kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &all, client.InNamespace(agent.Namespace)); err != nil {
		// A read error must not erase a previously computed team; degrade to
		// informational False and keep the previous members when possible.
		team := &kubeadpv1alpha1.TeamStatus{Group: teamName, SecretName: KubeadpSecretNameFor(agent)}
		if agent.Status.Team != nil {
			team.Members = append([]kubeadpv1alpha1.TeamMember(nil), agent.Status.Team.Members...)
			team.TokenEpoch = agent.Status.Team.TokenEpoch
		}
		return team, TeamReasonListError, fmt.Sprintf("failed to list namespace Agents: %v", err)
	}

	var members []kubeadpv1alpha1.TeamMember
	orchestrators, workers := 0, 0
	for i := range all.Items {
		m := &all.Items[i]
		if m.Spec.TeamRef == nil || m.Spec.TeamRef.Name != teamName {
			continue
		}
		role := agentRole(m)
		members = append(members, kubeadpv1alpha1.TeamMember{
			Name:  m.Name,
			Role:  role,
			Ready: m.Status.Ready,
		})
		if role == kubeadpv1alpha1.AgentRoleOrchestrator {
			orchestrators++
		} else {
			workers++
		}
	}

	sort.Slice(members, func(i, j int) bool {
		return members[i].Name < members[j].Name
	})

	team := &kubeadpv1alpha1.TeamStatus{
		Group:      teamName,
		SecretName: KubeadpSecretNameFor(agent),
		Members:    members,
	}
	team.TokenEpoch = r.teamTokenEpoch(ctx, agent)

	valid, reason, message := teams.TeamValidity(teamName, len(members), orchestrators, workers)
	if valid {
		// Shape is correct; the controller does not gate on member readiness, so
		// the team is valid. Keep the historical reason and message.
		reason = TeamReasonValid
		message = fmt.Sprintf("team %q has %d orchestrator(s) and %d worker(s)", teamName, orchestrators, workers)
	}
	return team, reason, message
}

// teamTokenEpoch returns a short fingerprint of the group Secret's api-token so the
// tokenEpoch changes when the Secret is rotated (deleted and recreated). It returns
// an empty string when the Secret is not yet present.
func (r *AgentReconciler) teamTokenEpoch(ctx context.Context, agent *kubeadpv1alpha1.Agent) string {
	secret := &corev1.Secret{}
	key := client.ObjectKey{Name: KubeadpSecretNameFor(agent), Namespace: agent.Namespace}
	if err := r.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return ""
		}
		return ""
	}
	token, ok := secret.Data[KubeadpAPITokenKey]
	if !ok {
		return ""
	}
	sum := sha256.Sum256(token)
	return fmt.Sprintf("%x", sum[:8])
}

// teamChanged reports whether the previous and next TeamStatus differ.
func teamChanged(prev, next *kubeadpv1alpha1.TeamStatus) bool {
	if (prev == nil) != (next == nil) {
		return true
	}
	if prev == nil {
		return false
	}
	if prev.Group != next.Group || prev.SecretName != next.SecretName || prev.TokenEpoch != next.TokenEpoch {
		return true
	}
	if len(prev.Members) != len(next.Members) {
		return true
	}
	for i := range prev.Members {
		a, b := prev.Members[i], next.Members[i]
		if a.Name != b.Name || a.Role != b.Role || a.Ready != b.Ready {
			return true
		}
	}
	return false
}
