// Copyright Contributors to the kubeadp project

package a2a

import (
	"github.com/cjblackout/kubeadp/internal/names"
)

// AgentSAName returns the operator-managed ServiceAccount name for an Agent.
func AgentSAName(agentName string) string {
	return names.Bounded(AgentSAPrefix + agentName)
}

// SessionSAName returns the ServiceAccount and bound Secret name for an AgentSession.
func SessionSAName(sessionName string) string {
	return names.Bounded(SessionSAPrefix + sessionName)
}

// JobSAName returns the ServiceAccount and bound Secret name for a Job.
func JobSAName(jobName string) string {
	return names.Bounded(JobSAPrefix + jobName)
}
