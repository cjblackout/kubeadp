// Copyright Contributors to the kubeadp project

package controller

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

const (
	// ServerDeploymentSuffix is appended to Agent name for the Deployment name.
	ServerDeploymentSuffix = "-server"

	// ServerContainerName is the name of the main container in the server Deployment.
	ServerContainerName = "kubeadp-agent"

	// DefaultServerPort is the default port for OpenCode server.
	DefaultServerPort int32 = 4096

	// ServerHealthPath is the path used for readiness probes.
	ServerHealthPath = "/readyz"

	// ServerStartupHealthPath is the path used for startup and liveness probes.
	ServerStartupHealthPath = "/healthz"

	// LivenessPortOffset is added to the agent API port for the dedicated
	// liveness endpoint. That endpoint runs in its own thread and runtime
	// inside the daemon, so the startup and liveness probes still get an
	// answer while every worker thread of the main runtime is blocked by
	// job work.
	LivenessPortOffset int32 = 1000

	// LivenessListenEnv is the environment variable the daemon reads for the
	// liveness listener address.
	LivenessListenEnv = "AGENT_RUN_LIVENESS_LISTEN"

	// KubeadpSecretSuffix is appended to Agent name for the kubeadp auth secret.
	KubeadpSecretSuffix = "-kubeadp"

	// KubeadpSecretVolumeName is the volume name for mounting the kubeadp secret.
	KubeadpSecretVolumeName = "kubeadp-secret"

	// KubeadpSecretMountPath is where the kubeadp secret is mounted in the server container.
	KubeadpSecretMountPath = "/etc/kubeadp"

	// KubeadpWorkerConfigMapSuffix is appended to Agent name for the worker configmap.
	KubeadpWorkerConfigMapSuffix = "-worker-config"

	// KubeadpWorkerConfigVolumeName is the volume name for mounting the worker config.
	KubeadpWorkerConfigVolumeName = "worker-config"

	// KubeadpWorkerConfigMountPath is where config.toml is mounted in the server container.
	KubeadpWorkerConfigMountPath = "/etc/kubeadp-agent"

	// ProjectBanksConfigMapSuffix is appended to Agent name for the hot-reloaded
	// project-to-memory-bank ConfigMap.
	ProjectBanksConfigMapSuffix = "-project-banks"

	// ProjectBanksVolumeName is the volume name for mounting the project-banks ConfigMap.
	ProjectBanksVolumeName = "project-banks"

	// ProjectBanksMountPath is the directory where project-banks.json is mounted (no SubPath,
	// so kubelet refreshes it in place without restarting the Agent Pod).
	ProjectBanksMountPath = "/etc/kubeadp-agent/project-banks"

	// ProjectBanksFileName is the ConfigMap key / filename holding the JSON map of
	// project (and repository) name to effective Hindsight memory bank.
	ProjectBanksFileName = "project-banks.json"

	// CompactionConfigMapSuffix is appended to Agent name for the hot-reloaded
	// compaction configuration ConfigMap.
	CompactionConfigMapSuffix = "-compaction"
	// CompactionVolumeName is the volume name for mounting the compaction ConfigMap.
	CompactionVolumeName = "compaction"
	// CompactionMountPath is the directory where compaction.toml is mounted (no
	// SubPath, mirroring project-banks, so kubelet refreshes it in place without
	// restarting the Agent Pod). The agent program reads it fresh at each use.
	CompactionMountPath = "/etc/kubeadp-agent/compaction"
	// CompactionFileName is the ConfigMap key / filename holding the [compaction]
	// TOML section.
	CompactionFileName = "compaction.toml"

	// WorkerConfigHashAnnotationKey is the annotation key for the rendered config hash.
	WorkerConfigHashAnnotationKey = "kubeadp.io/worker-config-hash"

	// KubeadpSecretHashAnnotationKey is the annotation key for the kubeadp Secret content hash.
	KubeadpSecretHashAnnotationKey = "kubeadp.io/kubeadp-secret-hash"

	// EmptyProjectsHashAnnotationKey carries a hash of the set of the Agent's
	// Projects without repositories. The server Pod creates one empty repository
	// per such Project on start, so a change to that set must roll the Pod.
	EmptyProjectsHashAnnotationKey = "kubeadp.io/empty-projects-hash"

	// KubeadpAPITokenKey is the key in the secret containing the API Bearer token.
	KubeadpAPITokenKey = "api-token"

	// ServerSessionPVCSuffix is appended to Agent name for the session PVC name.
	ServerSessionPVCSuffix = "-server-sessions"

	// ServerSessionVolumeName is the volume name for the session PVC.
	ServerSessionVolumeName = "session-data"

	// ServerSessionMountPath is where the session PVC is mounted in the server container.
	ServerSessionMountPath = "/data/sessions"

	// ServerSessionHomePath is the HOME directory of the server container when
	// session persistence is enabled. It lives inside the session PVC so the
	// opencode engine's own state (~/.config/opencode, its node_modules and
	// database) survives pod restarts alongside the worker's AGENT_RUN_STATE_ROOT.
	// The worker pod has no /etc/passwd entry for the running uid in SCC
	// environments, so a fixed absolute path is used and pre-created by the
	// workspace init script.
	ServerSessionHomePath = ServerSessionMountPath + "/home"

	// DefaultSessionPVCSize is the default size for the session PVC.
	DefaultSessionPVCSize = "1Gi"

	// ServerWorkspacePVCSuffix is appended to Agent name for the workspace PVC name.
	ServerWorkspacePVCSuffix = "-server-workspace"

	// DefaultWorkspacePVCSize is the default size for the workspace PVC.
	DefaultWorkspacePVCSize = "10Gi"

	// DefaultProbeTimeoutSeconds is the default timeout for probe HTTP/TCP checks.
	DefaultProbeTimeoutSeconds = 5

	// DefaultProbeFailureThreshold is the default failure threshold before probe is considered failed.
	DefaultProbeFailureThreshold = 3

	// DefaultStartupFailureThreshold is the failure threshold for the startup probe.
	// 2 + 2*30 = 62s max startup time.
	DefaultStartupFailureThreshold = 30

	// DefaultStartupPeriodSeconds is the period for the startup probe.
	DefaultStartupPeriodSeconds = 2

	// DefaultLivenessPeriodSeconds is the period for the liveness probe. The
	// liveness route runs on a dedicated thread and answers from a heartbeat
	// the daemon's main runtime updates, so the tolerance for a busy agent
	// lives in that 60s heartbeat limit inside the route, not here; a short
	// period only keeps the detection of a truly stuck daemon fast.
	DefaultLivenessPeriodSeconds = 10

	// DefaultLivenessTimeoutSeconds is the timeout for the liveness probe.
	// The liveness route does nothing but read an atomic value, so the
	// default probe timeout is ample; there is nothing slow to wait for.
	DefaultLivenessTimeoutSeconds = 5

	// DefaultLivenessFailureThreshold is how many consecutive liveness failures
	// restart the container. With the 10s period and 5s timeout a stuck daemon
	// is restarted about 100-110s after it stops making progress, while a
	// busy but healthy one never fails: the 60s heartbeat limit inside the
	// liveness route absorbs slow ticks under a saturated CPU.
	DefaultLivenessFailureThreshold = 5

	// DefaultReadinessPeriodSeconds is the period for the readiness probe.
	DefaultReadinessPeriodSeconds = 10

	// MeshTokenVolumeName is the projected ServiceAccount token volume carrying
	// the A2A mesh credential. The mesh token (audience kubeadp-mesh) is what
	// the daemon presents to the operator directory and to other daemons.
	MeshTokenVolumeName = "kubeadp-mesh-token"

	// MeshTokenMountPath is where the projected mesh token is mounted.
	MeshTokenMountPath = "/var/run/secrets/kubeadp/mesh"

	// MeshTokenKey is the key (file name) holding the token inside the volume.
	MeshTokenKey = "token"

	// ServerTokenKey is the key (file name) holding the kubeadp-server token inside the volume.
	ServerTokenKey = "server-token"

	// OperatorServerName is the Kubernetes Service name of the operator server
	// (the REST API the directory and mesh control-plane routes are served from).
	OperatorServerName = "kubeadp-server"

	// DefaultOperatorPort is the port of the operator server Service.
	DefaultOperatorPort = 2746

	// DefaultOperatorNamespace is the fallback namespace of the operator when
	// the controller's own POD_NAMESPACE is unknown.
	DefaultOperatorNamespace = "kubeadp-system"

	// MeshTokenExpirationSeconds is how long a projected mesh SA token is valid.
	MeshTokenExpirationSeconds int64 = 3600

	// OperatorURLEnvVar names the daemon-side env var carrying the operator
	// control-plane URL (SPEC §7.9: a2a.operator_url / KUBEADP_A2A_OPERATOR_URL).
	OperatorURLEnvVar = "KUBEADP_A2A_OPERATOR_URL"

	// MeshSATokenFileEnvVar names the daemon-side env var carrying the path of
	// the projected mesh SA token file (SPEC §7.3: KUBEADP_A2A_SA_TOKEN_FILE).
	MeshSATokenFileEnvVar = "KUBEADP_A2A_SA_TOKEN_FILE"

	// A2AAuditEnvVar names the daemon-side env var controlling whether A2A
	// metadata audit logging and streaming are enabled ("true" or "false").
	A2AAuditEnvVar = "KUBEADP_A2A_AUDIT"

	// ServerCAConfigMapSuffix is appended to Agent name for the CA ConfigMap
	// that carries the operator server CA certificate into the Agent's namespace.
	ServerCAConfigMapSuffix = "-server-ca"

	// ServerCAVolumeName is the volume name for mounting the CA ConfigMap in the
	// agent pod.
	ServerCAVolumeName = "server-ca"

	// ServerCAVolumeMountPath is where the CA ConfigMap is mounted in the agent
	// pod. The CA certificate is read from the file below.
	ServerCAVolumeMountPath = "/etc/kubeadp/server-ca"

	// ServerCAKey is the key (both in the source Secret and in the per-Agent
	// ConfigMap) that holds the CA certificate.
	ServerCAKey = "ca.crt"

	// ServerCAFileEnvVar names the pod env var carrying the path of the mounted
	// operator server CA certificate (SPEC §7.9: KUBEADP_SERVER_CA_FILE). Only
	// set when the operator serves HTTPS.
	ServerCAFileEnvVar = "KUBEADP_SERVER_CA_FILE"

	// ServerCAHashAnnotationKey is the annotation key for the hash of the CA
	// certificate in the pod template; a changed CA rolls the agent pod.
	ServerCAHashAnnotationKey = "kubeadp.io/server-ca-hash"
)

