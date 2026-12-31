// Copyright Contributors to the kubeadp project

// Package types provides API types for the kubeadp server.
package types

import (
	"encoding/json"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/features"
)

// AgentSessionResponse represents an AgentSession in the API.
type AgentSessionResponse struct {
	Name string `json:"name"`
	// ID names the folder and the branch of the session.
	ID                string                                `json:"id,omitempty"`
	Repository        string                                `json:"repository,omitempty"`
	Branch            string                                `json:"branch,omitempty"`
	BaseBranch        string                                `json:"baseBranch,omitempty"`
	WorkDir           string                                `json:"workDir,omitempty"`
	DisplayName       string                                `json:"displayName"`
	Namespace         string                                `json:"namespace"`
	AgentName         string                                `json:"agentName"`
	Project           string                                `json:"project,omitempty"`
	Engine            string                                `json:"engine,omitempty"`
	Phase             string                                `json:"phase"`
	PID               *int                                  `json:"pid,omitempty"`
	StartTime         *time.Time                            `json:"startTime,omitempty"`
	UptimeSecs        int64                                 `json:"uptimeSecs,omitempty"`
	RestartCount      int                                   `json:"restartCount,omitempty"`
	LastExitReason    string                                `json:"lastExitReason,omitempty"`
	LastHealthResult  string                                `json:"lastHealthResult,omitempty"`
	Paused            bool                                  `json:"paused"`
	Controlled        bool                                  `json:"controlled"`
	EngineReady       *bool                                 `json:"engineReady,omitempty"`
	CreatedAt         time.Time                             `json:"createdAt"`
	Conditions        []Condition                           `json:"conditions,omitempty"`
	ConfigHash        string                                `json:"configHash,omitempty"`
	ResourceVersion   string                                `json:"resourceVersion,omitempty"`
	Generation        int64                                 `json:"generation,omitempty"`
	Access            *kubeadpv1alpha1.AccessSpec           `json:"access,omitempty"`
	AccessStatus      *kubeadpv1alpha1.AccessStatus         `json:"accessStatus,omitempty"`
	Credentials       []kubeadpv1alpha1.Credential          `json:"credentials,omitempty"`
	CredentialsStatus []kubeadpv1alpha1.RunCredentialStatus `json:"credentialsStatus,omitempty"`
	Share             *ShareStatusInfo                      `json:"share,omitempty"`
	// RemoteControl is the session's remote-control state (state, name and
	// URL) as mirrored from the agent program; absent when not set.
	RemoteControl *kubeadpv1alpha1.AgentSessionRemoteControlStatus `json:"remoteControl,omitempty"`
	Spec          *AgentSessionSpecResponse                        `json:"spec,omitempty"`
	// RawSpec is the stored spec so a form can carry along the fields it does not show.
	RawSpec *kubeadpv1alpha1.AgentSessionSpec `json:"rawSpec,omitempty"`
	// Effective reports the resolved run settings and their origins (status.effective).
	Effective *kubeadpv1alpha1.RunEffectiveSettings `json:"effective,omitempty"`
}

// AgentSessionSpecResponse is the session spec as rendered by the dashboard
// (the "Config" view). It mirrors kubeadpv1alpha1.AgentSessionSpec without
// the k8s types.
type AgentSessionSpecResponse struct {
	AgentRef           string   `json:"agentRef"`
	Project            string   `json:"project,omitempty"`
	Repository         string   `json:"repository,omitempty"`
	BaseBranch         string   `json:"baseBranch,omitempty"`
	Model              string   `json:"model,omitempty"`
	RepoURL            string   `json:"repoURL,omitempty"`
	RepoRef            string   `json:"repoRef,omitempty"`
	SessionID          string   `json:"sessionID,omitempty"`
	RemoteName         string   `json:"remoteName,omitempty"`
	ClaudeArgs         []string `json:"claudeArgs,omitempty"`
	InstructionsName   string   `json:"instructionsName,omitempty"`
	InstructionsKey    string   `json:"instructionsKey,omitempty"`
	Sandbox            *bool    `json:"sandbox,omitempty"`
	GrantsROPaths      []string `json:"grantsROPaths,omitempty"`
	GrantsRWPaths      []string `json:"grantsRWPaths,omitempty"`
	GrantsEnv          []string `json:"grantsEnv,omitempty"`
	ReadinessPollSecs  *int32   `json:"readinessPollSecs,omitempty"`
	HangTimeoutSecs    *int32   `json:"hangTimeoutSecs,omitempty"`
	KillGraceSecs      *int32   `json:"killGraceSecs,omitempty"`
	MaxCrashes         *int32   `json:"maxCrashes,omitempty"`
	CrashWindowSecs    *int32   `json:"crashWindowSecs,omitempty"`
	FailedCooldownSecs *int32   `json:"failedCooldownSecs,omitempty"`
	Suspended          bool     `json:"suspended"`
}

// AgentSessionListResponse represents a list of AgentSessions.
type AgentSessionListResponse struct {
	Sessions   []AgentSessionResponse `json:"sessions"`
	Total      int                    `json:"total"`
	Pagination *Pagination            `json:"pagination,omitempty"`
}

// TeamSessionResponse is one session of an orchestrator team member.
type TeamSessionResponse struct {
	Name        string            `json:"name"`
	DisplayName string            `json:"displayName,omitempty"`
	Phase       string            `json:"phase"`
	Engine      string            `json:"engine,omitempty"`
	Restarts    int               `json:"restarts,omitempty"`
	Jobs        []TeamJobResponse `json:"jobs,omitempty"`
}

// TeamJobResponse is one job of a team, listed under its session or worker.
type TeamJobResponse struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	State       string `json:"state"`
}

// TeamMemberResponse is one Agent of a team.
type TeamMemberResponse struct {
	Name         string                `json:"name"`
	Hosts        []string              `json:"hosts"`
	Engine       string                `json:"engine,omitempty"`
	EngineSource string                `json:"engineSource,omitempty"`
	Ready        bool                  `json:"ready"`
	Suspended    bool                  `json:"suspended"`
	ActiveJobs   int                   `json:"activeJobs"`
	Sessions     []TeamSessionResponse `json:"sessions,omitempty"`
}

// TeamJobCountsResponse aggregates the jobs that belong to a team.
type TeamJobCountsResponse struct {
	Running int `json:"running"`
	Queued  int `json:"queued"`
}

// TeamResponse is the computed view of one peer group of a namespace.
type TeamResponse struct {
	Group       string                    `json:"group"`
	Namespace   string                    `json:"namespace,omitempty"`
	Valid       bool                      `json:"valid"`
	Members     []TeamMemberResponse      `json:"members"`
	Jobs        TeamJobCountsResponse     `json:"jobs"`
	Conditions  []Condition               `json:"conditions,omitempty"`
	DisplayName string                    `json:"displayName,omitempty"`
	Description string                    `json:"description,omitempty"`
	Spec        *kubeadpv1alpha1.TeamSpec `json:"spec,omitempty"`
	CreatedAt   *time.Time                `json:"createdAt,omitempty"`
}

// TeamListResponse represents a list of teams.
type TeamListResponse struct {
	Teams []TeamResponse `json:"teams"`
	Total int            `json:"total"`
}

