// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AgentSessionPhase defines the lifecycle phase of an AgentSession.
// +kubebuilder:validation:Enum=Pending;Running;Stopped;Failed
type AgentSessionPhase string

const (
	// AgentSessionPhasePending indicates the session is scheduled or preparing to launch.
	AgentSessionPhasePending AgentSessionPhase = "Pending"
	// AgentSessionPhaseRunning indicates the session supervisor process is currently active.
	AgentSessionPhaseRunning AgentSessionPhase = "Running"
	// AgentSessionPhaseStopped indicates the session was manually stopped or paused.
	AgentSessionPhaseStopped AgentSessionPhase = "Stopped"
	// AgentSessionPhaseFailed indicates the session crashed repeatedly or failed health checks.
	AgentSessionPhaseFailed AgentSessionPhase = "Failed"
)

// SessionRepo is the repository cloned as the session workdir.
type SessionRepo struct {
	// URL of the Git repository.
	// Credentials belong in secretRef, an http(s) address with user information is refused.
	// +kubebuilder:validation:Pattern=`^(https?://[^/?#@]+([/?#].*)?|(ssh|git|file)://.+|[^:/@]+@[^:/@]+:.+|/.+)$`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=2048
	URL string `json:"url"`

	// Ref is the branch or tag to clone (default: the remote default branch).
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Ref string `json:"ref,omitempty"`

	// SecretRef references a Secret with Git credentials (username/password or
	// token keys, as for Git contexts). They reach git only through a credential
	// helper environment, never through .git/config or the URL.
	// +optional
	SecretRef *GitSecretReference `json:"secretRef,omitempty"`
}

// SessionGrants is the supervisor grants schema (kubeadp-agent SPEC 6.4): what a
// sandboxed session may additionally see.
type SessionGrants struct {
	// ROPaths are absolute paths readable inside the sandbox.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=1024
	// +kubebuilder:validation:XValidation:rule="self.all(p, p.startsWith('/') && p != '/' && !p.contains('..') && p != '/proc' && !p.startsWith('/proc/') && p != '/dev' && !p.startsWith('/dev/'))",message="paths must be absolute and must not be /, /proc, /dev or contain .."
	ROPaths []string `json:"roPaths,omitempty"`

	// RWPaths are absolute paths writable inside the sandbox.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=1024
	// +kubebuilder:validation:XValidation:rule="self.all(p, p.startsWith('/') && p != '/' && !p.contains('..') && p != '/proc' && !p.startsWith('/proc/') && p != '/dev' && !p.startsWith('/dev/'))",message="paths must be absolute and must not be /, /proc, /dev or contain .."
	RWPaths []string `json:"rwPaths,omitempty"`

	// Env lists environment variable names or trailing-star globs passed into the sandbox.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=128
	// +kubebuilder:validation:items:MaxLength=128
	// +kubebuilder:validation:items:Pattern=`^[A-Za-z_][A-Za-z0-9_]*\*?$`
	Env []string `json:"env,omitempty"`
}

