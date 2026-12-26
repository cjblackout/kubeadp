// Copyright Contributors to the kubeadp project

package a2a

import "time"

const (
	// DefaultMeshAudience is the primary A2A mesh audience.
	DefaultMeshAudience = "kubeadp-mesh"
	// DefaultServerAudience is the audience the operator REST API (the server
	// accepts. It is projected in the same SA token volume as the mesh audience
	// so one token works for both the mesh and the operator control plane.
	DefaultServerAudience = "kubeadp-server"

	// MeshTokenExpirationSeconds is the TokenRequest / projected token lifetime (10 minutes, Kubernetes minimum is 600s).
	MeshTokenExpirationSeconds int64 = 600
	// MeshTokenTTL is the Go duration equivalent of MeshTokenExpirationSeconds.
	MeshTokenTTL = 10 * time.Minute

	// DefaultIssuer is the operator identity stamped on compiled policy bundles
	// (bundle.operator). It is the original A2A credential issuer name kept for
	// the trust-domain label and audit; there is no signing key (v2).
	DefaultIssuer = "kubeadp-operator"

	// SessionSAPrefix is the ServiceAccount / bound Secret name prefix for AgentSessions.
	SessionSAPrefix = "kubeadp-session-"
	// JobSAPrefix is the ServiceAccount / bound Secret name prefix for Jobs.
	JobSAPrefix = "kubeadp-job-"
	// AgentSAPrefix is the ServiceAccount name prefix for the operator-managed per-Agent accounts.
	AgentSAPrefix = "kubeadp-agent-"
	// LabelLineage marks a principal (Job or AgentSession) as a member of
	// an operator-attested A2A lineage rooted at the given UID.
	LabelLineage = "kubeadp.io/a2a-lineage"

	// LabelManaged marks an A2APolicy as operator-managed (reverted if edited,
	// garbage collected by its owner).
	LabelManaged = "kubeadp.io/managed"
)