// NamePreviewRequest asks the server for the object Name a create would derive
// from a display name and an agent name, without creating the object.
type NamePreviewRequest struct {
	// DisplayName the human readable name whose derived object Name is asked.
	DisplayName string `json:"displayName"`
	// AgentName the hosting agent whose name is part of the derived Name.
	AgentName string `json:"agentName"`
}

// NamePreviewResponse reports the derived object Name.
type NamePreviewResponse struct {
	// Name the object Name the server would assign for the given inputs.
	Name string `json:"name"`
}

// CreateAgentSessionRequest represents a request to create an AgentSession.
// The engine is always the Agent's resolved engine; it is not settable here.
type CreateAgentSessionRequest struct {
	// Name is the explicit object Name. When empty, the server derives the
	// object Name from DisplayName and AgentName; when both are given it is
	// kept as-is.
	Name string `json:"name,omitempty"`
	// DisplayName is a human readable name, shown in the console and CLI. It is
	// stored in spec.displayName and may be changed at any time without
	// restarting the session.
	DisplayName string `json:"displayName,omitempty"`
	AgentName   string `json:"agentName"`
	// Project names the Project this session belongs to. It must be attached
	// to the Agent named in agentName, otherwise the create answers 400 with
	// code `project_not_attached`.
	Project string `json:"project,omitempty"`
	// Repository names the repository of the Project; required when the
	// Project has several.
	Repository string `json:"repository,omitempty"`
	// BaseBranch is the branch the session starts from; default: the one of
	// the repository in the Project.
	BaseBranch string `json:"baseBranch,omitempty"`
	// Model is the model of the session; a create without one answers 400 with
	// code `model_required`.
	Model            string                      `json:"model,omitempty"`
	Sandbox          *bool                       `json:"sandbox,omitempty"`
	Access           *kubeadpv1alpha1.AccessSpec `json:"access,omitempty"`
	RepoURL          string                      `json:"repoURL,omitempty"`
	RepoRef          string                      `json:"repoRef,omitempty"`
	InstructionsName string                      `json:"instructionsName,omitempty"`
	InstructionsKey  string                      `json:"instructionsKey,omitempty"`
	// Spec is the complete session spec. The short fields above take
	// precedence over the same fields in it; setting both to different
	// values is refused.
	Spec *kubeadpv1alpha1.AgentSessionSpec `json:"spec,omitempty"`
}

// ServerAuthInfo describes the authentication mode of the server
type ServerAuthInfo struct {
	Mode string `json:"mode"`
	User string `json:"user,omitempty"`
}

type ServerInfo struct {
	Version string         `json:"version"`
	Auth    ServerAuthInfo `json:"auth"`
}

// NamespaceList represents a list of namespaces
type NamespaceList struct {
	Namespaces []string `json:"namespaces"`
}

// AgentReference represents a reference to an Agent
type AgentReference struct {
	Name string `json:"name"`
}

// ContextItem represents a context item in the API. It carries the source of
// the context exactly as configured: for a Git context the repository, ref,
// path and the name of the credential Secret; for a URL context the source and
// the name of the credential Secret; for a ConfigMap context the ConfigMap
// name, key and optionality; for a Text context the text. Secret values are
// never included (URL credentials and header values are removed).
type ContextItem struct {
	// Id is a stable, unique identifier for this context within its effective
	// set (its owner, template and projects). The context content endpoint is
	// addressed by this id, so contexts that share a name or have no name are
	// still distinguishable.
	Id          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Text        string `json:"text,omitempty"`
	MountPath   string `json:"mountPath,omitempty"`
	// ConfigMap is the source of a ConfigMap context.
	ConfigMap *ContextConfigMapSource `json:"configMap,omitempty"`
	// Git is the source of a Git context.
	Git *ContextGitSource `json:"git,omitempty"`
	// URL is the source of a URL context.
	URL *ContextURLSource `json:"url,omitempty"`
	// Skill is the source of a Skill context.
	Skill *ContextGitSource `json:"skill,omitempty"`
	// Origin is where a context comes from when the response can tell:
	// "own", "template <name>" or "project <name>". Empty when unknown.
	Origin string `json:"origin,omitempty"`
}

// ContextConfigMapSource is the source of a ConfigMap context.
type ContextConfigMapSource struct {
	Name     string `json:"name"`
	Key      string `json:"key,omitempty"`
	Optional *bool  `json:"optional,omitempty"`
}

// ContextGitSource is the source of a Git context. Only the Secret name is
// carried, never credential values.
type ContextGitSource struct {
	Repository string         `json:"repository"`
	Ref        string         `json:"ref,omitempty"`
	Path       string         `json:"path,omitempty"`
	SecretName string         `json:"secretName,omitempty"`
	Sync       *GitSyncConfig `json:"sync,omitempty"`
}

// ContextURLSource is the source of a URL context. Only the credential Secret
// name is carried; header values and credentials embedded in the URL are
// removed.
type ContextURLSource struct {
	Source         string `json:"source"`
	SecretName     string `json:"secretName,omitempty"`
	HasHeaders     bool   `json:"hasHeaders,omitempty"`
	HasCredentials bool   `json:"hasCredentials,omitempty"`
}

// GitSyncConfig represents the sync configuration of a Git context
type GitSyncConfig struct {
	Enabled  bool   `json:"enabled"`
	Interval string `json:"interval,omitempty"`
	Policy   string `json:"policy,omitempty"`
}

// ContextFile is one file of a context's content. Binary files are reported by
// their size, never converted to a string.
type ContextFile struct {
	Name    string `json:"name"`
	Content string `json:"content,omitempty"`
	Binary  bool   `json:"binary,omitempty"`
	Size    int    `json:"size,omitempty"`
}

