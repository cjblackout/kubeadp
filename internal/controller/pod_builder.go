// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"

	a2a "github.com/cjblackout/kubeadp/internal/a2a"
)

// agentConfig holds the resolved configuration from Agent or AgentTemplate
type agentConfig struct {
	kubeadpImage         string // kubeadp-agent image (runs worker and orchestrator)
	workspaceDir         string
	contexts             []kubeadpv1alpha1.ContextItem
	projects             []string          // Projects of the Agent: each has a folder in the workspace
	emptyProjects        []string          // Projects without repositories: each gets an empty repository in its contexts folder
	projectBanks         map[string]string // Maps each Project name (and each of its repo names) to its effective Hindsight memory bank
	skills               []kubeadpv1alpha1.SkillSource
	plugins              []kubeadpv1alpha1.PluginSpec          // OpenCode plugins to load
	mcpServers           []kubeadpv1alpha1.MCPServerSpec       // npm MCP servers wired into every engine
	config               *runtime.RawExtension                 // OpenCode config (inline JSON object, resolved from configRef if set)
	configRef            *kubeadpv1alpha1.OpenCodeConfigSource // OpenCode config from external source (resolved into config by reconciler)
	credentials          []kubeadpv1alpha1.Credential
	podSpec              *kubeadpv1alpha1.AgentPodSpec
	serviceAccountName   string
	kubeadpSecretName    string // per-Agent Secret holding the Agent's API token
	maxConcurrentJobs    *int32
	quota                *kubeadpv1alpha1.QuotaConfig
	caBundle             *kubeadpv1alpha1.CABundleConfig           // Custom CA bundle configuration (nil = no custom CA)
	proxy                *kubeadpv1alpha1.ProxyConfig              // HTTP/HTTPS proxy configuration (nil = no proxy)
	imagePullSecrets     []corev1.LocalObjectReference             // Image pull secrets for private registries
	port                 int32                                     // Server port (default 4096)
	extraPorts           []kubeadpv1alpha1.ExtraPort               // Additional ports to expose on Service/Deployment
	persistence          *kubeadpv1alpha1.PersistenceConfig        // Persistence configuration
	suspend              bool                                      // Whether Agent is suspended
	serverReady          bool                                      // Whether Agent server is ready (from status)
	extraEnv             []corev1.EnvVar                           // Extra env vars injected into ALL containers
	systemContainers     *kubeadpv1alpha1.SystemContainerOverrides // Per-container-type env/mount overrides
	engine               *kubeadpv1alpha1.AgentEngine              // Execution engine (opencode, antigravity, claude-code)
	engineTerms          *kubeadpv1alpha1.EngineTermsConfig        // Data-sharing choice of the engine
	worker               *kubeadpv1alpha1.WorkerConfig             // Typed worker config
	clusterDefaultEngine *kubeadpv1alpha1.AgentEngine              // Cluster-wide default engine from KubeadpConfig.spec.workerDefaults
	template             *kubeadpv1alpha1.AgentTemplate            // Resolved AgentTemplate (when spec.templateRef is set)
	updatePolicy         *kubeadpv1alpha1.UpdatePolicy             // Pod-template update hold policy
}

func resolveEngineChain(candidates ...*kubeadpv1alpha1.AgentEngine) kubeadpv1alpha1.AgentEngine {
	for _, c := range candidates {
		if c != nil && *c != "" {
			return *c
		}
	}
	return kubeadpv1alpha1.AgentEngineOpenCode
}

// ResolveEffectiveEngine returns the effective execution engine for an Agent.
// Precedence: agent.Spec.Engine > tmpl.Spec.Engine >
// clusterCfg.Spec.AgentDefaults.Engine > "opencode".
// Both the pod/worker-config builders and the Agent status writer call this
// function so status.engine cannot diverge from the daemon configuration.
func ResolveEffectiveEngine(
	agent *kubeadpv1alpha1.Agent,
	tmpl *kubeadpv1alpha1.AgentTemplate,
	clusterCfg *kubeadpv1alpha1.KubeadpConfig,
) kubeadpv1alpha1.AgentEngine {
	var agentEngine, tmplEngine, clusterEngine *kubeadpv1alpha1.AgentEngine
	if agent != nil {
		agentEngine = agent.Spec.Engine
	}
	if tmpl != nil {
		tmplEngine = tmpl.Spec.Engine
	}
	if clusterCfg != nil && clusterCfg.Spec.AgentDefaults != nil {
		clusterEngine = clusterCfg.Spec.AgentDefaults.Engine
	}
	return resolveEngineChain(agentEngine, tmplEngine, clusterEngine)
}

// resolveDefaultEngine resolves the single engine an Agent's daemon runs every
// session/job on. The Agent's own engine (already template-merged by
// MergeAgentWithTemplate) wins; otherwise the platform default ("opencode").
// The orchestrator and the worker/server both derive their per-role default
// from here so the engine a session lands on is always the Agent's engine,
// never a per-session override and never a silent fallback to another engine.
func (c agentConfig) resolveDefaultEngine() string {
	return string(resolveEngineChain(c.engine, c.clusterDefaultEngine))
}

// ResolveAgentConfig extracts configuration from the Agent spec.
func ResolveAgentConfig(agent *kubeadpv1alpha1.Agent) agentConfig {
	cfg := agentConfig{
		kubeadpImage:       defaultString(agent.Spec.KubeadpImage, DefaultKubeadpImage()),
		workspaceDir:       agent.Spec.WorkspaceDir,
		plugins:            agent.Spec.Plugins,
		config:             agent.Spec.Config,
		configRef:          agent.Spec.ConfigRef,
		credentials:        agent.Spec.Credentials,
		podSpec:            agent.Spec.PodSpec,
		serviceAccountName: a2a.AgentSAName(agent.Name),
		kubeadpSecretName:  KubeadpSecretNameFor(agent),
		maxConcurrentJobs:  agent.Spec.MaxConcurrentJobs,
		quota:              agent.Spec.Quota,
		caBundle:           agent.Spec.CABundle,
		proxy:              agent.Spec.Proxy,
		imagePullSecrets:   agent.Spec.ImagePullSecrets,
		port:               agent.Spec.Port,
		extraPorts:         agent.Spec.ExtraPorts,
		persistence:        agent.Spec.Persistence,
		suspend:            agent.Spec.Suspend,
		serverReady:        agent.Status.Ready,
		engine:             agent.Spec.Engine,
		engineTerms:        agent.Spec.EngineTerms,
		worker:             agent.Spec.Worker,
		updatePolicy:       agent.Spec.UpdatePolicy,
	}
	if agent.Spec.PodSpec != nil {
		cfg.extraEnv = agent.Spec.PodSpec.ExtraEnv
		cfg.systemContainers = agent.Spec.PodSpec.SystemContainers
	}
	return cfg
}