// AgentSessionSpec defines the desired state of an AgentSession.
// Sessions exist on orchestrator Agents only. Adding or changing a session
// rewrites the supervisor configuration, which the supervisor reads at start,
// so the orchestrator pod restarts.
// +kubebuilder:validation:XValidation:rule="!(has(self.sandbox) && !self.sandbox && has(self.grants))",message="grants require sandbox=true"
type AgentSessionSpec struct {
	// DisplayName is a human readable name, shown in the console and CLI. It is
	// independent of the object Name: it may be changed at any time without
	// restarting or renaming the session. When a session is created through the
	// server with a display name but no explicit name, the server derives the
	// object Name from the display name.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[^\p{Cc}]*$`
	DisplayName string `json:"displayName,omitempty"`

	// AgentRef specifies the orchestrator Agent running the session.
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="agentRef is immutable"
	AgentRef LocalAgentReference `json:"agentRef"`

	// Project names the Project this session belongs to. The Project must be attached to the
	// Agent named in agentRef.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="project is immutable"
	Project string `json:"project,omitempty"`

	// AcceptTerms accepts the terms of service of the engine for this session.
	// With false, an Antigravity session does not start (condition EngineSetupRequired
	// of the Agent). Jobs always accept the terms of their engine.
	// +required
	// +kubebuilder:default=true
	AcceptTerms *bool `json:"acceptTerms,omitempty"`

	// Model is the model of the session. A changed model restarts the session.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Model string `json:"model,omitempty"`

	// Repository names the repository of the Project the session works on. The
	// session gets its own copy, on its own branch. When empty, the Project must
	// have exactly one repository, otherwise the session stays Pending with
	// reason RepositoryRequired.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Repository string `json:"repository,omitempty"`

	// BaseBranch is the branch the session starts from. Default: baseBranch of the
	// repository in the Project. It is read once, when the session is created.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	BaseBranch string `json:"baseBranch,omitempty"`

	// Repo is the repository setting of 2026.12.1: a clone of this address at
	// /workspace/sessions/<name>, independent of the Project. Use repository
	// for new sessions. The clone init container keeps the folder in step
	// with this setting: a changed url moves the old clone aside in the same
	// directory (named with the time, never deleted) and clones the new
	// repository, named on the Supervised condition (reason RepoMovedAside)
	// and in one event; a changed ref is fetched and checked out only when
	// nothing can be lost (otherwise Applied stays False, reason
	// RefChangeBlocked, naming the reason and the way out); an unchanged
	// repository is left untouched, and a clone cut off in the middle is
	// repaired instead of re-cloned.
	// +optional
	Repo *SessionRepo `json:"repo,omitempty"`

	// SessionID is the id of the conversation in the engine, to continue an
	// existing one. Default: derived from status.id.
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`
	SessionID string `json:"sessionId,omitempty"`

	// RemoteName is the remote-control name (default <agent>-<name>).
	// Antigravity chooses its own name.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	RemoteName string `json:"remoteName,omitempty"`

	// RemoteControl enables the session's native remote-control pairing. The
	// controller defaults it to true for the Claude Code and Antigravity
	// engines and always keeps it off for OpenCode, so the field has no CRD
	// default; set it to false to opt a supported session out.
	// +optional
	RemoteControl *bool `json:"remoteControl,omitempty"`

	// ClaudeArgs are the engine arguments. Default:
	// --dangerously-skip-permissions. Remote control is rendered separately
	// (see RemoteControl); the engine adds its own option.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=512
	ClaudeArgs []string `json:"claudeArgs,omitempty"`

	// Instructions selects the per-session instruction file, mounted as
	// /etc/kubeadp-agent/instructions/sessions/<name>.md.
	// +optional
	Instructions *corev1.ConfigMapKeySelector `json:"instructions,omitempty"`

	// Sandbox indicates whether the session runs under sandbox containment. Default true.
	// +optional
	Sandbox *bool `json:"sandbox,omitempty"`

	// Grants re-expose selected resources to a sandboxed session.
	// +optional
	Grants *SessionGrants `json:"grants,omitempty"`

	// Contexts provides additional context for this session.
	// +optional
	Contexts []ContextItem `json:"contexts,omitempty"`

	// Skills configures external skills for this session.
	// +optional
	Skills []SkillSource `json:"skills,omitempty"`

	// MCPServers configures MCP servers for this session.
	// +optional
	// +listType=map
	// +listMapKey=name
	MCPServers []MCPServerSpec `json:"mcpServers,omitempty"`

	// ReadinessPollSecs specifies auth-readiness check interval in seconds.
	// +optional
	// +kubebuilder:validation:Minimum=1
	ReadinessPollSecs *int32 `json:"readinessPollSecs,omitempty"`

	// HangTimeoutSecs specifies silent-PTY seconds before kill+restart (0 = disabled).
	// +optional
	// +kubebuilder:validation:Minimum=0
	HangTimeoutSecs *int32 `json:"hangTimeoutSecs,omitempty"`

	// KillGraceSecs specifies SIGTERM to SIGKILL grace period in seconds.
	// +optional
	// +kubebuilder:validation:Minimum=1
	KillGraceSecs *int32 `json:"killGraceSecs,omitempty"`

	// MaxCrashes specifies crashes within crashWindowSecs before marking the session failed (0 = unlimited).
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxCrashes *int32 `json:"maxCrashes,omitempty"`

	// CrashWindowSecs specifies the crash-threshold window in seconds.
	// +optional
	// +kubebuilder:validation:Minimum=1
	CrashWindowSecs *int32 `json:"crashWindowSecs,omitempty"`

	// FailedCooldownSecs specifies how long a failed session stays failed before retrying.
	// +optional
	// +kubebuilder:validation:Minimum=1
	FailedCooldownSecs *int32 `json:"failedCooldownSecs,omitempty"`

	// Suspended stops the session through the supervisor sessions API (no pod restart).
	// +optional
	Suspended bool `json:"suspended,omitempty"`

	// Hindsight configures Hindsight memory for this session.
	// +optional
	Hindsight *SessionHindsight `json:"hindsight,omitempty"`

	// Credentials attach Secrets of the namespace to this session only, over the
	// daemon's private per-run directory. They are never mounted into the Agent
	// pod, stored in the state database, or written to logs.
	// +optional
	// +kubebuilder:validation:MaxItems=12
	Credentials []Credential `json:"credentials,omitempty"`

	// Access declares the Kubernetes access granted to this session's own
	// ServiceAccount. The session's Agent access is not inherited.
	// +optional
	Access *AccessSpec `json:"access,omitempty"`

	// Share configures a shareable terminal link for this AgentSession.
	// When enabled, the controller generates a cryptographic share token and stores it
	// in a Secret. The kubeadp server exposes a standalone terminal page at
	// /s/{token} that requires no Kubernetes credentials.
	// Read-only by default (readOnly defaults to true).
	// +optional
	Share *ShareConfig `json:"share,omitempty"`
}

// LocalAgentReference contains enough information to let you locate the referenced Agent in the same namespace.
type LocalAgentReference struct {
	// Name of the referent.
	Name string `json:"name"`
}

// AgentSessionFinalizer keeps an AgentSession until its live daemon session is deleted.
const AgentSessionFinalizer = "kubeadp.io/agent-session"

// AgentSessionStatus defines the observed state of an AgentSession.
type AgentSessionStatus struct {
	// Phase is the high-level lifecycle status of the session.
	// +optional
	Phase AgentSessionPhase `json:"phase,omitempty"`

	// PID is the operating system process ID on the agent container.
	// +optional
	PID *int `json:"pid,omitempty"`

	// StartTime is RFC3339 timestamp when the session started.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// UptimeSecs is the elapsed seconds the session has been continuously running.
	// +optional
	UptimeSecs int64 `json:"uptimeSecs,omitempty"`

	// RestartCount is how many times the process has been restarted by the supervisor.
	// +optional
	RestartCount int `json:"restartCount,omitempty"`

	// LastExitReason describes the exit code or signal from the last termination.
	// +optional
	LastExitReason string `json:"lastExitReason,omitempty"`

	// LastHealthResult describes the outcome of the latest readiness/health check.
	// +optional
	LastHealthResult string `json:"lastHealthResult,omitempty"`

	// Paused indicates if the session is currently paused.
	// +optional
	Paused bool `json:"paused,omitempty"`

	// Controlled indicates whether the session process is currently running
	// under the supervisor's control.
	// +optional
	Controlled bool `json:"controlled,omitempty"`

	// Engine reported by the worker daemon.
	// +optional
	Engine string `json:"engine,omitempty"`

	// HindsightBank is the effective Hindsight memory bank for this session (from its Project).
	// +optional
	HindsightBank string `json:"hindsightBank,omitempty"`

	// HindsightMemory reports Hindsight memory save status for this session.
	// +optional
	HindsightMemory *HindsightMemoryStatus `json:"hindsightMemory,omitempty"`

	// EngineReady is reported for server-backed engines requiring warm-up.
	// +optional
	EngineReady *bool `json:"engineReady,omitempty"`

	// AppliedAt is the timestamp when the session configuration was last applied live to the daemon.
	// +optional
	AppliedAt *metav1.Time `json:"appliedAt,omitempty"`

	// Source indicates where the daemon loaded the session from ("file" or "api").
	// +optional
	Source string `json:"source,omitempty"`

	// ID is the id of the session. It names the folder and the branch.
	// +optional
	ID string `json:"id,omitempty"`

	// Repository is the repository of the Project the session has a copy of.
	// +optional
	Repository string `json:"repository,omitempty"`

	// Branch is the branch the session started on.
	// +optional
	Branch string `json:"branch,omitempty"`

	// BaseBranch is the branch the session was created from.
	// +optional
	BaseBranch string `json:"baseBranch,omitempty"`

	// SessionID is the id of the conversation in the engine.
	// +optional
	SessionID string `json:"sessionId,omitempty"`

	// RemoteControl reports the state of the session's remote control.
	// +optional
	RemoteControl *AgentSessionRemoteControlStatus `json:"remoteControl,omitempty"`

	// WorkDir is the session workdir inside the orchestrator pod.
	// +optional
	WorkDir string `json:"workDir,omitempty"`

	// ConfigHash is the hash of this session's rendered supervisor entry.
	// +optional
	ConfigHash string `json:"configHash,omitempty"`

	// LastAppliedRepo records the repository the orchestrator pod last rolled
	// with for this session (encoded as url|ref|secret). A spec.repo change
	// that differs from it requires an orchestrator pod roll.
	// +optional
	LastAppliedRepo string `json:"lastAppliedRepo,omitempty"`

	// LastAppliedInstructions records the instructions selector the orchestrator
	// pod last rolled with for this session (encoded as name|key|optional). A
	// spec.instructions change that differs from it requires an orchestrator pod roll.
	// +optional
	LastAppliedInstructions string `json:"lastAppliedInstructions,omitempty"`

	// Conditions represent the latest available observations of the session's state.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Effective reports the resolved settings and their origins (session > project > agent > config).
	// +optional
	Effective *RunEffectiveSettings `json:"effective,omitempty"`

	// Credentials reports the effective per-run credentials and their origins
	// (project or session). Secret values are never stored here.
	// +optional
	// +listType=atomic
	Credentials []RunCredentialStatus `json:"credentials,omitempty"`

	// Access reports the observed state of the Kubernetes access granted to
	// this session's ServiceAccount.
	// +optional
	Access *AccessStatus `json:"access,omitempty"`

	// Share contains the status of the share link feature.
	// +optional
	Share *ShareStatus `json:"share,omitempty"`
}

// Remote-control states reported in AgentSessionStatus.RemoteControl.State.
// The controller sets NotSupported, Off and Pending from the session spec and
// the agent's engine; the daemon updates the entry to On or Unavailable once
// it knows whether the connection exists, and fills in Name and URL.
const (
	// RemoteControlStateNotSupported: the engine cannot do remote control (OpenCode).
	RemoteControlStateNotSupported = "NotSupported"
	// RemoteControlStateOff: remote control is switched off for this session.
	RemoteControlStateOff = "Off"
	// RemoteControlStatePending: remote control is switched on but the daemon
	// has not reported the connection yet.
	RemoteControlStatePending = "Pending"
	// RemoteControlStateOn: the daemon reported the remote-control connection;
	// Name and URL are filled in.
	RemoteControlStateOn = "On"
	// RemoteControlStateUnavailable: the daemon reported that the
	// remote-control connection is not available.
	RemoteControlStateUnavailable = "Unavailable"
)

// AgentSessionRemoteControlStatus reports the state of the session's remote
// control. State is NotSupported when the engine cannot do remote control
// (OpenCode), Off when it is switched off, and Pending when it is switched on
// and the daemon has not reported the connection yet; the daemon updates it to
// On or Unavailable and fills in Name and URL.
type AgentSessionRemoteControlStatus struct {
	// State is the remote-control state (NotSupported, Off, Pending, On,
	// Unavailable).
	// +optional
	State string `json:"state,omitempty"`
	// Name is the remote-control name, known once the daemon reports it.
	// +optional
	Name string `json:"name,omitempty"`
	// URL is the remote-control URL, known once the daemon reports it.
	// +optional
	URL string `json:"url,omitempty"`
	// Message is a human-readable detail (for example why it is not supported).
	// +optional
	Message string `json:"message,omitempty"`
}

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=ags
// +kubebuilder:validation:XValidation:rule="!self.metadata.name.matches('^([0-9a-f]{8}|[0-9a-f]{12})$')",message="session names must not look like an ID (8 or 12 hexadecimal characters)"
// +kubebuilder:printcolumn:JSONPath=`.spec.agentRef.name`,name="Agent",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.phase`,name="Status",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.engine`,name="Engine",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.pid`,name="PID",type=integer,priority=1
// +kubebuilder:printcolumn:JSONPath=`.status.restartCount`,name="Restarts",type=integer,priority=1
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date

// AgentSession manages a long-running, supervised interactive agent session on an Agent pod.
type AgentSession struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AgentSessionSpec   `json:"spec,omitempty"`
	Status AgentSessionStatus `json:"status,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:object:root=true

// AgentSessionList contains a list of AgentSessions.
type AgentSessionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentSession `json:"items"`
}