// ContextContentResponse is the content of a single context. For a Text
// context, Content holds the text. For a ConfigMap context, Files holds the
// ConfigMap's files (one, or all of them); Binary and Size describe a binary
// value instead of Content. For Git and URL contexts the source is returned and
// no content is downloaded. Truncated is set when content was limited to 1 MiB.
type ContextContentResponse struct {
	Name      string        `json:"name,omitempty"`
	Type      string        `json:"type"`
	Content   string        `json:"content,omitempty"`
	Files     []ContextFile `json:"files,omitempty"`
	Source    string        `json:"source,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Binary    bool          `json:"binary,omitempty"`
	Size      int           `json:"size,omitempty"`
}

// CreateJobRequest represents a request to create a job
type CreateJobRequest struct {
	Name string `json:"name,omitempty"`
	// DisplayName is a human readable name, shown in the console and CLI. It is
	// stored in spec.displayName and may be changed at any time without
	// restarting the Job. When given and Name is empty, the server derives the
	// object Name from it.
	DisplayName string                        `json:"displayName,omitempty"`
	Description string                        `json:"description,omitempty"`
	AgentRef    *AgentReference               `json:"agentRef,omitempty"`
	Timeout     string                        `json:"timeout,omitempty"`
	Contexts    []kubeadpv1alpha1.ContextItem `json:"contexts,omitempty"`
	// Access declares the Kubernetes access granted to this Job's ServiceAccount.
	Access *kubeadpv1alpha1.AccessSpec `json:"access,omitempty"`
	// Credentials attach Secrets of the namespace to this Job only.
	Credentials []kubeadpv1alpha1.Credential `json:"credentials,omitempty"`
	// Grants re-exposes selected resources (env, roPaths, rwPaths) to a
	// sandboxed Job.
	Grants *kubeadpv1alpha1.SessionGrants `json:"grants,omitempty"`
	// Skills configures external skills for this Job.
	Skills []kubeadpv1alpha1.SkillSource `json:"skills,omitempty"`
	// MCPServers configures MCP servers for this Job.
	MCPServers []kubeadpv1alpha1.MCPServerSpec `json:"mcpServers,omitempty"`
	// Instructions selects a ConfigMap key holding instructions for this Job.
	Instructions *corev1.ConfigMapKeySelector `json:"instructions,omitempty"`
	// Annotations are copied to the created Job's metadata (for example the
	// kubeadp.io/quota-override annotation of the "Start Anyway" choice).
	Annotations map[string]string `json:"annotations,omitempty"`

	JobStartOptions
}

// JobStartOptions are the worker job options of a Job (kubeadp-agent job API).
type JobStartOptions struct {
	Project string `json:"project,omitempty"`
	// Repository names one repository of the Project this Job runs on. When
	// empty, the Project must have exactly one repository (or none, in which
	// case the Project's own name is the repository).
	Repository   string         `json:"repository,omitempty"`
	GitRef       string         `json:"gitRef,omitempty"`
	Model        string         `json:"model,omitempty"`
	Effort       string         `json:"effort,omitempty"`
	Sandbox      *bool          `json:"sandbox,omitempty"`
	AddDirs      []string       `json:"addDirs,omitempty"`
	Plan         *bool          `json:"plan,omitempty"`
	PrintTimeout string         `json:"printTimeout,omitempty"`
	Proxy        string         `json:"proxy,omitempty"`
	Hindsight    *HindsightInfo `json:"hindsight,omitempty"`
	// FromWorktree starts the job from a named git worktree.
	FromWorktree string `json:"fromWorktree,omitempty"`
	// MaxRuntime bounds how long the job may run.
	MaxRuntime string `json:"maxRuntime,omitempty"`
	// StallPolicy overrides the stall detection and retry behaviour.
	StallPolicy *StallPolicyInfo `json:"stallPolicy,omitempty"`
	// FromPatch seeds the job worktree with a patch, inline or from a ConfigMap.
	FromPatch *FromPatchSourceInfo `json:"fromPatch,omitempty"`
	// Compaction overrides the job compaction behaviour for this run.
	Compaction *CompactionInfo `json:"compaction,omitempty"`
}

// CompactionInfo is the per-run compaction override for a job.
type CompactionInfo struct {
	// BeforeRetry compacts the conversation before the job is retried. An unset
	// value means the agent default is used.
	BeforeRetry *bool `json:"beforeRetry,omitempty"`
}

// FromPatchSourceInfo is the seed patch source for a job; exactly one of text
// or configMapKeyRef is set.
type FromPatchSourceInfo struct {
	Text            string                       `json:"text,omitempty"`
	ConfigMapKeyRef *corev1.ConfigMapKeySelector `json:"configMapKeyRef,omitempty"`
}

// StallPolicyInfo is the stall detection and retry policy of a job run.
type StallPolicyInfo struct {
	Enabled    *bool  `json:"enabled,omitempty"`
	Threshold  string `json:"threshold,omitempty"`
	MaxRetries *int32 `json:"maxRetries,omitempty"`
	Backoff    string `json:"backoff,omitempty"`
	BackoffMax string `json:"backoffMax,omitempty"`
}

// HindsightInfo configures Hindsight memory for a job run.
type HindsightInfo struct {
	Enabled  *bool  `json:"enabled,omitempty"`
	Query    string `json:"query,omitempty"`
	TurnSync *bool  `json:"turnSync,omitempty"`
}

// JobResponse represents a job in API responses
type JobResponse struct {
	Name           string                           `json:"name"`
	Namespace      string                           `json:"namespace"`
	Phase          string                           `json:"phase"`
	DisplayName    string                           `json:"displayName,omitempty"`
	Description    string                           `json:"description,omitempty"`
	AgentRef       *AgentReference                  `json:"agentRef,omitempty"`
	Timeout        string                           `json:"timeout,omitempty"`
	Project        string                           `json:"project,omitempty"`
	Repository     string                           `json:"repository,omitempty"`
	Model          string                           `json:"model,omitempty"`
	Session        *SessionInfoResponse             `json:"session,omitempty"`
	StartTime      *time.Time                       `json:"startTime,omitempty"`
	CompletionTime *time.Time                       `json:"completionTime,omitempty"`
	Duration       string                           `json:"duration,omitempty"`
	CreatedAt      time.Time                        `json:"createdAt"`
	Conditions     []Condition                      `json:"conditions,omitempty"`
	Labels         map[string]string                `json:"labels,omitempty"`
	Features       map[string]features.FeatureState `json:"features,omitempty"`

	// JobID is the worker job this Job is bound to (status.jobId).
	JobID string `json:"jobId,omitempty"`
	// Worker mirrors status.worker (the kubeadp-agent worker job state).
	Worker *kubeadpv1alpha1.WorkerJobStatus `json:"worker,omitempty"`
	// Stall mirrors status.stall (the stalled-job retry state).
	Stall *kubeadpv1alpha1.JobStallStatus `json:"stall,omitempty"`
	// ActionRequests are the declared actions (spec.actionRequests).
	ActionRequests []kubeadpv1alpha1.JobActionRequest `json:"actionRequests,omitempty"`
	// Actions is the history of executed actionRequests (status.actions).
	Actions []kubeadpv1alpha1.JobAction `json:"actions,omitempty"`
	// ResourceVersion enables conflict detection on updates.
	ResourceVersion string `json:"resourceVersion,omitempty"`
	// Generation changes only when spec changes (not on status updates).
	Generation int64 `json:"generation,omitempty"`
	// Access is the desired Kubernetes access (spec.access).
	Access *kubeadpv1alpha1.AccessSpec `json:"access,omitempty"`
	// AccessStatus is the observed access state (status.access).
	AccessStatus *kubeadpv1alpha1.AccessStatus `json:"accessStatus,omitempty"`
	// Credentials are the declared per-run credentials (spec.credentials).
	Credentials []kubeadpv1alpha1.Credential `json:"credentials,omitempty"`
	// CredentialsStatus reports the effective per-run credentials and their origins.
	CredentialsStatus []kubeadpv1alpha1.RunCredentialStatus `json:"credentialsStatus,omitempty"`
	// TrackerTask is the external task-tracker task ID (kubeadp.io/tracker-task).
	TrackerTask string `json:"trackerTask,omitempty"`
	// TrackerURL is the external task-tracker task URL (kubeadp.io/tracker-url).
	TrackerURL string `json:"trackerUrl,omitempty"`
	// QuotaNextCheck is when the operator will next re-check the provider
	// quota for this held Job (status.quotaNextCheck); set while held.
	QuotaNextCheck *time.Time `json:"quotaNextCheck,omitempty"`
	// Effective reports the resolved run settings and their origins (status.effective).
	Effective *kubeadpv1alpha1.RunEffectiveSettings `json:"effective,omitempty"`
}

// SessionInfoResponse represents session information in API responses
type SessionInfoResponse struct {
	ID      string                  `json:"id,omitempty"`
	Title   string                  `json:"title,omitempty"`
	Summary *SessionSummaryResponse `json:"summary,omitempty"`
}

// SessionSummaryResponse represents session summary statistics
type SessionSummaryResponse struct {
	MessageCount int32               `json:"messageCount,omitempty"`
	TokenUsage   *TokenUsageResponse `json:"tokenUsage,omitempty"`
	Cost         string              `json:"cost,omitempty"`
	FilesChanged int32               `json:"filesChanged,omitempty"`
	Additions    int32               `json:"additions,omitempty"`
	Deletions    int32               `json:"deletions,omitempty"`
}

// TokenUsageResponse represents token usage in API responses
type TokenUsageResponse struct {
	Input     int64 `json:"input,omitempty"`
	Output    int64 `json:"output,omitempty"`
	Reasoning int64 `json:"reasoning,omitempty"`
	Cache     int64 `json:"cache,omitempty"`
}

// Pagination represents pagination metadata
type Pagination struct {
	Limit      int  `json:"limit"`
	Offset     int  `json:"offset"`
	TotalCount int  `json:"totalCount"`
	HasMore    bool `json:"hasMore"`
}

// JobListResponse represents a list of jobs
type JobListResponse struct {
	Jobs       []JobResponse `json:"jobs"`
	Total      int           `json:"total"` // Keep for backward compat
	Pagination *Pagination   `json:"pagination,omitempty"`
}

// Condition represents a status condition
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// CredentialInfo represents credential information (without secrets)
type CredentialInfo struct {
	Name      string `json:"name"`
	SecretRef string `json:"secretRef"`
	MountPath string `json:"mountPath,omitempty"`
	Env       string `json:"env,omitempty"`
}

// QuotaInfo represents quota configuration
type QuotaInfo struct {
	MaxJobStarts  *int32 `json:"maxJobStarts,omitempty"`
	WindowSeconds *int32 `json:"windowSeconds,omitempty"`
}

// PluginInfo represents a plugin in API responses
type PluginInfo struct {
	Name    string                 `json:"name"`
	Target  string                 `json:"target,omitempty"`
	Options map[string]interface{} `json:"options,omitempty"`
}

// AgentQuotaSummary is a compact provider quota view attached to Agent responses.
type AgentQuotaSummary struct {
	Enforcement   kubeadpv1alpha1.QuotaEnforcement `json:"enforcement,omitempty"`
	CanUsePercent *int32                           `json:"canUsePercent,omitempty"`
	Violation     bool                             `json:"violation,omitempty"`
	// Blocked is whether a start is blocked right now (mode-independent fact).
	Blocked bool `json:"blocked,omitempty"`
	// BlockedMessage is the human-readable reason for Blocked, with the
	// current numbers. Empty when not blocked.
	BlockedMessage string `json:"blockedMessage,omitempty"`
}

// AgentResponse represents an agent in API responses
type AgentResponse struct {
	Name               string                              `json:"name"`
	Namespace          string                              `json:"namespace"`
	Profile            string                              `json:"profile,omitempty"`
	TemplateRef        *AgentReference                     `json:"templateRef,omitempty"`
	TeamRef            *AgentReference                     `json:"teamRef,omitempty"`
	Projects           []kubeadpv1alpha1.ProjectReference  `json:"projects,omitempty"`
	KubeadpImage       string                              `json:"kubeadpImage,omitempty"`
	WorkspaceDir       string                              `json:"workspaceDir,omitempty"`
	CredentialsCount   int                                 `json:"credentialsCount"`
	PluginsCount       int                                 `json:"pluginsCount"`
	MaxConcurrentJobs  *int32                              `json:"maxConcurrentJobs,omitempty"`
	RunningJobs        *int                                `json:"runningJobs,omitempty"`
	SessionsCount      *int                                `json:"sessionsCount,omitempty"`
	Quota              *QuotaInfo                          `json:"quota,omitempty"`
	Credentials        []CredentialInfo                    `json:"credentials,omitempty"`
	Plugins            []PluginInfo                        `json:"plugins,omitempty"`
	Config             map[string]interface{}              `json:"config,omitempty"`
	CreatedAt          time.Time                           `json:"createdAt"`
	Labels             map[string]string                   `json:"labels,omitempty"`
	Features           map[string]features.FeatureState    `json:"features,omitempty"`
	Standby            *StandbyInfo                        `json:"standby,omitempty"`
	UpdatePolicy       *UpdatePolicyInfo                   `json:"updatePolicy,omitempty"`
	Conditions         []Condition                         `json:"conditions,omitempty"`
	ServerStatus       *ServerStatusInfo                   `json:"serverStatus,omitempty"`
	Engine             *kubeadpv1alpha1.AgentEngine        `json:"engine,omitempty"`
	EngineSource       string                              `json:"engineSource,omitempty"`
	Hosts              []kubeadpv1alpha1.AgentHost         `json:"hosts,omitempty"`
	Worker             *kubeadpv1alpha1.WorkerConfig       `json:"worker,omitempty"`
	WorkerStatus       *kubeadpv1alpha1.WorkerStatus       `json:"workerStatus,omitempty"`
	Sessions           *kubeadpv1alpha1.OrchestratorConfig `json:"sessions,omitempty"`
	Orchestrator       *kubeadpv1alpha1.OrchestratorConfig `json:"orchestrator,omitempty"`
	OrchestratorStatus *kubeadpv1alpha1.OrchestratorStatus `json:"orchestratorStatus,omitempty"`
	QuotaStatus        *AgentQuotaSummary                  `json:"quotaStatus,omitempty"`
	Persistence        *kubeadpv1alpha1.PersistenceConfig  `json:"persistence,omitempty"`
	ResourceVersion    string                              `json:"resourceVersion,omitempty"`
	Generation         int64                               `json:"generation,omitempty"`
	// Inherited lists what the Agent takes from its template and the platform defaults.
	Inherited []kubeadpv1alpha1.InheritedValue `json:"inherited,omitempty"`
	PodSpec   *kubeadpv1alpha1.AgentPodSpec    `json:"podSpec,omitempty"`
	// Spec is the stored spec, unchanged. Set when one Agent is read or patched.
	Spec *kubeadpv1alpha1.AgentSpec `json:"spec,omitempty"`
}

// AgentTemplateResponse represents an agent template in API responses
type AgentTemplateResponse struct {
	Name             string                        `json:"name"`
	Namespace        string                        `json:"namespace"`
	KubeadpImage     string                        `json:"kubeadpImage,omitempty"`
	WorkspaceDir     string                        `json:"workspaceDir,omitempty"`
	CredentialsCount int                           `json:"credentialsCount"`
	PluginsCount     int                           `json:"pluginsCount"`
	Credentials      []CredentialInfo              `json:"credentials,omitempty"`
	Plugins          []PluginInfo                  `json:"plugins,omitempty"`
	Config           map[string]interface{}        `json:"config,omitempty"`
	CreatedAt        time.Time                     `json:"createdAt"`
	Labels           map[string]string             `json:"labels,omitempty"`
	Conditions       []Condition                   `json:"conditions,omitempty"`
	AgentCount       int                           `json:"agentCount"`
	Engine           *kubeadpv1alpha1.AgentEngine  `json:"engine,omitempty"`
	Hosts            []kubeadpv1alpha1.AgentHost   `json:"hosts,omitempty"`
	Worker           *kubeadpv1alpha1.WorkerConfig `json:"worker,omitempty"`
	PodSpec          *kubeadpv1alpha1.AgentPodSpec `json:"podSpec,omitempty"`
	Generation       int64                         `json:"generation,omitempty"`
	// TeamRef and ProjectRef say who may use the template; without both it is for every Agent
	// of the namespace.
	TeamRef    *kubeadpv1alpha1.TeamReference    `json:"teamRef,omitempty"`
	ProjectRef *kubeadpv1alpha1.ProjectReference `json:"projectRef,omitempty"`
	// Spec is the stored spec, unchanged. Set when one template is read or patched.
	Spec         *kubeadpv1alpha1.AgentTemplateSpec `json:"spec,omitempty"`
	UpdatePolicy *UpdatePolicyInfo                  `json:"updatePolicy,omitempty"`
}

// AgentTemplateListResponse represents a list of agent templates
type AgentTemplateListResponse struct {
	Templates  []AgentTemplateResponse `json:"templates"`
	Total      int                     `json:"total"`
	Pagination *Pagination             `json:"pagination,omitempty"`
}

// StandbyInfo represents standby configuration in API requests/responses
type StandbyInfo struct {
	IdleTimeout string `json:"idleTimeout"`
}

// UpdatePolicyInfo represents the pod-template update policy in API responses
type UpdatePolicyInfo struct {
	// MaxWait is how long the controller holds a pod-template update while
	// jobs run; "0s" applies updates immediately. Empty when unset (default).
	MaxWait string `json:"maxWait,omitempty"`
}

// ServerStatusInfo represents the status of an Agent's deployment
type ServerStatusInfo struct {
	DeploymentName string `json:"deploymentName,omitempty"`
	ServiceName    string `json:"serviceName,omitempty"`
	URL            string `json:"url,omitempty"`
	Ready          bool   `json:"ready"`
	Port           int32  `json:"port,omitempty"`
	Suspended      bool   `json:"suspended"`
	// Deleting is true from the request to delete the Agent until its pod has ended.
	Deleting        bool                `json:"deleting,omitempty"`
	IdleSince       *time.Time          `json:"idleSince,omitempty"`
	GitSyncStatuses []GitSyncStatusInfo `json:"gitSyncStatuses,omitempty"`
}

// GitSyncStatusInfo represents the sync state of a Git context
type GitSyncStatusInfo struct {
	Name       string     `json:"name"`
	CommitHash string     `json:"commitHash,omitempty"`
	LastSynced *time.Time `json:"lastSynced,omitempty"`
}

// LogEvent represents a Server-Sent Event for log streaming
type LogEvent struct {
	Type    string  `json:"type"`
	Phase   *string `json:"phase,omitempty"`
	Content *string `json:"content,omitempty"`
	Message string  `json:"message,omitempty"`
}

// SystemLogSource is one control-plane log source: a container of a pod of this
// release (controller, server or tracker-bridge). The log endpoint is
// addressed by Pod name; Component names the source group for the UI.
type SystemLogSource struct {
	Component  string   `json:"component"`
	Pod        string   `json:"pod"`
	Containers []string `json:"containers"`
	Start      string   `json:"start"`
	Restarts   int32    `json:"restarts"`
	Ready      bool     `json:"ready"`
}

// SystemLogsResponse is the list of control-plane log sources for this release.
type SystemLogsResponse struct {
	Sources []SystemLogSource `json:"sources"`
}

// HealthResponse represents the health endpoint response
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Uptime  string `json:"uptime"`
}

// AgentListResponse represents a list of agents
type AgentListResponse struct {
	Agents     []AgentResponse `json:"agents"`
	Total      int             `json:"total"`
	Pagination *Pagination     `json:"pagination,omitempty"`
}

// DirectoryEntry is one peer in the A2A mesh operator directory. It mirrors the
// daemon's AgentEntry (name, namespace, url) plus the mesh-facing attributes the
// daemon resolver needs to address a peer.
type DirectoryEntry struct {
	Name               string   `json:"name"`
	Namespace          string   `json:"namespace"`
	URL                string   `json:"url,omitempty"`
	Kind               string   `json:"kind,omitempty"`
	Hosts              []string `json:"hosts,omitempty"`
	State              string   `json:"state,omitempty"`
	Team               string   `json:"team,omitempty"`
	ServiceAccountName string   `json:"serviceAccountName,omitempty"`
	// Engine is the hosting Agent's engine (agent entries), empty when unset.
	Engine string `json:"engine,omitempty"`
	// Agent is the hosting Agent's name for session and job entries; equal to
	// Name for agent entries.
	Agent string `json:"agent,omitempty"`
	// DisplayName is the human readable name of a session or job entry; empty
	// for agent entries and for entries without one. Addressing always goes by
	// Name; the display name is only shown next to it.
	DisplayName string `json:"displayName,omitempty"`
}

// A2ADirectoryResponse is the operator A2A mesh directory. "Entries" is the
// canonical pluralisation used by the mesh REST surface (SPEC §7.9).
type A2ADirectoryResponse struct {
	Entries []DirectoryEntry `json:"entries"`
	Total   int              `json:"total"`
}

// A2ARunRef identifies one sending or receiving run of an A2A message:
// the specific session or job (kind/name), the agent that hosts it and the
// namespace it lives in.
type A2ARunRef struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Agent     string `json:"agent"`
	Namespace string `json:"namespace"`
}

// A2ACanMessageResponse is GET /api/v1/namespaces/{namespace}/a2a/can-message:
// the answer to "Can A message B?" for the console. It is evaluated with the
// same policy bundle and the same Decide call as a real message. "Decision" is
// one of allowed|denied_by_rule|denied_by_default|unknown_sender|
// unknown_receiver; "Rule" is the compiled rule that decided (empty when no
// rule matched, which is the default refusal) and "Reason" is a
// console-facing sentence explaining the outcome.
type A2ACanMessageResponse struct {
	From     A2ARunRef `json:"from"`
	To       A2ARunRef `json:"to"`
	Action   string    `json:"action"`
	Allowed  bool      `json:"allowed"`
	Decision string    `json:"decision"`
	Rule     string    `json:"rule,omitempty"`
	Reason   string    `json:"reason"`
}

// A2AAuditEntry is one A2A audit row streamed by a daemon to the operator
// audit sink (SPEC §7.15) or written by the operator's own relay. Rows are
// metadata only: they never carry message text. Timestamps are unix seconds.
type A2AAuditEntry struct {
	Timestamp   int64  `json:"timestamp"`
	FromAgentID string `json:"fromAgentId"`
	ToAgentID   string `json:"toAgentId"`
	// FromRun and ToRun name the specific sending and receiving runs.
	FromRun     A2ARunRef `json:"fromRun,omitempty"`
	ToRun       A2ARunRef `json:"toRun,omitempty"`
	MessageID   string    `json:"messageId"`
	MessageSize int64     `json:"messageSize,omitempty"`
	Channel     string    `json:"channel,omitempty"`
	DeliveredAt int64     `json:"deliveredAt,omitempty"`
	InjectedAt  int64     `json:"injectedAt,omitempty"`
	// Outcome is the daemon outcome vocabulary
	// queued|injected|expired|dropped|rejected.
	Outcome string `json:"outcome"`
	// Reason is the optional policy enforcement refusal reason
	// (policy_denied, unknown_principal, ...). Empty for successful messages.
	Reason string `json:"reason,omitempty"`
	// Rule is the name of the A2A policy rule that decided the message, when
	// one matched (an allowing or denying rule). Empty when no rule matched.
	Rule string `json:"rule,omitempty"`
	// Namespace is the sender's namespace, filled by the operator from the
	// authenticated mesh credential (never trusted from the body).
	Namespace string `json:"namespace,omitempty"`
}

// A2AAuditIngestRequest is the body of POST /api/v1/a2a/v1/audit: a batch of
// audit rows from one daemon.
type A2AAuditIngestRequest struct {
	Rows []A2AAuditEntry `json:"rows"`
}

// A2AAuditIngestResponse acknowledges an accepted audit batch.
type A2AAuditIngestResponse struct {
	Accepted int `json:"accepted"`
}

// A2AAuditQueryResponse is GET /api/v1/a2a/v1/audit: the bounded in-memory
// audit ring, newest first. "Truncated" is true when more matching rows exist
// than the requested limit returned.
type A2AAuditQueryResponse struct {
	Rows      []A2AAuditEntry `json:"rows"`
	Total     int             `json:"total"`
	Truncated bool            `json:"truncated"`
	Enabled   bool            `json:"enabled"`
}

// A2AMessageAddr identifies a sender or receiver of an A2A message. Kind is
// one of "session" or "job"; Name is the object name (for a job the worker job
// id is accepted as well).
type A2AMessageAddr struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// A2ATarget addresses the receiving agent of an A2A message.
type A2ATarget struct {
	Namespace string `json:"namespace"`
	Agent     string `json:"agent"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
}

