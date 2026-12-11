// Copyright Contributors to the kubeadp project

package a2a

import "time"

const (
	// DefaultMeshAudience is the primary A2A mesh audience.
	DefaultMeshAudience = "kubeadp-mesh"
	// DefaultServerAudience is the audience the operator REST API (the server)
	// accepts. It is projected in the same SA token volume as the mesh audience
	// so one token works for both the mesh and the operator control plane.
	DefaultServerAudience = "kubeadp-server"

	// MeshTokenExpirationSeconds is the TokenRequest / projected token lifetime (10 minutes, Kubernetes minimum is 600s).
	MeshTokenExpirationSeconds int64 = 600
	// MeshTokenTTL is the Go duration equivalent of MeshTokenExpirationSeconds.
	MeshTokenTTL = 10 * time.Minute

	// SessionSAPrefix is the ServiceAccount / bound Secret name prefix for AgentSessions.
	SessionSAPrefix = "kubeadp-session-"
	// JobSAPrefix is the ServiceAccount / bound Secret name prefix for Jobs.
	JobSAPrefix = "kubeadp-job-"
	// AgentSAPrefix is the ServiceAccount name prefix for Agents when not explicitly set.
	AgentSAPrefix = "kubeadp-agent-"
)