// meshTokenExpirationSeconds is the TTL of the projected mesh SA tokens. It is
// a var so its address can be taken for the ServiceAccountTokenProjection.
var meshTokenExpirationSeconds int64 = MeshTokenExpirationSeconds

// a2aAuditEnvValue returns "true" when KubeadpConfig.spec.a2a.audit.enabled
// is true, and "false" otherwise (off by default).
func a2aAuditEnvValue(sysCfg systemConfig) string {
	if sysCfg.clusterConfig != nil &&
		sysCfg.clusterConfig.Spec.A2A != nil &&
		sysCfg.clusterConfig.Spec.A2A.Audit != nil &&
		sysCfg.clusterConfig.Spec.A2A.Audit.Enabled {
		return "true"
	}
	return "false"
}

// operatorNamespace returns the namespace the operator server runs in, used to
// build the operator control-plane URL for the daemons.
func operatorNamespace() string {
	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		return ns
	}
	return DefaultOperatorNamespace
}

// operatorServerURL returns the operator control-plane base URL the daemons use
// for directory discovery. An explicitly configured operatorURL (from the
// controller --a2a-operator-url flag, set by the Helm chart to the actual
// server Service) wins; otherwise the well-known defaults are used.
func operatorServerURL(operatorURL, clusterDomain string) string {
	if operatorURL != "" {
		return operatorURL
	}
	if clusterDomain == "" {
		clusterDomain = DefaultClusterDomain
	}
	return fmt.Sprintf("http://%s.%s.svc.%s:%d", OperatorServerName, operatorNamespace(), clusterDomain, DefaultOperatorPort)
}

// ServerWorkerConfigMapName returns the ConfigMap name for the Agent's worker config.
func ServerWorkerConfigMapName(agentName string) string {
	return agentName + KubeadpWorkerConfigMapSuffix
}

// ServerProjectBanksConfigMapName returns the ConfigMap name for the Agent's
// hot-reloaded project-to-memory-bank map.
func ServerProjectBanksConfigMapName(agentName string) string {
	return agentName + ProjectBanksConfigMapSuffix
}

// BuildServerProjectBanksConfigMap creates the ConfigMap mapping each Project
// name (and repo name) attached to the Agent to its effective Hindsight memory
// bank. It is mounted as a directory without SubPath and never hashed into the
// Pod template, so changing a bank never restarts the Agent Pod.
func BuildServerProjectBanksConfigMap(agent *kubeadpv1alpha1.Agent, banks map[string]string) *corev1.ConfigMap {
	if banks == nil {
		banks = map[string]string{}
	}
	data, err := json.MarshalIndent(banks, "", "  ")
	if err != nil {
		data = []byte("{}")
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerProjectBanksConfigMapName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string]string{
			ProjectBanksFileName: string(data) + "\n",
		},
	}
}

// ServerCompactionConfigMapName returns the ConfigMap name for the Agent's
// hot-reloaded compaction configuration.
func ServerCompactionConfigMapName(agentName string) string {
	return agentName + CompactionConfigMapSuffix
}

// BuildServerCompactionConfigMap creates the ConfigMap holding the [compaction]
// TOML section for the Agent. It is mounted as a directory without SubPath and
// never hashed into the Pod template, so changing a compaction value never
// restarts the Agent Pod: the agent program reads compaction.toml fresh at each
// use (start of an engine, automatic compaction, retry). The same section is
// served to both a worker and an orchestrator Agent.
func BuildServerCompactionConfigMap(agent *kubeadpv1alpha1.Agent, compactionTOML []byte) *corev1.ConfigMap {
	if compactionTOML == nil {
		compactionTOML = []byte{}
	}
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerCompactionConfigMapName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string]string{
			CompactionFileName: string(compactionTOML),
		},
	}
}

// ServerCAConfigMapName returns the per-Agent ConfigMap name that carries the
// operator server CA certificate.
func ServerCAConfigMapName(agentName string) string {
	return agentName + ServerCAConfigMapSuffix
}

// BuildServerCAConfigMap creates the per-Agent ConfigMap holding the operator
// server CA certificate (certificate only, never a private key).
func BuildServerCAConfigMap(agent *kubeadpv1alpha1.Agent, caPEM []byte) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerCAConfigMapName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string]string{
			ServerCAKey: string(caPEM),
		},
	}
}