// A2AMessage is the wire representation of one A2A message exchanged between
// sessions/jobs, carried on POST /api/v1/a2a/v1/messages and delivered to the
// receiving agent on POST /api/v1/a2a/deliver.
type A2AMessage struct {
	MessageID string         `json:"messageId"`
	From      A2AMessageAddr `json:"from"`
	To        A2ATarget      `json:"to"`
	ContextID string         `json:"contextId,omitempty"`
	Text      string         `json:"text"`
	Hop       int            `json:"hop"`
}

// A2APostMessageRequest is the body of POST /api/v1/a2a/v1/messages. The
// sender namespace and identity are taken from the authenticated agent, never
// from the body; From.Kind/Name name the specific session/job within it.
type A2APostMessageRequest struct {
	MessageID string         `json:"messageId"`
	From      A2AMessageAddr `json:"from"`
	To        A2ATarget      `json:"to"`
	ContextID string         `json:"contextId,omitempty"`
	Text      string         `json:"text"`
	Hop       int            `json:"hop"`
}

// A2ADelivery is the body of POST /api/v1/a2a/deliver on the receiving Agent.
// The server builds it from the verified runs: From is the address for a reply,
// and jobs are named by worker job id.
type A2ADelivery struct {
	MessageID string    `json:"messageId"`
	From      A2ATarget `json:"from"`
	To        A2ATarget `json:"to"`
	ContextID string    `json:"contextId,omitempty"`
	Text      string    `json:"text"`
	Hop       int       `json:"hop"`
}

