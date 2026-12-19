// Copyright Contributors to the kubeadp project

package teams

import (
	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// A2APolicy represents the full-mesh A2A policy bundle derived from a Team's membership.
type A2APolicy struct {
	Team            string   `json:"team"`
	Namespace       string   `json:"namespace"`
	Enabled         bool     `json:"enabled"`
	Members         []string `json:"members"`
	MaxMessageBytes int64    `json:"maxMessageBytes,omitempty"`
}

// BuildA2APolicy derives the A2A policy bundle for a Team from its members.
// Within a Team, any member can talk to any other member (full mesh); across Teams nothing.
func BuildA2APolicy(team *kubeadpv1alpha1.Team, agents []kubeadpv1alpha1.Agent) A2APolicy {
	enabled := team.Spec.A2A == nil || team.Spec.A2A.Enabled == nil || *team.Spec.A2A.Enabled
	var maxBytes int64
	if team.Spec.A2A != nil && team.Spec.A2A.MaxMessageBytes != nil {
		maxBytes = *team.Spec.A2A.MaxMessageBytes
	}
	var members []string
	for i := range agents {
		ag := &agents[i]
		if ag.Namespace == team.Namespace && ag.Spec.TeamRef != nil && ag.Spec.TeamRef.Name == team.Name {
			members = append(members, ag.Name)
		}
	}
	return A2APolicy{
		Team:            team.Name,
		Namespace:       team.Namespace,
		Enabled:         enabled,
		Members:         members,
		MaxMessageBytes: maxBytes,
	}
}
