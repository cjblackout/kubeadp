// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ContextType defines the type of context source
// +kubebuilder:validation:Enum=Text;ConfigMap;Git;Runtime;URL;Skill
type ContextType string

const (
	// ContextTypeText represents text content defined directly in YAML.
	ContextTypeText ContextType = "Text"

	// ContextTypeConfigMap represents content from a ConfigMap
	ContextTypeConfigMap ContextType = "ConfigMap"

	// ContextTypeGit represents content from a Git repository
	ContextTypeGit ContextType = "Git"

	// ContextTypeRuntime represents kubeadp platform awareness context.
	// When enabled, the controller injects a system prompt that explains
	// the runtime environment to the agent.
	ContextTypeRuntime ContextType = "Runtime"

	// ContextTypeURL represents content fetched from a remote HTTP/HTTPS URL.
	// It is fetched before the worker of an Agent starts, or at the start of a job.
	//
	// Use cases:
	//   - Remote API specifications (OpenAPI, GraphQL schemas)
	//   - External documentation or guidelines
	//   - Dynamic configuration from external services
	ContextTypeURL ContextType = "URL"

	// ContextTypeSkill represents a Git repository containing SKILL.md files.
	ContextTypeSkill ContextType = "Skill"
)

// ConfigMapContext references a ConfigMap for context content.
type ConfigMapContext struct {
	// Name of the ConfigMap
	// +required
	Name string `json:"name"`

	// Key specifies a single key to mount as a file.
	// If not specified, all keys are mounted as files in the directory.
	// +optional
	Key string `json:"key,omitempty"`

	// Optional specifies whether the ConfigMap must exist.
	// +optional
	Optional *bool `json:"optional,omitempty"`
}

