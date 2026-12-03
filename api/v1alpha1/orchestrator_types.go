// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AgentRole selects which kubeadp-agent daemon an Agent pod runs.
// +kubebuilder:validation:Enum=worker;orchestrator
type AgentRole string

const (
	// AgentRoleWorker runs `kubeadp-agent worker` (default).
	AgentRoleWorker AgentRole = "worker"
	// AgentRoleOrchestrator runs `kubeadp-agent orchestrator`: the supervisor of
	// interactive sessions that also re-exports the worker job API.
	AgentRoleOrchestrator AgentRole = "orchestrator"
)

// ConfigMapReference references a ConfigMap in the Agent's namespace.
type ConfigMapReference struct {
	// Name of the ConfigMap.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// OrchestratorA2AConfig configures the agent-to-agent surface of an orchestrator.
type OrchestratorA2AConfig struct {
	// Enabled exposes the A2A surface (default true).
	// +optional
	// +kubebuilder:default=true
	Enabled *bool `json:"enabled,omitempty"`

	// Port is the listen port of the orchestrator API and A2A surface (default 8002).
	// Exported as AGENT_ORCHESTRATE_LISTEN=0.0.0.0:<port> and exposed on the Agent Service.
	// +optional
	// +kubebuilder:default=8002
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`

	// Labels are added to the Agent Service (peer discovery, for example
	// a2a.example.com/agent: "true").
	// +optional
	// +kubebuilder:validation:MaxProperties=16
	Labels map[string]string `json:"labels,omitempty"`
}

// OrchestratorWebTerminalConfig exposes a ttyd web terminal (opt-in).
type OrchestratorWebTerminalConfig struct {
	// Enabled starts ttyd next to the orchestrator and exposes it on the Agent Service.
	// Requires a ttyd binary in the image (the kubeadp-agent image ships one).
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Port is the ttyd listen port (default 8443).
	// +optional
	// +kubebuilder:default=8443
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`
}

// OrchestratorPreviewConfig exposes a port range of the pod on a second Service
// named <agent>-preview.
// +kubebuilder:validation:XValidation:rule="self.portEnd >= self.portStart",message="portEnd must be >= portStart"
// +kubebuilder:validation:XValidation:rule="self.portEnd - self.portStart < 100",message="at most 100 preview ports"
type OrchestratorPreviewConfig struct {
	// PortStart is the first port of the range.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	PortStart int32 `json:"portStart"`

	// PortEnd is the last port of the range (inclusive).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	PortEnd int32 `json:"portEnd"`
}

// OrchestratorInstructions mounts instruction files read-only at
// /etc/kubeadp-agent/instructions. The ConfigMaps are owned by the user; the
// operator watches them and rolls the Deployment when their data changes.
type OrchestratorInstructions struct {
	// Global selects the key mounted as global.md.
	// +optional
	Global *corev1.ConfigMapKeySelector `json:"global,omitempty"`

	// SessionsFrom references a ConfigMap whose keys session-<name>.md are
	// projected to sessions/<name>.md (a ConfigMap key may not contain '/').
	// +optional
	SessionsFrom *ConfigMapReference `json:"sessionsFrom,omitempty"`
}

// OrchestratorSupervisor holds the global supervisor options of
// kubeadp-agent DOCS section 5.5.
type OrchestratorSupervisor struct {
	// HeartbeatIntervalSecs is the heartbeat write interval.
	// +optional
	// +kubebuilder:validation:Minimum=1
	HeartbeatIntervalSecs *int32 `json:"heartbeatIntervalSecs,omitempty"`

	// StaleHeartbeatSecs is the heartbeat age after which the status probe reports stale.
	// +optional
	// +kubebuilder:validation:Minimum=1
	StaleHeartbeatSecs *int32 `json:"staleHeartbeatSecs,omitempty"`

	// ShutdownGraceSecs is the grace before SIGKILL on supervisor shutdown.
	// +optional
	// +kubebuilder:validation:Minimum=1
	ShutdownGraceSecs *int32 `json:"shutdownGraceSecs,omitempty"`

	// DefaultSandbox is the sandbox setting of generated sessions.
	// +optional
	DefaultSandbox *bool `json:"defaultSandbox,omitempty"`

	// ClaudeSessionArgs are extra arguments appended to every session invocation
	// (CLAUDE_SESSION_ARGS).
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	ClaudeSessionArgs string `json:"claudeSessionArgs,omitempty"`

	// LegacySessionPrefix is the session prefix generated sessions used before
	// the current derivation (CLAUDE_LEGACY_SESSION_PREFIX). When set, a
	// workspace that stored transcripts or state under it keeps its old session
	// id and remote prefix; new workspaces use the current derivation.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	LegacySessionPrefix string `json:"legacySessionPrefix,omitempty"`

	// DefaultSessionEngine is the engine of sessions that do not set one
	// (default_session_engine). Falls back to spec.engine.
	// +optional
	DefaultSessionEngine *AgentEngine `json:"defaultSessionEngine,omitempty"`

	// ClaudeConfigDir is the base Claude configuration directory.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	// +kubebuilder:validation:XValidation:rule="self.startsWith('/') && !self.contains('..')",message="claudeConfigDir must be an absolute path without .."
	ClaudeConfigDir string `json:"claudeConfigDir,omitempty"`
}

// OrchestratorConfig configures an orchestrator Agent (spec.role=orchestrator).
// The operator owns the components it generates from this block: the Service(s),
// the supervisor config ConfigMap and the instruction mounts.
type OrchestratorConfig struct {
	// A2A configures the agent-to-agent surface and the orchestrator listen port.
	// +optional
	A2A *OrchestratorA2AConfig `json:"a2a,omitempty"`

	// WebTerminal exposes a ttyd terminal (opt-in).
	// +optional
	WebTerminal *OrchestratorWebTerminalConfig `json:"webTerminal,omitempty"`

	// Preview exposes a port range on the Service <agent>-preview.
	// +optional
	Preview *OrchestratorPreviewConfig `json:"preview,omitempty"`

	// Instructions mounts the global and per-session instruction files.
	// +optional
	Instructions *OrchestratorInstructions `json:"instructions,omitempty"`

	// Supervisor holds the global supervisor options.
	// +optional
	Supervisor *OrchestratorSupervisor `json:"supervisor,omitempty"`

	// Adoption configures the adoption of jobs started on workers by the orchestrator
	// (agent-run start, jobset identity) that have no Job CR yet.
	// +optional
	Adoption *OrchestratorAdoptionConfig `json:"adoption,omitempty"`
}

// OrchestratorAdoptionConfig controls the adoption reconciler for a peer group's workers.
type OrchestratorAdoptionConfig struct {
	// Enabled turns job adoption on or off for the peer group. Default true.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// MaxActiveJobs caps how many adopted Jobs the peer group's workers may have in
	// aggregate at once. Beyond it, new adoptions pause and the orchestrator Agents
	// report the AdoptionCapped condition. Default 200.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxActiveJobs int32 `json:"maxActiveJobs,omitempty"`
}

// OrchestratorStatus reports the operator-managed components of an orchestrator Agent.
type OrchestratorStatus struct {
	// A2AURL is the in-cluster URL peers use (KUBEADP_A2A_URL).
	// +optional
	A2AURL string `json:"a2aURL,omitempty"`

	// PreviewServiceName is the name of the preview Service, if any.
	// +optional
	PreviewServiceName string `json:"previewServiceName,omitempty"`

	// ConfigHash is the hash of the generated supervisor configuration.
	// +optional
	ConfigHash string `json:"configHash,omitempty"`

	// Sessions is the number of AgentSessions rendered into the supervisor configuration.
	// +optional
	Sessions int32 `json:"sessions,omitempty"`

	// RepoSyncRepos is the number of repositories synced by the repo-sync sidecar.
	// +optional
	RepoSyncRepos int32 `json:"repoSyncRepos,omitempty"`

	// DeploymentReady reports whether the orchestrator Deployment has fully rolled out.
	// +optional
	DeploymentReady bool `json:"deploymentReady,omitempty"`

	// RepoSyncReady reports whether the repo-sync sidecar container is ready in the running pod.
	// Absent when no repo-sync sidecar is configured.
	// +optional
	RepoSyncReady *bool `json:"repoSyncReady,omitempty"`

	// Services lists the Services the operator created for the orchestrator Agent.
	// +optional
	Services []string `json:"services,omitempty"`

	// PVCs lists the persistent volume claims created for the orchestrator Agent.
	// +optional
	PVCs []string `json:"pvcs,omitempty"`

	// ObservedAt is the time the component status was last observed.
	// +optional
	ObservedAt metav1.Time `json:"observedAt,omitempty"`
}
