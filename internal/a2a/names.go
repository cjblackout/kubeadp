// Copyright Contributors to the kubeadp project

package a2a

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const maxK8sNameLen = 63

// boundedK8sName returns prefix+name if it fits within 63 characters; otherwise
// it truncates and appends an 8-character SHA-256 suffix so names stay within
// Kubernetes DNS label limits and remain collision-free.
func boundedK8sName(prefix, name string) string {
	full := prefix + name
	if len(full) <= maxK8sNameLen {
		return full
	}
	sum := sha256.Sum256([]byte(full))
	suffix := "-" + hex.EncodeToString(sum[:4]) // 9 chars
	keep := maxK8sNameLen - len(suffix)
	if keep < len(prefix) {
		keep = len(prefix)
	}
	truncated := strings.TrimRight(full[:keep], "-")
	return truncated + suffix
}

// AgentSAName returns the operator-managed ServiceAccount name for an Agent.
func AgentSAName(agentName string) string {
	return boundedK8sName(AgentSAPrefix, agentName)
}

// SessionSAName returns the ServiceAccount and bound Secret name for an AgentSession.
func SessionSAName(sessionName string) string {
	return boundedK8sName(SessionSAPrefix, sessionName)
}

// JobSAName returns the ServiceAccount and bound Secret name for a Job.
func JobSAName(jobName string) string {
	return boundedK8sName(JobSAPrefix, jobName)
}