// systemConfig holds resolved system-level configuration from KubeadpConfig.
// This configures internal kubeadp components (context-init, plugin-init).
type systemConfig struct {
	// systemImage is the container image for internal kubeadp components.
	// Defaults to DefaultOperatorImage if not specified.
	systemImage string
	// systemImagePullPolicy is the image pull policy for system containers.
	// Defaults to IfNotPresent if not specified.
	systemImagePullPolicy corev1.PullPolicy
	// proxy is the cluster-wide proxy configuration from KubeadpConfig.
	// Agent-level proxy takes precedence over this.
	proxy *kubeadpv1alpha1.ProxyConfig
	// clusterDomain is the cluster domain name (e.g., "cluster.local")
	// Defaults to "cluster.local" if not specified in KubeadpConfig
	clusterDomain string
	// operatorURL is the operator control-plane base URL (the operator REST
	// server that serves the A2A directory, SPEC §7.9). Set from the controller
	// --a2a-operator-url flag (the Helm chart passes the actual server Service
	// name and port). When empty, the operator is derived from the well-known
	// defaults (see operatorServerURL), and always from operatorNamespace.
	operatorURL string
	// observability is the cluster-wide observability configuration from KubeadpConfig.
	// When set and enabled, OTel env vars are injected into agent Pods.
	observability *kubeadpv1alpha1.ObservabilitySpec
	// clusterConfig is the cluster-wide KubeadpConfig singleton.
	clusterConfig *kubeadpv1alpha1.KubeadpConfig
	// serverCA is the PEM certificate of the CA that signs the operator server
	// TLS certificate, read from the server CA Secret configured on the
	// controller command line. When non-nil the operator serves HTTPS and every
	// agent pod mounts this CA (via a per-agent ConfigMap) so the agent trusts
	// the server. nil keeps agents on the plain-HTTP path.
	serverCA []byte
}

// applySystemDefaults merges cluster-level configuration from KubeadpConfig
// into the agent config where the Agent doesn't specify its own values.
// Agent-level settings always take precedence over cluster-level.
func (c *agentConfig) applySystemDefaults(sys systemConfig) {
	if c.proxy == nil && sys.proxy != nil {
		c.proxy = sys.proxy
	}
	if c.clusterDefaultEngine == nil && sys.clusterConfig != nil && sys.clusterConfig.Spec.AgentDefaults != nil && sys.clusterConfig.Spec.AgentDefaults.Engine != nil {
		c.clusterDefaultEngine = sys.clusterConfig.Spec.AgentDefaults.Engine
	}
}

// fileMount represents a file to be mounted at a specific path
type fileMount struct {
	filePath string
	fileMode *int32 // Optional file permission mode (e.g., 0755 for executable)
}

// dirMount represents a directory to be mounted from a ConfigMap
type dirMount struct {
	dirPath       string
	configMapName string
	optional      bool
}

// gitMount represents a Git repository to be cloned and mounted
type gitMount struct {
	contextName       string // Context name (for volume naming)
	repository        string // Git repository URL
	ref               string // Git reference (branch, tag, or commit SHA)
	repoPath          string // Path within the repository to mount
	mountPath         string // Where to mount in the container
	depth             int    // Clone depth (1 = shallow, 0 = full)
	secretName        string // Optional secret name for authentication
	recurseSubmodules bool   // Whether to recursively clone submodules

	// Skill filtering: when set, only these named subdirectories under repoPath
	// should be visible at mountPath (one SubPath mount per name).
	// Used to prevent agents from discovering unselected skills.
	names []string

	// Sync fields (only effective for Agent contexts)
	syncEnabled  bool          // Whether auto-sync is enabled
	syncInterval time.Duration // Polling interval
}

// resolvedContext holds a resolved context with its content and metadata
type resolvedContext struct {
	name      string // Context name (for XML tag)
	namespace string // Context namespace (for XML tag)
	ctxType   string // Context type (for XML tag)
	content   string // Resolved content
	mountPath string // Mount path (empty = append to job.md)
	fileMode  *int32 // Optional file permission mode (e.g., 0755 for executable)
}

// sanitizeConfigMapKey converts a file path to a valid ConfigMap key.
// ConfigMap keys must be alphanumeric, '-', '_', or '.'.
func sanitizeConfigMapKey(filePath string) string {
	// Remove leading slash and replace remaining slashes with dashes
	key := strings.TrimPrefix(filePath, "/")
	key = strings.ReplaceAll(key, "/", "-")
	return key
}

// getParentDir returns the parent directory of a file path.
// For "/etc/github-app/script.sh", it returns "/etc/github-app".
func getParentDir(filePath string) string {
	lastSlash := strings.LastIndex(filePath, "/")
	if lastSlash <= 0 {
		return "/"
	}
	return filePath[:lastSlash]
}

// isUnderPath checks if filePath is under basePath.
// For example, "/workspace/job.md" is under "/workspace".
func isUnderPath(filePath, basePath string) bool {
	// Normalize paths to ensure consistent comparison
	basePath = strings.TrimSuffix(basePath, "/")
	return filePath == basePath || strings.HasPrefix(filePath, basePath+"/")
}

