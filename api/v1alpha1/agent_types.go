// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=ag
// +kubebuilder:printcolumn:JSONPath=`.spec.profile`,name="Profile",type=string,priority=1
// +kubebuilder:printcolumn:JSONPath=`.spec.kubeadpImage`,name="Image",type=string,priority=1
// +kubebuilder:printcolumn:JSONPath=`.spec.maxConcurrentJobs`,name="MaxJobs",type=integer,priority=1
// +kubebuilder:printcolumn:JSONPath=`.status.ready`,name="Ready",type=boolean
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date

// Agent defines a running AI agent instance.
// When created, the controller provisions a Deployment (running OpenCode server) and a Service.
// Jobs reference Agents via agentRef and connect using `opencode run --attach`.
//
// +kubebuilder:validation:XValidation:rule="!has(self.spec.engine) || !has(self.spec.worker) || !has(self.spec.worker.defaultEngine) || self.spec.engine == self.spec.worker.defaultEngine",message="spec.engine must match spec.worker.defaultEngine when both are set"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.orchestrator) || (has(self.spec.role) ? self.spec.role == 'orchestrator' : has(self.spec.templateRef))",message="spec.orchestrator requires spec.role=orchestrator"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.role) || self.spec.role != 'orchestrator' || !has(self.spec.worker)",message="spec.worker is not allowed when spec.role=orchestrator"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.config) || !has(self.spec.configRef)",message="spec.config and spec.configRef are mutually exclusive"
type Agent struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the agent configuration
	Spec AgentSpec `json:"spec"`

	// Status represents the current status of the Agent
	// +optional
	Status AgentStatus `json:"status,omitempty"`
}

// QuotaConfig defines rate limiting for Job starts within a sliding time window.
// This is different from maxConcurrentJobs which limits concurrent running Jobs.
// Quota limits the RATE at which new Jobs can start.
// +kubebuilder:validation:XValidation:rule="!has(self.maxJobStarts) && !has(self.windowSeconds) || has(self.maxJobStarts) && has(self.windowSeconds)",message="spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together"
// +kubebuilder:validation:XValidation:rule="has(self.maxJobStarts) || has(self.windowSeconds) || has(self.provider)",message="spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider"
type QuotaConfig struct {
	// MaxJobStarts is the maximum number of Job starts allowed within the window.
	// It is optional so that an Agent can configure only the provider quota; the
	// start-rate window is enabled only when both MaxJobStarts and WindowSeconds
	// are set.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxJobStarts *int32 `json:"maxJobStarts,omitempty"`

	// WindowSeconds defines the sliding window duration in seconds.
	// For example, 3600 (1 hour) means "max N jobs per hour".
	// Like MaxJobStarts it is optional; the start-rate window is enabled only
	// when both fields are set.
	// +kubebuilder:validation:Minimum=60
	// +kubebuilder:validation:Maximum=86400
	// +optional
	WindowSeconds *int32 `json:"windowSeconds,omitempty"`

	// Provider configures provider-backed quota enforcement for this Agent.
	// When set, the worker's normalised provider snapshot is consulted before
	// Jobs are started and sessions are applied. This is separate from the
	// start-rate limit above: the provider quota is a spending quota, enforced
	// by the operator according to provider.enforcement.
	// +optional
	Provider *QuotaProvider `json:"provider,omitempty"`
}

// JobStartRecord represents a record of a Job start for quota tracking.
// Stored in AgentStatus to persist across controller restarts.
type JobStartRecord struct {
	// JobName is the name of the Job that was started.
	JobName string `json:"jobName"`

	// JobNamespace is the namespace of the Job.
	JobNamespace string `json:"jobNamespace"`

	// StartTime is when the Job transitioned to Running phase.
	StartTime metav1.Time `json:"startTime"`
}

// DeletionPolicy controls what happens to an Agent's persistent volumes when the
// Agent is deleted.
type DeletionPolicy string

const (
	// DeletionPolicyDelete deletes the Agent's PVCs when the Agent is deleted (default).
	// The claims carry the Agent as their controller owner and are garbage-collected by
	// Kubernetes when the Agent goes away.
	DeletionPolicyDelete DeletionPolicy = "Delete"

	// DeletionPolicyRetain keeps the Agent's PVCs when the Agent is deleted. The claims
	// carry no owner reference and remain in the namespace; an Event is recorded on the
	// Agent deletion to say they were retained.
	DeletionPolicyRetain DeletionPolicy = "Retain"
)

// PersistenceConfig configures persistent storage sizes and storage classes for Agents.
// Both sessions and workspace PVCs are always created for every Agent; this struct
// is optional and only overrides the default sizes or StorageClassName.
type PersistenceConfig struct {
	// DeletionPolicy controls what happens to the Agent's persistent volumes when the
	// Agent is deleted. Defaults to "Delete".
	// Deprecated: use Sessions.DeletionPolicy and Workspace.DeletionPolicy instead.
	// Still used as the fallback for any volume that does not set its own DeletionPolicy.
	// +optional
	// +kubebuilder:validation:Enum=Delete;Retain
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`

	// Sessions configures the PVC for OpenCode/worker session data (state, SQLite DB).
	// +optional
	Sessions *VolumePersistence `json:"sessions,omitempty"`

	// Workspace configures the PVC for the workspace directory.
	// +optional
	Workspace *VolumePersistence `json:"workspace,omitempty"`
}

// VolumePersistence defines PVC configuration for a persistent volume.
type VolumePersistence struct {
	// DeletionPolicy controls what happens to this volume's PVC when the Agent is
	// deleted. Falls back to PersistenceConfig.DeletionPolicy, then "Delete".
	// +optional
	// +kubebuilder:validation:Enum=Delete;Retain
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`

	// StorageClassName for the PVC. If empty, uses cluster default StorageClass.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// Size of the PVC.
	// If not specified, defaults to 1Gi for sessions and 10Gi for workspace.
	// Must be a valid resource quantity (e.g. "1Gi", "512Mi") or empty; an
	// invalid value would otherwise fail the reconcile loop that builds the PVC.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == '' || isQuantity(self)",message="size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set"
	Size string `json:"size,omitempty"`
}