// BuildServerWorkerConfigMap creates a ConfigMap for an Agent's worker config.toml.
func BuildServerWorkerConfigMap(agent *kubeadpv1alpha1.Agent, configTOML []byte) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerWorkerConfigMapName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string]string{
			"config.toml": string(configTOML),
		},
	}
}

// ServerDeploymentName returns the Deployment name for a Server-mode Agent.
func ServerDeploymentName(agentName string) string {
	return agentName + ServerDeploymentSuffix
}

// ServerServiceName returns the Service name for a Server-mode Agent.
// We use the Agent name directly for simpler DNS resolution.
func ServerServiceName(agentName string) string {
	return agentName
}

// ServerURL returns the in-cluster URL for a Server-mode Agent.
func ServerURL(agentName, namespace string, port int32, clusterDomain string) string {
	return fmt.Sprintf("http://%s.%s.svc.%s:%d", agentName, namespace, clusterDomain, port)
}

// KubeadpSecretName returns the Secret name for the kubeadp auth token of an Agent.
// Use KubeadpSecretNameFor when the Agent is at hand.
func KubeadpSecretName(agentName string) string {
	return agentName + KubeadpSecretSuffix
}

// KubeadpSecretNameFor returns the per-Agent Secret that holds the Agent's own API token.
func KubeadpSecretNameFor(agent *kubeadpv1alpha1.Agent) string {
	return KubeadpSecretName(agent.Name)
}

// ServerSessionPVCName returns the PVC name for session persistence.
func ServerSessionPVCName(agentName string) string {
	return agentName + ServerSessionPVCSuffix
}

// ServerWorkspacePVCName returns the PVC name for workspace persistence.
func ServerWorkspacePVCName(agentName string) string {
	return agentName + ServerWorkspacePVCSuffix
}

// BuildServerWorkspacePVC creates a PersistentVolumeClaim for workspace persistence.
func BuildServerWorkspacePVC(agent *kubeadpv1alpha1.Agent) (*corev1.PersistentVolumeClaim, error) {
	return buildServerPVCFrom(agent, persistenceVol(agent.Spec.Persistence, "workspace"),
		ServerWorkspacePVCName(agent.Name), DefaultWorkspacePVCSize, "workspace")
}

// BuildServerSessionPVC creates a PersistentVolumeClaim for session data persistence.
func BuildServerSessionPVC(agent *kubeadpv1alpha1.Agent) (*corev1.PersistentVolumeClaim, error) {
	return buildServerPVCFrom(agent, persistenceVol(agent.Spec.Persistence, "session"),
		ServerSessionPVCName(agent.Name), DefaultSessionPVCSize, "session")
}

// persistenceVol returns the VolumePersistence for the named volume type from a
// persistence config, or an empty one when not configured.
func persistenceVol(p *kubeadpv1alpha1.PersistenceConfig, label string) *kubeadpv1alpha1.VolumePersistence {
	if p == nil {
		return &kubeadpv1alpha1.VolumePersistence{}
	}
	switch label {
	case "session":
		if p.Sessions != nil {
			return p.Sessions
		}
	case "workspace":
		if p.Workspace != nil {
			return p.Workspace
		}
	}
	return &kubeadpv1alpha1.VolumePersistence{}
}

// getServerLabels returns the common labels used by Server-mode resources.
func getServerLabels(agentName string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "kubeadp-server",
		"app.kubernetes.io/instance":   agentName,
		"app.kubernetes.io/component":  "server",
		"app.kubernetes.io/managed-by": "kubeadp",
		AgentLabelKey:                  agentName,
	}
}