// sanitizeVolumeName converts a directory path to a valid Kubernetes volume name.
// Volume names must be lowercase alphanumeric, '-', '.', max 63 chars.
func sanitizeVolumeName(dirPath string) string {
	// Remove leading slash and replace slashes with dashes
	name := strings.TrimPrefix(dirPath, "/")
	name = strings.ReplaceAll(name, "/", "-")
	name = strings.ToLower(name)
	// Prepend "ctx-" to make it clear this is a context volume
	name = "ctx-" + name
	// Truncate to 63 chars max
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

// boolPtr returns a pointer to the given bool value
func boolPtr(b bool) *bool {
	return &b
}

// defaultString returns the first string if it's not empty, otherwise the second one.
func defaultString(val, defaultVal string) string {
	if val == "" {
		return defaultVal
	}
	return val
}

var (
	defaultImagesMu               sync.RWMutex
	defaultKubeadpImage           string
	defaultKubeadpImagePullPolicy corev1.PullPolicy
)

// SetDefaultKubeadpImage configures the cluster-wide default kubeadp-agent
// image used when Agent.spec.kubeadpImage is unset. An empty string resets to
// FallbackKubeadpImage. Safe for concurrent use.
func SetDefaultKubeadpImage(image string) {
	defaultImagesMu.Lock()
	defaultKubeadpImage = strings.TrimSpace(image)
	defaultImagesMu.Unlock()
}

// DefaultKubeadpImage returns the configured default kubeadp-agent image, or
// FallbackKubeadpImage when none has been configured. Safe for concurrent use.
func DefaultKubeadpImage() string {
	defaultImagesMu.RLock()
	img := defaultKubeadpImage
	defaultImagesMu.RUnlock()
	if img != "" {
		return img
	}
	return FallbackKubeadpImage
}

// SetDefaultKubeadpImagePullPolicy configures the image pull policy applied to
// agent and repo-sync containers. An empty value resets to IfNotPresent. Safe
// for concurrent use.
func SetDefaultKubeadpImagePullPolicy(policy corev1.PullPolicy) {
	defaultImagesMu.Lock()
	defaultKubeadpImagePullPolicy = corev1.PullPolicy(strings.TrimSpace(string(policy)))
	defaultImagesMu.Unlock()
}

// DefaultKubeadpImagePullPolicy returns the configured image pull policy for
// agent and repo-sync containers, or corev1.PullIfNotPresent when unset. Safe
// for concurrent use.
func DefaultKubeadpImagePullPolicy() corev1.PullPolicy {
	defaultImagesMu.RLock()
	p := defaultKubeadpImagePullPolicy
	defaultImagesMu.RUnlock()
	if p != "" {
		return p
	}
	return corev1.PullIfNotPresent
}

// kubeadpImagePullPolicy returns the pull policy of an agent or repo-sync
// container: the configured one for the default image; an image that the Agent
// names itself follows its tag (":latest" is always pulled).
func kubeadpImagePullPolicy(image string) corev1.PullPolicy {
	if image == DefaultKubeadpImage() {
		return DefaultKubeadpImagePullPolicy()
	}
	return inferImagePullPolicy(image)
}

const (
	// FallbackKubeadpImage is the built-in fallback kubeadp-agent image used when
	// neither --default-agent-image (or KUBEADP_DEFAULT_AGENT_IMAGE) nor
	// Agent.spec.kubeadpImage is set. It carries the kubeadp-agent and kubeadp-cli
	// binaries, the claude-code and Antigravity harness engines, and the bundled
	// opencode CLI engine. It runs workers and orchestrators.
	FallbackKubeadpImage = "ghcr.io/cjblackout/kubeadp-agent@sha256:212ebbad1e31a4c3eecc72a10c30c654bc502e04826ff1c5ce01b1626d659c68"

	// DefaultOperatorImage is the default kubeadp container image.
	// This unified image provides: controller, server, context-init and plugin-init.
	DefaultOperatorImage = "ghcr.io/cjblackout/kubeadp:latest"

	// ToolsVolumeName is the volume name for sharing OpenCode config (/tools/opencode.json)
	// between context-init and the main container.
	ToolsVolumeName = "tools"

	// WorkspaceVolumeName is the volume name for the writable workspace
	WorkspaceVolumeName = "workspace"

	// ToolsMountPath is the mount path for the tools volume
	ToolsMountPath = "/tools"

	// PluginsVolumeName is the name of the emptyDir volume for installed plugins.
	PluginsVolumeName = "plugins-volume"

	// OpenCodeConfigPath is the path where OpenCode config (server) is written
	OpenCodeConfigPath = "/tools/opencode.json"

	// OpenCodeTUIConfigPath is the path where OpenCode TUI config is written
	OpenCodeTUIConfigPath = "/tools/tui.json"

	// OpenCodeConfigEnvVar is the environment variable name for OpenCode config path
	OpenCodeConfigEnvVar = "OPENCODE_CONFIG"

	// OpenCodeTUIConfigEnvVar is the environment variable for the TUI config path.
	// When set, OpenCode loads TUI plugins from this config file during interactive sessions.
	OpenCodeTUIConfigEnvVar = "OPENCODE_TUI_CONFIG"

	// OpenCodeConfigContentEnvVar is the environment variable for injecting config content
	// This is used to inject instructions for loading context files without conflicting
	// with repository's AGENTS.md. OpenCode merges OPENCODE_CONFIG_CONTENT with OPENCODE_CONFIG.
	OpenCodeConfigContentEnvVar = "OPENCODE_CONFIG_CONTENT"

	// OpenCodePermissionEnvVar is the environment variable for OpenCode permission configuration.
	// This allows overriding permission settings to enable non-interactive/automated mode.
	// The value is a JSON object mapping tool names to permission actions (allow/ask/deny).
	OpenCodePermissionEnvVar = "OPENCODE_PERMISSION"

	// DefaultOpenCodePermission is the default permission configuration for automated execution.
	// In Kubernetes/CI environments, we need to allow all permissions to avoid interactive prompts
	// that would block job execution. Users can still restrict permissions via Agent.spec.config.
	//
	// The value must be valid JSON since OpenCode parses it with JSON.parse().
	// {"*":"allow"} sets all tools to "allow" mode, enabling full autonomous operation.
	// For restricted permissions, users should configure them in Agent.spec.config's permission field.
	DefaultOpenCodePermission = `{"*":"allow"}`

	// ContextFileRelPath is the relative path (from workspaceDir) for kubeadp context file.
	// This path is chosen to avoid conflicts with repository's AGENTS.md files.
	// OpenCode loads this file via the instructions config injected through OPENCODE_CONFIG_CONTENT.
	ContextFileRelPath = ".kubeadp/context.md"

	// DefaultMemoryLimit is the default memory limit for agent containers.
	// AI coding agents can consume unbounded memory during execution,
	// which risks triggering system-level OOM and taking down the entire node.
	// This default ensures OOM kills only the container, not the node.
	DefaultMemoryLimit = "4Gi"

	// DefaultMemoryRequest is the default memory request for agent containers,
	// sized for one running job: an idle worker takes ~660 MiB and every
	// parallel engine run adds ~500 MiB. The limit covers the default
	// parallelism of 3. Users can override via podSpec.resources.
	DefaultMemoryRequest = "1Gi"

	// DefaultSecretFileMode is the default permission mode for mounted secrets.
	// 0600 gives read/write access to the owner only.
	DefaultSecretFileMode int32 = 0600

	// DefaultGitRef is the default Git reference to clone
	DefaultGitRef = "HEAD"

	// DefaultGitDepth is the default Git clone depth
	DefaultGitDepth = 1

	// DefaultHomeDir is the default HOME directory for SCC compatibility
	DefaultHomeDir = "/tmp"

	// DefaultShell is the default SHELL for SCC compatibility
	DefaultShell = "/bin/bash"

	// DefaultClusterDomain is the default Kubernetes cluster domain used for
	// constructing service URLs when no custom domain is configured.
	DefaultClusterDomain = "cluster.local"

	// CABundleVolumeName is the volume name for custom CA certificate bundle
	CABundleVolumeName = "ca-bundle"

	// CABundleMountPath is the mount path for the custom CA bundle volume
	CABundleMountPath = "/etc/ssl/certs/custom-ca"

	// CABundleFileName is the projected filename for the CA certificate inside the volume
	CABundleFileName = "tls.crt"

	// CustomCACertEnvVar is the environment variable pointing to the CA certificate file path
	CustomCACertEnvVar = "CUSTOM_CA_CERT_PATH"

	// DefaultCABundleConfigMapKey is the default key for CA bundles stored in ConfigMaps.
	// Compatible with cert-manager trust-manager Bundle resources.
	DefaultCABundleConfigMapKey = "ca-bundle.crt"

	// DefaultCABundleSecretKey is the default key for CA bundles stored in Secrets
	DefaultCABundleSecretKey = "ca.crt"
)

// inferImagePullPolicy returns Always for images with :latest tag or no tag
// (Kubernetes defaults untagged images to :latest), and IfNotPresent for
// images with a specific version tag or digest reference (@sha256:...).
func inferImagePullPolicy(image string) corev1.PullPolicy {
	// Digest references (e.g. image@sha256:abc) are immutable — always IfNotPresent
	if strings.Contains(image, "@") {
		return corev1.PullIfNotPresent
	}
	// Extract the tag after the last colon (skip port-like colons by checking for '/')
	tag := ""
	if idx := strings.LastIndex(image, ":"); idx != -1 {
		candidate := image[idx+1:]
		// If there's a '/' in the candidate, it's a port separator, not a tag
		if !strings.Contains(candidate, "/") {
			tag = candidate
		}
	}
	// No tag or explicitly "latest" → Always pull
	if tag == "" || tag == "latest" {
		return corev1.PullAlways
	}
	return corev1.PullIfNotPresent
}

// gitSafeDirectoryEnvVars returns env vars that inject safe.directory=* into git's
// config via GIT_CONFIG_COUNT without overriding the global config file path.
//
// This is used by the executor (worker) container when Git contexts are mounted:
// init containers may clone repositories as a different UID than the executor
// (common in OpenShift SCC / random-UID environments), so git would otherwise
// refuse to operate on the repository with a "detected dubious ownership" error.
//
// Unlike setting GIT_CONFIG_GLOBAL, this approach adds safe.directory on top of
// git's normal config resolution, so the user's ~/.gitconfig (user.name, aliases,
// pull.rebase, etc.) is still respected. See issue #284.
func gitSafeDirectoryEnvVars() []corev1.EnvVar {
	return []corev1.EnvVar{
		{Name: "GIT_CONFIG_COUNT", Value: "1"},
		{Name: "GIT_CONFIG_KEY_0", Value: "safe.directory"},
		{Name: "GIT_CONFIG_VALUE_0", Value: "*"},
	}
}

// contextInitFileMapping represents a mapping from ConfigMap key to target file path.
// This mirrors the FileMapping struct in cmd/kubeadp/context_init.go.
type contextInitFileMapping struct {
	Key        string `json:"key"`
	TargetPath string `json:"targetPath"`
	FileMode   *int32 `json:"fileMode,omitempty"` // Optional file permission mode (e.g., 0755)
}

// contextInitDirMapping represents a mapping from source directory to target directory.
// This mirrors the DirMapping struct in cmd/kubeadp/context_init.go.
type contextInitDirMapping struct {
	SourcePath string `json:"sourcePath"`
	TargetPath string `json:"targetPath"`
}

// buildContextInitContainer creates an init container that copies ConfigMap content to the writable workspace.
// This enables agents to create files in the workspace directory, which is not possible with direct ConfigMap mounts.
// The init container uses /kubeadp context-init command which reads configuration from environment variables.
func buildContextInitContainer(workspaceDir string, fileMounts []fileMount, dirMounts []dirMount, sysCfg systemConfig) corev1.Container {
	// HOME and SHELL are set for SCC (Security Context Constraints) compatibility: a random
	// UID has no home directory and no shell in /etc/passwd.
	envVars := []corev1.EnvVar{
		{Name: "HOME", Value: DefaultHomeDir},
		{Name: "SHELL", Value: DefaultShell},
		{Name: "WORKSPACE_DIR", Value: workspaceDir},
		{Name: "CONFIGMAP_PATH", Value: "/configmap-files"},
	}

	// Build file mappings JSON
	if len(fileMounts) > 0 {
		mappings := make([]contextInitFileMapping, 0, len(fileMounts))
		for _, mount := range fileMounts {
			mappings = append(mappings, contextInitFileMapping{
				Key:        sanitizeConfigMapKey(mount.filePath),
				TargetPath: mount.filePath,
				FileMode:   mount.fileMode,
			})
		}
		mappingsJSON, _ := json.Marshal(mappings)
		envVars = append(envVars, corev1.EnvVar{
			Name:  "FILE_MAPPINGS",
			Value: string(mappingsJSON),
		})
	}

	// Build directory mappings JSON
	if len(dirMounts) > 0 {
		mappings := make([]contextInitDirMapping, 0, len(dirMounts))
		for i, dm := range dirMounts {
			mappings = append(mappings, contextInitDirMapping{
				SourcePath: fmt.Sprintf("/configmap-dir-%d", i),
				TargetPath: dm.dirPath,
			})
		}
		mappingsJSON, _ := json.Marshal(mappings)
		envVars = append(envVars, corev1.EnvVar{
			Name:  "DIR_MAPPINGS",
			Value: string(mappingsJSON),
		})
	}

	return corev1.Container{
		Name:            "context-init",
		Image:           sysCfg.systemImage,
		ImagePullPolicy: sysCfg.systemImagePullPolicy,
		Command:         []string{"/kubeadp", "context-init"},
		Env:             envVars,
		// VolumeMounts will be added by the caller
	}
}

// buildPluginInitContainer creates an init container that installs OpenCode plugins
// and npm MCP servers via npm into the shared /plugins volume. The server container
// then loads plugins from file:///plugins/node_modules/<package> without needing npm
// itself, and the worker starts MCP servers as `node /plugins/node_modules/<package>`
// entry points.
func buildPluginInitContainer(plugins []kubeadpv1alpha1.PluginSpec, mcpServers []kubeadpv1alpha1.MCPServerSpec, sysCfg systemConfig) corev1.Container {
	// Collect npm package specifiers (with versions); plugins and MCP servers
	// share one install.
	packages := make([]string, 0, len(plugins)+len(mcpServers))
	seen := make(map[string]bool)
	for _, p := range plugins {
		pkgName := p.Name
		if seen[pkgName] {
			continue
		}
		seen[pkgName] = true
		packages = append(packages, pkgName)
	}
	for _, m := range mcpServers {
		pkgName := m.Package
		if seen[pkgName] {
			continue
		}
		seen[pkgName] = true
		packages = append(packages, pkgName)
	}

	packagesJSON, _ := json.Marshal(packages) //nolint:errcheck // string array always marshals

	return corev1.Container{
		Name:            "plugin-init",
		Image:           sysCfg.systemImage,
		ImagePullPolicy: sysCfg.systemImagePullPolicy,
		Command:         []string{"/kubeadp", "plugin-init"},
		// HOME and SHELL are set for SCC compatibility — npm install may write to ~/.npmrc.
		Env: []corev1.EnvVar{
			{Name: "HOME", Value: DefaultHomeDir},
			{Name: "SHELL", Value: DefaultShell},
			{Name: "PLUGIN_PACKAGES", Value: string(packagesJSON)},
			{Name: "PLUGIN_DIR", Value: DefaultPluginsMountBase},
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      PluginsVolumeName,
				MountPath: DefaultPluginsMountBase,
			},
		},
		SecurityContext: defaultSecurityContext(),
	}
}