// ProxyConfig configures HTTP/HTTPS proxy settings for all containers in generated Pods.
// These environment variables are injected into every init container and worker container.
// The ".svc" and ".cluster.local" suffixes are always appended to NoProxy to prevent
// proxying in-cluster traffic.
type ProxyConfig struct {
	// HttpProxy is the URL of the HTTP proxy server.
	// Sets HTTP_PROXY and http_proxy environment variables.
	// Example: "http://proxy.corp.example.com:8080"
	// +optional
	HttpProxy string `json:"httpProxy,omitempty"` //nolint:staticcheck,revive // JSON API field name convention

	// HttpsProxy is the URL of the HTTPS proxy server.
	// Sets HTTPS_PROXY and https_proxy environment variables.
	// Example: "http://proxy.corp.example.com:8080"
	// +optional
	HttpsProxy string `json:"httpsProxy,omitempty"` //nolint:staticcheck,revive // JSON API field name convention

	// NoProxy is a comma-separated list of hosts that should bypass the proxy.
	// Sets NO_PROXY and no_proxy environment variables.
	// ".svc" and ".cluster.local" are always appended automatically.
	// Example: "localhost,127.0.0.1,10.0.0.0/8,.corp.example.com"
	// +optional
	NoProxy string `json:"noProxy,omitempty"`
}

// PluginTarget specifies which OpenCode plugin runtime to load the plugin into.
// +kubebuilder:validation:Enum=server;tui
type PluginTarget string

const (
	// PluginTargetServer loads the plugin into the OpenCode server runtime.
	// Server plugins run in the background within `opencode serve` and provide hooks
	// for tools, auth, events, message interception, etc.
	// Configuration is injected into opencode.json.
	PluginTargetServer PluginTarget = "server"

	// PluginTargetTUI loads the plugin into the OpenCode TUI runtime.
	// TUI plugins run when users interact with the Agent via `kubeadp-cli agent attach`
	// or the web terminal, providing custom commands, themes, and UI extensions.
	// Configuration is injected into tui.json via OPENCODE_TUI_CONFIG.
	PluginTargetTUI PluginTarget = "tui"
)

// PluginSpec defines an OpenCode plugin to install from the npm registry.
// OpenCode plugins are async TypeScript functions that extend Agent capabilities.
//
// OpenCode supports two plugin targets:
//   - server: backend hooks (tools, auth, events, message interception) — runs in `opencode serve`
//   - tui: terminal UI extensions (commands, themes, UI slots) — runs during interactive sessions
//
// The controller creates a plugin-init container that runs `npm install` to download
// the plugin and all its dependencies into a shared /plugins volume. OpenCode loads
// plugins from file:///plugins/node_modules/{package} — the executor container does
// not need npm installed.
type PluginSpec struct {
	// Name is the npm package specifier of the plugin.
	// Supports standard npm specifier formats:
	//   "cc-safety-net"                    — latest version
	//   "cc-safety-net@0.8.2"             — specific version
	//   "@aexol/opencode-tui"             — scoped package
	//   "@aexol/opencode-tui@^1.0.0"      — version range
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Target specifies which OpenCode plugin runtime to load this plugin into.
	// - "server" (default): loaded by `opencode serve`, provides backend hooks
	// - "tui": loaded during interactive terminal sessions, provides UI extensions
	//
	// +optional
	// +kubebuilder:default=server
	Target PluginTarget `json:"target,omitempty"`

	// Options is an arbitrary JSON object passed to the plugin function
	// as the second argument (PluginOptions).
	// Each plugin defines its own options schema.
	//
	// Example:
	//   options:
	//     endpoint: "http://otel-collector:4318"
	//     verbose: true
	//
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Options *runtime.RawExtension `json:"options,omitempty"`
}

// MCPServerSpec defines a Model Context Protocol server that is installed from
// the npm registry and wired into every engine of the Agent.
//
// The controller installs the package with the same plugin-init container and
// shared /plugins volume used for plugins, and passes the server list to the
// worker, which resolves the package's bin entry and starts it with `node`.
// Each engine receives the server in its own configuration format
// (opencode `mcp`, claude-code and antigravity `mcpServers`), so one
// declaration works for all three engines.
//
// Prefer a shared HTTP MCP server when one is available: several Agents then
// share one running server, and no per-Agent install or process is needed.
// Use spec.mcpServers for servers that must run next to the Agent (local
// files, private network, npm-only distribution).
type MCPServerSpec struct {
	// Name is the identifier of the MCP server in the engine configuration.
	// Engines list servers under this name; it must be a unique identifier
	// made of letters, digits, hyphens and underscores.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`
	Name string `json:"name"`

	// Package is the npm package specifier of the MCP server.
	// Supports standard npm specifier formats:
	//   "server-filesystem"                — latest version
	//   "server-filesystem@0.3.0"          — specific version
	//   "@org/server-filesystem"           — scoped package
	//   "@org/server-filesystem@^1.2.0"    — version range
	//
	// The package must ship a `bin` entry; the server is started as
	// `node <bin-entry>` from the shared /plugins volume.
	//
	// +required
	// +kubebuilder:validation:MinLength=1
	Package string `json:"package"`

	// Args are passed to the server entry point after it.
	//
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	Args []string `json:"args,omitempty"`

	// Env sets environment variables for the server process. The server also
	// inherits the environment of its engine (including the Agent's
	// spec.credentials env vars).
	//
	// +optional
	// +kubebuilder:validation:MaxProperties=32
	Env map[string]string `json:"env,omitempty"`
}

// AgentTemplateReference is a reference to an AgentTemplate in the same namespace.
type AgentTemplateReference struct {
	// Name of the AgentTemplate.
	// +required
	Name string `json:"name"`

	// Omit names entries of the template's lists (contexts, skills, plugins, mcpServers,
	// credentials, extraPorts, imagePullSecrets) that this Agent does not take.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	Omit []string `json:"omit,omitempty"`
}

