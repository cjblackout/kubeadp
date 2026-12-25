// Copyright Contributors to the kubeadp project

package v1alpha1

import "slices"

// AgentHost names one workload kind an Agent can host.
// +kubebuilder:validation:Enum=jobs;sessions
type AgentHost string

const (
	// AgentHostJobs allows the Agent to run Jobs.
	AgentHostJobs AgentHost = "jobs"
	// AgentHostSessions allows the Agent to host interactive AgentSessions.
	AgentHostSessions AgentHost = "sessions"
)

// AllAgentHosts returns both workload kinds in canonical order.
func AllAgentHosts() []AgentHost {
	return []AgentHost{AgentHostJobs, AgentHostSessions}
}

// EffectiveHosts normalizes a raw hosts slice into canonical order (jobs, sessions).
// An empty slice defaults to both jobs and sessions so upgraded objects whose
// removed spec.role field was dropped by the API server keep hosting their workloads.
func EffectiveHosts(hosts []AgentHost) []AgentHost {
	if len(hosts) == 0 {
		return AllAgentHosts()
	}
	var hasJobs, hasSessions bool
	for _, h := range hosts {
		switch h {
		case AgentHostJobs:
			hasJobs = true
		case AgentHostSessions:
			hasSessions = true
		}
	}
	out := make([]AgentHost, 0, 2)
	if hasJobs {
		out = append(out, AgentHostJobs)
	}
	if hasSessions {
		out = append(out, AgentHostSessions)
	}
	if len(out) == 0 {
		return AllAgentHosts()
	}
	return out
}

// HostsContains reports whether hosts contains target.
func HostsContains(hosts []AgentHost, target AgentHost) bool {
	return slices.Contains(hosts, target)
}

// HostsEqual reports whether two host slices represent the same effective set.
func HostsEqual(a, b []AgentHost) bool {
	return slices.Equal(EffectiveHosts(a), EffectiveHosts(b))
}

// HostsStrings converts a slice of AgentHost values to strings.
func HostsStrings(hosts []AgentHost) []string {
	eff := EffectiveHosts(hosts)
	out := make([]string, len(eff))
	for i, h := range eff {
		out[i] = string(h)
	}
	return out
}

// EffectiveHosts returns the host set currently in use for the Agent.
// status.hosts is authoritative once the controller has written it so a blocked
// change to spec.hosts or the template never takes effect prematurely.
// Before status.hosts is populated, spec.hosts is used, otherwise both jobs and sessions.
func (a *Agent) EffectiveHosts() []AgentHost {
	if a == nil {
		return AllAgentHosts()
	}
	if len(a.Status.Hosts) > 0 {
		return EffectiveHosts(a.Status.Hosts)
	}
	if len(a.Spec.Hosts) > 0 {
		return EffectiveHosts(a.Spec.Hosts)
	}
	return AllAgentHosts()
}

// HostsJobs reports whether the Agent hosts jobs.
func (a *Agent) HostsJobs() bool {
	return HostsContains(a.EffectiveHosts(), AgentHostJobs)
}

// HostsSessions reports whether the Agent hosts sessions.
func (a *Agent) HostsSessions() bool {
	return HostsContains(a.EffectiveHosts(), AgentHostSessions)
}

// SessionsConfig returns the effective session configuration block, falling back
// to the deprecated spec.orchestrator field when spec.sessions is unset.
func (s *AgentSpec) SessionsConfig() *OrchestratorConfig {
	if s.Sessions != nil {
		return s.Sessions
	}
	return s.Orchestrator
}

// SessionsConfig returns the effective session configuration block of a template,
// falling back to the deprecated spec.orchestrator field when spec.sessions is unset.
func (s *AgentTemplateSpec) SessionsConfig() *OrchestratorConfig {
	if s.Sessions != nil {
		return s.Sessions
	}
	return s.Orchestrator
}