// BuildServerDeployment creates a Deployment for an Agent.
// The Deployment runs OpenCode in serve mode with a single replica.
// Context parameters (contextConfigMap, fileMounts, dirMounts, gitMounts) enable
// Agent-level contexts to be loaded via init containers.
func BuildServerDeployment(agent *kubeadpv1alpha1.Agent, agentCfg agentConfig, sysCfg systemConfig, contextConfigMap *corev1.ConfigMap, ctxFileMounts []fileMount, ctxDirMounts []dirMount, ctxGitMounts []gitMount, gitHashAnnotations map[string]string) *appsv1.Deployment {
	port := GetServerPort(agent)

	// Build labels for selector and pod template
	labels := getServerLabels(agent.Name)

	// Merge custom labels from PodSpec if provided
	if agentCfg.podSpec != nil && agentCfg.podSpec.Labels != nil {
		maps.Copy(labels, agentCfg.podSpec.Labels)
	}

	// Build pod annotations for the Deployment pod template.
	//
	// When the user does not set podSpec.annotations, preserve the controller-
	// managed gitHashAnnotations as-is (which may be nil when there is no git
	// sync and no context ConfigMap). This avoids flipping nil -> empty map {},
	// which could needlessly churn the pod template on upgrade.
	//
	// When the user does set podSpec.annotations, merge them on top of the
	// controller-managed annotations (user wins on key conflict). User
	// annotations such as a ConfigMap checksum are part of the pod template, so
	// changing them triggers a new ReplicaSet and rollout. See issue #280.
	annotations := gitHashAnnotations
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.Annotations) > 0 {
		annotations = make(map[string]string, len(gitHashAnnotations)+len(agentCfg.podSpec.Annotations))
		maps.Copy(annotations, gitHashAnnotations)
		maps.Copy(annotations, agentCfg.podSpec.Annotations)
	}

	// Build environment variables
	// HOME and SHELL are set for SCC (Security Context Constraints) compatibility.
	// In SCC environments, containers run with random UIDs that have no /etc/passwd entry,
	// causing HOME=/ (not writable) and SHELL=/sbin/nologin.
	//
	// The main container runs the kubeadp-agent image itself: kubeadp-agent,
	// kubeadp-cli and the bundled engines live in /usr/local/bin.
	stateRoot := ServerSessionMountPath
	opencodeBinary := "/usr/local/bin/opencode"
	binPath := "kubeadp-agent"
	workerCommand, roleEnv := daemonCommandForHosts(effectiveAgentHosts(agent))
	containerImage := agentCfg.kubeadpImage
	initPrefix := "true"
	homeDir := ServerSessionHomePath
	envVars := []corev1.EnvVar{
		{Name: "HOME", Value: homeDir},
		{Name: "SHELL", Value: DefaultShell},
		// Commits made through the worker API (job commit) need an identity.
		{Name: "GIT_AUTHOR_NAME", Value: "kubeadp"},
		{Name: "GIT_AUTHOR_EMAIL", Value: "kubeadp@localhost"},
		{Name: "GIT_COMMITTER_NAME", Value: "kubeadp"},
		{Name: "GIT_COMMITTER_EMAIL", Value: "kubeadp@localhost"},
		{Name: "PATH", Value: "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
		{Name: "WORKSPACE_DIR", Value: agentCfg.workspaceDir},
		// kubeadp-agent configuration
		{Name: "KUBEADP_API_TOKEN_FILE", Value: KubeadpSecretMountPath + "/" + KubeadpAPITokenKey},
		// The worker's own agent name, available to the hindsight retain path so
		// a job's memory carries the agent tag.
		{Name: "KUBEADP_AGENT_NAME", Value: agent.Name},
		{Name: "AGENT_RUN_WORKSPACE_ROOT", Value: agentCfg.workspaceDir},
		{Name: "AGENT_RUN_STATE_ROOT", Value: stateRoot},
		{Name: "AGENT_RUN_OPENCODE_PATH", Value: opencodeBinary},
		// The opencode engine home/XDG data (~/.config/opencode) lives under the
		// container HOME. Keep HOME on the session volume when session persistence
		// is enabled so opencode's own state survives pod restarts alongside the
		// worker's state_root.
		{Name: "KUBEADP_SANDBOX_HOME", Value: homeDir},
		{Name: "AGENT_RUN_API_LISTEN", Value: fmt.Sprintf("0.0.0.0:%d", port)},
		// Address of the dedicated liveness endpoint (own thread, runtime and
		// port inside the daemon); the startup and liveness probes target it
		// so they do not depend on the main runtime.
		{Name: LivenessListenEnv, Value: fmt.Sprintf("0.0.0.0:%d", port+LivenessPortOffset)},
	}
	envVars = append(envVars, roleEnv...)

	// Engine default resolution: the single engine this Agent's daemon
	// runs on, shared with the orchestrator path.
	defaultEngine := agentCfg.resolveDefaultEngine()
	envVars = append(envVars, corev1.EnvVar{
		Name:  "AGENT_RUN_DEFAULT_ENGINE",
		Value: defaultEngine,
	})

	// Sandbox RO Paths: default includes context mount paths, .kubeadp, skills, plugins, config dir
	roPathsMap := make(map[string]bool)
	for _, fm := range ctxFileMounts {
		if filepath.IsAbs(fm.filePath) {
			roPathsMap[filepath.Clean(fm.filePath)] = true
		} else {
			roPathsMap[filepath.Join(agentCfg.workspaceDir, fm.filePath)] = true
		}
	}
	for _, dm := range ctxDirMounts {
		if filepath.IsAbs(dm.dirPath) {
			roPathsMap[filepath.Clean(dm.dirPath)] = true
		} else {
			roPathsMap[filepath.Join(agentCfg.workspaceDir, dm.dirPath)] = true
		}
	}
	roPathsMap[filepath.Join(agentCfg.workspaceDir, ".kubeadp")] = true
	roPathsMap[DefaultSkillsMountBase] = true
	roPathsMap[DefaultPluginsMountBase] = true
	roPathsMap[filepath.Dir(OpenCodeConfigPath)] = true

	if agentCfg.worker != nil && agentCfg.worker.Sandbox != nil {
		for _, p := range agentCfg.worker.Sandbox.ROPaths {
			if filepath.IsAbs(p) && !hasDotDotElement(p) {
				roPathsMap[filepath.Clean(p)] = true
			}
		}
	}

	// Check extraEnv for existing KUBEADP_SANDBOX_RO_PATHS
	for _, ev := range extraEnvVars(agentCfg) {
		if ev.Name == "KUBEADP_SANDBOX_RO_PATHS" && ev.Value != "" {
			for _, p := range strings.Split(ev.Value, ":") {
				p = strings.TrimSpace(p)
				if filepath.IsAbs(p) && !hasDotDotElement(p) {
					roPathsMap[filepath.Clean(p)] = true
				}
			}
		}
	}

	var roPathsList []string
	for p := range roPathsMap {
		// Never include workspace root itself
		if p != filepath.Clean(agentCfg.workspaceDir) && p != "/" {
			roPathsList = append(roPathsList, p)
		}
	}
	sort.Strings(roPathsList)
	if len(roPathsList) > 0 {
		envVars = append(envVars, corev1.EnvVar{
			Name:  "KUBEADP_SANDBOX_RO_PATHS",
			Value: strings.Join(roPathsList, ":"),
		})
	}

	// Build sandbox env allow-list: default to OPENCODE_* plus any explicit credential env names.
	sandboxAllowList := []string{"OPENCODE_*"}
	for _, cred := range agentCfg.credentials {
		if cred.Env != nil && *cred.Env != "" {
			sandboxAllowList = append(sandboxAllowList, *cred.Env)
		}
	}
	// Names the Agent's worker config allows explicitly (worker.sandbox.envAllow); the environment variable
	// wins over the config file in the worker, so they must be part of it.
	if agentCfg.worker != nil && agentCfg.worker.Sandbox != nil {
		sandboxAllowList = append(sandboxAllowList, agentCfg.worker.Sandbox.EnvAllow...)
	}
	// spec.proxy puts the proxy variables into the pod; the job sandbox only passes what is allowed.
	if agentCfg.proxy != nil {
		sandboxAllowList = append(sandboxAllowList,
			"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy")
	}
	// Names the operator sets via podSpec.extraEnv are added to the allow-list
	// automatically, so they do not have to be repeated in worker.sandbox.envAllow.
	// Secret-derived names the worker hard-denies are never advertised.
	for _, ev := range extraEnvVars(agentCfg) {
		if envNameDenied(ev.Name, ev.Value) {
			continue
		}
		sandboxAllowList = append(sandboxAllowList, ev.Name)
	}
	envVars = append(envVars, corev1.EnvVar{
		Name:  "KUBEADP_SANDBOX_ENV_ALLOW",
		Value: strings.Join(uniqueStrings(sandboxAllowList), ","),
	})

	// Git credentials for the worker's own fetches of a project's source (private repositories). They
	// are not in the sandbox allow-list, so job processes never see them.
	gitCreds, _ := planGitCredentials(ctxGitMounts)
	envVars = append(envVars, workerCredentialEnv(gitCreds)...)

	// Set OPENCODE_PERMISSION only if the Agent config does not include custom permissions.
	// When the config has a "permission" field, the user has explicitly configured
	// permission behavior (e.g., "ask" mode for interactive sessions), so we must not override it.
	if !configHasPermission(agentCfg.config) {
		envVars = append(envVars, corev1.EnvVar{
			Name:  OpenCodePermissionEnvVar,
			Value: DefaultOpenCodePermission,
		})
	}

	// Add OpenCode config if provided, or if skills/plugins are configured (injected into config)
	if !configIsEmpty(agentCfg.config) || len(agentCfg.skills) > 0 || hasServerPlugins(agentCfg.plugins) {
		envVars = append(envVars, corev1.EnvVar{
			Name:  OpenCodeConfigEnvVar,
			Value: OpenCodeConfigPath,
		})
	}

	// If TUI plugins are configured, set OPENCODE_TUI_CONFIG env var.
	if hasTUIPlugins(agentCfg.plugins) {
		envVars = append(envVars, corev1.EnvVar{
			Name:  OpenCodeTUIConfigEnvVar,
			Value: OpenCodeTUIConfigPath,
		})
	}

	// MCP servers: the worker resolves each npm package's entry point under
	// the shared /plugins volume and wires it into every engine's MCP config.
	if len(agentCfg.mcpServers) > 0 {
		envVars = append(envVars, mcpServersEnvVar(agentCfg.mcpServers))
	}

	// Build volume mounts
	volumeMounts := []corev1.VolumeMount{
		{Name: ToolsVolumeName, MountPath: ToolsMountPath},
		{Name: WorkspaceVolumeName, MountPath: agentCfg.workspaceDir},
		{Name: KubeadpWorkerConfigVolumeName, MountPath: KubeadpWorkerConfigMountPath + "/config.toml", SubPath: "config.toml", ReadOnly: true},
		{Name: ProjectBanksVolumeName, MountPath: ProjectBanksMountPath, ReadOnly: true},
		{Name: CompactionVolumeName, MountPath: CompactionMountPath, ReadOnly: true},
		{Name: accessRuntimeVolumeName, MountPath: accessRuntimeMountPath},
	}

	// Build volumes
	workspaceVolumeSource := corev1.VolumeSource{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: ServerWorkspacePVCName(agent.Name),
		},
	}

	volumes := []corev1.Volume{
		{
			Name: ToolsVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name:         WorkspaceVolumeName,
			VolumeSource: workspaceVolumeSource,
		},
		{
			Name: KubeadpWorkerConfigVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: ServerWorkerConfigMapName(agent.Name),
					},
				},
			},
		},
		{
			Name: ProjectBanksVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: ServerProjectBanksConfigMapName(agent.Name),
					},
					Optional: func() *bool { b := true; return &b }(),
				},
			},
		},
		{
			Name: CompactionVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: ServerCompactionConfigMapName(agent.Name),
					},
					Optional: func() *bool { b := true; return &b }(),
				},
			},
		},
		{
			// Per-run Kubernetes access credentials (`spec.access`): a tmpfs
			// (never the workspace) so the daemon can deliver the token files
			// of each run into a 0700 directory wiped on pod roll.
			Name: accessRuntimeVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory},
			},
		},
	}

	// Add session persistence volume. The kubeadp-agent worker persists ALL of
	// its state (config.toml, state.sqlite, job metadata/logs, a2a-inbox,
	// opencode serve state) under AGENT_RUN_STATE_ROOT, which is set to
	// ServerSessionMountPath, so the PVC carries every worker artifact.
	// HOME is pointed at ServerSessionHomePath on the same PVC so the opencode
	// engine's own data (~/.config/opencode, node_modules, DB) survives restarts.
	volumes = append(volumes, corev1.Volume{
		Name: ServerSessionVolumeName,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: ServerSessionPVCName(agent.Name),
			},
		},
	})
	volumeMounts = append(volumeMounts, corev1.VolumeMount{
		Name:      ServerSessionVolumeName,
		MountPath: ServerSessionMountPath,
	})

	// Add kubeadp auth secret volume and mount
	kubeadpSecretVolume := corev1.Volume{
		Name: KubeadpSecretVolumeName,
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: KubeadpSecretNameFor(agent),
			},
		},
	}
	volumes = append(volumes, kubeadpSecretVolume)
	volumeMounts = append(volumeMounts, corev1.VolumeMount{
		Name:      KubeadpSecretVolumeName,
		MountPath: KubeadpSecretMountPath,
		ReadOnly:  true,
	})

	// Projected ServiceAccount token carrying the A2A mesh credential. The
	// token (audience kubeadp-mesh, SPEC §7.3) lets the daemon authenticate to
	// the operator directory and other mesh peers. It is independent of
	// AutomountServiceAccountToken: the projected volume mounts the token
	// explicitly, so agent pods do not need the default token.
	volumes = append(volumes, corev1.Volume{
		Name: MeshTokenVolumeName,
		VolumeSource: corev1.VolumeSource{
			Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{
					{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
							Audience:          a2a.DefaultMeshAudience,
							ExpirationSeconds: &meshTokenExpirationSeconds,
							Path:              MeshTokenKey,
						},
					},
					{
						ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
							Audience:          a2a.DefaultServerAudience,
							ExpirationSeconds: &meshTokenExpirationSeconds,
							Path:              ServerTokenKey,
						},
					},
				},
			},
		},
	})
	volumeMounts = append(volumeMounts, corev1.VolumeMount{
		Name:      MeshTokenVolumeName,
		MountPath: MeshTokenMountPath,
		ReadOnly:  true,
	})
	envVars = append(envVars,
		corev1.EnvVar{
			Name:  OperatorURLEnvVar,
			Value: operatorServerURL(sysCfg.operatorURL, sysCfg.clusterDomain),
		},
		corev1.EnvVar{
			Name:  MeshSATokenFileEnvVar,
			Value: MeshTokenMountPath + "/" + MeshTokenKey,
		},
		corev1.EnvVar{
			Name:  "KUBEADP_NAMESPACE",
			Value: agent.Namespace,
		},
		corev1.EnvVar{
			Name:  "KUBEADP_TOKEN_FILE",
			Value: MeshTokenMountPath + "/" + ServerTokenKey,
		},
		corev1.EnvVar{
			Name:  A2AAuditEnvVar,
			Value: a2aAuditEnvValue(sysCfg),
		},
	)

	// When the operator server serves HTTPS (a server CA is configured), mount
	// the per-Agent CA ConfigMap and point KUBEADP_SERVER_CA_FILE at it, so the
	// daemon's A2A clients and the in-pod kubeadp-cli trust the operator. A
	// changed CA rolls the pod via the pod-template hash annotation.
	if len(sysCfg.serverCA) > 0 {
		if annotations == nil {
			annotations = map[string]string{}
		}
		volumes = append(volumes, corev1.Volume{
			Name: ServerCAVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: ServerCAConfigMapName(agent.Name),
					},
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      ServerCAVolumeName,
			MountPath: ServerCAVolumeMountPath,
			ReadOnly:  true,
		})
		envVars = append(envVars, corev1.EnvVar{
			Name:  ServerCAFileEnvVar,
			Value: ServerCAVolumeMountPath + "/" + ServerCAKey,
		})
		annotations[ServerCAHashAnnotationKey] = fmt.Sprintf("%x", sha256.Sum256(sysCfg.serverCA))
	}

	// Add credentials (secrets as env vars or file mounts)
	credVols, credMounts, credEnvs, credEnvFroms := buildCredentials(agentCfg.credentials)
	volumes = append(volumes, credVols...)
	volumeMounts = append(volumeMounts, credMounts...)
	envVars = append(envVars, credEnvs...)

	// Track init containers. The server container runs the kubeadp-agent image,
	// which bundles kubeadp-agent, kubeadp-cli and all CLI engines.
	var initContainers []corev1.Container

	// Add context init containers and volumes
	var contextInitMounts []corev1.VolumeMount

	// Add context ConfigMap volume if it exists
	if contextConfigMap != nil {
		volumes = append(volumes, corev1.Volume{
			Name: "context-files",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: contextConfigMap.Name,
					},
				},
			},
		})
		contextInitMounts = append(contextInitMounts, corev1.VolumeMount{
			Name:      "context-files",
			MountPath: "/configmap-files",
			ReadOnly:  true,
		})
	}

	// Add directory mounts (ConfigMapRef - entire ConfigMap as a directory)
	for i, dm := range ctxDirMounts {
		volumeName := fmt.Sprintf("dir-mount-%d", i)
		volumes = append(volumes, corev1.Volume{
			Name: volumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: dm.configMapName,
					},
					Optional: &dm.optional,
				},
			},
		})
		contextInitMounts = append(contextInitMounts, corev1.VolumeMount{
			Name:      volumeName,
			MountPath: fmt.Sprintf("/configmap-dir-%d", i),
			ReadOnly:  true,
		})
	}

	// Add context-init container if there are any files or directories to copy
	if len(ctxFileMounts) > 0 || len(ctxDirMounts) > 0 {
		contextInit := buildContextInitContainer(agentCfg.workspaceDir, ctxFileMounts, ctxDirMounts, sysCfg)
		contextInit.VolumeMounts = append(contextInit.VolumeMounts, contextInitMounts...)
		contextInit.VolumeMounts = append(contextInit.VolumeMounts, corev1.VolumeMount{
			Name:      WorkspaceVolumeName,
			MountPath: agentCfg.workspaceDir,
		})

		// Mount /tools volume so context-init can write config file
		if !configIsEmpty(agentCfg.config) || len(agentCfg.skills) > 0 || hasServerPlugins(agentCfg.plugins) {
			contextInit.VolumeMounts = append(contextInit.VolumeMounts, corev1.VolumeMount{
				Name:      ToolsVolumeName,
				MountPath: ToolsMountPath,
			})
		}

		// Handle files outside workspace
		externalDirs := make(map[string]bool)
		for _, fm := range ctxFileMounts {
			if !isUnderPath(fm.filePath, agentCfg.workspaceDir) {
				parentDir := getParentDir(fm.filePath)
				if parentDir == ToolsMountPath {
					continue
				}
				externalDirs[parentDir] = true
			}
		}
		sortedExternalDirs := make([]string, 0, len(externalDirs))
		for dir := range externalDirs {
			sortedExternalDirs = append(sortedExternalDirs, dir)
		}
		sort.Strings(sortedExternalDirs)
		for _, dir := range sortedExternalDirs {
			volumeName := sanitizeVolumeName(dir)
			volumes = append(volumes, corev1.Volume{
				Name: volumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			})
			contextInit.VolumeMounts = append(contextInit.VolumeMounts, corev1.VolumeMount{
				Name:      volumeName,
				MountPath: dir,
			})
			volumeMounts = append(volumeMounts, corev1.VolumeMount{
				Name:      volumeName,
				MountPath: dir,
			})
		}

		initContainers = append(initContainers, contextInit)
	}

	initContainers = append(initContainers, buildURLInitContainers(agentCfg, sysCfg)...)

	// Git contexts are synced by repo-sync: the init container (--once) creates the
	// content before the server starts, the sidecar (--loop) keeps it current.
	var sidecars []corev1.Container
	if plan := planRepoSync(agentCfg.workspaceDir, ctxGitMounts); len(plan.repos) > 0 {
		volumes = append(volumes, corev1.Volume{
			Name: RepoSyncConfigVolumeName,
			VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: RepoSyncConfigMapName(agent.Name)},
			}},
		})
		var syncMounts []corev1.VolumeMount
		for _, dir := range plan.externalDirs(agentCfg.workspaceDir) {
			name := sanitizeVolumeName(dir)
			if !slices.ContainsFunc(volumes, func(v corev1.Volume) bool { return v.Name == name }) {
				volumes = append(volumes, corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
				volumeMounts = append(volumeMounts, corev1.VolumeMount{Name: name, MountPath: dir})
			}
			syncMounts = append(syncMounts, corev1.VolumeMount{Name: name, MountPath: dir})
		}
		initContainers = append(initContainers, buildRepoSyncContainer("--once", binPath, containerImage, plan, agentCfg.workspaceDir, syncMounts, agentCfg))
		sidecars = append(sidecars, buildRepoSyncContainer("--loop", binPath, containerImage, plan, agentCfg.workspaceDir, syncMounts, agentCfg))
		if script := plan.symlinkScript(); script != "" {
			initPrefix += "; " + script
		}
	}

	// Add plugin-init container and plugins volume if plugins or MCP servers
	// are configured (both install into the same shared volume)
	if len(agentCfg.plugins) > 0 || len(agentCfg.mcpServers) > 0 {
		pluginInit := buildPluginInitContainer(agentCfg.plugins, agentCfg.mcpServers, sysCfg)
		initContainers = append(initContainers, pluginInit)

		volumes = append(volumes, corev1.Volume{
			Name: PluginsVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      PluginsVolumeName,
			MountPath: DefaultPluginsMountBase,
			ReadOnly:  true,
		})
	}

	// Inject safe.directory via GIT_CONFIG_COUNT if we have Git mounts.
	// This lets git operate on repositories cloned by init containers that may
	// run as different UIDs (SCC/random-UID environments). We avoid
	// GIT_CONFIG_GLOBAL here so the user's ~/.gitconfig is not masked. See #284.
	if len(ctxGitMounts) > 0 {
		envVars = append(envVars, gitSafeDirectoryEnvVars()...)
	}

	// Check if context file is being mounted and inject OPENCODE_CONFIG_CONTENT
	contextFilePath := agentCfg.workspaceDir + "/" + ContextFileRelPath
	for _, fm := range ctxFileMounts {
		if fm.filePath == contextFilePath {
			envVars = append(envVars, corev1.EnvVar{
				Name:  OpenCodeConfigContentEnvVar,
				Value: `{"instructions":["` + ContextFileRelPath + `"]}`,
			})
			break
		}
	}

	// Add custom CA bundle to all containers if configured
	if agentCfg.caBundle != nil && (agentCfg.caBundle.ConfigMapRef != nil || agentCfg.caBundle.SecretRef != nil) {
		caVolume, caMount, caEnv := buildCABundleVolumeMountEnv(agentCfg.caBundle)
		volumes = append(volumes, caVolume)

		// Add CA bundle mount and env to all init containers
		for i := range initContainers {
			initContainers[i].VolumeMounts = append(initContainers[i].VolumeMounts, caMount)
			initContainers[i].Env = append(initContainers[i].Env, caEnv)
		}

		// Add CA bundle mount and env to the worker container
		volumeMounts = append(volumeMounts, caMount)
		envVars = append(envVars, caEnv)
	}

	// Add HTTP/HTTPS proxy environment variables to all containers if configured
	if agentCfg.proxy != nil {
		proxyEnvs := buildProxyEnvVars(agentCfg.proxy, sysCfg.clusterDomain)
		// Add to all init containers
		for i := range initContainers {
			initContainers[i].Env = append(initContainers[i].Env, proxyEnvs...)
		}
		// Add to worker container env vars
		envVars = append(envVars, proxyEnvs...)
	}

	// Add OpenTelemetry environment variables if observability is configured.
	// For server-mode Agents, the agent name comes from the Agent resource itself.
	if otelEnabled(sysCfg.observability) {
		// Server Deployments generate Pod names at runtime (deploy-hash-random),
		// so k8s.pod.name cannot be hardcoded. Instead, buildOTelEnvVars uses
		// $(OTEL_POD_NAME) in OTEL_RESOURCE_ATTRIBUTES, and we inject the
		// OTEL_POD_NAME env var via the Downward API (fieldRef: metadata.name).
		podNameEnv := corev1.EnvVar{
			Name: OtelPodNameEnvVar,
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{
					FieldPath: "metadata.name",
				},
			},
		}
		// Add Downward API pod name to all containers before OTel env vars
		// so $(OTEL_POD_NAME) in OTEL_RESOURCE_ATTRIBUTES can reference it.
		for i := range initContainers {
			initContainers[i].Env = append(initContainers[i].Env, podNameEnv)
		}
		envVars = append(envVars, podNameEnv)

		injectOTelEnv(sysCfg.observability, types.NamespacedName{Namespace: agent.Namespace, Name: agent.Name}, initContainers, &envVars)
	}

	// Apply user-defined extraEnv and per-container-type systemContainers overrides.
	// Note: repo-sync sidecar overrides are applied separately below (after sidecar construction)
	// because sidecars are not init containers.
	applyExtraEnvAndSystemOverrides(initContainers, &envVars, agentCfg)

	// Inject secret env vars from rendered worker config (e.g. AGENT_RUN_HINDSIGHT_API_KEY, proxy)
	rendered := RenderWorkerConfig(agent, agentCfg.template, sysCfg.clusterConfig)
	for _, env := range rendered.EnvVars {
		envVars = append(envVars, env)
	}

	// Build the worker command running kubeadp-agent worker.
	// When context-init handles config file writing, we don't need inline heredoc.
	// The main container runs the kubeadp-agent image directly: kubeadp-agent
	// and all CLI engines live in /usr/local/bin.
	hasContextInit := len(ctxFileMounts) > 0 || len(ctxDirMounts) > 0
	homeInitDirs := []string{homeDir}
	agentCfg.config = withDefaultOpenCodeDisabledProviders(agentCfg.config, agentCfg.engine)
	var command []string
	if !configIsEmpty(agentCfg.config) && !hasContextInit {
		// No context-init container — write config inline in the command
		command = []string{
			"sh", "-c",
			fmt.Sprintf("%s; cat > %s << 'KOCEOF'\n%s\nKOCEOF\n%s",
				initPrefix, OpenCodeConfigPath, string(agentCfg.config.Raw),
				workspaceInitScript(agentCfg.workspaceDir, workerCommand, agentCfg.emptyProjects, homeInitDirs...)),
		}
	} else {
		// Config is written by context-init, or no config at all
		command = []string{
			"sh", "-c",
			fmt.Sprintf("%s; %s", initPrefix,
				workspaceInitScript(agentCfg.workspaceDir, workerCommand, agentCfg.emptyProjects, homeInitDirs...)),
		}
	}

	ports := buildContainerPorts(port, agentCfg.extraPorts)
	// The dedicated liveness endpoint port: probed by the kubelet, never
	// exposed through the Service.
	livenessPort := port + LivenessPortOffset
	ports = append(ports, corev1.ContainerPort{
		Name:          "liveness",
		ContainerPort: livenessPort,
		Protocol:      corev1.ProtocolTCP,
	})

	// Build the main container
	container := corev1.Container{
		Name:            ServerContainerName,
		Image:           containerImage,
		ImagePullPolicy: inferImagePullPolicy(containerImage),
		WorkingDir:      agentCfg.workspaceDir,
		Command:         command,
		Env:             envVars,
		EnvFrom:         credEnvFroms,
		VolumeMounts:    volumeMounts,
		Ports:           ports,
		// StartupProbe gates liveness and readiness probes until the server
		// is fully initialized. It targets the dedicated liveness port: the
		// daemon answers it from its own thread as soon as the main runtime
		// has started (the first heartbeat tick), while the API listener may
		// still be initializing.
		StartupProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{
					Path:   ServerStartupHealthPath,
					Port:   intstr.FromInt32(livenessPort),
					Scheme: corev1.URISchemeHTTP,
				},
			},
			InitialDelaySeconds: DefaultStartupPeriodSeconds,
			PeriodSeconds:       DefaultStartupPeriodSeconds,
			TimeoutSeconds:      DefaultProbeTimeoutSeconds,
			FailureThreshold:    DefaultStartupFailureThreshold,
		},
		// LivenessProbe targets the dedicated liveness port too: it answers
		// independently of job load and fails only when the daemon's main
		// runtime stops making progress (stale heartbeat), never because the
		// agent is busy.
		LivenessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{
					Path:   ServerStartupHealthPath,
					Port:   intstr.FromInt32(livenessPort),
					Scheme: corev1.URISchemeHTTP,
				},
			},
			PeriodSeconds:    DefaultLivenessPeriodSeconds,
			TimeoutSeconds:   DefaultLivenessTimeoutSeconds,
			FailureThreshold: DefaultLivenessFailureThreshold,
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				HTTPGet: &corev1.HTTPGetAction{
					Path:   ServerHealthPath,
					Port:   intstr.FromInt32(port),
					Scheme: corev1.URISchemeHTTP,
				},
			},
			PeriodSeconds:    DefaultReadinessPeriodSeconds,
			TimeoutSeconds:   DefaultProbeTimeoutSeconds,
			FailureThreshold: DefaultProbeFailureThreshold,
		},
	}

	// Apply resource requirements - use custom if provided, otherwise use defaults
	if agentCfg.podSpec != nil && agentCfg.podSpec.Resources != nil {
		container.Resources = *agentCfg.podSpec.Resources
	} else {
		container.Resources = defaultResources()
	}

	// Apply security context - use custom if provided, otherwise use restricted default
	if agentCfg.podSpec != nil && agentCfg.podSpec.SecurityContext != nil {
		container.SecurityContext = agentCfg.podSpec.SecurityContext
	} else {
		container.SecurityContext = defaultSecurityContext()
	}

	// Apply lifecycle hooks (e.g., postStart for starting code-server)
	if agentCfg.podSpec != nil && agentCfg.podSpec.Lifecycle != nil {
		container.Lifecycle = agentCfg.podSpec.Lifecycle
	}

	// Apply extra volume mounts to the server container
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.ExtraVolumeMounts) > 0 {
		container.VolumeMounts = append(container.VolumeMounts, agentCfg.podSpec.ExtraVolumeMounts...)
	}

	// Apply default security context to init containers
	for i := range initContainers {
		if initContainers[i].SecurityContext == nil {
			initContainers[i].SecurityContext = defaultSecurityContext()
		}
	}

	// CA bundle, proxy, extraEnv and the repoSync overrides apply to the repo-sync sidecar too.
	for i := range sidecars {
		if agentCfg.caBundle != nil && (agentCfg.caBundle.ConfigMapRef != nil || agentCfg.caBundle.SecretRef != nil) {
			_, caMount, caEnv := buildCABundleVolumeMountEnv(agentCfg.caBundle)
			sidecars[i].VolumeMounts = append(sidecars[i].VolumeMounts, caMount)
			sidecars[i].Env = append(sidecars[i].Env, caEnv)
		}
		if agentCfg.proxy != nil {
			sidecars[i].Env = append(sidecars[i].Env, buildProxyEnvVars(agentCfg.proxy, sysCfg.clusterDomain)...)
		}
		sidecars[i].Env = append(sidecars[i].Env, agentCfg.extraEnv...)
		if agentCfg.systemContainers != nil {
			applyInitContainerOverrides(&sidecars[i], agentCfg.systemContainers.RepoSync)
		}
	}

	// Add extra volumes from PodSpec
	if agentCfg.podSpec != nil && len(agentCfg.podSpec.ExtraVolumes) > 0 {
		volumes = append(volumes, agentCfg.podSpec.ExtraVolumes...)
	}

	// Build pod template spec
	containers := []corev1.Container{container}
	containers = append(containers, sidecars...)
	podSpec := corev1.PodSpec{
		ServiceAccountName: agentCfg.serviceAccountName,
		InitContainers:     initContainers,
		Containers:         containers,
		Volumes:            volumes,
		RestartPolicy:      corev1.RestartPolicyAlways,
	}
	f := false
	podSpec.AutomountServiceAccountToken = &f

	// Add imagePullSecrets for private registry authentication
	if len(agentCfg.imagePullSecrets) > 0 {
		podSpec.ImagePullSecrets = agentCfg.imagePullSecrets
	}

	// Apply scheduling configuration if provided
	if agentCfg.podSpec != nil && agentCfg.podSpec.Scheduling != nil {
		scheduling := agentCfg.podSpec.Scheduling
		if scheduling.NodeSelector != nil {
			podSpec.NodeSelector = scheduling.NodeSelector
		}
		if scheduling.Tolerations != nil {
			podSpec.Tolerations = scheduling.Tolerations
		}
		if scheduling.Affinity != nil {
			podSpec.Affinity = scheduling.Affinity
		}
	}

	// Apply runtime class if specified
	if agentCfg.podSpec != nil && agentCfg.podSpec.RuntimeClassName != nil {
		podSpec.RuntimeClassName = agentCfg.podSpec.RuntimeClassName
	}

	// Apply pod-level security context if specified, defaulting fsGroup when
	// the pod mounts an operator-created PVC so the non-root agent can write.
	var podSC *corev1.PodSecurityContext
	if agentCfg.podSpec != nil {
		podSC = agentCfg.podSpec.PodSecurityContext
	}
	podSpec.SecurityContext = defaultPodSecurityContextForPVC(podSC, true)

	// Single replica for now (simplicity)
	replicas := int32(1)

	// ReadWriteOnce volumes cannot be mounted by an old and a new pod at once.
	strategy := appsv1.DeploymentStrategy{
		Type: appsv1.RecreateDeploymentStrategyType,
	}

	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerDeploymentName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: strategy,
			Selector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					AgentLabelKey: agent.Name,
				},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      labels,
					Annotations: annotations,
				},
				Spec: podSpec,
			},
		},
	}
}