// buildCredentials resolves credentials into volumes, volume mounts, and environment variables.
func buildCredentials(credentials []kubeadpv1alpha1.Credential) ([]corev1.Volume, []corev1.VolumeMount, []corev1.EnvVar, []corev1.EnvFromSource) {
	var volumes []corev1.Volume
	var volumeMounts []corev1.VolumeMount
	var envVars []corev1.EnvVar
	var envFromSources []corev1.EnvFromSource

	// Add credentials (secrets as env vars or file mounts)
	for i, cred := range credentials {
		// Check if Key is specified - determines mounting behavior
		if cred.SecretRef.Key == nil || *cred.SecretRef.Key == "" {
			// No key specified: mount entire secret
			if cred.MountPath != nil && *cred.MountPath != "" {
				// Mount entire secret as a directory (each key becomes a file)
				volumeName := fmt.Sprintf("credential-%d", i)

				// Default file mode is 0600 (read/write for owner only)
				var fileMode = DefaultSecretFileMode
				if cred.FileMode != nil {
					fileMode = *cred.FileMode
				}

				volumes = append(volumes, corev1.Volume{
					Name: volumeName,
					VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{
							SecretName:  cred.SecretRef.Name,
							DefaultMode: &fileMode,
						},
					},
				})
				volumeMounts = append(volumeMounts, corev1.VolumeMount{
					Name:      volumeName,
					MountPath: *cred.MountPath,
				})
			} else {
				// Mount entire secret as environment variables
				envFromSources = append(envFromSources, corev1.EnvFromSource{
					SecretRef: &corev1.SecretEnvSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: cred.SecretRef.Name,
						},
					},
				})
			}
			continue
		}

		// Key is specified: use the existing single-key mounting behavior
		// Add as environment variable if Env is specified
		if cred.Env != nil && *cred.Env != "" {
			envVars = append(envVars, corev1.EnvVar{
				Name: *cred.Env,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: cred.SecretRef.Name,
						},
						Key: *cred.SecretRef.Key,
					},
				},
			})
		}

		// Add as file mount if MountPath is specified
		if cred.MountPath != nil && *cred.MountPath != "" {
			volumeName := fmt.Sprintf("credential-%d", i)

			// Default file mode is 0600 (read/write for owner only)
			var fileMode = DefaultSecretFileMode
			if cred.FileMode != nil {
				fileMode = *cred.FileMode
			}

			volumes = append(volumes, corev1.Volume{
				Name: volumeName,
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: cred.SecretRef.Name,
						Items: []corev1.KeyToPath{
							{
								Key:  *cred.SecretRef.Key,
								Path: "secret-file",
								Mode: &fileMode,
							},
						},
						DefaultMode: &fileMode,
					},
				},
			})
			volumeMounts = append(volumeMounts, corev1.VolumeMount{
				Name:      volumeName,
				MountPath: *cred.MountPath,
				SubPath:   "secret-file",
			})
		}
	}

	return volumes, volumeMounts, envVars, envFromSources
}