// AgentSpec defines agent configuration
type AgentSpec struct {
	// TemplateRef references the AgentTemplate this Agent is an instance of.
	// The Agent takes every setting from the template that it does not set itself; named list
	// entries of both are combined, and the Agent's entry wins on the same name.
	// The engine and the role of both must agree, and a template of a team or project is only
	// for its members; otherwise the condition TemplateValid is False and the Agent keeps
	// running as it is.
	// +optional
	TemplateRef *AgentTemplateReference `json:"templateRef,omitempty"`

	// TeamRef references the Team in the same namespace that this Agent belongs to.
	TeamRef *TeamReference `json:"teamRef"`

	// Profile is a brief, human-readable summary of the Agent's purpose and capabilities.
	// This is for documentation and discovery only — it has no functional effect on execution.
	// Visible via `kubectl get agents -o wide` for quick identification.
	//
	// Example:
	//   profile: "Full-stack development agent with GitHub and AWS access"
	// +optional
	Profile string `json:"profile,omitempty"`

	// AgentImage specifies the OpenCode init container image.
	//
	// Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI
	// engine, so no separate opencode init container image is
	// used any more. Kept for CRD compatibility.
	// +optional
	AgentImage string `json:"agentImage,omitempty"`

	// KubeadpImage specifies the kubeadp-agent image.
	// This image contains the kubeadp-agent and kubeadp-cli binaries and the
	// bundled CLI engines; it runs the worker or orchestrator directly as the
	// main container.
	// If not specified, defaults to the kubeadp-agent image pinned by the operator release.
	// +optional
	KubeadpImage string `json:"kubeadpImage,omitempty"`

	// AttachImage specifies the lightweight image used for --attach Pods.
	//
	// Deprecated: ignored. Kept for CRD compatibility.
	// +optional
	AttachImage string `json:"attachImage,omitempty"`

	// WorkspaceDir specifies the working directory inside the agent container.
	// This is where projects and context files are placed.
	// The agent image must support the WORKSPACE_DIR environment variable.
	// Without it the value of the template, then of KubeadpConfig.spec.agentDefaults, then
	// /workspace is used.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern=`^/.*`
	WorkspaceDir string `json:"workspaceDir,omitempty"`

	// Deprecated: ignored. The kubeadp-agent of the image starts the engine. Kept for CRD
	// compatibility.
	// +optional
	Command []string `json:"command,omitempty"`

	// Contexts provides default contexts for all jobs using this Agent.
	// A Job can add its own contexts.
	//
	// Use this for organization-wide defaults like coding standards, security policies,
	// or common tool configurations that should apply to all jobs.
	// +optional
	Contexts []ContextItem `json:"contexts,omitempty"`

	// Skills defines external skill sources for the Agent.
	// Skills are SKILL.md files organized as one-folder-per-skill in Git repositories.
	// The controller clones skill repositories and auto-injects skills.paths into
	// the OpenCode configuration so skills are discovered automatically.
	//
	// Skills are semantically different from Contexts:
	//   - Contexts provide knowledge ("what the agent knows")
	//   - Skills provide capabilities ("what the agent can do")
	//
	// When templateRef is set, Agent skills replace template skills (same as contexts).
	// +optional
	Skills []SkillSource `json:"skills,omitempty"`

	// Plugins declares OpenCode plugins to load for this Agent.
	// The controller merges these into the OpenCode configuration's plugin array.
	// Plugin credentials should be provided via spec.credentials (as env vars).
	//
	// Plugins extend Agent capabilities through OpenCode's hook system:
	// custom tools, auth providers, message interception, event handling, etc.
	//
	// When templateRef is set, Agent plugins replace template plugins (same merge
	// strategy as contexts, skills, and credentials).
	//
	// Example:
	//   plugins:
	//     - name: "@kubeadp/opencode-slack-plugin"
	//     - name: "opencode-plugin-otel"
	//       options:
	//         endpoint: "http://otel-collector:4318"
	// +optional
	Plugins []PluginSpec `json:"plugins,omitempty"`

	// MCPServers declares Model Context Protocol servers for this Agent.
	// Each server is installed from the npm registry into the shared /plugins
	// volume (same mechanism as plugins) and wired into every engine's MCP
	// configuration, so one declaration serves all engines. Prefer a shared
	// HTTP MCP server when one is available.
	//
	// When templateRef is set, Agent mcpServers combine with template
	// mcpServers (the Agent's entry wins on the same name, same merge
	// strategy as plugins).
	//
	// Example:
	//   mcpServers:
	//     - name: "filesystem"
	//       package: "@modelcontextprotocol/server-filesystem"
	//       args: ["/workspace"]
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	MCPServers []MCPServerSpec `json:"mcpServers,omitempty"`

	// Config provides OpenCode configuration as an inline object.
	// This configuration is written to /tools/opencode.json and the OPENCODE_CONFIG
	// environment variable is set to point to this file.
	//
	// The config should be a valid JSON object compatible with OpenCode's config schema.
	// See: https://opencode.ai/config.json for the schema.
	//
	// Mutually exclusive with configRef — use one or the other.
	//
	// Example:
	//   config:
	//     model: opencode/big-pickle
	//     small_model: opencode/big-pickle
	//
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Config *runtime.RawExtension `json:"config,omitempty"`

	// ConfigMapRef references a ConfigMap containing the OpenCode configuration.
	// The controller reads the ConfigMap at reconcile time and uses its content
	// the same way as inline config (written to /tools/opencode.json, with
	// skills/plugins injected before writing).
	//
	// The ConfigMap must contain a key with the OpenCode config JSON.
	// If key is omitted, defaults to "opencode.json".
	// The value must be a valid JSON object compatible with OpenCode's config schema.
	// See: https://opencode.ai/config.json for the schema.
	//
	// Mutually exclusive with config — use one or the other.
	//
	// Example:
	//   configRef:
	//     configMapRef:
	//       name: my-opencode-config
	//       key: config.json
	//
	// +optional
	ConfigRef *OpenCodeConfigSource `json:"configRef,omitempty"`

	// Credentials defines secrets that should be available to the agent.
	// Similar to GitHub Actions secrets, these can be mounted as files or
	// exposed as environment variables.
	//
	// Example use cases:
	//   - GitHub token for repository access (env: GITHUB_TOKEN)
	//   - SSH keys for git operations (file: ~/.ssh/id_rsa)
	//   - API keys for external services (env: ANTHROPIC_API_KEY)
	//   - Cloud credentials (file: ~/.config/gcloud/credentials.json)
	// +optional
	Credentials []Credential `json:"credentials,omitempty"`

	// PodSpec defines advanced Pod configuration for agent pods.
	// This includes labels, scheduling, runtime class, and other Pod-level settings.
	// Use this for fine-grained control over how agent pods are created.
	// +optional
	PodSpec *AgentPodSpec `json:"podSpec,omitempty"`

	// MaxConcurrentJobs limits the number of Jobs that can run concurrently
	// using this Agent. When the limit is reached, new Jobs will enter Queued
	// phase until capacity becomes available.
	//
	// This is useful when the Agent uses backend AI services with rate limits
	// (e.g., Claude, Gemini API quotas) to prevent overwhelming the service.
	//
	// - nil or 0: unlimited (default behavior, no concurrency limit)
	// - positive number: maximum number of Jobs that can be in Running phase
	//
	// Example:
	//   maxConcurrentJobs: 3  # Only 3 Jobs can run at once
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxConcurrentJobs *int32 `json:"maxConcurrentJobs,omitempty"`

	// Quota defines rate limiting for Job starts within a sliding time window.
	// When configured, Jobs will be queued if the quota is exceeded.
	// This is complementary to maxConcurrentJobs:
	//   - maxConcurrentJobs: limits how many Jobs run at once
	//   - quota: limits how quickly new Jobs can start
	//
	// Example:
	//   quota:
	//     maxJobStarts: 10
	//     windowSeconds: 3600  # 10 jobs per hour
	// +optional
	Quota *QuotaConfig `json:"quota,omitempty"`

	// CABundle configures custom CA certificates for TLS verification.
	// The CA bundle is mounted into all init containers (repo-sync, context-init, plugin-init)
	// and the worker container, enabling HTTPS access to servers using private/self-signed CAs.
	//
	// Compatible with cert-manager trust-manager Bundle resources (ConfigMap with "ca-bundle.crt" key).
	//
	// Example:
	//   caBundle:
	//     configMapRef:
	//       name: custom-ca-bundle
	//       key: ca-bundle.crt
	// +optional
	CABundle *CABundleConfig `json:"caBundle,omitempty"`

	// Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods.
	// When set, HTTP_PROXY, HTTPS_PROXY, NO_PROXY (and lowercase variants) environment
	// variables are injected into all init containers and the worker container.
	//
	// This is useful in enterprise environments where all outbound traffic must go
	// through a corporate proxy server.
	//
	// Agent-level proxy overrides cluster-level proxy from KubeadpConfig.
	//
	// Example:
	//   proxy:
	//     httpProxy: "http://proxy.corp.example.com:8080"
	//     httpsProxy: "http://proxy.corp.example.com:8080"
	//     noProxy: "localhost,127.0.0.1,10.0.0.0/8"
	// +optional
	Proxy *ProxyConfig `json:"proxy,omitempty"`

	// ImagePullSecrets is a list of references to secrets for pulling container images
	// from private registries. These are added to the Pod spec's imagePullSecrets field.
	//
	// This is useful when kubeadpImage (or deprecated agentImage/attachImage) is hosted in
	// private registries that require authentication (e.g., Harbor, AWS ECR, GCR).
	//
	// The referenced Secrets must exist in the same namespace as the Agent and be
	// of type kubernetes.io/dockerconfigjson.
	//
	// Example:
	//   imagePullSecrets:
	//     - name: harbor-registry-secret
	//     - name: gcr-secret
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// Port is the port OpenCode server listens on inside the Agent's Deployment.
	// Jobs connect to the Agent via this port using `opencode run --attach`.
	// Orchestrator Agents ignore this field: their server always listens on 8002.
	// Defaults to 4096 if not specified.
	// +optional
	// +kubebuilder:default=4096
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`

	// ExtraPorts defines additional ports to expose on the Agent's Service and Deployment.
	// This is useful for DinD scenarios where containers running inside the agent
	// need to be accessible from outside (e.g., web application UIs, VS Code server,
	// database ports for debugging).
	//
	// Each extra port is added to both the Deployment's container ports and the
	// Agent's Service. Users can then access them via kubectl port-forward or Ingress.
	//
	// Example:
	//   extraPorts:
	//     - name: webapp
	//       port: 3000
	//     - name: vscode
	//       port: 8080
	// +optional
	ExtraPorts []ExtraPort `json:"extraPorts,omitempty"`

	// Persistence configures persistent storage sizes and storage classes for the Agent.
	// Sessions and workspace PVCs are always created; when omitted, default sizes
	// (1Gi sessions, 10Gi workspace) and the cluster default StorageClass are used.
	// +optional
	Persistence *PersistenceConfig `json:"persistence,omitempty"`

	// Suspend scales the Agent's Deployment to 0 replicas when true.
	// The Agent is stopped but PVCs and Service are retained, so it
	// can be resumed without data loss. Jobs targeting a suspended Agent
	// enter Queued phase until the Agent is resumed.
	//
	// This field can be set by users (via kubectl/UI) or by the controller
	// when standby is configured (automatic lifecycle management).
	//
	// Similar to Kubernetes CronJob's spec.suspend field.
	// +optional
	Suspend bool `json:"suspend,omitempty"`

	// Standby configures automatic suspend/resume lifecycle management.
	// When configured, the controller automatically:
	//   - Suspends the Agent (sets spec.suspend=true) after idleTimeout with no active Jobs
	//   - Resumes the Agent (sets spec.suspend=false) when a new Job arrives
	//
	// Without standby, spec.suspend is controlled only by the user.
	//
	// Example:
	//   standby:
	//     idleTimeout: "30m"   # Auto-suspend after 30 minutes idle
	// +optional
	Standby *StandbyConfig `json:"standby,omitempty"`

	// UpdatePolicy controls when the controller applies pending pod-template
	// updates to the Agent's Deployment. By default the controller holds an
	// update while jobs are running on the Agent and applies it once they
	// finish (or after maxWait at the latest).
	//
	// Example:
	//   updatePolicy:
	//     maxWait: "30m"   # Apply the update at the latest after 30 minutes
	// +optional
	UpdatePolicy *UpdatePolicy `json:"updatePolicy,omitempty"`

	// Share configures a shareable terminal link for this Agent.
	// When enabled, the controller generates a cryptographic share token and stores it
	// in a Secret. The kubeadp server exposes a standalone terminal page at
	// /s/{token} that requires no Kubernetes credentials.
	//
	// This enables Agent developers to share terminal access with "Agent Consumers"
	// (e.g., QA engineers, stakeholders) who don't have cluster access.
	//
	// Example:
	//   share:
	//     enabled: true
	//     expiresAt: "2026-05-01T00:00:00Z"
	// +optional
	Share *ShareConfig `json:"share,omitempty"`

	// WebTerminal configures the authenticated ttyd web terminal for this Agent (default: enabled on port 8443).
	// +optional
	WebTerminal *WebTerminalConfig `json:"webTerminal,omitempty"`

	// Engine specifies the execution engine for the Agent.
	// Single source of truth that maps to worker.default_engine.
	// +optional
	// +kubebuilder:validation:Enum=opencode;antigravity;claude-code
	Engine *AgentEngine `json:"engine,omitempty"`

	// EngineTerms declares that the administrator has accepted the legal terms
	// of the engine and sets the data-sharing choice. kubeadp never accepts
	// terms itself.
	// +optional
	EngineTerms *EngineTermsConfig `json:"engineTerms,omitempty"`

	// Worker configures the kubeadp-agent worker daemon settings.
	// Mirrors SPEC 9.2 [common] and [worker] configuration keys.
	// Rendered into ConfigMap <agent>-worker-config mounted at /etc/kubeadp-agent/config.toml.
	// +optional
	Worker *WorkerConfig `json:"worker,omitempty"`

	// Role selects the daemon the server pod runs: worker or orchestrator.
	// An Agent that does not set it takes the role of its template, and worker without one; the
	// controller writes it here. Immutable. Sessions (AgentSession) exist on orchestrator
	// Agents only.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="role is immutable"
	Role AgentRole `json:"role,omitempty"`

	// Projects attaches the Agent to Projects of its namespace. The Agent receives each
	// Project's repositories, contexts, skills and plugins (before its own), and runs the Jobs
	// of those Projects. Jobs name their Project in spec.project.
	//
	// Every Agent belongs to at least one Project; there is no default, so the Projects must
	// exist before the Agent is created.
	//
	// +required
	// +kubebuilder:validation:MinItems=1
	// +listType=map
	// +listMapKey=name
	Projects []ProjectReference `json:"projects,omitempty"`

	// Orchestrator configures an orchestrator Agent; only allowed when role=orchestrator.
	// +optional
	Orchestrator *OrchestratorConfig `json:"orchestrator,omitempty"`

	// Instructions mounts the global instruction file for worker jobs read-only
	// at /etc/kubeadp-agent/instructions/global.md. Only the Global key is used;
	// SessionsFrom is ignored for a worker Agent. Orchestrators keep using
	// orchestrator.instructions.
	// +optional
	Instructions *OrchestratorInstructions `json:"instructions,omitempty"`
}

// AgentStatus defines the observed state of Agent
type AgentStatus struct {
	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the Agent's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// JobStartHistory tracks recent Job starts for quota enforcement.
	// The controller prunes entries older than the quota window automatically.
	// This is only populated when quota is configured on the Agent.
	// +optional
	// +listType=atomic
	JobStartHistory []JobStartRecord `json:"jobStartHistory,omitempty"`

	// DeploymentName is the name of the Kubernetes Deployment running the Agent.
	// Format: "{agent-name}-server"
	// +optional
	DeploymentName string `json:"deploymentName,omitempty"`

	// ServiceName is the name of the Kubernetes Service exposing the Agent.
	// Format: "{agent-name}"
	// +optional
	ServiceName string `json:"serviceName,omitempty"`

	// URL is the in-cluster URL to reach the Agent's OpenCode server.
	// Format: "http://{service-name}.{namespace}.svc.cluster.local:{port}"
	// Jobs use this URL with `opencode run --attach` to connect to the Agent.
	// +optional
	URL string `json:"url,omitempty"`

	// Ready indicates whether the Agent's Deployment is ready to accept jobs.
	// +optional
	Ready bool `json:"ready,omitempty"`

	// Suspended mirrors spec.suspend for observability.
	// When true, Ready is always false. Use this to distinguish "suspended"
	// from "not ready due to an issue".
	// +optional
	Suspended bool `json:"suspended,omitempty"`

	// IdleSince records when the Agent became idle (no running or queued Jobs).
	// Nil when Jobs are active. Used with spec.standby to determine
	// when to auto-suspend.
	// +optional
	IdleSince *metav1.Time `json:"idleSince,omitempty"`

	// Share contains the status of the share link feature.
	// +optional
	Share *ShareStatus `json:"share,omitempty"`

	// Worker contains the observed status of the kubeadp-agent worker daemon.
	// Mirrored from the worker API.
	// +optional
	Worker *WorkerStatus `json:"worker,omitempty"`

	// Quota contains the observed provider quota state of the Agent,
	// mirrored from the worker's /quota response. This is only populated when
	// spec.quota.provider is configured.
	// +optional
	Quota *QuotaStatus `json:"quota,omitempty"`

	// Inherited lists what the Agent takes from its template and from the platform defaults.
	// +optional
	// +listType=atomic
	Inherited []InheritedValue `json:"inherited,omitempty"`

	// Role mirrors spec.role.
	// +optional
	Role AgentRole `json:"role,omitempty"`

	// Engine is the effective execution engine for this Agent (spec.engine when set,
	// else inherited from template / KubeadpConfig workerDefaults / built-in default "opencode").
	// +optional
	Engine AgentEngine `json:"engine,omitempty"`

	// HindsightMemory reports the worker's Hindsight memory save status: the
	// targeted bank, the last successful save, items waiting to be sent and the
	// last error.
	// +optional
	HindsightMemory *HindsightMemoryStatus `json:"hindsightMemory,omitempty"`

	// Orchestrator reports the operator-managed components of an orchestrator Agent.
	// +optional
	Orchestrator *OrchestratorStatus `json:"orchestrator,omitempty"`

	// Team reports the team (spec.teamRef) this Agent belongs to and its members.
	// Populated for every Agent with a teamRef.
	// +optional
	Team *TeamStatus `json:"team,omitempty"`
}

// TeamStatus reports the team of an Agent.
type TeamStatus struct {
	// Group is the team name (spec.teamRef.name).
	// +optional
	Group string `json:"group,omitempty"`

	// SecretName is the name of the Agent's kubeadp Secret holding its api-token
	// (KubeadpSecretNameFor). Rotate the token by deleting the Secret; the
	// operator recreates it with a new one.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// Members lists the Agents of the namespace that share the same team.
	// +optional
	// +listType=atomic
	Members []TeamMember `json:"members,omitempty"`
}

// InheritedValue is one value an Agent does not set itself.
type InheritedValue struct {
	// Field is the path of the value below spec; an entry of a named list is written as
	// "credentials/github".
	Field string `json:"field"`

	// From is the source of the value: the template or the platform defaults (KubeadpConfig).
	// +kubebuilder:validation:Enum=template;platform
	From string `json:"from"`
}

// TeamMember describes one member of a peer group.
type TeamMember struct {
	// Name is the Agent name.
	// +required
	Name string `json:"name"`

	// Role is the member's role (worker or orchestrator).
	// +optional
	Role AgentRole `json:"role,omitempty"`

	// Ready indicates whether the member's server Deployment is ready.
	// +optional
	Ready bool `json:"ready,omitempty"`
}

// StandbyConfig configures automatic suspend/resume lifecycle management for an Agent.
// When configured on an Agent, the controller manages spec.suspend automatically:
// it suspends the Agent after idleTimeout with no active Jobs, and resumes it
// when a new Job arrives.
type StandbyConfig struct {
	// IdleTimeout is the duration after which the Agent is automatically suspended
	// when there are no running or queued Jobs.
	//
	// Example: "30m", "1h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	IdleTimeout metav1.Duration `json:"idleTimeout"`
}

// UpdatePolicy controls when the controller applies pending pod-template
// updates to an Agent's Deployment.
type UpdatePolicy struct {
	// MaxWait is the maximum time the controller holds a pending pod-template
	// update while jobs are running on the Agent. Once exceeded, the update is
	// applied even if jobs are still running; running jobs are interrupted and
	// can continue on the new pod. Set to "0s" to apply updates immediately
	// without waiting for running jobs.
	//
	// Defaults to 60m when unset. Example: "30m", "1h".
	// +optional
	// +kubebuilder:default="60m"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	MaxWait *metav1.Duration `json:"maxWait,omitempty"`
}

// ShareConfig configures a shareable terminal link for an Agent.
// When enabled, the controller generates a cryptographic token stored in a Secret,
// and the kubeadp server exposes a standalone terminal page at /s/{token}
// that requires no Kubernetes credentials.
// EngineTermsConfig declares the administrator's acceptance of the engine's
// legal terms and data-sharing choice. kubeadp never accepts terms itself.
type EngineTermsConfig struct {
	// Accepted declares that the administrator has accepted the terms of service
	// of the engine. Defaults to false; kubeadp never sets this to true.
	// +kubebuilder:default=false
	Accepted bool `json:"accepted"`

	// DataSharing controls whether the engine may share usage data or telemetry
	// with the provider where the engine offers a supported setting.
	// Defaults to false.
	// +optional
	// +kubebuilder:default=false
	DataSharing bool `json:"dataSharing,omitempty"`
}

// WebTerminalConfig configures the authenticated ttyd web terminal.
type WebTerminalConfig struct {
	// Enabled controls whether ttyd is started in the Agent pod (default: true).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Port is the TCP port ttyd listens on (default: 8443).
	// +optional
	// +kubebuilder:default=8443
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port,omitempty"`
}