// A2APostMessageResponse is the success response of POST /api/v1/a2a/v1/messages.
// "delivery" is either "queued" or "injected".
type A2APostMessageResponse struct {
	Delivered bool   `json:"delivered"`
	Delivery  string `json:"delivery"`
}

// A2AReadRequest is the body of POST /api/v1/a2a/v1/read. The sender namespace
// and agent identity are taken from the authenticated agent, never from the
// body; From.Kind/Name name the specific session or job within it. Target
// names a job (by Job name or worker job id) whose worktree is to be read, and
// Operation is one of "files", "cat" or "fetch".
type A2AReadRequest struct {
	From      A2AMessageAddr `json:"from"`
	Target    A2ATarget      `json:"target"`
	Operation string         `json:"operation"`
	Path      *string        `json:"path,omitempty"`
	Paths     []string       `json:"paths,omitempty"`
}

// A2AReadResponse is the success response of POST /api/v1/a2a/v1/read. Content
// is the computed result of the read operation (a file listing, a file's
// content, or a base64 archive with its manifest), bounded by the same size
// caps as the worker's own HTTP routes.
type A2AReadResponse struct {
	Content any `json:"content"`
}

// ConfigResponse represents the KubeadpConfig in API responses
type ConfigResponse struct {
	Name           string                             `json:"name"`
	CreatedAt      time.Time                          `json:"createdAt"`
	SystemImage    *SystemImageConfig                 `json:"systemImage,omitempty"`
	Cleanup        *CleanupConfig                     `json:"cleanup,omitempty"`
	Proxy          *ProxyConfigInfo                   `json:"proxy,omitempty"`
	WorkerDefaults *kubeadpv1alpha1.WorkerConfig      `json:"workerDefaults,omitempty"`
	JobDefaults    *kubeadpv1alpha1.JobDefaultsConfig `json:"jobDefaults,omitempty"`
	Labels         map[string]string                  `json:"labels,omitempty"`
	Generation     int64                              `json:"generation,omitempty"`
	// RawSpec is the stored spec so a form can carry along the fields it does not show.
	RawSpec *kubeadpv1alpha1.KubeadpConfigSpec `json:"rawSpec,omitempty"`
}