// buildCABundleVolumeMountEnv creates the Volume, VolumeMount, and EnvVar for custom CA bundle.
// It supports both ConfigMap and Secret sources, using the specified key or a default
// based on the source type. The CA certificate is projected to CABundleFileName inside the volume.
func buildCABundleVolumeMountEnv(caBundle *kubeadpv1alpha1.CABundleConfig) (corev1.Volume, corev1.VolumeMount, corev1.EnvVar) {
	var volume corev1.Volume

	if caBundle.ConfigMapRef != nil {
		key := caBundle.ConfigMapRef.Key
		if key == "" {
			key = DefaultCABundleConfigMapKey
		}
		volume = corev1.Volume{
			Name: CABundleVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: caBundle.ConfigMapRef.Name,
					},
					Items: []corev1.KeyToPath{
						{Key: key, Path: CABundleFileName},
					},
				},
			},
		}
	} else if caBundle.SecretRef != nil {
		key := caBundle.SecretRef.Key
		if key == "" {
			key = DefaultCABundleSecretKey
		}
		volume = corev1.Volume{
			Name: CABundleVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: caBundle.SecretRef.Name,
					Items: []corev1.KeyToPath{
						{Key: key, Path: CABundleFileName},
					},
				},
			},
		}
	}

	mount := corev1.VolumeMount{
		Name:      CABundleVolumeName,
		MountPath: CABundleMountPath,
		ReadOnly:  true,
	}

	env := corev1.EnvVar{
		Name:  CustomCACertEnvVar,
		Value: CABundleMountPath + "/" + CABundleFileName,
	}

	return volume, mount, env
}