type ShareConfig struct {
	// Enabled enables the share link feature.
	// When set to true, the controller generates a share token and stores it in a Secret.
	// When set to false (or the field is removed), the controller deletes the share Secret.
	Enabled bool `json:"enabled"`

	// ExpiresAt is the optional expiry time for the share link.
	// After this time, the link becomes invalid and the controller marks status.share.active as false.
	// The token Secret is retained (not deleted) so re-enabling with a new expiresAt reuses the same token.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`

	// AllowedIPs is an optional list of CIDR ranges allowed to access the share link.
	// When set, the server validates the client IP against these ranges.
	// Empty means all IPs are allowed.
	//
	// Example:
	//   allowedIPs: ["10.0.0.0/8", "192.168.1.0/24"]
	// +optional
	AllowedIPs []string `json:"allowedIPs,omitempty"`
}

// ShareStatus represents the observed state of the share link feature.
type ShareStatus struct {
	// SecretName is the name of the Secret containing the share token.
	// Format: "{agent-name}-share"
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// URL is the full shareable URL.
	// Only set when the server's external URL is configured in KubeadpConfig.
	// +optional
	URL string `json:"url,omitempty"`

	// Active indicates whether the share link is currently valid.
	// False when: share is disabled, expired, or Agent is not ready.
	// +optional
	Active bool `json:"active,omitempty"`
}