// SystemImageConfig represents system image configuration
type SystemImageConfig struct {
	Image           string `json:"image,omitempty"`
	ImagePullPolicy string `json:"imagePullPolicy,omitempty"`
}

// CleanupConfig represents cleanup configuration
type CleanupConfig struct {
	TTLSecondsAfterFinished *int32 `json:"ttlSecondsAfterFinished,omitempty"`
	MaxRetainedJobs         *int32 `json:"maxRetainedJobs,omitempty"`
}

// ProxyConfigInfo represents proxy configuration in API responses
type ProxyConfigInfo struct {
	HttpProxy  string `json:"httpProxy,omitempty"`  //nolint:staticcheck,revive // JSON API field name convention
	HttpsProxy string `json:"httpsProxy,omitempty"` //nolint:staticcheck,revive // JSON API field name convention
	NoProxy    string `json:"noProxy,omitempty"`
}

// CreateCronJobRequest represents a request to create a CronJob
type CreateCronJobRequest struct {
	Name                    string `json:"name,omitempty"`
	Schedule                string `json:"schedule"`
	TimeZone                string `json:"timeZone,omitempty"`
	ConcurrencyPolicy       string `json:"concurrencyPolicy,omitempty"`
	Suspend                 bool   `json:"suspend,omitempty"`
	SkipOnFailure           bool   `json:"skipOnFailure,omitempty"`
	StartingDeadlineSeconds *int64 `json:"startingDeadlineSeconds,omitempty"`
	MaxRetainedJobs         *int32 `json:"maxRetainedJobs,omitempty"`
	// DisplayName is the human readable name of the created Jobs.
	DisplayName string                        `json:"displayName,omitempty"`
	Description string                        `json:"description,omitempty"`
	AgentRef    *AgentReference               `json:"agentRef,omitempty"`
	Timeout     string                        `json:"timeout,omitempty"`
	Contexts    []kubeadpv1alpha1.ContextItem `json:"contexts,omitempty"`
	Access      *kubeadpv1alpha1.AccessSpec   `json:"access,omitempty"`
	// Grants re-exposes selected resources (env, roPaths, rwPaths) to a
	// sandboxed Job created by this CronJob.
	Grants *kubeadpv1alpha1.SessionGrants `json:"grants,omitempty"`
	// Skills configures external skills for the Jobs this CronJob creates.
	Skills []kubeadpv1alpha1.SkillSource `json:"skills,omitempty"`
	// Credentials attach Secrets of the namespace to the Jobs this CronJob creates.
	Credentials []kubeadpv1alpha1.Credential `json:"credentials,omitempty"`
	// MCPServers configures MCP servers for the Jobs this CronJob creates.
	MCPServers []kubeadpv1alpha1.MCPServerSpec `json:"mcpServers,omitempty"`
	// Instructions selects a ConfigMap key holding instructions for the Jobs
	// this CronJob creates.
	Instructions *corev1.ConfigMapKeySelector `json:"instructions,omitempty"`
	// JobTemplateAnnotations are copied to the metadata of created Jobs (for
	// example the kubeadp.io/quota-override annotation of "Start Anyway").
	JobTemplateAnnotations map[string]string `json:"jobTemplateAnnotations,omitempty"`
	JobStartOptions
}