// buildProxyEnvVars creates environment variables for HTTP/HTTPS proxy configuration.
// Both uppercase and lowercase variants are set for maximum compatibility.
// ".svc" and ".cluster.local" are always appended to NO_PROXY to prevent proxying
// in-cluster Kubernetes traffic.
func buildProxyEnvVars(proxy *kubeadpv1alpha1.ProxyConfig, clusterDomain string) []corev1.EnvVar {
	if proxy == nil {
		return nil
	}

	var envVars []corev1.EnvVar

	if proxy.HttpProxy != "" {
		envVars = append(envVars,
			corev1.EnvVar{Name: "HTTP_PROXY", Value: proxy.HttpProxy},
			corev1.EnvVar{Name: "http_proxy", Value: proxy.HttpProxy},
		)
	}

	if proxy.HttpsProxy != "" {
		envVars = append(envVars,
			corev1.EnvVar{Name: "HTTPS_PROXY", Value: proxy.HttpsProxy},
			corev1.EnvVar{Name: "https_proxy", Value: proxy.HttpsProxy},
		)
	}

	// Build NO_PROXY: user-specified values + mandatory in-cluster suffixes.
	// Each suffix is checked against the individual entries to avoid duplication.
	noProxy := proxy.NoProxy
	if noProxy == "" {
		noProxy = ".svc,." + clusterDomain
	} else {
		if !noProxyHasEntry(noProxy, ".svc") {
			noProxy += ",.svc"
		}
		if clusterDomain != "" && !noProxyHasEntry(noProxy, "."+clusterDomain) {
			noProxy += ",." + clusterDomain
		}
	}

	envVars = append(envVars,
		corev1.EnvVar{Name: "NO_PROXY", Value: noProxy},
		corev1.EnvVar{Name: "no_proxy", Value: noProxy},
	)

	return envVars
}

// noProxyHasEntry reports whether the comma-separated NO_PROXY list contains the given entry.
func noProxyHasEntry(noProxy, entry string) bool {
	for _, e := range strings.Split(noProxy, ",") {
		if strings.TrimSpace(e) == entry {
			return true
		}
	}
	return false
}

// OTel environment variable constants for OpenTelemetry integration.
const (
	// OtelExporterEndpointEnvVar is the standard OTel env var for the OTLP exporter endpoint.
	OtelExporterEndpointEnvVar = "OTEL_EXPORTER_OTLP_ENDPOINT"
	// OtelExporterHeadersEnvVar is the standard OTel env var for exporter headers.
	OtelExporterHeadersEnvVar = "OTEL_EXPORTER_OTLP_HEADERS"
	// OtelResourceAttributesEnvVar is the standard OTel env var for resource attributes.
	OtelResourceAttributesEnvVar = "OTEL_RESOURCE_ATTRIBUTES"
	// OtelInstrumentationGenAICaptureMessageContentEnvVar enables recording full prompt/response
	// content on LLM spans per OTel GenAI semantic conventions.
	OtelInstrumentationGenAICaptureMessageContentEnvVar = "OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT"
	// OtelPodNameEnvVar is the env var for the Pod name resolved via Downward API.
	// Used in OTEL_RESOURCE_ATTRIBUTES as $(OTEL_POD_NAME) for Deployments where
	// the Pod name is not known at construction time.
	OtelPodNameEnvVar = "OTEL_POD_NAME"
)

// otelEnabled returns true if OpenTelemetry is configured and ready to use.
// This checks the full nil/Enabled/Endpoint chain in one place,
// avoiding duplication of this guard condition across callers.
func otelEnabled(o *kubeadpv1alpha1.ObservabilitySpec) bool {
	return o != nil && o.OpenTelemetry != nil && o.OpenTelemetry.Enabled && o.OpenTelemetry.Endpoint != ""
}

