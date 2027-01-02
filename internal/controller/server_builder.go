// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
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