// BuildServerService creates a Service for an Agent.
func BuildServerService(agent *kubeadpv1alpha1.Agent) *corev1.Service {
	port := GetServerPort(agent)

	labels := getServerLabels(agent.Name)

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerServiceName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    labels,
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP,
			Selector: map[string]string{
				AgentLabelKey: agent.Name,
			},
			Ports: buildServicePorts(port, agent.Spec.ExtraPorts),
		},
	}
	if IsOrchestrator(agent) {
		orchestratorServiceExtras(svc, agent)
	}
	return svc
}

// buildContainerPorts constructs the container port list for an Agent Deployment.
// It always includes the main OpenCode server port and appends any extra ports.
func buildContainerPorts(serverPort int32, extraPorts []kubeadpv1alpha1.ExtraPort) []corev1.ContainerPort {
	ports := []corev1.ContainerPort{
		{
			Name:          "http",
			ContainerPort: serverPort,
			Protocol:      corev1.ProtocolTCP,
		},
	}
	for _, ep := range extraPorts {
		protocol := ep.Protocol
		if protocol == "" {
			protocol = corev1.ProtocolTCP
		}
		ports = append(ports, corev1.ContainerPort{
			Name:          ep.Name,
			ContainerPort: ep.Port,
			Protocol:      protocol,
		})
	}
	return ports
}