// ExtraPort defines an additional port to expose on the Agent's Service and Deployment.
// This enables access to services running inside the agent container, such as
// web applications started via Docker-in-Docker, VS Code server, or database ports.
type ExtraPort struct {
	// Name is the name of this port within the Service.
	// Must be unique among all ports (including the main OpenCode server port).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=15
	Name string `json:"name"`

	// Port is the port number to expose on both the container and the Service.
	// +required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// Protocol defaults to TCP.
	// +optional
	// +kubebuilder:default=TCP
	// +kubebuilder:validation:Enum=TCP;UDP
	Protocol corev1.Protocol `json:"protocol,omitempty"`
}

// InitContainerOverrides allows injecting extra environment variables and
// volume mounts into a specific kubeadp-managed init or sidecar container.
// This is useful for enterprise environments (e.g., OpenShift with SCC) that
// require custom env vars such as HOME, or need to mount additional secrets
// into specific system containers.
type InitContainerOverrides struct {
	// ExtraEnv defines additional environment variables for this container.
	// These are appended after the controller-managed env vars, so they can
	// override controller defaults (e.g., HOME, SHELL) if needed.
	//
	// Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef,
	// and fieldRef.
	//
	// Example — fix HOME for OpenShift SCC compatibility:
	//   extraEnv:
	//     - name: HOME
	//       value: /tmp
	//
	// Example — inject a secret value:
	//   extraEnv:
	//     - name: GIT_TOKEN
	//       valueFrom:
	//         secretKeyRef:
	//           name: my-git-secret
	//           key: token
	//
	// +optional
	ExtraEnv []corev1.EnvVar `json:"extraEnv,omitempty"`

	// ExtraVolumeMounts defines additional volume mounts for this container.
	// Referenced volumes must be declared in podSpec.extraVolumes.
	//
	// Example — mount a corporate CA bundle into repo-sync:
	//   extraVolumeMounts:
	//     - name: corp-ca
	//       mountPath: /etc/ssl/corp
	//       readOnly: true
	//
	// +optional
	ExtraVolumeMounts []corev1.VolumeMount `json:"extraVolumeMounts,omitempty"`
}

