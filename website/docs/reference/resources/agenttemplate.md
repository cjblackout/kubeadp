# AgentTemplate

AgentTemplate is a type of Agent: an engine, a role and the settings that belong to them. An Agent is an instance of it and sets only what is its own.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `agt`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: opencode-worker
spec:
  engine: opencode
  hosts: [jobs]
  maxConcurrentJobs: 3
  credentials:
    - name: model-key
      env: MODEL_API_KEY
      secretRef:
        name: model-creds
        key: api-key
```

See also: [Templates and defaults](../../operator-guide/templates-and-defaults.md)

## Spec


Spec defines the template configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `caBundle` | [spec.caBundle](#speccabundle) | no | — | — | CABundle configures custom CA certificates for TLS verification. |
| `compaction` | [spec.compaction](#speccompaction) | no | — | — | Compaction provides default compaction settings for Agents using this template. An Agent's own compaction settings win per field. |
| `config` | object | no | — | — | Config provides OpenCode configuration as an inline object. Mutually exclusive with configRef. |
| `configRef` | [spec.configRef](#specconfigref) | no | — | — | ConfigRef references an external source for the OpenCode configuration JSON. The controller reads the referenced resource and uses its content the same way as inline config. Mutually exclusive with config. |
| `credentials` | array of [spec.credentials](#speccredentials) | no | — | — | Credentials defines secrets that should be available to the agent. |
| `engine` | `string` | no | — | — | Engine is the engine of every Agent of this template. An Agent that names another one is refused. Without it the template is for the default engine. |
| `engineTerms` | [spec.engineTerms](#specengineterms) | no | — | — | EngineTerms is the default data-sharing choice for Agents of this template. The Agent's own engineTerms wins. |
| `extraPorts` | array of [spec.extraPorts](#specextraports) | no | — | — | ExtraPorts defines additional ports to expose on the Agent's Service and Deployment. |
| `hosts` | array of `string` | no | — | max items 2 | Hosts is the default host set for Agents using this template. An Agent's own spec.hosts overrides this default. |
| `imagePullSecrets` | array of [LocalObjectReference](https://kubernetes.io/docs/reference/kubernetes-api/common/v1/#localobjectreference-v1-core) | no | — | — | ImagePullSecrets is a list of references to secrets for pulling container images from private registries. |
| `kubeadpImage` | `string` | no | — | — | KubeadpImage specifies the kubeadp-agent image. This image contains the kubeadp-agent and kubeadp-cli binaries and the bundled CLI engines; it runs the worker or orchestrator directly as the main container. If not specified, defaults to the kubeadp-agent image pinned by the operator release. |
| `maxConcurrentJobs` | `integer` | no | — | min 0 | MaxConcurrentJobs provides a default concurrency limit for Agents derived from this template. Agents can override this value in their own spec. nil or 0 means unlimited. |
| `orchestrator` | [spec.orchestrator](#specorchestrator) | no | — | — | Orchestrator is the deprecated alias of Sessions. Read only when Sessions is unset so upgraded templates keep their settings. Cannot be set together with Sessions. |
| `persistence` | [spec.persistence](#specpersistence) | no | — | — | Persistence provides default persistent storage settings for Agents using this template. An Agent's own persistence settings win when set. |
| `plugins` | array of [spec.plugins](#specplugins) | no | — | — | Plugins declares OpenCode plugins to load for Agents derived from this template. The controller merges these into the OpenCode configuration's plugin array. |
| `podSpec` | [spec.podSpec](#specpodspec) | no | — | — | PodSpec defines advanced Pod configuration for agent pods. |
| `projectRef` | [spec.projectRef](#specprojectref) | no | — | — | ProjectRef reserves the template for the Agents of one Project of the namespace. |
| `proxy` | [spec.proxy](#specproxy) | no | — | — | Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods. |
| `quota` | [spec.quota](#specquota) | no | — | — | Quota provides default rate limiting for Agents derived from this template. Agents can override this value in their own spec. |
| `sessions` | [spec.sessions](#specsessions) | no | — | — | Sessions holds default session hosting settings, applied when the Agent hosts sessions. |
| `teamRef` | [spec.teamRef](#specteamref) | no | — | — | TeamRef reserves the template for the Agents of one Team of the namespace. A template without teamRef and projectRef is for every Agent of the namespace. |
| `updatePolicy` | [spec.updatePolicy](#specupdatepolicy) | no | — | — | UpdatePolicy controls when the controller applies pending pod-template updates to the Deployment of Agents derived from this template. Agents can override this value in their own spec. |
| `worker` | [spec.worker](#specworker) | no | — | — | Worker configures default worker daemon settings for Agents using this template. |
| `workspaceDir` | `string` | no | — | min length 1 | WorkspaceDir specifies the working directory inside the agent container. This is where projects and context files are placed. |

## spec.caBundle

CABundle configures custom CA certificates for TLS verification.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMapRef` | [spec.caBundle.configMapRef](#speccabundleconfigmapref) | no | — | — | ConfigMapRef references a ConfigMap containing PEM-encoded CA certificates. Compatible with cert-manager trust-manager Bundle resources. |
| `secretRef` | [spec.caBundle.secretRef](#speccabundlesecretref) | no | — | — | SecretRef references a Secret containing PEM-encoded CA certificates. |

## spec.caBundle.configMapRef

ConfigMapRef references a ConfigMap containing PEM-encoded CA certificates. Compatible with cert-manager trust-manager Bundle resources.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key containing the PEM-encoded CA bundle. Defaults to "ca-bundle.crt" for ConfigMapRef, "ca.crt" for SecretRef. |
| `name` | `string` | yes | — | — | Name of the ConfigMap or Secret. |

## spec.caBundle.secretRef

SecretRef references a Secret containing PEM-encoded CA certificates.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key containing the PEM-encoded CA bundle. Defaults to "ca-bundle.crt" for ConfigMapRef, "ca.crt" for SecretRef. |
| `name` | `string` | yes | — | — | Name of the ConfigMap or Secret. |

## spec.compaction

Compaction provides default compaction settings for Agents using this template. An Agent's own compaction settings win per field.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `auto` | `boolean` | no | — | — | Auto enables automatic compaction of the conversation before the context is full. Built-in default: true. |
| `beforeRetry` | `boolean` | no | — | — | BeforeRetry compacts the conversation before a Job of the Agent is continued with a retry. An unset value is inherited; the built-in default is true. |
| `instructions` | `string` | no | — | max length 4096 | Instructions is free text that describes what the compaction summary must keep. Maximum 4096. |
| `keepTokens` | `integer` | no | — | min 0 | KeepTokens is the size in tokens of the newest part of the conversation that stays word for word after a compaction. Minimum 0; when both are set it must be smaller than thresholdTokens. |
| `model` | `string` | no | — | max length 256 | Model is the model that writes the compaction summary. Maximum 256. |
| `thresholdTokens` | `integer` | no | — | min 1000 | ThresholdTokens is the context size in tokens at which automatic compaction happens. Minimum 1000. |

## spec.configRef

ConfigRef references an external source for the OpenCode configuration JSON. The controller reads the referenced resource and uses its content the same way as inline config. Mutually exclusive with config.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMapRef` | [spec.configRef.configMapRef](#specconfigrefconfigmapref) | no | — | — | ConfigMapRef references a ConfigMap containing the OpenCode configuration JSON. If key is omitted, defaults to "opencode.json". |
| `secretRef` | [spec.configRef.secretRef](#specconfigrefsecretref) | no | — | — | SecretRef references a Secret containing the OpenCode configuration JSON. If key is omitted, defaults to "opencode.json". Useful when the config contains sensitive values (e.g., API keys) that should not appear in a ConfigMap. |

## spec.configRef.configMapRef

ConfigMapRef references a ConfigMap containing the OpenCode configuration JSON. If key is omitted, defaults to "opencode.json".

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key in the ConfigMap containing the OpenCode config JSON. Defaults to "opencode.json". |
| `name` | `string` | yes | — | — | Name of the ConfigMap in the same namespace. |

## spec.configRef.secretRef

SecretRef references a Secret containing the OpenCode configuration JSON. If key is omitted, defaults to "opencode.json". Useful when the config contains sensitive values (e.g., API keys) that should not appear in a ConfigMap.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key in the Secret containing the OpenCode config JSON. Defaults to "opencode.json". |
| `name` | `string` | yes | — | — | Name of the Secret in the same namespace. |

## spec.credentials[]

Credential represents a secret that should be available to the agent. Each credential references a Kubernetes Secret and specifies how to expose it. Mounting behavior depends on whether SecretRef.Key is specified: 1. No Key specified + No MountPath: entire Secret as environment variables 2. No Key specified + MountPath: entire Secret as directory (each key becomes a file) 3. Key specified + Env: single key as environment variable 4. Key specified + MountPath: single key as file.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | `string` | no | — | — | Env specifies the environment variable name to expose the secret value. Only applicable when SecretRef.Key is specified. If specified, the secret key's value is set as this environment variable. |
| `fileMode` | `integer` | no | — | — | FileMode specifies the permission mode for mounted files. Only applicable when MountPath is specified. Defaults to 0600 (read/write for owner only) for security. Use 0400 for read-only files like SSH keys. |
| `mountPath` | `string` | no | — | — | MountPath specifies where to mount the secret. - If SecretRef.Key is specified: mounts the single key's value as a file at this path. |
| `name` | `string` | yes | — | — | Name is a descriptive name for this credential (for documentation purposes). |
| `secretRef` | [spec.credentials.secretRef](#speccredentialssecretref) | yes | — | — | SecretRef references the Kubernetes Secret containing the credential. |

## spec.credentials.secretRef

SecretRef references the Kubernetes Secret containing the credential.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key of the Secret to select. If not specified, the entire Secret is used: - With MountPath: mounted as a directory (each key becomes a file) - Without MountPath: all keys become environment variables When Key is omitted, the Env field on the Credential is ignored. |
| `name` | `string` | yes | — | — | Name of the Secret. |

## spec.engineTerms

EngineTerms is the default data-sharing choice for Agents of this template. The Agent's own engineTerms wins.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `dataSharing` | `boolean` | no | `false` | — | DataSharing controls whether the engine may share usage data or telemetry with the provider where the engine offers a supported setting. Defaults to false. |

## spec.extraPorts[]

ExtraPort defines an additional port to expose on the Agent's Service and Deployment. This enables access to services running inside the agent container, such as web applications started via Docker-in-Docker, VS Code server, or database ports.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1; max length 15 | Name is the name of this port within the Service. Must be unique among all ports (including the main OpenCode server port). |
| `port` | `integer` | yes | — | min 1; max 65535 | Port is the port number to expose on both the container and the Service. |
| `protocol` | `string` | no | `TCP` | `TCP`, `UDP` | Protocol defaults to TCP. |

## spec.orchestrator

Orchestrator is the deprecated alias of Sessions. Read only when Sessions is unset so upgraded templates keep their settings. Cannot be set together with Sessions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.orchestrator.a2a](#specorchestratora2a) | no | — | — | A2A configures the agent-to-agent surface and the orchestrator listen port. |
| `instructions` | [spec.orchestrator.instructions](#specorchestratorinstructions) | no | — | — | Instructions mounts the global and per-session instruction files. |
| `preview` | [spec.orchestrator.preview](#specorchestratorpreview) | no | — | — | Preview exposes a port range on the Service &lt;agent&gt;-preview. |
| `supervisor` | [spec.orchestrator.supervisor](#specorchestratorsupervisor) | no | — | — | Supervisor holds the global supervisor options. |

## spec.orchestrator.a2a

A2A configures the agent-to-agent surface and the orchestrator listen port.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | `true` | — | Enabled exposes the A2A surface (default true). |
| `labels` | map[string]`string` | no | — | — | Labels are added to the Agent Service (peer discovery, for example a2a.example.com/agent: "true"). |
| `port` | `integer` | no | `8002` | min 1; max 65535 | Port is the listen port of the orchestrator API and A2A surface (default 8002). Exported as AGENT_ORCHESTRATE_LISTEN=0.0.0.0:&lt;port&gt; and exposed on the Agent Service. |

## spec.orchestrator.instructions

Instructions mounts the global and per-session instruction files.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `global` | [spec.orchestrator.instructions.global](#specorchestratorinstructionsglobal) | no | — | — | Global selects the key mounted as global.md. |

## spec.orchestrator.instructions.global

Global selects the key mounted as global.md.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.orchestrator.preview

Preview exposes a port range on the Service &lt;agent&gt;-preview.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `portEnd` | `integer` | yes | — | min 1; max 65535 | PortEnd is the last port of the range (inclusive). |
| `portStart` | `integer` | yes | — | min 1; max 65535 | PortStart is the first port of the range. |

## spec.orchestrator.supervisor

Supervisor holds the global supervisor options.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `claudeSessionArgs` | `string` | no | — | max length 1024 | ClaudeSessionArgs are extra arguments appended to every session invocation (CLAUDE_SESSION_ARGS). |
| `defaultSandbox` | `boolean` | no | — | — | DefaultSandbox is the sandbox setting of generated sessions. |
| `heartbeatIntervalSecs` | `integer` | no | — | min 1 | HeartbeatIntervalSecs is the heartbeat write interval. |
| `shutdownGraceSecs` | `integer` | no | — | min 1 | ShutdownGraceSecs is the grace before SIGKILL on supervisor shutdown. |
| `staleHeartbeatSecs` | `integer` | no | — | min 1 | StaleHeartbeatSecs is the heartbeat age after which the status probe reports stale. |

## spec.persistence

Persistence provides default persistent storage settings for Agents using this template. An Agent's own persistence settings win when set.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `deletionPolicy` | `string` | no | — | `Delete`, `Retain` | DeletionPolicy controls what happens to the Agent's persistent volumes when the Agent is deleted. Defaults to "Delete". Deprecated: use Sessions.DeletionPolicy and Workspace.DeletionPolicy instead. Still used as the fallback for any volume that does not set its own DeletionPolicy. |
| `sessions` | [spec.persistence.sessions](#specpersistencesessions) | no | — | — | Sessions configures the PVC for OpenCode/worker session data (state, SQLite DB). |
| `workspace` | [spec.persistence.workspace](#specpersistenceworkspace) | no | — | — | Workspace configures the PVC for the workspace directory. |

## spec.persistence.sessions

Sessions configures the PVC for OpenCode/worker session data (state, SQLite DB).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `deletionPolicy` | `string` | no | — | `Delete`, `Retain` | DeletionPolicy controls what happens to this volume's PVC when the Agent is deleted. Falls back to PersistenceConfig.DeletionPolicy, then "Delete". |
| `size` | `string` | no | — | — | Size of the PVC. If not specified, defaults to 1Gi for sessions and 10Gi for workspace. Must be a valid resource quantity (e.g. "1Gi", "512Mi") or empty; an invalid value would otherwise fail the reconcile loop that builds the PVC. |
| `storageClassName` | `string` | no | — | — | StorageClassName for the PVC. If empty, uses cluster default StorageClass. |

## spec.persistence.workspace

Workspace configures the PVC for the workspace directory.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `deletionPolicy` | `string` | no | — | `Delete`, `Retain` | DeletionPolicy controls what happens to this volume's PVC when the Agent is deleted. Falls back to PersistenceConfig.DeletionPolicy, then "Delete". |
| `size` | `string` | no | — | — | Size of the PVC. If not specified, defaults to 1Gi for sessions and 10Gi for workspace. Must be a valid resource quantity (e.g. "1Gi", "512Mi") or empty; an invalid value would otherwise fail the reconcile loop that builds the PVC. |
| `storageClassName` | `string` | no | — | — | StorageClassName for the PVC. If empty, uses cluster default StorageClass. |

## spec.plugins[]

PluginSpec defines an OpenCode plugin to install from the npm registry. OpenCode plugins are async TypeScript functions that extend Agent capabilities. OpenCode supports two plugin targets: - server: backend hooks (tools, auth, events, message interception) — runs in `opencode serve` - tui: terminal UI extensions (commands, themes, UI slots) — runs during interactive sessions The controller creates a plugin-init container that runs `npm install` to download the plugin and all its dependencies into a shared /plugins volume. OpenCode loads plugins from file:///plugins/node_modules/\{package\} — the executor container does not need npm installed.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1 | Name is the npm package specifier of the plugin. Supports standard npm specifier formats: "cc-safety-net" — latest version "cc-safety-net@0.8.2" — specific version "@aexol/opencode-tui" — scoped package "@aexol/opencode-tui@^1.0.0" — version range. |
| `options` | object | no | — | — | Options is an arbitrary JSON object passed to the plugin function as the second argument (PluginOptions). Each plugin defines its own options schema. |
| `target` | `string` | no | `server` | `server`, `tui` | Target specifies which OpenCode plugin runtime to load this plugin into. - "server" (default): loaded by `opencode serve`, provides backend hooks - "tui": loaded during interactive terminal sessions, provides UI extensions. |

## spec.podSpec

PodSpec defines advanced Pod configuration for agent pods.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `annotations` | map[string]`string` | no | — | — | Annotations defines additional annotations to add to the agent pod template. These annotations are applied to the Pod template (and, for Agents, the Deployment's pod template) alongside controller-managed annotations. Unlike labels, annotations are not used for selection, but they ARE included in the Deployment's pod template spec, so changing them triggers a new ReplicaSet and rolling update. This makes them suitable for: - Hashing ConfigMap/Secret contents to force rollouts when mounted configuration changes (e.g., checksum/config: &lt;sha256&gt;) - Integrating with tooling that reads pod annotations (e.g., vault-agent injection, Istio, Datadog) - Arbitrary non-identifying metadata Example — roll pods when a mounted ConfigMap changes: annotations: checksum/config: &lt;sha256-of-configmap-data&gt;. |
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables injected into ALL containers in the agent pod — every init container and the executor container. These are appended after controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) when necessary. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. For per-container-type targeting, use podSpec.systemContainers instead. Example — inject a corporate registry URL into all containers: extraEnv: - name: CORPORATE_REGISTRY value: registry.corp.example.com - name: MY_API_KEY valueFrom: secretKeyRef: name: api-keys key: my-api-key. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for the executor (worker) container. Each mount must reference a volume defined in ExtraVolumes by name. Mounts are applied to the main executor container only (not init containers). To mount volumes into init containers, use podSpec.systemContainers.*.extraVolumeMounts. Example — mount shared skills into the OpenCode skills directory: extraVolumeMounts: - name: shared-skills mountPath: /workspace/.opencode/skills readOnly: true. |
| `extraVolumes` | array of [Volume](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume/) | no | — | — | ExtraVolumes defines additional volumes to add to the agent pod. These volumes are appended to the pod's volume list alongside the controller-managed volumes (tools, workspace, etc.). Use this to mount ConfigMaps, Secrets, PVCs, NFS shares, or any other Kubernetes volume types into agent pods. Combined with ExtraVolumeMounts, this enables scenarios like: - Mounting shared skills from a PVC or NFS share - Providing configuration files from ConfigMaps - Attaching external storage for large datasets Example — mount shared skills from NFS: extraVolumes: - name: shared-skills nfs: server: nfs.example.com path: /exports/skills. |
| `labels` | map[string]`string` | no | — | — | Labels defines additional labels to add to the agent pod. These labels are applied to the Pod template and enable integration with: - NetworkPolicy podSelector for network isolation - Service selector for service discovery - PodMonitor/ServiceMonitor for Prometheus monitoring - Any other label-based pod selection. |
| `lifecycle` | [Lifecycle](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/lifecycle/) | no | — | — | Lifecycle describes actions that the management system should take in response to container lifecycle events. This is applied to the executor (worker) container. Common use case: start a sidecar process (e.g., code-server, language server) alongside the main OpenCode process using a postStart hook. Note: postStart runs in parallel with the container's entrypoint (not sequentially). If the postStart handler fails, the container is killed and restarted. The handler should complete quickly — use background processes (&) for long-running services. Example — start code-server alongside OpenCode: lifecycle: postStart: exec: command: ["/usr/local/bin/start-code-server.sh"] See: https://kubernetes.io/docs/concepts/containers/container-lifecycle-hooks/. |
| `podSecurityContext` | [PodSecurityContext](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/pod-security-context/) | no | — | — | PodSecurityContext defines pod-level security attributes and common container settings. Applied to the Pod spec directly (affects all containers). |
| `resources` | [spec.podSpec.resources](#specpodspecresources) | no | — | — | Resources specifies the compute resources (CPU, memory) for the agent container. This applies to the Agent's Deployment. If not specified, uses the cluster's default resource limits. |
| `runtimeClassName` | `string` | no | — | — | RuntimeClassName specifies the RuntimeClass to use for agent pods. RuntimeClass provides a way to select container runtime configurations such as gVisor (runsc) or Kata Containers for enhanced isolation. This is useful when running untrusted AI agent code that may generate and execute arbitrary commands. Using gVisor or Kata provides an additional layer of security beyond standard container isolation. The RuntimeClass must exist in the cluster before use. Common values: "gvisor", "kata", "runc" (default if not specified) |
| `scheduling` | [spec.podSpec.scheduling](#specpodspecscheduling) | no | — | — | Scheduling defines pod scheduling configuration for agent pods. This includes node selection, tolerations, and affinity rules. |
| `securityContext` | [SecurityContext](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/security-context/) | no | — | — | SecurityContext defines the security options for the agent container. This is applied to the worker container (and init containers where applicable). If not specified, a restricted default is applied: - allowPrivilegeEscalation: false - capabilities: drop ALL - seccompProfile: RuntimeDefault Enterprise users can further tighten this with: - runAsNonRoot: true - readOnlyRootFilesystem: true (requires emptyDir volumes for writable paths) |
| `systemContainers` | [spec.podSpec.systemContainers](#specpodspecsystemcontainers) | no | — | — | SystemContainers configures per-container-type overrides for kubeadp-managed system containers (init containers and repo-sync sidecar). Use this for fine-grained control when you need different env vars or volume mounts on specific container types rather than all containers. This is particularly useful for OpenShift SCC environments where the repo-sync containers need HOME=/tmp set explicitly: systemContainers: repoSync: extraEnv: - name: HOME value: /tmp. |

## spec.podSpec.resources

Resources specifies the compute resources (CPU, memory) for the agent container. This applies to the Agent's Deployment. If not specified, uses the cluster's default resource limits.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `claims` | array of [ResourceClaim](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/resource-claim/) | no | — | — | Claims lists the names of resources, defined in spec.resourceClaims, that are used by this container. This field depends on the DynamicResourceAllocation feature gate. This field is immutable. It can only be set for containers. |
| `limits` | object | no | — | — | Limits describes the maximum amount of compute resources allowed. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/. |
| `requests` | object | no | — | — | Requests describes the minimum amount of compute resources required. If Requests is omitted for a container, it defaults to Limits if that is explicitly specified, otherwise to an implementation-defined value. Requests cannot exceed Limits. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/. |

## spec.podSpec.scheduling

Scheduling defines pod scheduling configuration for agent pods. This includes node selection, tolerations, and affinity rules.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `affinity` | [Affinity](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/affinity/) | no | — | — | Affinity specifies affinity and anti-affinity rules for pods. This enables advanced scheduling based on node attributes, pod co-location, or pod anti-affinity for high availability. |
| `nodeSelector` | map[string]`string` | no | — | — | NodeSelector specifies a selector for scheduling pods to specific nodes. The pod will only be scheduled to nodes that have all the specified labels. |
| `tolerations` | array of [Toleration](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/toleration/) | no | — | — | Tolerations allows pods to be scheduled on nodes with matching taints. |

## spec.podSpec.systemContainers

SystemContainers configures per-container-type overrides for kubeadp-managed system containers (init containers and repo-sync sidecar). Use this for fine-grained control when you need different env vars or volume mounts on specific container types rather than all containers. This is particularly useful for OpenShift SCC environments where the repo-sync containers need HOME=/tmp set explicitly: systemContainers: repoSync: extraEnv: - name: HOME value: /tmp.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `contextInit` | [spec.podSpec.systemContainers.contextInit](#specpodspecsystemcontainerscontextinit) | no | — | — | ContextInit configures overrides for the context-init init container. This container copies ConfigMap content into the writable workspace directory. |
| `pluginInit` | [spec.podSpec.systemContainers.pluginInit](#specpodspecsystemcontainersplugininit) | no | — | — | PluginInit configures overrides for the plugin-init init container. This container installs OpenCode plugins via npm into the shared /plugins volume. |
| `repoSync` | [spec.podSpec.systemContainers.repoSync](#specpodspecsystemcontainersreposync) | no | — | — | RepoSync configures overrides applied to the repo-sync sidecar and its init container (kubeadp-agent repo-sync), which sync the Git contexts of an Agent. |

## spec.podSpec.systemContainers.contextInit

ContextInit configures overrides for the context-init init container. This container copies ConfigMap content into the writable workspace directory.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.podSpec.systemContainers.pluginInit

PluginInit configures overrides for the plugin-init init container. This container installs OpenCode plugins via npm into the shared /plugins volume.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.podSpec.systemContainers.repoSync

RepoSync configures overrides applied to the repo-sync sidecar and its init container (kubeadp-agent repo-sync), which sync the Git contexts of an Agent.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables for this container. These are appended after the controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) if needed. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. Example — fix HOME for OpenShift SCC compatibility: extraEnv: - name: HOME value: /tmp Example — inject a secret value: extraEnv: - name: GIT_TOKEN valueFrom: secretKeyRef: name: my-git-secret key: token. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for this container. Referenced volumes must be declared in podSpec.extraVolumes. Example — mount a corporate CA bundle into repo-sync: extraVolumeMounts: - name: corp-ca mountPath: /etc/ssl/corp readOnly: true. |

## spec.projectRef

ProjectRef reserves the template for the Agents of one Project of the namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Project. |

## spec.proxy

Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `httpProxy` | `string` | no | — | — | HttpProxy is the URL of the HTTP proxy server. Sets HTTP_PROXY and http_proxy environment variables. |
| `httpsProxy` | `string` | no | — | — | HttpsProxy is the URL of the HTTPS proxy server. Sets HTTPS_PROXY and https_proxy environment variables. |
| `noProxy` | `string` | no | — | — | NoProxy is a comma-separated list of hosts that should bypass the proxy. Sets NO_PROXY and no_proxy environment variables. ".svc" and ".cluster.local" are always appended automatically. |

## spec.quota

Quota provides default rate limiting for Agents derived from this template. Agents can override this value in their own spec.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `maxJobStarts` | `integer` | no | — | min 1 | MaxJobStarts is the maximum number of Job starts allowed within the window. It is optional so that an Agent can configure only the provider quota; the start-rate window is enabled only when both MaxJobStarts and WindowSeconds are set. |
| `provider` | [spec.quota.provider](#specquotaprovider) | no | — | — | Provider configures provider-backed quota enforcement for this Agent. When set, the worker's normalised provider snapshot is consulted before Jobs are started and sessions are applied. This is separate from the start-rate limit above: the provider quota is a spending quota, enforced by the operator according to provider.enforcement. |
| `windowSeconds` | `integer` | no | — | min 60; max 86400 | WindowSeconds defines the sliding window duration in seconds. For example, 3600 (1 hour) means "max N jobs per hour". Like MaxJobStarts it is optional; the start-rate window is enabled only when both fields are set. |

## spec.quota.provider

Provider configures provider-backed quota enforcement for this Agent. When set, the worker's normalised provider snapshot is consulted before Jobs are started and sessions are applied. This is separate from the start-rate limit above: the provider quota is a spending quota, enforced by the operator according to provider.enforcement.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `accountKey` | `string` | no | — | max length 512 | AccountKey identifies the provider account (e.g. an API key name or project id) in the refresh request. When empty, the worker uses its default account. |
| `budgets` | [spec.quota.provider.budgets](#specquotaproviderbudgets) | no | — | — | Budgets is the optional ledger budget configuration. Budgets describe the spending limits the provider would enforce; they are informational for the operator's calculation but are reflected in the snapshot. |
| `enforcement` | `string` | no | `Warn` | `Off`, `Audit`, `Warn`, `Strict` | Enforcement is how the operator treats a would-deny decision. Defaults to "Warn". |
| `minRefreshInterval` | `string` | no | `60s` | — | MinRefreshInterval is the minimum interval between automatic refresh probes per account. Defaults to 60s. A refresh is only issued when more than this much time has passed since the last one. |
| `staleAfter` | `string` | no | `6h` | — | StaleAfter is how old a snapshot may be before it is considered stale. Defaults to 6h. |
| `windows` | [spec.quota.provider.windows](#specquotaproviderwindows) | no | — | — | Windows configures per-window thresholds used by the operator's calculation. |

## spec.quota.provider.budgets

Budgets is the optional ledger budget configuration. Budgets describe the spending limits the provider would enforce; they are informational for the operator's calculation but are reflected in the snapshot.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `costUSD` | `string` | no | — | — | CostUSD is the optional total cost budget in US dollars. It is informational only and is not enforced; use the per-window costUSD (fiveHour/weekly) for an actual cost cap, which the worker enforces. |
| `fiveHour` | [spec.quota.provider.budgets.fiveHour](#specquotaproviderbudgetsfivehour) | no | — | — | FiveHour is the token budget for the five-hour window. |
| `weekly` | [spec.quota.provider.budgets.weekly](#specquotaproviderbudgetsweekly) | no | — | — | Weekly is the token budget for the weekly window. |

## spec.quota.provider.budgets.fiveHour

FiveHour is the token budget for the five-hour window.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `costUSD` | `string` | no | — | — | CostUSD is the cost budget in US dollars. |
| `tokens` | `integer` | no | — | min 0 | Tokens is the token budget for the window. |

## spec.quota.provider.budgets.weekly

Weekly is the token budget for the weekly window.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `costUSD` | `string` | no | — | — | CostUSD is the cost budget in US dollars. |
| `tokens` | `integer` | no | — | min 0 | Tokens is the token budget for the window. |

## spec.quota.provider.windows

Windows configures per-window thresholds used by the operator's calculation.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `fiveHour` | [spec.quota.provider.windows.fiveHour](#specquotaproviderwindowsfivehour) | no | — | — | FiveHour configures the five-hour provider window. |
| `weekly` | [spec.quota.provider.windows.weekly](#specquotaproviderwindowsweekly) | no | — | — | Weekly configures the calendar-week provider window. |

## spec.quota.provider.windows.fiveHour

FiveHour configures the five-hour provider window.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `minRemainingPercent` | `integer` | no | — | min 0; max 100 | MinRemainingPercent is the minimum remaining percentage below which the window is considered exhausted. When unset, the defaults are used: 10 for five_hour and 5 for weekly. An explicit 0 means 0 (the window is exhausted only when the remaining percentage is below zero). |
| `pacing` | `boolean` | no | — | — | Pacing (weekly only) enables weekly pacing: the window is usable when the weekly used amount is at or below the pace for the amount of week elapsed. |
| `reservePercent` | `integer` | no | — | min 0; max 100 | ReservePercent is subtracted from the usable percentage when computing can_use_percent. Defaults to 0. |

## spec.quota.provider.windows.weekly

Weekly configures the calendar-week provider window.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `minRemainingPercent` | `integer` | no | — | min 0; max 100 | MinRemainingPercent is the minimum remaining percentage below which the window is considered exhausted. When unset, the defaults are used: 10 for five_hour and 5 for weekly. An explicit 0 means 0 (the window is exhausted only when the remaining percentage is below zero). |
| `pacing` | `boolean` | no | — | — | Pacing (weekly only) enables weekly pacing: the window is usable when the weekly used amount is at or below the pace for the amount of week elapsed. |
| `reservePercent` | `integer` | no | — | min 0; max 100 | ReservePercent is subtracted from the usable percentage when computing can_use_percent. Defaults to 0. |

## spec.sessions

Sessions holds default session hosting settings, applied when the Agent hosts sessions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.sessions.a2a](#specsessionsa2a) | no | — | — | A2A configures the agent-to-agent surface and the orchestrator listen port. |
| `instructions` | [spec.sessions.instructions](#specsessionsinstructions) | no | — | — | Instructions mounts the global and per-session instruction files. |
| `preview` | [spec.sessions.preview](#specsessionspreview) | no | — | — | Preview exposes a port range on the Service &lt;agent&gt;-preview. |
| `supervisor` | [spec.sessions.supervisor](#specsessionssupervisor) | no | — | — | Supervisor holds the global supervisor options. |

## spec.sessions.a2a

A2A configures the agent-to-agent surface and the orchestrator listen port.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | `true` | — | Enabled exposes the A2A surface (default true). |
| `labels` | map[string]`string` | no | — | — | Labels are added to the Agent Service (peer discovery, for example a2a.example.com/agent: "true"). |
| `port` | `integer` | no | `8002` | min 1; max 65535 | Port is the listen port of the orchestrator API and A2A surface (default 8002). Exported as AGENT_ORCHESTRATE_LISTEN=0.0.0.0:&lt;port&gt; and exposed on the Agent Service. |

## spec.sessions.instructions

Instructions mounts the global and per-session instruction files.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `global` | [spec.sessions.instructions.global](#specsessionsinstructionsglobal) | no | — | — | Global selects the key mounted as global.md. |

## spec.sessions.instructions.global

Global selects the key mounted as global.md.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.sessions.preview

Preview exposes a port range on the Service &lt;agent&gt;-preview.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `portEnd` | `integer` | yes | — | min 1; max 65535 | PortEnd is the last port of the range (inclusive). |
| `portStart` | `integer` | yes | — | min 1; max 65535 | PortStart is the first port of the range. |

## spec.sessions.supervisor

Supervisor holds the global supervisor options.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `claudeSessionArgs` | `string` | no | — | max length 1024 | ClaudeSessionArgs are extra arguments appended to every session invocation (CLAUDE_SESSION_ARGS). |
| `defaultSandbox` | `boolean` | no | — | — | DefaultSandbox is the sandbox setting of generated sessions. |
| `heartbeatIntervalSecs` | `integer` | no | — | min 1 | HeartbeatIntervalSecs is the heartbeat write interval. |
| `shutdownGraceSecs` | `integer` | no | — | min 1 | ShutdownGraceSecs is the grace before SIGKILL on supervisor shutdown. |
| `staleHeartbeatSecs` | `integer` | no | — | min 1 | StaleHeartbeatSecs is the heartbeat age after which the status probe reports stale. |

## spec.teamRef

TeamRef reserves the template for the Agents of one Team of the namespace. A template without teamRef and projectRef is for every Agent of the namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1 | Name is the name of the Team resource. |

## spec.updatePolicy

UpdatePolicy controls when the controller applies pending pod-template updates to the Deployment of Agents derived from this template. Agents can override this value in their own spec.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `maxWait` | `string` | no | `60m` | — | MaxWait is the maximum time the controller holds a pending pod-template update while jobs are running on the Agent. Once exceeded, the update is applied even if jobs are still running; running jobs are interrupted and can continue on the new pod. Set to "0s" to apply updates immediately without waiting for running jobs. Defaults to 60m when unset. |

## spec.worker

Worker configures default worker daemon settings for Agents using this template.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2a` | [spec.worker.a2a](#specworkera2a) | no | — | — | A2A defines Agent-to-Agent protocol configuration. |
| `defaultEffort` | `string` | no | — | — | DefaultEffort specifies default reasoning effort. |
| `gcMaxAgeDays` | `integer` | no | — | min 1 | GCMaxAgeDays specifies maximum age in days before completed jobs are garbage collected. |
| `hindsight` | [spec.worker.hindsight](#specworkerhindsight) | no | — | — | Hindsight defines Hindsight memory configuration. |
| `launchTimeoutSecs` | `integer` | no | — | min 1 | LaunchTimeoutSecs specifies timeout in seconds for agent process launch. |
| `maxRuntime` | `string` | no | — | — | MaxRuntime specifies maximum execution duration string for jobs (e.g. "2h", "30m"). |
| `proxy` | [spec.worker.proxy](#specworkerproxy) | no | — | — | Proxy defines HTTP/HTTPS/NO_PROXY settings. |
| `shutdownGraceSecs` | `integer` | no | — | min 1 | ShutdownGraceSecs specifies graceful shutdown period in seconds for job processes. |
| `stallMinutes` | `integer` | no | — | min 1 | StallMinutes specifies inactivity timeout in minutes before a job is flagged stalled. |
| `stallPolicy` | [spec.worker.stallPolicy](#specworkerstallpolicy) | no | — | — | StallPolicy configures the operator's stalled-job retry-with-backoff-then-abort behaviour for Jobs managed by this Agent/AgentTemplate (or, at the cluster level via KubeadpConfig.spec.workerDefaults.stallPolicy, for all Jobs). Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (stallPolicy) &gt; KubeadpConfig workerDefaults.stallPolicy &gt; defaults. Only the fields set here override the level below; a nil StallPolicy inherits entirely from the level below. |

## spec.worker.a2a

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

## spec.worker.hindsight

Hindsight defines Hindsight memory configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `apiKeySecretRef` | [spec.worker.hindsight.apiKeySecretRef](#specworkerhindsightapikeysecretref) | no | — | — | APIKeySecretRef references a Secret containing the Hindsight API key. Injected as AGENT_RUN_HINDSIGHT_API_KEY environment variable. Inline secrets are rejected. |
| `autoRecall` | `boolean` | no | — | — | AutoRecall specifies whether Hindsight context should automatically be recalled. |
| `autoRetain` | `boolean` | no | — | — | AutoRetain specifies whether Hindsight memory should automatically retain learnings. |
| `enabled` | `boolean` | no | — | — | Enabled enables or disables Hindsight memory. |
| `profile` | `string` | no | — | — | Profile specifies the Hindsight profile name. |
| `tag` | `string` | no | — | — | Tag specifies the project tag. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |
| `url` | `string` | no | — | — | URL specifies the remote Hindsight API base URL. |

## spec.worker.hindsight.apiKeySecretRef

APIKeySecretRef references a Secret containing the Hindsight API key. Injected as AGENT_RUN_HINDSIGHT_API_KEY environment variable. Inline secrets are rejected.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.worker.proxy

Proxy defines HTTP/HTTPS/NO_PROXY settings.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `http` | [spec.worker.proxy.http](#specworkerproxyhttp) | no | — | — | HTTP proxy URL. |
| `https` | [spec.worker.proxy.https](#specworkerproxyhttps) | no | — | — | HTTPS proxy URL. |
| `noProxy` | [spec.worker.proxy.noProxy](#specworkerproxynoproxy) | no | — | — | NoProxy specifies comma-separated hosts to bypass proxy. |

## spec.worker.proxy.http

HTTP proxy URL.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.worker.proxy.http.secretKeyRef](#specworkerproxyhttpsecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.worker.proxy.http.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.worker.proxy.https

HTTPS proxy URL.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.worker.proxy.https.secretKeyRef](#specworkerproxyhttpssecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.worker.proxy.https.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.worker.proxy.noProxy

NoProxy specifies comma-separated hosts to bypass proxy.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `secretKeyRef` | [spec.worker.proxy.noProxy.secretKeyRef](#specworkerproxynoproxysecretkeyref) | no | — | — | SecretKeyRef selects a key of a Secret in the resource's namespace. |
| `value` | `string` | no | — | — | Value specified directly. |

## spec.worker.proxy.noProxy.secretKeyRef

SecretKeyRef selects a key of a Secret in the resource's namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key of the secret to select from. Must be a valid secret key. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the Secret or its key must be defined. |

## spec.worker.stallPolicy

StallPolicy configures the operator's stalled-job retry-with-backoff-then-abort behaviour for Jobs managed by this Agent/AgentTemplate (or, at the cluster level via KubeadpConfig.spec.workerDefaults.stallPolicy, for all Jobs). Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (stallPolicy) &gt; KubeadpConfig workerDefaults.stallPolicy &gt; defaults. Only the fields set here override the level below; a nil StallPolicy inherits entirely from the level below.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `backoff` | `string` | no | — | — | Backoff is the initial delay between detecting a stall and acting on it (stopping the run and retrying). Each further stall doubles the delay up to BackoffMax. Defaults to 1m. |
| `backoffMax` | `string` | no | — | — | BackoffMax caps the backoff delay between stall actions. Defaults to 10m. |
| `enabled` | `boolean` | no | — | — | Enabled toggles automated stall recovery. Defaults to true. When false the controller only flags the stall (WorkerSyncStale condition + Warning event) and never touches the worker job. |
| `maxRetries` | `integer` | no | — | min 0; max 10 | MaxRetries is how many times a stalled job is retried before it is aborted (Failed, reason JobStalled). Defaults to 2. |
| `threshold` | `string` | no | — | — | Threshold is how long a job must be idle (with no busy child process) before it is considered stalled. Defaults to 20m. |

## Status


Status represents the current status of the AgentTemplate.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the AgentTemplate's state. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the most recent generation observed by the controller. |

## status.conditions[]

Condition contains details for one aspect of the current state of this API Resource.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `lastTransitionTime` | `string` | yes | — | — | LastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. |
| `message` | `string` | yes | — | max length 32768 | Message is a human readable message indicating details about the transition. This may be an empty string. |
| `observedGeneration` | `integer` | no | — | min 0 | ObservedGeneration represents the.metadata.generation that the condition was set based upon. For instance, if.metadata.generation is currently 12, but the.status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. |
| `reason` | `string` | yes | — | min length 1; max length 1024 | Reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. |
| `status` | `string` | yes | — | `True`, `False`, `Unknown` | Status of the condition, one of True, False, Unknown. |
| `type` | `string` | yes | — | max length 316 | Type of condition in CamelCase or in foo.example.com/CamelCase. |