// buildOTelEnvVars creates environment variables for OpenTelemetry integration.
// When observability is enabled with a valid endpoint, it injects:
// - OTEL_EXPORTER_OTLP_ENDPOINT: the user's Collector address
// - OTEL_EXPORTER_OTLP_HEADERS: optional headers (inline or from Secrets)
// - OTEL_RESOURCE_ATTRIBUTES: standard K8s + kubeadp + user-defined attributes
// - OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT: if recordContent is true
//
// Headers with secretKeyRef are resolved at container startup by kubelet,
// so no controller-side Secret reading is needed.
//
// When ids.PodName is empty (server-mode Deployment where Pod name is not known at
// construction time), the k8s.pod.name attribute uses a Downward API env var
// reference $(OTEL_POD_NAME) that Kubernetes resolves at container startup.
// The caller must also inject the OTEL_POD_NAME env var with fieldRef: metadata.name.
func buildOTelEnvVars(observability *kubeadpv1alpha1.ObservabilitySpec, agent types.NamespacedName) []corev1.EnvVar {
	if !otelEnabled(observability) {
		return nil
	}

	otel := observability.OpenTelemetry

	var envVars []corev1.EnvVar

	// OTEL_EXPORTER_OTLP_ENDPOINT
	envVars = append(envVars, corev1.EnvVar{
		Name:  OtelExporterEndpointEnvVar,
		Value: otel.Endpoint,
	})

	// OTEL_EXPORTER_OTLP_HEADERS
	if len(otel.Headers) > 0 {
		// Sort header names for deterministic output.
		// Without sorting, Go map iteration order is randomized, causing
		// Deployment specs to diff on every reconcile and trigger infinite rollouts.
		headerNames := make([]string, 0, len(otel.Headers))
		for name := range otel.Headers {
			headerNames = append(headerNames, name)
		}
		sort.Strings(headerNames)

		var headerParts []string
		for _, name := range headerNames {
			src := otel.Headers[name]
			if src.Value != "" {
				// Inline value: include directly in the headers string
				headerParts = append(headerParts, fmt.Sprintf("%s=%s", name, src.Value))
			} else if src.ValueFrom != nil && src.ValueFrom.SecretKeyRef != nil {
				// Secret reference: use EnvVar with ValueFrom so kubelet resolves it
				// We can't use ValueFrom for a single env var that aggregates multiple headers,
				// so we use a helper approach: inject the header value as a separate env var
				// and reference it in the OTEL_EXPORTER_OTLP_HEADERS value.
				// However, OTel SDK expects a single comma-separated string.
				// The solution is to use $(VAR_NAME) expansion in the Value field,
				// which Kubernetes resolves at container startup.
				helperVarName := sanitizeOTelHeaderEnvVarName(name)
				envVars = append(envVars, corev1.EnvVar{
					Name: helperVarName,
					ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: src.ValueFrom.SecretKeyRef,
					},
				})
				headerParts = append(headerParts, fmt.Sprintf("%s=$(%s)", name, helperVarName))
			}
		}
		if len(headerParts) > 0 {
			envVars = append(envVars, corev1.EnvVar{
				Name:  OtelExporterHeadersEnvVar,
				Value: strings.Join(headerParts, ","),
			})
		}
	}

	// OTEL_RESOURCE_ATTRIBUTES: standard K8s + kubeadp + user-defined
	// Sort user-defined attributes for deterministic output (see headers comment above).
	var attrParts []string
	attrParts = append(attrParts,
		fmt.Sprintf("kubeadp.job.namespace=%s", agent.Namespace),
		fmt.Sprintf("kubeadp.agent.name=%s", agent.Name),
		fmt.Sprintf("k8s.namespace.name=%s", agent.Namespace),
		"k8s.pod.name=$(OTEL_POD_NAME)",
	)
	if len(otel.ResourceAttributes) > 0 {
		attrKeys := make([]string, 0, len(otel.ResourceAttributes))
		for k := range otel.ResourceAttributes {
			attrKeys = append(attrKeys, k)
		}
		sort.Strings(attrKeys)
		for _, k := range attrKeys {
			attrParts = append(attrParts, fmt.Sprintf("%s=%s", k, otel.ResourceAttributes[k]))
		}
	}
	envVars = append(envVars, corev1.EnvVar{
		Name:  OtelResourceAttributesEnvVar,
		Value: strings.Join(attrParts, ","),
	})

	// OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT
	if otel.RecordContent {
		envVars = append(envVars, corev1.EnvVar{
			Name:  OtelInstrumentationGenAICaptureMessageContentEnvVar,
			Value: "true",
		})
	}

	return envVars
}

// buildOTelConfigContent creates the OPENCODE_CONFIG_CONTENT value for injecting
// experimental.openTelemetry into OpenCode config. This activates Layer 2
// (AI SDK LLM call traces with GenAI semantic conventions).
// OpenCode merges OPENCODE_CONFIG_CONTENT with OPENCODE_CONFIG, so this
// doesn't conflict with user-provided config.
func buildOTelConfigContent(enableLLMTraces bool) string {
	if !enableLLMTraces {
		return ""
	}
	return `{"experimental":{"openTelemetry":true}}`
}

// mergeOpenCodeConfigContent merges two OPENCODE_CONFIG_CONTENT JSON values.
// Both values are JSON objects; their fields are merged (deep merge for nested objects).
// This is needed when both context file instructions and OTel experimental config
// need to be injected via OPENCODE_CONFIG_CONTENT simultaneously.
func mergeOpenCodeConfigContent(existing, additional string) string {
	var existingMap, additionalMap map[string]interface{}
	if err := json.Unmarshal([]byte(existing), &existingMap); err != nil {
		// If existing is not valid JSON, just append the additional
		return additional
	}
	if err := json.Unmarshal([]byte(additional), &additionalMap); err != nil {
		// If additional is not valid JSON, keep existing
		return existing
	}
	merged := mergeOpenCodeConfigMaps(existingMap, additionalMap)
	out, err := json.Marshal(merged)
	if err != nil {
		return existing
	}
	return string(out)
}

// mergeOpenCodeConfigMaps merges b into a: nested objects are merged
// recursively, scalars and arrays from b win.
func mergeOpenCodeConfigMaps(a, b map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{}, len(a)+len(b))
	for k, v := range a {
		result[k] = v
	}
	for k, v := range b {
		if av, ok := result[k]; ok {
			if aObj, ok := av.(map[string]interface{}); ok {
				if bObj, ok := v.(map[string]interface{}); ok {
					result[k] = mergeOpenCodeConfigMaps(aObj, bObj)
					continue
				}
			}
		}
		result[k] = v
	}
	return result
}

// upsertOpenCodeConfigContent finds an existing OPENCODE_CONFIG_CONTENT env var
// and merges additionalContent into it, or appends a new entry if not found.
func upsertOpenCodeConfigContent(envVars *[]corev1.EnvVar, additionalContent string) {
	for i, ev := range *envVars {
		if ev.Name == OpenCodeConfigContentEnvVar {
			(*envVars)[i].Value = mergeOpenCodeConfigContent(ev.Value, additionalContent)
			return
		}
	}
	*envVars = append(*envVars, corev1.EnvVar{
		Name:  OpenCodeConfigContentEnvVar,
		Value: additionalContent,
	})
}