// SystemContainerOverrides configures per-container-type overrides for
// kubeadp-managed system containers (init containers and repo-sync sidecar).
// Use this when you need different env vars or volume mounts on specific
// container types rather than all containers.
//
// Container types and their roles:
//   - contextInit: copies ConfigMap content into the writable workspace
//   - repoSync: the repo-sync sidecar and init container that keep Git contexts in sync
//   - pluginInit: installs OpenCode plugins via npm
type SystemContainerOverrides struct {
	// ContextInit configures overrides for the context-init init container.
	// This container copies ConfigMap content into the writable workspace directory.
	// +optional
	ContextInit *InitContainerOverrides `json:"contextInit,omitempty"`

	// RepoSync configures overrides applied to the repo-sync sidecar and its
	// init container (kubeadp-agent repo-sync), which sync the Git contexts of an Agent.
	// +optional
	RepoSync *InitContainerOverrides `json:"repoSync,omitempty"`

	// PluginInit configures overrides for the plugin-init init container.
	// This container installs OpenCode plugins via npm into the shared /plugins volume.
	// +optional
	PluginInit *InitContainerOverrides `json:"pluginInit,omitempty"`
}

// AgentPodSpec defines advanced Pod configuration for agent pods.
// This groups all Pod-level settings that control how the agent container runs.
// These settings apply to the Agent's Deployment.
type AgentPodSpec struct {
	// Labels defines additional labels to add to the agent pod.
	// These labels are applied to the Pod template and enable integration with:
	//   - NetworkPolicy podSelector for network isolation
	//   - Service selector for service discovery
	//   - PodMonitor/ServiceMonitor for Prometheus monitoring
	//   - Any other label-based pod selection
	//
	// Example: To make pods match a NetworkPolicy with podSelector:
	//   labels:
	//     network-policy: agent-restricted
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations defines additional annotations to add to the agent pod template.
	// These annotations are applied to the Pod template (and, for Agents, the
	// Deployment's pod template) alongside controller-managed annotations.
	//
	// Unlike labels, annotations are not used for selection, but they ARE included
	// in the Deployment's pod template spec, so changing them triggers a new
	// ReplicaSet and rolling update. This makes them suitable for:
	//   - Hashing ConfigMap/Secret contents to force rollouts when mounted
	//     configuration changes (e.g., checksum/config: <sha256>)
	//   - Integrating with tooling that reads pod annotations (e.g., vault-agent
	//     injection, Istio, Datadog)
	//   - Arbitrary non-identifying metadata
	//
	// Example — roll pods when a mounted ConfigMap changes:
	//   annotations:
	//     checksum/config: <sha256-of-configmap-data>
	//
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// Scheduling defines pod scheduling configuration for agent pods.
	// This includes node selection, tolerations, and affinity rules.
	// +optional
	Scheduling *PodScheduling `json:"scheduling,omitempty"`

	// RuntimeClassName specifies the RuntimeClass to use for agent pods.
	// RuntimeClass provides a way to select container runtime configurations
	// such as gVisor (runsc) or Kata Containers for enhanced isolation.
	//
	// This is useful when running untrusted AI agent code that may generate
	// and execute arbitrary commands. Using gVisor or Kata provides an
	// additional layer of security beyond standard container isolation.
	//
	// The RuntimeClass must exist in the cluster before use.
	// Common values: "gvisor", "kata", "runc" (default if not specified)
	//
	// Example:
	//   runtimeClassName: gvisor
	//
	// See: https://kubernetes.io/docs/concepts/containers/runtime-class/
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// Resources specifies the compute resources (CPU, memory) for the agent container.
	// This applies to the Agent's Deployment.
	// If not specified, uses the cluster's default resource limits.
	//
	// Example:
	//   resources:
	//     requests:
	//       memory: "512Mi"
	//       cpu: "500m"
	//     limits:
	//       memory: "2Gi"
	//       cpu: "2"
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// SecurityContext defines the security options for the agent container.
	// This is applied to the worker container (and init containers where applicable).
	//
	// If not specified, a restricted default is applied:
	//   - allowPrivilegeEscalation: false
	//   - capabilities: drop ALL
	//   - seccompProfile: RuntimeDefault
	//
	// Enterprise users can further tighten this with:
	//   - runAsNonRoot: true
	//   - readOnlyRootFilesystem: true (requires emptyDir volumes for writable paths)
	//
	// Example:
	//   securityContext:
	//     runAsNonRoot: true
	//     allowPrivilegeEscalation: false
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`

	// PodSecurityContext defines pod-level security attributes and common container settings.
	// Applied to the Pod spec directly (affects all containers).
	//
	// Example:
	//   podSecurityContext:
	//     runAsUser: 1000
	//     runAsGroup: 1000
	//     fsGroup: 1000
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`

	// Lifecycle describes actions that the management system should take in response
	// to container lifecycle events. This is applied to the executor (worker) container.
	//
	// Common use case: start a sidecar process (e.g., code-server, language server)
	// alongside the main OpenCode process using a postStart hook.
	//
	// Note: postStart runs in parallel with the container's entrypoint (not sequentially).
	// If the postStart handler fails, the container is killed and restarted.
	// The handler should complete quickly — use background processes (&) for long-running services.
	//
	// Example — start code-server alongside OpenCode:
	//   lifecycle:
	//     postStart:
	//       exec:
	//         command: ["/usr/local/bin/start-code-server.sh"]
	//
	// See: https://kubernetes.io/docs/concepts/containers/container-lifecycle-hooks/
	// +optional
	Lifecycle *corev1.Lifecycle `json:"lifecycle,omitempty"`

	// ExtraVolumes defines additional volumes to add to the agent pod.
	// These volumes are appended to the pod's volume list alongside
	// the controller-managed volumes (tools, workspace, etc.).
	//
	// Use this to mount ConfigMaps, Secrets, PVCs, NFS shares, or any other
	// Kubernetes volume types into agent pods. Combined with ExtraVolumeMounts,
	// this enables scenarios like:
	//   - Mounting shared skills from a PVC or NFS share
	//   - Providing configuration files from ConfigMaps
	//   - Attaching external storage for large datasets
	//
	// Example — mount shared skills from NFS:
	//   extraVolumes:
	//     - name: shared-skills
	//       nfs:
	//         server: nfs.example.com
	//         path: /exports/skills
	//
	// +optional
	ExtraVolumes []corev1.Volume `json:"extraVolumes,omitempty"`

	// ExtraVolumeMounts defines additional volume mounts for the executor (worker) container.
	// Each mount must reference a volume defined in ExtraVolumes by name.
	//
	// Mounts are applied to the main executor container only (not init containers).
	// To mount volumes into init containers, use podSpec.systemContainers.*.extraVolumeMounts.
	//
	// Example — mount shared skills into the OpenCode skills directory:
	//   extraVolumeMounts:
	//     - name: shared-skills
	//       mountPath: /workspace/.opencode/skills
	//       readOnly: true
	//
	// +optional
	ExtraVolumeMounts []corev1.VolumeMount `json:"extraVolumeMounts,omitempty"`

	// ExtraEnv defines additional environment variables injected into ALL containers
	// in the agent pod — every init container and the executor container.
	// These are appended after controller-managed env vars, so they can override
	// controller defaults (e.g., HOME, SHELL) when necessary.
	//
	// Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef,
	// and fieldRef.
	//
	// For per-container-type targeting, use podSpec.systemContainers instead.
	//
	// Example — inject a corporate registry URL into all containers:
	//   extraEnv:
	//     - name: CORPORATE_REGISTRY
	//       value: registry.corp.example.com
	//     - name: MY_API_KEY
	//       valueFrom:
	//         secretKeyRef:
	//           name: api-keys
	//           key: my-api-key
	//
	// +optional
	ExtraEnv []corev1.EnvVar `json:"extraEnv,omitempty"`

	// SystemContainers configures per-container-type overrides for kubeadp-managed
	// system containers (init containers and repo-sync sidecar).
	// Use this for fine-grained control when you need different env vars or volume mounts
	// on specific container types rather than all containers.
	//
	// This is particularly useful for OpenShift SCC environments where the repo-sync
	// containers need HOME=/tmp set explicitly:
	//
	//   systemContainers:
	//     repoSync:
	//       extraEnv:
	//         - name: HOME
	//           value: /tmp
	//
	// +optional
	SystemContainers *SystemContainerOverrides `json:"systemContainers,omitempty"`
}

