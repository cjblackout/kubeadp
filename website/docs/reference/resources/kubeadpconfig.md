# KubeadpConfig

KubeadpConfig defines system-level configuration for kubeadp. This CRD provides cluster-wide settings for the kubeadp system. It is a cluster-scoped singleton resource that must be named "cluster". Following the OpenShift convention for cluster-wide configuration resources.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Cluster-scoped
- **Short names:** `ktc`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  a2a:
    audit:
      enabled: true
```

See also: [Templates and defaults](../../operator-guide/templates-and-defaults.md)

## Spec


Spec defines the kubeadp configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.a2a](#speca2a) | no | — | — | A2A configures cluster-wide A2A (Agent-to-Agent) settings. |
| `agentDefaults` | [spec.agentDefaults](#specagentdefaults) | no | — | — | AgentDefaults are the settings of every Agent of the cluster that neither the Agent nor its template sets, so that a template does not have to repeat them. |
| `cleanup` | [spec.cleanup](#speccleanup) | no | — | — | Cleanup configures automatic cleanup of completed Jobs. When configured, completed/failed Jobs are automatically deleted based on TTL (time-to-live) and/or retention count policies. If not specified, Jobs are not automatically deleted (default behavior). |
| `clusterDomain` | `string` | no | — | max length 253 | ClusterDomain specifies the cluster domain name (e.g., "cluster.local"). This is used for constructing in-cluster service URLs. If not specified, "cluster.local" is used as the default. |
| `jobDefaults` | [spec.jobDefaults](#specjobdefaults) | no | — | — | JobDefaults provides cluster-wide default settings for job execution. |
| `observability` | [spec.observability](#specobservability) | no | — | — | Observability configures OpenTelemetry telemetry for OpenCode agent Pods. When enabled, the controller injects OTLP environment variables into Pod specs so that OpenCode's built-in OTel support is activated automatically. If not specified, no telemetry is produced. |
| `proxy` | [spec.proxy](#specproxy) | no | — | — | Proxy configures cluster-wide HTTP/HTTPS proxy settings for all generated Pods. Agent-level proxy settings take precedence over cluster-level settings. If not specified, no proxy environment variables are injected. |
| `systemImage` | [spec.systemImage](#specsystemimage) | no | — | — | SystemImage configures the kubeadp system image used for internal components such as the context-init and plugin-init containers. If not specified, uses the built-in default image with IfNotPresent policy. |
| `workerDefaults` | [spec.workerDefaults](#specworkerdefaults) | no | — | — | WorkerDefaults provides cluster-wide default settings for kubeadp-agent workers. Merged into Agent/Template worker settings as the base layer. |

## spec.a2a

A2A configures cluster-wide A2A (Agent-to-Agent) settings.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `audit` | [spec.a2a.audit](#speca2aaudit) | no | — | — | Audit configures A2A metadata audit logging and streaming to the operator. Disabled by default. |

## spec.a2a.audit

Audit configures A2A metadata audit logging and streaming to the operator. Disabled by default.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | `false` | — | Enabled controls whether daemons record and stream A2A audit events and the operator stores them. Default: false. |

## spec.agentDefaults

AgentDefaults are the settings of every Agent of the cluster that neither the Agent nor its template sets, so that a template does not have to repeat them.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `caBundle` | [spec.agentDefaults.caBundle](#specagentdefaultscabundle) | no | — | — | CABundle configures custom CA certificates for TLS verification. |
| `compaction` | [spec.agentDefaults.compaction](#specagentdefaultscompaction) | no | — | — | Compaction is the cluster-wide default compaction settings for every Agent that sets neither spec.compaction nor a template compaction; per-field, the Agent wins over the template over these defaults. |
| `engine` | `string` | no | — | — | Engine is the cluster-wide default execution engine for Agents that set neither spec.engine nor a template engine (built-in default: opencode). |
| `imagePullSecrets` | array of [LocalObjectReference](https://kubernetes.io/docs/reference/kubernetes-api/common/v1/#localobjectreference-v1-core) | no | — | — | ImagePullSecrets are added to the ones of the template and the Agent. The Secrets must exist in the namespace of each Agent. |
| `podSpec` | [spec.agentDefaults.podSpec](#specagentdefaultspodspec) | no | — | — | PodSpec is combined with the podSpec of the template and the Agent: scheduling, resources, security context, extra volumes and environment variables. |
| `workspaceDir` | `string` | no | — | — | WorkspaceDir is the working directory of an Agent (built-in default: /workspace). |

## spec.agentDefaults.caBundle

CABundle configures custom CA certificates for TLS verification.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMapRef` | [spec.agentDefaults.caBundle.configMapRef](#specagentdefaultscabundleconfigmapref) | no | — | — | ConfigMapRef references a ConfigMap containing PEM-encoded CA certificates. Compatible with cert-manager trust-manager Bundle resources. |
| `secretRef` | [spec.agentDefaults.caBundle.secretRef](#specagentdefaultscabundlesecretref) | no | — | — | SecretRef references a Secret containing PEM-encoded CA certificates. |

## spec.agentDefaults.caBundle.configMapRef

ConfigMapRef references a ConfigMap containing PEM-encoded CA certificates. Compatible with cert-manager trust-manager Bundle resources.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key containing the PEM-encoded CA bundle. Defaults to "ca-bundle.crt" for ConfigMapRef, "ca.crt" for SecretRef. |
| `name` | `string` | yes | — | — | Name of the ConfigMap or Secret. |

## spec.agentDefaults.caBundle.secretRef

SecretRef references a Secret containing PEM-encoded CA certificates.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key containing the PEM-encoded CA bundle. Defaults to "ca-bundle.crt" for ConfigMapRef, "ca.crt" for SecretRef. |
| `name` | `string` | yes | — | — | Name of the ConfigMap or Secret. |

## spec.agentDefaults.compaction

Compaction is the cluster-wide default compaction settings for every Agent that sets neither spec.compaction nor a template compaction; per-field, the Agent wins over the template over these defaults.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `auto` | `boolean` | no | — | — | Auto enables automatic compaction of the conversation before the context is full. Built-in default: true. |
| `beforeRetry` | `boolean` | no | — | — | BeforeRetry compacts the conversation before a Job of the Agent is continued with a retry. An unset value is inherited; the built-in default is true. |
| `instructions` | `string` | no | — | max length 4096 | Instructions is free text that describes what the compaction summary must keep. Maximum 4096. |
| `keepTokens` | `integer` | no | — | min 0 | KeepTokens is the size in tokens of the newest part of the conversation that stays word for word after a compaction. Minimum 0; when both are set it must be smaller than thresholdTokens. |
| `model` | `string` | no | — | max length 256 | Model is the model that writes the compaction summary. Maximum 256. |
| `thresholdTokens` | `integer` | no | — | min 1000 | ThresholdTokens is the context size in tokens at which automatic compaction happens. Minimum 1000. |

## spec.agentDefaults.podSpec

PodSpec is combined with the podSpec of the template and the Agent: scheduling, resources, security context, extra volumes and environment variables.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `annotations` | map[string]`string` | no | — | — | Annotations defines additional annotations to add to the agent pod template. These annotations are applied to the Pod template (and, for Agents, the Deployment's pod template) alongside controller-managed annotations. Unlike labels, annotations are not used for selection, but they ARE included in the Deployment's pod template spec, so changing them triggers a new ReplicaSet and rolling update. This makes them suitable for: - Hashing ConfigMap/Secret contents to force rollouts when mounted configuration changes (e.g., checksum/config: &lt;sha256&gt;) - Integrating with tooling that reads pod annotations (e.g., vault-agent injection, Istio, Datadog) - Arbitrary non-identifying metadata Example — roll pods when a mounted ConfigMap changes: annotations: checksum/config: &lt;sha256-of-configmap-data&gt;. |
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables injected into ALL containers in the agent pod — every init container and the executor container. These are appended after controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) when necessary. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. For per-container-type targeting, use podSpec.systemContainers instead. Example — inject a corporate registry URL into all containers: extraEnv: - name: CORPORATE_REGISTRY value: registry.corp.example.com - name: MY_API_KEY valueFrom: secretKeyRef: name: api-keys key: my-api-key. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for the executor (worker) container. Each mount must reference a volume defined in ExtraVolumes by name. Mounts are applied to the main executor container only (not init containers). To mount volumes into init containers, use podSpec.systemContainers.*.extraVolumeMounts. Example — mount shared skills into the OpenCode skills directory: extraVolumeMounts: - name: shared-skills mountPath: /workspace/.opencode/skills readOnly: true. |
| `extraVolumes` | array of [Volume](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume/) | no | — | — | ExtraVolumes defines additional volumes to add to the agent pod. These volumes are appended to the pod's volume list alongside the controller-managed volumes (tools, workspace, etc.). Use this to mount ConfigMaps, Secrets, PVCs, NFS shares, or any other Kubernetes volume types into agent pods. Combined with ExtraVolumeMounts, this enables scenarios like: - Mounting shared skills from a PVC or NFS share - Providing configuration files from ConfigMaps - Attaching external storage for large datasets Example — mount shared skills from NFS: extraVolumes: - name: shared-skills nfs: server: nfs.example.com path: /exports/skills. |
| `labels` | map[string]`string` | no | — | — | Labels defines additional labels to add to the agent pod. These labels are applied to the Pod template and enable integration with: - NetworkPolicy podSelector for network isolation - Service selector for service discovery - PodMonitor/ServiceMonitor for Prometheus monitoring - Any other label-based pod selection. |
| `lifecycle` | [Lifecycle](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/lifecycle/) | no | — | — | Lifecycle describes actions that the management system should take in response to container lifecycle events. This is applied to the executor (worker) container. Common use case: start a sidecar process (e.g., code-server, language server) alongside the main OpenCode process using a postStart hook. Note: postStart runs in parallel with the container's entrypoint (not sequentially). If the postStart handler fails, the container is killed and restarted. The handler should complete quickly — use background processes (&) for long-running services. Example — start code-server alongside OpenCode: lifecycle: postStart: exec: command: ["/usr/local/bin/start-code-server.sh"] See: https://kubernetes.io/docs/concepts/containers/container-lifecycle-hooks/. |
| `podSecurityContext` | [PodSecurityContext](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/pod-security-context/) | no | — | — | PodSecurityContext defines pod-level security attributes and common container settings. Applied to the Pod spec directly (affects all containers). |
| `resources` | [spec.agentDefaults.podSpec.resources](#specagentdefaultspodspecresources) | no | — | — | Resources specifies the compute resources (CPU, memory) for the agent container. This applies to the Agent's Deployment. If not specified, uses the cluster's default resource limits. |
| `runtimeClassName` | `string` | no | — | — | RuntimeClassName specifies the RuntimeClass to use for agent pods. RuntimeClass provides a way to select container runtime configurations such as gVisor (runsc) or Kata Containers for enhanced isolation. This is useful when running untrusted AI agent code that may generate and execute arbitrary commands. Using gVisor or Kata provides an additional layer of security beyond standard container isolation. The RuntimeClass must exist in the cluster before use. Common values: "gvisor", "kata", "runc" (default if not specified) |
| `scheduling` | [spec.agentDefaults.podSpec.scheduling](#specagentdefaultspodspecscheduling) | no | — | — | Scheduling defines pod scheduling configuration for agent pods. This includes node selection, tolerations, and affinity rules. |
| `securityContext` | [SecurityContext](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/security-context/) | no | — | — | SecurityContext defines the security options for the agent container. This is applied to the worker container (and init containers where applicable). If not specified, a restricted default is applied: - allowPrivilegeEscalation: false - capabilities: drop ALL - seccompProfile: RuntimeDefault Enterprise users can further tighten this with: - runAsNonRoot: true - readOnlyRootFilesystem: true (requires emptyDir volumes for writable paths) |
| `systemContainers` | [spec.agentDefaults.podSpec.systemContainers](#specagentdefaultspodspecsystemcontainers) | no | — | — | SystemContainers configures per-container-type overrides for kubeadp-managed system containers (init containers and repo-sync sidecar). Use this for fine-grained control when you need different env vars or volume mounts on specific container types rather than all containers. This is particularly useful for OpenShift SCC environments where the repo-sync containers need HOME=/tmp set explicitly: systemContainers: repoSync: extraEnv: - name: HOME value: /tmp. |

## spec.agentDefaults.podSpec.resources

Resources specifies the compute resources (CPU, memory) for the agent container. This applies to the Agent's Deployment. If not specified, uses the cluster's default resource limits.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `claims` | array of [ResourceClaim](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/resource-claim/) | no | — | — | Claims lists the names of resources, defined in spec.resourceClaims, that are used by this container. This field depends on the DynamicResourceAllocation feature gate. This field is immutable. It can only be set for containers. |
| `limits` | object | no | — | — | Limits describes the maximum amount of compute resources allowed. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/. |
| `requests` | object | no | — | — | Requests describes the minimum amount of compute resources required. If Requests is omitted for a container, it defaults to Limits if that is explicitly specified, otherwise to an implementation-defined value. Requests cannot exceed Limits. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/. |

## spec.agentDefaults.podSpec.scheduling

Scheduling defines pod scheduling configuration for agent pods. This includes node selection, tolerations, and affinity rules.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `affinity` | [Affinity](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/affinity/) | no | — | — | Affinity specifies affinity and anti-affinity rules for pods. This enables advanced scheduling based on node attributes, pod co-location, or pod anti-affinity for high availability. |
| `nodeSelector` | map[string]`string` | no | — | — | NodeSelector specifies a selector for scheduling pods to specific nodes. The pod will only be scheduled to nodes that have all the specified labels. |
| `tolerations` | array of [Toleration](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/toleration/) | no | — | — | Tolerations allows pods to be scheduled on nodes with matching taints. |

## spec.agentDefaults.podSpec.systemContainers

SystemContainers configures per-container-type overrides for kubeadp-managed system containers (init containers and repo-sync sidecar). Use this for fine-grained control when you need different env vars or volume mounts on specific container types rather than all containers. This is particularly useful for OpenShift SCC environments where the repo-sync containers need HOME=/tmp set explicitly: systemContainers: repoSync: extraEnv: - name: HOME value: /tmp.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `contextInit` | [spec.agentDefaults.podSpec.systemContainers.contextInit](#specagentdefaultspodspecsystemcontainerscontextinit) | no | — | — | ContextInit configures overrides for the context-init init container. This container copies ConfigMap content into the writable workspace directory. |
| `pluginInit` | [spec.agentDefaults.podSpec.systemContainers.pluginInit](#specagentdefaultspodspecsystemcontainersplugininit) | no | — | — | PluginInit configures overrides for the plugin-init init container. This container installs OpenCode plugins via npm into the shared /plugins volume. |
| `repoSync` | [spec.agentDefaults.podSpec.systemContainers.repoSync](#specagentdefaultspodspecsystemcontainersreposync) | no | — | — | RepoSync configures overrides applied to the repo-sync sidecar and its init container (kubeadp-agent repo-sync), which sync the Git contexts of an Agent. |

## spec.agentDefaults.podSpec.systemContainers.contextInit

ContextInit configures overrides for the context-init init container. This container copies ConfigMap content into the writable workspace directory.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.agentDefaults.podSpec.systemContainers.pluginInit

PluginInit configures overrides for the plugin-init init container. This container installs OpenCode plugins via npm into the shared /plugins volume.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.agentDefaults.podSpec.systemContainers.repoSync

RepoSync configures overrides applied to the repo-sync sidecar and its init container (kubeadp-agent repo-sync), which sync the Git contexts of an Agent.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.cleanup

Cleanup configures automatic cleanup of completed Jobs. When configured, completed/failed Jobs are automatically deleted based on TTL (time-to-live) and/or retention count policies. If not specified, Jobs are not automatically deleted (default behavior).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `maxRetainedJobs` | `integer` | no | — | min 0 | MaxRetainedJobs specifies the maximum number of completed/failed Jobs to retain per namespace. When exceeded, the oldest Jobs (by CompletionTime) are deleted first. If unset or nil, retention-based cleanup is disabled. Note: This is a cluster-wide configuration that applies the same limit to each namespace. TTL cleanup takes precedence - Jobs exceeding TTL are deleted regardless of this limit. This count only applies to Jobs that haven't exceeded TTL yet. |
| `ttlSecondsAfterFinished` | `integer` | no | — | min 0 | TTLSecondsAfterFinished specifies the TTL for cleaning up finished Jobs. If set, completed/failed Jobs will be deleted after this duration from CompletionTime. If unset or nil, TTL-based cleanup is disabled. |

## spec.jobDefaults

JobDefaults provides cluster-wide default settings for job execution.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `effort` | `string` | no | — | — | Effort default for jobs. |
| `hindsight` | [spec.jobDefaults.hindsight](#specjobdefaultshindsight) | no | — | — | Hindsight default for jobs. |
| `proxy` | `string` | no | — | — | Proxy default for jobs. |
| `sandbox` | `boolean` | no | — | — | Sandbox default for jobs. |

## spec.jobDefaults.hindsight

Hindsight default for jobs.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled toggles Hindsight memory for this job run. |
| `query` | `string` | no | — | — | Query specifies a custom query to prime Hindsight context. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |

## spec.observability

Observability configures OpenTelemetry telemetry for OpenCode agent Pods. When enabled, the controller injects OTLP environment variables into Pod specs so that OpenCode's built-in OTel support is activated automatically. If not specified, no telemetry is produced.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `openTelemetry` | [spec.observability.openTelemetry](#specobservabilityopentelemetry) | no | — | — | OpenTelemetry configures OpenTelemetry telemetry integration. When enabled, the controller injects OTLP environment variables into agent Pods so that OpenCode's built-in OTel support is activated automatically. |

## spec.observability.openTelemetry

OpenTelemetry configures OpenTelemetry telemetry integration. When enabled, the controller injects OTLP environment variables into agent Pods so that OpenCode's built-in OTel support is activated automatically.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enableLLMTraces` | `boolean` | no | — | — | EnableLLMTraces injects experimental.openTelemetry into OpenCode config to enable LLM call traces with GenAI semantic conventions. When true, every LLM call produces spans with model, token counts, and latency that nest within the application-level turn spans (Layer 3). Requires endpoint to be set (Layer 1 must be active for Layer 2 to work). |
| `enabled` | `boolean` | yes | — | — | Enabled determines whether OpenTelemetry telemetry is produced. When true, the controller injects OTEL_EXPORTER_OTLP_ENDPOINT and related environment variables into agent Pod specs. |
| `endpoint` | `string` | yes | — | — | Endpoint is the OTLP/HTTP endpoint for the user's OpenTelemetry Collector. This is the user's existing observability infrastructure — kubeadp does NOT deploy or manage Collectors. Required when enabled is true. |
| `headers` | map[string]`object` | no | — | — | Headers specifies optional headers for collector authentication (e.g., SaaS API keys). Values can be inline or resolved from a Secret via valueFrom.secretKeyRef to avoid leaking API keys in the KubeadpConfig. |
| `recordContent` | `boolean` | no | — | — | RecordContent determines whether to record full prompt/response content on LLM spans. Default false; set true only in trusted environments. When true, the controller injects OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true per OTel GenAI spec. This may expose sensitive data (API keys, PII, proprietary code). |
| `resourceAttributes` | map[string]`string` | no | — | — | ResourceAttributes specifies additional resource attributes to add to all spans. The controller also automatically injects standard attributes: kubeadp.job.name, kubeadp.job.namespace, kubeadp.agent.name, k8s.namespace.name, k8s.pod.name. |

## spec.proxy

Proxy configures cluster-wide HTTP/HTTPS proxy settings for all generated Pods. Agent-level proxy settings take precedence over cluster-level settings. If not specified, no proxy environment variables are injected.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `httpProxy` | `string` | no | — | — | HttpProxy is the URL of the HTTP proxy server. Sets HTTP_PROXY and http_proxy environment variables. |
| `httpsProxy` | `string` | no | — | — | HttpsProxy is the URL of the HTTPS proxy server. Sets HTTPS_PROXY and https_proxy environment variables. |
| `noProxy` | `string` | no | — | — | NoProxy is a comma-separated list of hosts that should bypass the proxy. Sets NO_PROXY and no_proxy environment variables. ".svc" and ".cluster.local" are always appended automatically. |

## spec.systemImage

SystemImage configures the kubeadp system image used for internal components such as the context-init and plugin-init containers. If not specified, uses the built-in default image with IfNotPresent policy.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `image` | `string` | no | — | — | Image specifies the system image to use for internal kubeadp components. If not specified, defaults to the built-in DefaultOperatorImage. |
| `imagePullPolicy` | `string` | no | — | `Always`, `Never`, `IfNotPresent` | ImagePullPolicy specifies the image pull policy for the system image. Defaults to IfNotPresent if not specified. |

## spec.workerDefaults

WorkerDefaults provides cluster-wide default settings for kubeadp-agent workers. Merged into Agent/Template worker settings as the base layer.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.workerDefaults.a2a](#specworkerdefaultsa2a) | no | — | — | A2A defines Agent-to-Agent protocol configuration. |
| `defaultEffort` | `string` | no | — | — | DefaultEffort specifies default reasoning effort. |
| `gcMaxAgeDays` | `integer` | no | — | min 1 | GCMaxAgeDays specifies maximum age in days before completed jobs are garbage collected. |
| `hindsight` | [spec.workerDefaults.hindsight](#specworkerdefaultshindsight) | no | — | — | Hindsight defines Hindsight memory configuration. |
| `launchTimeoutSecs` | `integer` | no | — | min 1 | LaunchTimeoutSecs specifies timeout in seconds for agent process launch. |
| `maxRuntime` | `string` | no | — | — | MaxRuntime specifies maximum execution duration string for jobs (e.g. "2h", "30m"). |
| `proxy` | [spec.workerDefaults.proxy](#specworkerdefaultsproxy) | no | — | — | Proxy defines HTTP/HTTPS/NO_PROXY settings. |
| `shutdownGraceSecs` | `integer` | no | — | min 1 | ShutdownGraceSecs specifies graceful shutdown period in seconds for job processes. |
| `stallMinutes` | `integer` | no | — | min 1 | StallMinutes specifies inactivity timeout in minutes before a job is flagged stalled. |
| `stallPolicy` | [spec.workerDefaults.stallPolicy](#specworkerdefaultsstallpolicy) | no | — | — | StallPolicy configures the operator's stalled-job retry-with-backoff-then-abort behaviour for Jobs managed by this Agent/AgentTemplate (or, at the cluster level via KubeadpConfig.spec.workerDefaults.stallPolicy, for all Jobs). Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (stallPolicy) &gt; KubeadpConfig workerDefaults.stallPolicy &gt; defaults. Only the fields set here override the level below; a nil StallPolicy inherits entirely from the level below. |

## spec.workerDefaults.a2a

A2A defines Agent-to-Agent protocol configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `ackSecs` | `integer` | no | — | min 0 | AckSecs specifies escalation ladder ack window in seconds. |
| `echo` | `boolean` | no | — | — | Echo specifies user-visible A2A echo in transcripts. |
| `enabled` | `boolean` | no | — | — | Enabled enables or disables A2A messaging. |
| `forceSecs` | `integer` | no | — | min 0 | ForceSecs specifies escalation ladder force timeout (0 = never kill). |
| `inboxTtlSecs` | `integer` | no | — | min 10 | InboxTTLDurationSecs specifies inbox message TTL in seconds (min 10). |
| `interruptMinSecs` | `integer` | no | — | min 0 | InterruptMinSecs specifies minimum seconds between interrupt steps on one job. |
| `liveIdleSecs` | `integer` | no | — | min 0 | LiveIdleSecs specifies idle seconds before live channel close (0 or &gt;= 10). |
| `liveStdin` | `boolean` | no | — | — | LiveStdin specifies whether live stdin transport is enabled for idle turn channel. |
| `mcpEnabled` | `boolean` | no | — | — | MCPEnabled specifies whether agent A2A MCP tools are enabled. |

## spec.workerDefaults.hindsight

Hindsight defines Hindsight memory configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `apiKeySecretRef` | [spec.workerDefaults.hindsight.apiKeySecretRef](#specworkerdefaultshindsightapikeysecretref) | no | — | — | APIKeySecretRef references a Secret containing the Hindsight API key. Injected as AGENT_RUN_HINDSIGHT_API_KEY environment variable. Inline secrets are rejected. |
| `autoRecall` | `boolean` | no | — | — | AutoRecall specifies whether Hindsight context should automatically be recalled. |
| `autoRetain` | `boolean` | no | — | — | AutoRetain specifies whether Hindsight memory should automatically retain learnings. |
| `enabled` | `boolean` | no | — | — | Enabled enables or disables Hindsight memory. |
| `profile` | `string` | no | — | — | Profile specifies the Hindsight profile name. |
| `tag` | `string` | no | — | — | Tag specifies the project tag. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |
| `url` | `string` | no | — | — | URL specifies the remote Hindsight API base URL. |

## spec.workerDefaults.hindsight.apiKeySecretRef

APIKeySecretRef references a Secret containing the Hindsight API key. Injected as AGENT_RUN_HINDSIGHT_API_KEY environment variable. Inline secrets are rejected.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.workerDefaults.proxy

Proxy defines HTTP/HTTPS/NO_PROXY settings.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `http` | [spec.workerDefaults.proxy.http](#specworkerdefaultsproxyhttp) | no | — | — | HTTP proxy URL. |
| `https` | [spec.workerDefaults.proxy.https](#specworkerdefaultsproxyhttps) | no | — | — | HTTPS proxy URL. |
| `noProxy` | [spec.workerDefaults.proxy.noProxy](#specworkerdefaultsproxynoproxy) | no | — | — | NoProxy specifies comma-separated hosts to bypass proxy. |

## spec.workerDefaults.proxy.http

HTTP proxy URL.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.workerDefaults.proxy.http.secretKeyRef](#specworkerdefaultsproxyhttpsecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.workerDefaults.proxy.http.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.workerDefaults.proxy.https

HTTPS proxy URL.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.workerDefaults.proxy.https.secretKeyRef](#specworkerdefaultsproxyhttpssecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.workerDefaults.proxy.https.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.workerDefaults.proxy.noProxy

NoProxy specifies comma-separated hosts to bypass proxy.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.workerDefaults.proxy.noProxy.secretKeyRef](#specworkerdefaultsproxynoproxysecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.workerDefaults.proxy.noProxy.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.workerDefaults.stallPolicy

StallPolicy configures the operator's stalled-job retry-with-backoff-then-abort behaviour for Jobs managed by this Agent/AgentTemplate (or, at the cluster level via KubeadpConfig.spec.workerDefaults.stallPolicy, for all Jobs). Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (stallPolicy) &gt; KubeadpConfig workerDefaults.stallPolicy &gt; defaults. Only the fields set here override the level below; a nil StallPolicy inherits entirely from the level below.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `backoff` | `string` | no | — | — | Backoff is the initial delay between detecting a stall and acting on it (stopping the run and retrying). Each further stall doubles the delay up to BackoffMax. Defaults to 1m. |
| `backoffMax` | `string` | no | — | — | BackoffMax caps the backoff delay between stall actions. Defaults to 10m. |
| `enabled` | `boolean` | no | — | — | Enabled toggles automated stall recovery. Defaults to true. When false the controller only flags the stall (WorkerSyncStale condition + Warning event) and never touches the worker job. |
| `maxRetries` | `integer` | no | — | min 0; max 10 | MaxRetries is how many times a stalled job is retried before it is aborted (Failed, reason JobStalled). Defaults to 2. |
| `threshold` | `string` | no | — | — | Threshold is how long a job must be idle (with no busy child process) before it is considered stalled. Defaults to 20m. |