// injectOTelEnv adds OpenTelemetry environment variables to all containers. The
// caller sets OTEL_POD_NAME from the Downward API (fieldRef: metadata.name) before,
// so that $(OTEL_POD_NAME) in OTEL_RESOURCE_ATTRIBUTES resolves.
func injectOTelEnv(observability *kubeadpv1alpha1.ObservabilitySpec, agent types.NamespacedName, initContainers []corev1.Container, envVars *[]corev1.EnvVar) {
	if !otelEnabled(observability) {
		return
	}

	otelEnvs := buildOTelEnvVars(observability, agent)

	// Add to all init containers (so any OTel-instrumented init code can export)
	for i := range initContainers {
		initContainers[i].Env = append(initContainers[i].Env, otelEnvs...)
	}
	// Add to worker container env vars
	*envVars = append(*envVars, otelEnvs...)

	// Inject experimental.openTelemetry into OpenCode config via OPENCODE_CONFIG_CONTENT.
	// OpenCode merges OPENCODE_CONFIG_CONTENT with OPENCODE_CONFIG, so this doesn't
	// conflict with user-provided config. This activates Layer 2 (AI SDK telemetry
	// producing GenAI semantic convention spans for LLM calls).
	otelConfigContent := buildOTelConfigContent(observability.OpenTelemetry.EnableLLMTraces)
	if otelConfigContent != "" {
		upsertOpenCodeConfigContent(envVars, otelConfigContent)
	}
}

// sanitizeOTelHeaderEnvVarName converts an HTTP header name to a valid Kubernetes
// env var name for use as a helper variable in OTEL_EXPORTER_OTLP_HEADERS expansion.
// Kubernetes env var names must match [a-zA-Z_][a-zA-Z0-9_]*.
// All non-alphanumeric characters are replaced with underscores, and the result
// is prefixed with "OTEL_HEADER_".
func sanitizeOTelHeaderEnvVarName(headerName string) string {
	var b strings.Builder
	b.WriteString("OTEL_HEADER_")
	for _, r := range headerName {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(unicode.ToUpper(r))
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// defaultResources returns the default resource requirements for agent containers.
// This prevents unbounded memory growth from triggering node-level OOM.
// Users can override via podSpec.resources in Agent or AgentTemplate spec.
func defaultResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(DefaultMemoryRequest),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(DefaultMemoryLimit),
		},
	}
}

// defaultSecurityContext returns the default restricted security context for containers.
// This enforces baseline Pod Security Standards:
// - No privilege escalation
// - Drop all Linux capabilities
// - RuntimeDefault seccomp profile
//
// Users can override this via AgentPodSpec.SecurityContext for stricter settings
// (e.g., runAsNonRoot, readOnlyRootFilesystem).
func defaultSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: boolPtr(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{"ALL"},
		},
		SeccompProfile: &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeRuntimeDefault,
		},
	}
}

// applyInitContainerOverrides appends extra env vars and volume mounts from
// InitContainerOverrides to a container. It is a no-op when overrides is nil.
// Overrides are appended after controller-managed values so users can override
// controller defaults (e.g., HOME, SHELL) when needed.
func applyInitContainerOverrides(c *corev1.Container, overrides *kubeadpv1alpha1.InitContainerOverrides) {
	if overrides == nil {
		return
	}
	c.Env = append(c.Env, overrides.ExtraEnv...)
	c.VolumeMounts = append(c.VolumeMounts, overrides.ExtraVolumeMounts...)
}

// applyExtraEnvAndSystemOverrides applies user-defined extraEnv (global) and per-container-type
// systemContainers overrides to init containers and executor env vars.
//
// Application order (most-specific-wins):
//  1. Global extraEnv → ALL containers (init + executor)
//  2. Per-container-type systemContainers → matched init containers only
//
// The server builder applies the overrides of the repo-sync containers after calling this function.
func applyExtraEnvAndSystemOverrides(initContainers []corev1.Container, executorEnvVars *[]corev1.EnvVar, cfg agentConfig) {
	// Apply user-defined extra env vars to ALL containers (init + executor).
	// These are applied last so they can override any controller-managed defaults.
	if len(cfg.extraEnv) > 0 {
		for i := range initContainers {
			initContainers[i].Env = append(initContainers[i].Env, cfg.extraEnv...)
		}
		*executorEnvVars = append(*executorEnvVars, cfg.extraEnv...)
	}

	// Apply per-container-type overrides from systemContainers.
	// These are applied after global extraEnv for maximum specificity.
	if cfg.systemContainers != nil {
		sc := cfg.systemContainers
		for i := range initContainers {
			switch initContainers[i].Name {
			case "context-init":
				applyInitContainerOverrides(&initContainers[i], sc.ContextInit)
			case "plugin-init":
				applyInitContainerOverrides(&initContainers[i], sc.PluginInit)
			}
		}
	}
}

// configIsEmpty returns true if the config is nil or has no raw JSON bytes.
func configIsEmpty(config *runtime.RawExtension) bool {
	return config == nil || len(config.Raw) == 0
}

// configHasPermission checks if the Agent's OpenCode config JSON contains
// a "permission" field. When present, the user has explicitly configured
// permissions (e.g., for interactive sessions), so we should not override with the default
// all-allow environment variable.
func configHasPermission(config *runtime.RawExtension) bool {
	if configIsEmpty(config) {
		return false
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(config.Raw, &parsed); err != nil {
		return false
	}
	_, ok := parsed["permission"]
	return ok
}

// sessionTitle generates a unique session title for the OpenCode session.
// Format: "kubeadp/<namespace>/<job-name>/<uid-prefix>"
// The UID prefix ensures uniqueness when a Job is deleted and recreated with
// the same name (each new Job object gets a new UID from Kubernetes).
// This enables the Job controller to look up the correct session by title
// via the OpenCode API (GET /session?search=<title>).
func sessionTitle(job *kubeadpv1alpha1.Job) string {
	uid := string(job.UID)
	if len(uid) > 8 {
		uid = uid[:8]
	}
	return fmt.Sprintf("kubeadp/%s/%s/%s", job.Namespace, job.Name, uid)
}

// shellEscape wraps a string in single quotes for safe use in shell commands.
func shellEscape(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