// PodScheduling defines scheduling configuration for agent pods.
// All fields are applied directly to the Pod template.
type PodScheduling struct {
	// NodeSelector specifies a selector for scheduling pods to specific nodes.
	// The pod will only be scheduled to nodes that have all the specified labels.
	//
	// Example:
	//   nodeSelector:
	//     kubernetes.io/os: linux
	//     node-type: gpu
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// Tolerations allows pods to be scheduled on nodes with matching taints.
	//
	// Example:
	//   tolerations:
	//     - key: "dedicated"
	//       operator: "Equal"
	//       value: "ai-workload"
	//       effect: "NoSchedule"
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`

	// Affinity specifies affinity and anti-affinity rules for pods.
	// This enables advanced scheduling based on node attributes, pod co-location,
	// or pod anti-affinity for high availability.
	//
	// Example:
	//   affinity:
	//     nodeAffinity:
	//       requiredDuringSchedulingIgnoredDuringExecution:
	//         nodeSelectorTerms:
	//           - matchExpressions:
	//               - key: topology.kubernetes.io/zone
	//                 operator: In
	//                 values: ["us-west-2a", "us-west-2b"]
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
}

// Credential represents a secret that should be available to the agent.
// Each credential references a Kubernetes Secret and specifies how to expose it.
//
// Mounting behavior depends on whether SecretRef.Key is specified:
//
// 1. No Key specified + No MountPath: entire Secret as environment variables
// 2. No Key specified + MountPath: entire Secret as directory (each key becomes a file)
// 3. Key specified + Env: single key as environment variable
// 4. Key specified + MountPath: single key as file
// +kubebuilder:validation:XValidation:rule="!has(self.env) || has(self.secretRef.key)",message="env can only be set when secretRef.key is specified"
type Credential struct {
	// Name is a descriptive name for this credential (for documentation purposes).
	// +required
	Name string `json:"name"`

	// SecretRef references the Kubernetes Secret containing the credential.
	// +required
	SecretRef SecretReference `json:"secretRef"`

	// MountPath specifies where to mount the secret.
	// - If SecretRef.Key is specified: mounts the single key's value as a file at this path.
	//   Example: "/home/agent/.ssh/id_rsa" for SSH keys
	// - If SecretRef.Key is not specified: mounts the entire Secret as a directory,
	//   where each key in the Secret becomes a file in the directory.
	//   Example: "/etc/ssl/certs" for a Secret containing ca.crt, client.crt, client.key
	// +optional
	MountPath *string `json:"mountPath,omitempty"`

	// Env specifies the environment variable name to expose the secret value.
	// Only applicable when SecretRef.Key is specified.
	// If specified, the secret key's value is set as this environment variable.
	// Example: "GITHUB_TOKEN" for GitHub API access
	// +optional
	Env *string `json:"env,omitempty"`

	// FileMode specifies the permission mode for mounted files.
	// Only applicable when MountPath is specified.
	// Defaults to 0600 (read/write for owner only) for security.
	// Use 0400 for read-only files like SSH keys.
	// +optional
	FileMode *int32 `json:"fileMode,omitempty"`
}

// SecretReference references a Kubernetes Secret.
// When Key is specified, only that specific key is used.
// When Key is omitted, the entire Secret is used (behavior depends on Credential.MountPath).
type SecretReference struct {
	// Name of the Secret.
	// +required
	Name string `json:"name"`

	// Key of the Secret to select.
	// If not specified, the entire Secret is used:
	// - With MountPath: mounted as a directory (each key becomes a file)
	// - Without MountPath: all keys become environment variables
	// When Key is omitted, the Env field on the Credential is ignored.
	// +optional
	Key *string `json:"key,omitempty"`
}

// CABundleConfig configures custom CA certificates for TLS verification.
// The CA bundle is mounted into all init containers and the worker container,
// enabling access to HTTPS services that use private or self-signed certificates.
//
// Exactly one of ConfigMapRef or SecretRef must be specified.
// +kubebuilder:validation:XValidation:rule="has(self.configMapRef) || has(self.secretRef)",message="either configMapRef or secretRef must be specified"
// +kubebuilder:validation:XValidation:rule="!(has(self.configMapRef) && has(self.secretRef))",message="only one of configMapRef or secretRef can be specified"
type CABundleConfig struct {
	// ConfigMapRef references a ConfigMap containing PEM-encoded CA certificates.
	// Compatible with cert-manager trust-manager Bundle resources.
	// +optional
	ConfigMapRef *CABundleReference `json:"configMapRef,omitempty"`

	// SecretRef references a Secret containing PEM-encoded CA certificates.
	// +optional
	SecretRef *CABundleReference `json:"secretRef,omitempty"`
}

// CABundleReference references a ConfigMap or Secret containing a CA bundle.
type CABundleReference struct {
	// Name of the ConfigMap or Secret.
	// +required
	Name string `json:"name"`

	// Key containing the PEM-encoded CA bundle.
	// Defaults to "ca-bundle.crt" for ConfigMapRef, "ca.crt" for SecretRef.
	// +optional
	Key string `json:"key,omitempty"`
}

// OpenCodeConfigSource references an external source for the OpenCode configuration JSON.
// The controller reads the referenced resource at reconcile time and uses the content
// as the OpenCode config (same as inline spec.config, but sourced externally).
// Exactly one of configMapRef or secretRef must be specified.
//
// +kubebuilder:validation:XValidation:rule="has(self.configMapRef) || has(self.secretRef)",message="either configMapRef or secretRef must be specified"
// +kubebuilder:validation:XValidation:rule="!(has(self.configMapRef) && has(self.secretRef))",message="only one of configMapRef or secretRef can be specified"
type OpenCodeConfigSource struct {
	// ConfigMapRef references a ConfigMap containing the OpenCode configuration JSON.
	// If key is omitted, defaults to "opencode.json".
	// +optional
	ConfigMapRef *OpenCodeConfigMapReference `json:"configMapRef,omitempty"`

	// SecretRef references a Secret containing the OpenCode configuration JSON.
	// If key is omitted, defaults to "opencode.json".
	// Useful when the config contains sensitive values (e.g., API keys)
	// that should not appear in a ConfigMap.
	// +optional
	SecretRef *OpenCodeConfigSecretReference `json:"secretRef,omitempty"`
}

// OpenCodeConfigMapReference references a ConfigMap containing the OpenCode configuration JSON.
type OpenCodeConfigMapReference struct {
	// Name of the ConfigMap in the same namespace.
	// +required
	Name string `json:"name"`

	// Key in the ConfigMap containing the OpenCode config JSON.
	// Defaults to "opencode.json".
	// +optional
	Key string `json:"key,omitempty"`
}

// OpenCodeConfigSecretReference references a Secret containing the OpenCode configuration JSON.
type OpenCodeConfigSecretReference struct {
	// Name of the Secret in the same namespace.
	// +required
	Name string `json:"name"`

	// Key in the Secret containing the OpenCode config JSON.
	// Defaults to "opencode.json".
	// +optional
	Key string `json:"key,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// AgentList contains a list of Agent
type AgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Agent `json:"items"`
}