// UpdateCronJobRequest represents a request to update a CronJob
type UpdateCronJobRequest struct {
	Schedule                string                      `json:"schedule,omitempty"`
	TimeZone                *string                     `json:"timeZone,omitempty"`
	ConcurrencyPolicy       string                      `json:"concurrencyPolicy,omitempty"`
	Suspend                 *bool                       `json:"suspend,omitempty"`
	SkipOnFailure           *bool                       `json:"skipOnFailure,omitempty"`
	StartingDeadlineSeconds *int64                      `json:"startingDeadlineSeconds,omitempty"`
	MaxRetainedJobs         *int32                      `json:"maxRetainedJobs,omitempty"`
	Description             *string                     `json:"description,omitempty"`
	Access                  *kubeadpv1alpha1.AccessSpec `json:"access,omitempty"`
	Generation              *int64                      `json:"generation,omitempty"`
}

// CronJobResponse represents a CronJob in API responses
type CronJobResponse struct {
	Name                    string              `json:"name"`
	Namespace               string              `json:"namespace"`
	Schedule                string              `json:"schedule"`
	TimeZone                string              `json:"timeZone,omitempty"`
	ConcurrencyPolicy       string              `json:"concurrencyPolicy"`
	Suspend                 bool                `json:"suspend"`
	MaxRetainedJobs         int32               `json:"maxRetainedJobs,omitempty"`
	StartingDeadlineSeconds *int64              `json:"startingDeadlineSeconds,omitempty"`
	Active                  int32               `json:"active"`
	LastScheduleTime        *time.Time          `json:"lastScheduleTime,omitempty"`
	LastSuccessfulTime      *time.Time          `json:"lastSuccessfulTime,omitempty"`
	NextScheduleTime        *time.Time          `json:"nextScheduleTime,omitempty"`
	TotalExecutions         int64               `json:"totalExecutions"`
	JobTemplate             CronJobTemplateInfo `json:"jobTemplate"`
	// Spec is the stored CronJobSpec so a form can carry along the fields it does not show.
	Spec            *kubeadpv1alpha1.CronJobSpec `json:"spec,omitempty"`
	CreatedAt       time.Time                    `json:"createdAt"`
	Labels          map[string]string            `json:"labels,omitempty"`
	Conditions      []Condition                  `json:"conditions,omitempty"`
	ResourceVersion string                       `json:"resourceVersion,omitempty"`
	Generation      int64                        `json:"generation,omitempty"`
}

// CronJobTemplateInfo represents the job template in CronJob responses.
// Spec is the stored JobSpec so a form can carry along the fields it does not show.
type CronJobTemplateInfo struct {
	Description string                      `json:"description,omitempty"`
	AgentRef    *AgentReference             `json:"agentRef,omitempty"`
	Project     string                      `json:"project,omitempty"`
	Repository  string                      `json:"repository,omitempty"`
	Access      *kubeadpv1alpha1.AccessSpec `json:"access,omitempty"`
	Spec        *kubeadpv1alpha1.JobSpec    `json:"spec,omitempty"`
}

// CronJobListResponse represents a list of CronJobs
type CronJobListResponse struct {
	CronJobs   []CronJobResponse `json:"cronJobs"`
	Total      int               `json:"total"`
	Pagination *Pagination       `json:"pagination,omitempty"`
}

// ShareTokenResponse is returned by GET /agentsessions/{name}/share with the actual token value.
type ShareTokenResponse struct {
	Enabled    bool       `json:"enabled"`
	Active     bool       `json:"active"`
	ReadOnly   bool       `json:"readOnly"`
	Token      string     `json:"token,omitempty"`
	Path       string     `json:"path,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	AllowedIPs []string   `json:"allowedIPs,omitempty"`
}

// UpdateShareRequest is the request body for POST /agentsessions/{name}/share.
type UpdateShareRequest struct {
	Enabled    bool     `json:"enabled"`
	ReadOnly   *bool    `json:"readOnly,omitempty"`
	ExpiresIn  string   `json:"expiresIn,omitempty"` // Go duration string (e.g., "24h"); "0" removes the expiry, empty keeps it
	AllowedIPs []string `json:"allowedIPs,omitempty"`
}

// ShareInfoResponse represents session info returned for share link pages.
type ShareInfoResponse struct {
	SessionName string  `json:"sessionName"`
	AgentName   string  `json:"agentName"`
	Namespace   string  `json:"namespace"`
	ReadOnly    bool    `json:"readOnly"`
	ExpiresAt   *string `json:"expiresAt,omitempty"`
}

// ShareStatusInfo represents share configuration in API responses.
type ShareStatusInfo struct {
	Enabled    bool       `json:"enabled"`
	Active     bool       `json:"active"`
	ReadOnly   bool       `json:"readOnly"`
	SecretName string     `json:"secretName,omitempty"`
	URL        string     `json:"url,omitempty"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	AllowedIPs []string   `json:"allowedIPs,omitempty"`
}

