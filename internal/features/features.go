// Copyright Contributors to the kubeadp project

// Package features computes the effective feature set for a scope (cluster,
// team, agent, job, session, project) from KubeadpConfig, Team, Agent,
// object state, and caller RBAC.
package features

import (
	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// FeatureState describes whether a feature is enabled, can be enabled via a
// configuration flow, or is unavailable.
type FeatureState struct {
	Enabled    bool   `json:"enabled"`
	Reason     string `json:"reason,omitempty"`
	ConfigFlow string `json:"configFlow,omitempty"`
}

// ScopeInput holds the resources used to compute effective features.
type ScopeInput struct {
	Config  *kubeadpv1alpha1.KubeadpConfig
	Team    *kubeadpv1alpha1.Team
	Agent   *kubeadpv1alpha1.Agent
	Job     *kubeadpv1alpha1.Job
	Session *kubeadpv1alpha1.AgentSession
	Project *kubeadpv1alpha1.Project
}

// Compute returns the effective feature map for the given ScopeInput.
func Compute(in ScopeInput) map[string]FeatureState {
	out := make(map[string]FeatureState)

	// Team A2A
	if in.Team != nil {
		a2aEnabled := in.Team.Spec.A2A == nil || in.Team.Spec.A2A.Enabled == nil || *in.Team.Spec.A2A.Enabled
		out["team.a2a"] = FeatureState{
			Enabled:    a2aEnabled,
			ConfigFlow: "team-a2a",
		}
		out["team.quota"] = FeatureState{
			Enabled:    in.Team.Spec.Defaults != nil && in.Team.Spec.Defaults.Quota != nil,
			ConfigFlow: "enable-quota",
		}
	}

	// Agent features
	if in.Agent != nil {
		isWorker := in.Agent.Spec.Role != kubeadpv1alpha1.AgentRoleOrchestrator
		isOrchestrator := in.Agent.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator

		out["agent.createJob"] = FeatureState{
			Enabled: isWorker && in.Agent.Status.Ready && !in.Agent.Spec.Suspend && in.Agent.Spec.TeamRef != nil,
			Reason:  "Requires ready worker Agent in a Team",
		}
		out["agent.createSession"] = FeatureState{
			Enabled: isOrchestrator && in.Agent.Status.Ready,
			Reason:  "Requires ready orchestrator Agent",
		}
		out["agent.terminal"] = FeatureState{
			Enabled:    isWorker && in.Agent.Status.Ready,
			ConfigFlow: "enable-terminal",
		}
		out["agent.share"] = FeatureState{
			Enabled:    in.Agent.Spec.Share != nil && in.Agent.Spec.Share.Enabled,
			ConfigFlow: "enable-share",
		}
		out["agent.persistence"] = FeatureState{
			Enabled:    in.Agent.Spec.Persistence != nil,
			ConfigFlow: "enable-persistence",
		}
		out["agent.standby"] = FeatureState{
			Enabled:    in.Agent.Spec.Standby != nil,
			ConfigFlow: "enable-standby",
		}
		out["agent.quota"] = FeatureState{
			Enabled:    in.Agent.Spec.Quota != nil,
			ConfigFlow: "enable-quota",
		}
		out["agent.models"] = FeatureState{
			Enabled: in.Agent.Status.Worker != nil && len(in.Agent.Status.Worker.Models) > 0,
		}
		var engine string
		if in.Agent.Spec.Engine != nil {
			engine = string(*in.Agent.Spec.Engine)
		}
		out["agent.remoteControl"] = FeatureState{
			Enabled: engine == "claude-code" || engine == "opencode",
		}
		out["agent.auth"] = FeatureState{
			Enabled: isWorker,
		}
	}

	// Job features
	if in.Job != nil {
		workerLost := in.Job.Status.Worker != nil && in.Job.Status.Worker.Status == "lost"
		out["job.diff"] = FeatureState{Enabled: !workerLost}
		out["job.files"] = FeatureState{Enabled: !workerLost}
		out["job.todo"] = FeatureState{Enabled: !workerLost}
		out["job.retry"] = FeatureState{Enabled: in.Job.Status.Phase == "Failed" || in.Job.Status.Phase == "Completed"}
		out["job.kill"] = FeatureState{Enabled: in.Job.Status.Phase == "Running" || in.Job.Status.Phase == "Pending"}
		out["job.message"] = FeatureState{Enabled: in.Job.Status.Phase == "Running" && !workerLost}
	}

	return out
}