// buildServicePorts constructs the service port list for an Agent Service.
// It always includes the main OpenCode server port and appends any extra ports.
func buildServicePorts(serverPort int32, extraPorts []kubeadpv1alpha1.ExtraPort) []corev1.ServicePort {
	ports := []corev1.ServicePort{
		{
			Name:       "http",
			Port:       serverPort,
			TargetPort: intstr.FromInt32(serverPort),
			Protocol:   corev1.ProtocolTCP,
		},
	}
	for _, ep := range extraPorts {
		protocol := ep.Protocol
		if protocol == "" {
			protocol = corev1.ProtocolTCP
		}
		ports = append(ports, corev1.ServicePort{
			Name:       ep.Name,
			Port:       ep.Port,
			TargetPort: intstr.FromInt32(ep.Port),
			Protocol:   protocol,
		})
	}
	return ports
}

// GetServerPort returns the configured port or default.
func GetServerPort(agent *kubeadpv1alpha1.Agent) int32 {
	if IsOrchestrator(agent) {
		return orchestratorPort(agent)
	}
	if agent.Spec.Port != 0 {
		return agent.Spec.Port
	}
	return DefaultServerPort
}

// uniqueStrings drops empty and repeated entries, keeping the first occurrence's order.
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// envNameDenied reports whether an environment variable must never reach a job
// sandbox, mirroring the worker's sandbox policy (is_env_denied). The names
// match secrets, credential files and operator tokens; the worker hard-denies
// them regardless of the allow-list, so the controller must not advertise them
// either. A value that literally names the operator token or jobset root key
// file is denied the same way.
func envNameDenied(name, value string) bool {
	if strings.HasPrefix(name, "KUBEADP_API_TOKEN") ||
		strings.HasPrefix(name, "KUBEADP_JOBSET_ROOT_KEY") ||
		strings.HasPrefix(name, "KUBEADP_GIT_") ||
		name == "AGENT_ORCHESTRATE_TOKEN" ||
		name == "AGENT_RUN_HINDSIGHT_API_KEY" ||
		name == "OPENCODE_PASSWORD" ||
		name == "OPENCODE_SERVER_PASSWORD" ||
		name == "KUBEADP_REPO_SYNC_TOKEN" ||
		name == "KUBEADP_A2A_INBOX_TOKEN" ||
		strings.HasSuffix(name, "_TOKEN_FILE") ||
		strings.HasSuffix(name, "_ROOT_KEY_FILE") {
		return true
	}
	if v := strings.TrimSpace(value); v != "" {
		if v == KubeadpSecretMountPath+"/"+KubeadpAPITokenKey {
			return true
		}
	}
	return false
}