// ProjectRepoResponse represents one Git repository in a Project.
type ProjectRepoResponse struct {
	Name          string `json:"name"`
	URL           string `json:"url"`
	DefaultBranch string `json:"defaultBranch,omitempty"`
}

// ProjectResponse represents a Project resource.
type ProjectResponse struct {
	Name          string                                `json:"name"`
	Namespace     string                                `json:"namespace,omitempty"`
	Generation    int64                                 `json:"generation,omitempty"`
	DisplayName   string                                `json:"displayName,omitempty"`
	Description   string                                `json:"description,omitempty"`
	Repos         []ProjectRepoResponse                 `json:"repos"`
	Agents        []string                              `json:"agents"`
	Contexts      []ContextItem                         `json:"contexts,omitempty"`
	Valid         bool                                  `json:"valid"`
	Spec          *kubeadpv1alpha1.ProjectSpec          `json:"spec,omitempty"`
	Secrets       []kubeadpv1alpha1.ProjectSecretStatus `json:"secrets,omitempty"`
	HindsightBank string                                `json:"hindsightBank,omitempty"`
	Conditions    []Condition                           `json:"conditions,omitempty"`
	CreatedAt     *time.Time                            `json:"createdAt,omitempty"`
}

// ProjectListResponse represents a list of Projects.
type ProjectListResponse struct {
	Projects []ProjectResponse `json:"projects"`
}

// ProjectBranchesResponse represents the branches of a Project repository.
type ProjectBranchesResponse struct {
	Branches []string `json:"branches"`
	Default  string   `json:"default"`
}

// AgentPodResponse represents a Pod belonging to an Agent.
type AgentPodResponse struct {
	Name       string   `json:"name"`
	Phase      string   `json:"phase"`
	Containers []string `json:"containers"`
	Ready      bool     `json:"ready"`
	Restarts   int32    `json:"restarts"`
}

// AgentPodListResponse represents a list of Pods belonging to an Agent.
type AgentPodListResponse struct {
	Pods []AgentPodResponse `json:"pods"`
}

// ErrorResponse represents an error response
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
	// Code is the HTTP status as a number for server-generated errors. When an
	// error is proxied from the kubeadp-agent worker, the worker's own
	// machine-readable error code (e.g. "unsupported") is surfaced instead so
	// clients can branch on it.
	Code any `json:"code"`
}

// AccessRole is a grantable Role or ClusterRole returned by the access roles
// endpoint, with its rules so a console can show what it allows.
type AccessRole struct {
	Kind      string              `json:"kind"`
	Name      string              `json:"name"`
	Namespace string              `json:"namespace,omitempty"`
	Rules     []rbacv1.PolicyRule `json:"rules,omitempty"`
}

// AccessRolesResponse is the response of GET /api/v1/namespaces/{namespace}/access/roles.
type AccessRolesResponse struct {
	Roles                  []AccessRole `json:"roles"`
	OperatorGrantAny       bool         `json:"operatorGrantAny"`
	CanEscalateRole        bool         `json:"canEscalateRole"`
	CanEscalateClusterRole bool         `json:"canEscalateClusterRole"`
	CanUpdate              *bool        `json:"canUpdate,omitempty"`
}

// AccessAPIResource describes one discoverable Kubernetes resource and its verbs.
type AccessAPIResource struct {
	Name       string   `json:"name"`
	Namespaced bool     `json:"namespaced"`
	Verbs      []string `json:"verbs"`
}

// AccessAPIGroup describes one API group and its discoverable resources.
type AccessAPIGroup struct {
	Name      string              `json:"name"`
	Resources []AccessAPIResource `json:"resources"`
}

// AccessDiscoveryResponse is the response of GET /api/v1/namespaces/{namespace}/access/discovery.
type AccessDiscoveryResponse struct {
	Groups []AccessAPIGroup `json:"groups"`
}

// UpdateAccessRequest replaces access settings on an AgentSession or Job.
type UpdateAccessRequest struct {
	Access     *kubeadpv1alpha1.AccessSpec `json:"access"`
	Generation *int64                      `json:"generation"`
}

// RoleUser names one kubeadp object (session, job or cronjob) whose access
// spec binds the role.
type RoleUser struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// RoleItem is one Role or ClusterRole as presented by the console roles page.
// It carries the raw object (for the Raw view) plus console-oriented fields.
type RoleItem struct {
	Kind      string              `json:"kind"`
	Name      string              `json:"name"`
	Namespace string              `json:"namespace,omitempty"`
	Scope     string              `json:"scope"`
	System    bool                `json:"system"`
	Rules     []rbacv1.PolicyRule `json:"rules"`
	// AvailableForAccess reports whether the operator may bind the role: the
	// API server answers a SubjectAccessReview (verb bind) for the controller
	// ServiceAccount, so both a release created here and one granted by the
	// installation (Helm grantableRoles) show as available. It is null when the
	// review failed, in which case AvailableError carries the reason.
	AvailableForAccess *bool  `json:"availableForAccess"`
	AvailableError     string `json:"availableError,omitempty"`
	// ReleasedHere reports whether kubeadp itself created the grant. Only such
	// a release can be switched off from the console; one granted by the
	// installation cannot.
	ReleasedHere bool       `json:"releasedHere"`
	UsedBy       []RoleUser `json:"usedBy,omitempty"`
	// UsedByIncomplete reports that the UsedBy list was assembled from what the
	// caller may list, so it may leave out objects the caller cannot see.
	UsedByIncomplete  bool            `json:"usedByIncomplete,omitempty"`
	CreationTimestamp metav1.Time     `json:"creationTimestamp"`
	ResourceVersion   string          `json:"resourceVersion"`
	Object            json.RawMessage `json:"object"`
}

// ListRolesResponse is the response of the roles and cluster roles list
// endpoints.
type ListRolesResponse struct {
	Items []RoleItem `json:"items"`
}

// RoleWriteResponse is the create/update response. Item is the role as it now
// stands; when the role was saved but making it available for access failed,
// Warning carries the failure and Item reflects the actual available state.
type RoleWriteResponse struct {
	Item    RoleItem `json:"item"`
	Warning string   `json:"warning,omitempty"`
}

// RoleRequest is the create/update body for a Role or ClusterRole. The rules
// replace the role's entire rule set; resourceVersion must match for updates
// (the server answers 409 Conflict otherwise). AvailableForAccess makes the
// operator able to grant the role once the write succeeds.
type RoleRequest struct {
	// Name is the object name. Required for create (the collection route carries
	// no name); ignored for update (the name comes from the URL).
	Name  string              `json:"name,omitempty"`
	Rules []rbacv1.PolicyRule `json:"rules,omitempty"`
	// AvailableForAccess makes the operator able to grant the role once the
	// write succeeds. When nil the release is left untouched (a plain rule edit
	// never switches a release off).
	AvailableForAccess *bool  `json:"availableForAccess"`
	ResourceVersion    string `json:"resourceVersion,omitempty"`
}

// SetRoleAvailableRequest toggles the 'Available for Access' switch on a Role
// or ClusterRole.
type SetRoleAvailableRequest struct {
	Available bool `json:"available"`
}