// GitContext references content from a Git repository.
type GitContext struct {
	// Repository is the Git repository URL.
	// Example: "https://github.com/org/contexts"
	// Credentials belong in secretRef, an http(s) address with user information is refused.
	// +required
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^(https?://[^/?#@]+([/?#].*)?|(ssh|git|file)://.+|[^:/@]+@[^:/@]+:.+|/.+)$`
	Repository string `json:"repository"`

	// Path is the path within the repository to mount.
	// Can be a file or directory. If empty, the entire repository is mounted.
	//
	// Note on .git directory:
	//   - If Path is empty (entire repo): The mounted directory WILL contain .git/
	//   - If Path is specified (subdirectory): The mounted directory will NOT contain .git/
	//
	// Example: ".claude/", "docs/guide.md"
	// +optional
	Path string `json:"path,omitempty"`

	// Ref is the Git reference (branch, tag, or commit SHA).
	// Defaults to "HEAD" if not specified.
	// +optional
	// +kubebuilder:default="HEAD"
	Ref string `json:"ref,omitempty"`

	// Depth specifies the clone depth for shallow cloning.
	// 1 means shallow clone (fastest), 0 means full clone.
	// Defaults to 1 for efficiency.
	// +optional
	// +kubebuilder:default=1
	Depth *int `json:"depth,omitempty"`

	// RecurseSubmodules enables recursive cloning of Git submodules.
	// If true, submodules are initialized and cloned along with the repository.
	// Defaults to false (submodules are not cloned).
	// +optional
	RecurseSubmodules bool `json:"recurseSubmodules,omitempty"`

	// SecretRef references a Secret containing Git credentials.
	// The Secret should contain one of:
	//   - "username" + "password": For HTTPS token-based auth (password can be a PAT)
	//   - "ssh-privatekey": For SSH key-based auth
	// If not specified, anonymous clone is attempted.
	// +optional
	SecretRef *GitSecretReference `json:"secretRef,omitempty"`

	// Sync configures automatic synchronization of the Git repository.
	// Only effective for Agent contexts (ignored for Job contexts).
	// When enabled, the repository content is kept up-to-date with the remote.
	// +optional
	Sync *GitSync `json:"sync,omitempty"`
}

// GitSyncPolicy defines how Git sync changes are applied.
// +kubebuilder:validation:Enum=HotReload;Rollout
type GitSyncPolicy string

const (
	// GitSyncPolicyHotReload keeps the content current through the repo-sync sidecar.
	GitSyncPolicyHotReload GitSyncPolicy = "HotReload"

	// GitSyncPolicyRollout is accepted for compatibility; like HotReload it uses the
	// repo-sync sidecar (a change of the repo-sync configuration rolls the Deployment).
	GitSyncPolicyRollout GitSyncPolicy = "Rollout"
)

// GitSync configures automatic synchronization of a Git repository.
//
// Deprecated: every Git context of an Agent is synced by the repo-sync sidecar;
// only interval is used (default 5m, minimum 30s). The other fields are accepted
// so existing manifests still apply.
type GitSync struct {
	// Enabled enables periodic sync of the Git repository.
	// When true, the repo-sync sidecar keeps the Git content up to date; without
	// it the repository is refreshed once a day.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// Interval is the polling interval for checking remote changes.
	// Default: "5m"; the minimum is 30s.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	Interval metav1.Duration `json:"interval,omitempty"`

	// Policy determines how changes are applied.
	// HotReload (default): the repo-sync sidecar pulls changes in-place, no Pod restart.
	// Rollout is accepted for compatibility and behaves like HotReload.
	// +optional
	// +kubebuilder:default=HotReload
	Policy GitSyncPolicy `json:"policy,omitempty"`
}

// GitSecretReference references a Secret for Git authentication.
type GitSecretReference struct {
	// Name of the Secret containing Git credentials.
	// +required
	Name string `json:"name"`
}

// RuntimeContext enables kubeadp platform awareness for agents.
// When enabled, the controller adds a text that explains Agents, jobs and worktrees.
//
// This context type has no configurable fields - the content is generated
// by the controller at runtime.
type RuntimeContext struct {
	// No fields - content is generated by the controller
}

// URLContext references content from a remote HTTP/HTTPS URL.
// It is fetched before the worker of an Agent starts, or at the start of a job.
type URLContext struct {
	// Source is the URL to fetch content from.
	// Must be a valid HTTP or HTTPS URL.
	// Credentials belong in secretRef, an address with user information is refused.
	// +required
	// +kubebuilder:validation:Pattern=`^https?://[^/?#@]+([/?#].*)?$`
	// +kubebuilder:validation:MaxLength=2048
	Source string `json:"source"`

	// Headers specifies HTTP headers to include in the request.
	// Useful for authentication tokens or custom headers.
	// Example: {"Authorization": "Bearer token123"}
	// +optional
	Headers map[string]string `json:"headers,omitempty"`

	// SecretRef references a Secret containing authentication credentials.
	// The Secret can contain:
	//   - "token": Used as Bearer token in Authorization header
	//   - "username" + "password": Used for HTTP Basic authentication
	// If both Headers["Authorization"] and SecretRef are specified,
	// SecretRef takes precedence.
	// +optional
	SecretRef *URLSecretReference `json:"secretRef,omitempty"`

	// InsecureSkipTLSVerify skips TLS certificate verification.
	// WARNING: This is insecure and should only be used for testing
	// or with self-signed certificates in controlled environments.
	// +optional
	InsecureSkipTLSVerify bool `json:"insecureSkipTLSVerify,omitempty"`

	// Timeout specifies the request timeout in seconds.
	// Defaults to 30 seconds if not specified.
	// +optional
	// +kubebuilder:default=30
	// +kubebuilder:validation:Minimum=1
	Timeout *int32 `json:"timeout,omitempty"`
}

// URLSecretReference references a Secret for URL authentication.
type URLSecretReference struct {
	// Name of the Secret containing authentication credentials.
	// +required
	Name string `json:"name"`
}

// ContextItem defines context with content and mount path.
// Used directly in Job/Agent specs to provide additional context for job execution.
// +kubebuilder:validation:XValidation:rule="self.type != 'Text' || has(self.text)",message="text is required when type is Text"
// +kubebuilder:validation:XValidation:rule="self.type != 'ConfigMap' || has(self.configMap)",message="configMap is required when type is ConfigMap"
// +kubebuilder:validation:XValidation:rule="self.type != 'Git' || has(self.git)",message="git is required when type is Git"
// +kubebuilder:validation:XValidation:rule="self.type != 'URL' || has(self.url)",message="url is required when type is URL"
// +kubebuilder:validation:XValidation:rule="self.type != 'Skill' || has(self.skill)",message="skill is required when type is Skill"
// +kubebuilder:validation:XValidation:rule="self.type != 'Git' || has(self.mountPath)",message="mountPath is required for Git context type"
type ContextItem struct {
	// === Common Fields ===

	// Name is an optional identifier for this context.
	// Used for:
	//   - Logging and debugging (clearer error messages)
	//   - XML tag generation (contexts without a mountPath)
	//   - Context deduplication (same-named contexts can override each other)
	// If not specified, a default name is generated based on the context type and index.
	// +optional
	Name string `json:"name,omitempty"`

	// Description provides human-readable documentation for this context.
	// This is purely for documentation purposes and does not affect behavior.
	// Useful for explaining why a context is included or what it provides.
	// +optional
	Description string `json:"description,omitempty"`

	// === Type and Mount Configuration ===

	// Type of context source: Text, ConfigMap, Git, Runtime, Secret, or URL
	// +required
	Type ContextType `json:"type"`

	// MountPath specifies where the content of this context is placed.
	//
	// On an Agent, a relative path is below the workspaceDir of the Agent and an absolute path is
	// used as it is. On a Job, the path is below the worktree of the job.
	//
	// If not specified, the content is added to the instructions of the engine with XML tags. A
	// Runtime context has no path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`

	// FileMode is the file permission mode for the mounted file (e.g., 0755 for executable scripts).
	// Only applicable when MountPath is specified.
	// If not specified, defaults to 0644.
	// +optional
	FileMode *int32 `json:"fileMode,omitempty"`

	// === Type-Specific Fields ===

	// Text is the text content (required when Type == "Text").
	// Contains text content defined directly in YAML.
	// +optional
	Text string `json:"text,omitempty"`

	// ConfigMap context (required when Type == "ConfigMap")
	// +optional
	ConfigMap *ConfigMapContext `json:"configMap,omitempty"`

	// Git context (required when Type == "Git")
	// +optional
	Git *GitContext `json:"git,omitempty"`

	// Runtime context (optional when Type == "Runtime")
	// Enables kubeadp platform awareness. The controller injects a system prompt
	// that explains the runtime environment to the agent.
	// +optional
	Runtime *RuntimeContext `json:"runtime,omitempty"`

	// URL context (required when Type == "URL")
	// Fetches content from a remote HTTP/HTTPS URL at job execution time.
	// +optional
	URL *URLContext `json:"url,omitempty"`

	// Skill context (required when Type == "Skill")
	// References a Git repository containing SKILL.md files.
	// +optional
	Skill *GitSkillSource `json:"skill,omitempty"`
}