// defaultAgentFSGroup is the default fsGroup applied when an Agent pod mounts
// an operator-created PVC without an explicit fsGroup. The kubeadp-agent image
// runs as uid/gid 1000.
const defaultAgentFSGroup int64 = 1000

// defaultPodSecurityContextForPVC ensures a PodSecurityContext has FSGroup set
// when the pod mounts an operator-created PVC, without mutating the input.
func defaultPodSecurityContextForPVC(sc *corev1.PodSecurityContext, hasPVC bool) *corev1.PodSecurityContext {
	if !hasPVC {
		return sc
	}
	if sc != nil && sc.FSGroup != nil {
		return sc
	}
	fsGroup := defaultAgentFSGroup
	if sc != nil && sc.RunAsGroup != nil {
		fsGroup = *sc.RunAsGroup
	} else if sc != nil && sc.RunAsUser != nil {
		fsGroup = *sc.RunAsUser
	}
	if sc == nil {
		return &corev1.PodSecurityContext{FSGroup: &fsGroup}
	}
	copied := sc.DeepCopy()
	copied.FSGroup = &fsGroup
	return copied
}

// withDefaultOpenCodeDisabledProviders injects disabled_providers: ["opencode"] for
// OpenCode-engine agents unless the user's config already sets disabled_providers,
// enabled_providers, or configures the opencode provider.
func withDefaultOpenCodeDisabledProviders(raw *runtime.RawExtension, engine *kubeadpv1alpha1.AgentEngine) *runtime.RawExtension {
	if engine != nil && *engine != kubeadpv1alpha1.AgentEngineOpenCode {
		return raw
	}
	cfg := make(map[string]any)
	if raw != nil && len(raw.Raw) > 0 {
		if err := json.Unmarshal(raw.Raw, &cfg); err != nil {
			return raw
		}
	}
	if _, ok := cfg["disabled_providers"]; ok {
		return raw
	}
	if _, ok := cfg["enabled_providers"]; ok {
		return raw
	}
	for _, key := range []string{"providers", "provider"} {
		if providers, ok := cfg[key].(map[string]any); ok {
			if _, hasOpenCode := providers["opencode"]; hasOpenCode {
				return raw
			}
		}
	}
	cfg["disabled_providers"] = []string{"opencode"}
	b, err := json.Marshal(cfg)
	if err != nil {
		return raw
	}
	return &runtime.RawExtension{Raw: b}
}
