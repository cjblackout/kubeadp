# Agent

Agent defines a running AI agent instance. When created, the controller provisions a Deployment (running kubeadp-agent) and a Service. Jobs and AgentSessions reference Agents via agentRef.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `ag`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: burst-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  standby:
    idleTimeout: 30m
```

See also: [Agent configuration](../../operator-guide/agents.md)

## Spec


Spec defines the agent configuration.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `caBundle` | [spec.caBundle](#speccabundle) | no | — | — | CABundle configures custom CA certificates for TLS verification. The CA bundle is mounted into all init containers (repo-sync, context-init, plugin-init) and the worker container, enabling HTTPS access to servers using private/self-signed CAs. Compatible with cert-manager trust-manager Bundle resources (ConfigMap with "ca-bundle.crt" key). |
| `compaction` | [spec.compaction](#speccompaction) | no | — | — | Compaction configures conversation compaction for every session and every job of the Agent, on every engine. A field that is not set is inherited from the template, then from KubeadpConfig.spec.agentDefaults, then the built-in default. |
| `config` | object | no | — | — | Config provides OpenCode configuration as an inline object. This configuration is written to /tools/opencode.json and the OPENCODE_CONFIG environment variable is set to point to this file. The config should be a valid JSON object compatible with OpenCode's config schema. See: https://opencode.ai/config.json for the schema. Mutually exclusive with configRef — use one or the other. |
| `configRef` | [spec.configRef](#specconfigref) | no | — | — | ConfigMapRef references a ConfigMap containing the OpenCode configuration. The controller reads the ConfigMap at reconcile time and uses its content the same way as inline config (written to /tools/opencode.json, with skills/plugins injected before writing). The ConfigMap must contain a key with the OpenCode config JSON. If key is omitted, defaults to "opencode.json". The value must be a valid JSON object compatible with OpenCode's config schema. See: https://opencode.ai/config.json for the schema. Mutually exclusive with config — use one or the other. |
| `credentials` | array of [spec.credentials](#speccredentials) | no | — | — | Credentials defines secrets that should be available to the agent. Similar to GitHub Actions secrets, these can be mounted as files or exposed as environment variables. Example use cases: - GitHub token for repository access (env: GITHUB_TOKEN) - SSH keys for git operations (file: ~/.ssh/id_rsa) - API keys for external services (env: ANTHROPIC_API_KEY) - Cloud credentials (file: ~/.config/gcloud/credentials.json) |
| `engine` | `string` | no | — | — | Engine specifies the execution engine for the Agent. Single source of truth that maps to worker.default_engine. |
| `engineTerms` | [spec.engineTerms](#specengineterms) | no | — | — | EngineTerms sets the data-sharing choice of the engine. Jobs accept the terms of service themselves, sessions with spec.acceptTerms. |
| `extraPorts` | array of [spec.extraPorts](#specextraports) | no | — | — | ExtraPorts defines additional ports to expose on the Agent's Service and Deployment. This is useful for DinD scenarios where containers running inside the agent need to be accessible from outside (e.g., web application UIs, VS Code server, database ports for debugging). Each extra port is added to both the Deployment's container ports and the Agent's Service. Users can then access them via kubectl port-forward or Ingress. |
| `hosts` | array of `string` | no | — | max items 2 | Hosts selects which workloads the Agent hosts: jobs, sessions, or both. Without a value on the Agent and its template, the Agent hosts both. |
| `imagePullSecrets` | array of [LocalObjectReference](https://kubernetes.io/docs/reference/kubernetes-api/common/v1/#localobjectreference-v1-core) | no | — | — | ImagePullSecrets is a list of references to secrets for pulling container images from private registries. These are added to the Pod spec's imagePullSecrets field. This is useful when kubeadpImage is hosted in private registries that require authentication (e.g., Harbor, AWS ECR, GCR). The referenced Secrets must exist in the same namespace as the Agent and be of type kubernetes.io/dockerconfigjson. |
| `instructions` | [spec.instructions](#specinstructions) | no | — | — | Instructions mounts the global instruction file for jobs read-only at /etc/kubeadp-agent/instructions/global.md. Only the Global key is used; SessionsFrom is ignored for jobs. Sessions keep using sessions.instructions. |
| `kubeadpImage` | `string` | no | — | — | KubeadpImage specifies the kubeadp-agent image. This image contains the kubeadp-agent and kubeadp-cli binaries and the bundled CLI engines; it runs the worker or orchestrator directly as the main container. If not specified, defaults to the kubeadp-agent image pinned by the operator release. |
| `maxConcurrentJobs` | `integer` | no | — | min 0 | MaxConcurrentJobs limits the number of Jobs that can run concurrently using this Agent. When the limit is reached, new Jobs will enter Queued phase until capacity becomes available. This is useful when the Agent uses backend AI services with rate limits (e.g., Claude, Gemini API quotas) to prevent overwhelming the service. - nil or 0: unlimited (default behavior, no concurrency limit) - positive number: maximum number of Jobs that can be in Running phase. |
| `orchestrator` | [spec.orchestrator](#specorchestrator) | no | — | — | Orchestrator is the deprecated alias of Sessions. Read only when Sessions is unset so upgraded objects keep their settings. Cannot be set together with Sessions. |
| `persistence` | [spec.persistence](#specpersistence) | no | — | — | Persistence configures persistent storage sizes and storage classes for the Agent. Sessions and workspace PVCs are always created; when omitted, default sizes (1Gi sessions, 10Gi workspace) and the cluster default StorageClass are used. |
| `plugins` | array of [spec.plugins](#specplugins) | no | — | — | Plugins declares OpenCode plugins to load for this Agent. The controller merges these into the OpenCode configuration's plugin array. Plugin credentials should be provided via spec.credentials (as env vars). Plugins extend Agent capabilities through OpenCode's hook system: custom tools, auth providers, message interception, event handling, etc. When templateRef is set, Agent plugins replace template plugins (same merge strategy as contexts, skills, and credentials). |
| `podSpec` | [spec.podSpec](#specpodspec) | no | — | — | PodSpec defines advanced Pod configuration for agent pods. This includes labels, scheduling, runtime class, and other Pod-level settings. Use this for fine-grained control over how agent pods are created. |
| `port` | `integer` | no | `4096` | min 1; max 65535 | Port is the listen port of the agent API on an Agent that hosts only jobs. An Agent that hosts sessions listens on `spec.sessions.a2a.port` instead (default 8002). Defaults to 4096 if not specified. |
| `profile` | `string` | no | — | — | Profile is a brief, human-readable summary of the Agent's purpose and capabilities. This is for documentation and discovery only — it has no functional effect on execution. Visible via `kubectl get agents -o wide` for quick identification. |
| `projects` | array of [spec.projects](#specprojects) | yes | — | — | Projects attaches the Agent to Projects of its namespace. The Agent receives each Project's repositories, contexts, skills and plugins (before its own), and runs the Jobs of those Projects. Jobs name their Project in spec.project. Every Agent belongs to at least one Project; there is no default, so the Projects must exist before the Agent is created. |
| `proxy` | [spec.proxy](#specproxy) | no | — | — | Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods. When set, HTTP_PROXY, HTTPS_PROXY, NO_PROXY (and lowercase variants) environment variables are injected into all init containers and the worker container. This is useful in enterprise environments where all outbound traffic must go through a corporate proxy server. Agent-level proxy overrides cluster-level proxy from KubeadpConfig. |
| `quota` | [spec.quota](#specquota) | no | — | — | Quota defines rate limiting for Job starts within a sliding time window. When configured, Jobs will be queued if the quota is exceeded. This is complementary to maxConcurrentJobs: - maxConcurrentJobs: limits how many Jobs run at once - quota: limits how quickly new Jobs can start. |
| `sessions` | [spec.sessions](#specsessions) | no | — | — | Sessions configures session hosting (A2A, web terminal, preview ports, instructions, supervisor options); allowed when sessions are hosted. |
| `standby` | [spec.standby](#specstandby) | no | — | — | Standby configures automatic suspend/resume lifecycle management. When configured, the controller automatically: - Suspends the Agent (sets spec.suspend=true) after idleTimeout with no active Jobs - Resumes the Agent (sets spec.suspend=false) when a new Job arrives Without standby, spec.suspend is controlled only by the user. |
| `suspend` | `boolean` | no | — | — | Suspend scales the Agent's Deployment to 0 replicas when true. The Agent is stopped but PVCs and Service are retained, so it can be resumed without data loss. Jobs targeting a suspended Agent enter Queued phase until the Agent is resumed. This field can be set by users (via kubectl/UI) or by the controller when standby is configured (automatic lifecycle management). Similar to Kubernetes CronJob's spec.suspend field. |
| `teamRef` | [spec.teamRef](#specteamref) | yes | — | — | TeamRef references the Team in the same namespace that this Agent belongs to. |
| `templateRef` | [spec.templateRef](#spectemplateref) | no | — | — | TemplateRef references the AgentTemplate this Agent is an instance of. The Agent takes every setting from the template that it does not set itself; named list entries of both are combined, and the Agent's entry wins on the same name. The engine and the role of both must agree, and a template of a team or project is only for its members; otherwise the condition TemplateValid is False and the Agent keeps running as it is. |
| `updatePolicy` | [spec.updatePolicy](#specupdatepolicy) | no | — | — | UpdatePolicy controls when the controller applies pending pod-template updates to the Agent's Deployment. By default the controller holds an update while jobs are running on the Agent and applies it once they finish (or after maxWait at the latest). |
| `worker` | [spec.worker](#specworker) | no | — | — | Worker configures the kubeadp-agent worker daemon settings. Mirrors SPEC 9.2 [common] and [worker] configuration keys. Rendered into ConfigMap &lt;agent&gt;-worker-config mounted at /etc/kubeadp-agent/config.toml. |
| `workspaceDir` | `string` | no | — | min length 1 | WorkspaceDir specifies the working directory inside the agent container. This is where projects and context files are placed. The agent image must support the WORKSPACE_DIR environment variable. Without it the value of the template, then of KubeadpConfig.spec.agentDefaults, then /workspace is used. |

## spec.caBundle

CABundle configures custom CA certificates for TLS verification. The CA bundle is mounted into all init containers (repo-sync, context-init, plugin-init) and the worker container, enabling HTTPS access to servers using private/self-signed CAs. Compatible with cert-manager trust-manager Bundle resources (ConfigMap with "ca-bundle.crt" key).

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

Compaction configures conversation compaction for every session and every job of the Agent, on every engine. A field that is not set is inherited from the template, then from KubeadpConfig.spec.agentDefaults, then the built-in default.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `auto` | `boolean` | no | — | — | Auto enables automatic compaction of the conversation before the context is full. Built-in default: true. |
| `beforeRetry` | `boolean` | no | — | — | BeforeRetry compacts the conversation before a Job of the Agent is continued with a retry. An unset value is inherited; the built-in default is true. |
| `instructions` | `string` | no | — | max length 4096 | Instructions is free text that describes what the compaction summary must keep. Maximum 4096. |
| `keepTokens` | `integer` | no | — | min 0 | KeepTokens is the size in tokens of the newest part of the conversation that stays word for word after a compaction. Minimum 0; when both are set it must be smaller than thresholdTokens. |
| `model` | `string` | no | — | max length 256 | Model is the model that writes the compaction summary. Maximum 256. |
| `thresholdTokens` | `integer` | no | — | min 1000 | ThresholdTokens is the context size in tokens at which automatic compaction happens. Minimum 1000. |

## spec.configRef

ConfigMapRef references a ConfigMap containing the OpenCode configuration. The controller reads the ConfigMap at reconcile time and uses its content the same way as inline config (written to /tools/opencode.json, with skills/plugins injected before writing). The ConfigMap must contain a key with the OpenCode config JSON. If key is omitted, defaults to "opencode.json". The value must be a valid JSON object compatible with OpenCode's config schema. See: https://opencode.ai/config.json for the schema. Mutually exclusive with config — use one or the other.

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

EngineTerms sets the data-sharing choice of the engine. Jobs accept the terms of service themselves, sessions with spec.acceptTerms.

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

## spec.instructions

Instructions mounts the global instruction file for jobs read-only at /etc/kubeadp-agent/instructions/global.md. Only the Global key is used; SessionsFrom is ignored for jobs. Sessions keep using sessions.instructions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `global` | [spec.instructions.global](#specinstructionsglobal) | no | — | — | Global selects the key mounted as global.md. |

## spec.instructions.global

Global selects the key mounted as global.md.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.orchestrator

Orchestrator is the deprecated alias of Sessions. Read only when Sessions is unset so upgraded objects keep their settings. Cannot be set together with Sessions.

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

Persistence configures persistent storage sizes and storage classes for the Agent. Sessions and workspace PVCs are always created; when omitted, default sizes (1Gi sessions, 10Gi workspace) and the cluster default StorageClass are used.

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

PluginSpec defines an OpenCode plugin to install from the npm registry. OpenCode plugins are async TypeScript functions that extend Agent capabilities. OpenCode supports two plugin targets: - server: backend hooks (tools, auth, events, message interception) — runs in `opencode serve` - tui: terminal UI extensions (commands, themes, UI slots) — runs during interactive sessions The controller creates a plugin-init container that runs `npm install` to download the plugin and all its dependencies into a shared /plugins volume. OpenCode loads plugins from file:///plugins/node_modules/\{package\} — the server container does not need npm installed.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1 | Name is the npm package specifier of the plugin. Supports standard npm specifier formats: "cc-safety-net" — latest version "cc-safety-net@0.8.2" — specific version "@aexol/opencode-tui" — scoped package "@aexol/opencode-tui@^1.0.0" — version range. |
| `options` | object | no | — | — | Options is an arbitrary JSON object passed to the plugin function as the second argument (PluginOptions). Each plugin defines its own options schema. |
| `target` | `string` | no | `server` | `server`, `tui` | Target specifies which OpenCode plugin runtime to load this plugin into. - "server" (default): loaded by `opencode serve`, provides backend hooks - "tui": loaded during interactive terminal sessions, provides UI extensions. |

## spec.podSpec

PodSpec defines advanced Pod configuration for agent pods. This includes labels, scheduling, runtime class, and other Pod-level settings. Use this for fine-grained control over how agent pods are created.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `annotations` | map[string]`string` | no | — | — | Annotations defines additional annotations to add to the agent pod template. These annotations are applied to the Pod template (and, for Agents, the Deployment's pod template) alongside controller-managed annotations. Unlike labels, annotations are not used for selection, but they ARE included in the Deployment's pod template spec, so changing them triggers a new ReplicaSet and rolling update. This makes them suitable for: - Hashing ConfigMap/Secret contents to force rollouts when mounted configuration changes (e.g., checksum/config: &lt;sha256&gt;) - Integrating with tooling that reads pod annotations (e.g., vault-agent injection, Istio, Datadog) - Arbitrary non-identifying metadata Example — roll pods when a mounted ConfigMap changes: annotations: checksum/config: &lt;sha256-of-configmap-data&gt;. |
| `extraEnv` | array of [EnvVar](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/) | no | — | — | ExtraEnv defines additional environment variables injected into ALL containers in the agent pod — every init container and the server container. These are appended after controller-managed env vars, so they can override controller defaults (e.g., HOME, SHELL) when necessary. Supports all Kubernetes EnvVar sources: raw values, SecretKeyRef, ConfigMapKeyRef, and fieldRef. For per-container-type targeting, use podSpec.systemContainers instead. Example — inject a corporate registry URL into all containers: extraEnv: - name: CORPORATE_REGISTRY value: registry.corp.example.com - name: MY_API_KEY valueFrom: secretKeyRef: name: api-keys key: my-api-key. |
| `extraVolumeMounts` | array of [VolumeMount](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/) | no | — | — | ExtraVolumeMounts defines additional volume mounts for the server container. Each mount must reference a volume defined in ExtraVolumes by name. Mounts are applied to the main server container only (not init containers). To mount volumes into init containers, use podSpec.systemContainers.*.extraVolumeMounts. Example — mount shared skills into the OpenCode skills directory: extraVolumeMounts: - name: shared-skills mountPath: /workspace/.opencode/skills readOnly: true. |
| `extraVolumes` | array of [Volume](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume/) | no | — | — | ExtraVolumes defines additional volumes to add to the agent pod. These volumes are appended to the pod's volume list alongside the controller-managed volumes (tools, workspace, etc.). Use this to mount ConfigMaps, Secrets, PVCs, NFS shares, or any other Kubernetes volume types into agent pods. Combined with ExtraVolumeMounts, this enables scenarios like: - Mounting shared skills from a PVC or NFS share - Providing configuration files from ConfigMaps - Attaching external storage for large datasets Example — mount shared skills from NFS: extraVolumes: - name: shared-skills nfs: server: nfs.example.com path: /exports/skills. |
| `labels` | map[string]`string` | no | — | — | Labels defines additional labels to add to the agent pod. These labels are applied to the Pod template and enable integration with: - NetworkPolicy podSelector for network isolation - Service selector for service discovery - PodMonitor/ServiceMonitor for Prometheus monitoring - Any other label-based pod selection. |
| `lifecycle` | [Lifecycle](https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/lifecycle/) | no | — | — | Lifecycle describes actions that the management system should take in response to container lifecycle events. This is applied to the server container. Common use case: start a sidecar process (e.g., code-server, language server) alongside the main OpenCode process using a postStart hook. Note: postStart runs in parallel with the container's entrypoint (not sequentially). If the postStart handler fails, the container is killed and restarted. The handler should complete quickly — use background processes (&) for long-running services. Example — start code-server alongside OpenCode: lifecycle: postStart: exec: command: ["/usr/local/bin/start-code-server.sh"] See: https://kubernetes.io/docs/concepts/containers/container-lifecycle-hooks/. |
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

## spec.projects[]

ProjectReference names a Project of the same namespace.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Project. |

## spec.proxy

Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods. When set, HTTP_PROXY, HTTPS_PROXY, NO_PROXY (and lowercase variants) environment variables are injected into all init containers and the worker container. This is useful in enterprise environments where all outbound traffic must go through a corporate proxy server. Agent-level proxy overrides cluster-level proxy from KubeadpConfig.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `httpProxy` | `string` | no | — | — | HttpProxy is the URL of the HTTP proxy server. Sets HTTP_PROXY and http_proxy environment variables. |
| `httpsProxy` | `string` | no | — | — | HttpsProxy is the URL of the HTTPS proxy server. Sets HTTPS_PROXY and https_proxy environment variables. |
| `noProxy` | `string` | no | — | — | NoProxy is a comma-separated list of hosts that should bypass the proxy. Sets NO_PROXY and no_proxy environment variables. ".svc" and ".cluster.local" are always appended automatically. |

## spec.quota

Quota defines rate limiting for Job starts within a sliding time window. When configured, Jobs will be queued if the quota is exceeded. This is complementary to maxConcurrentJobs: - maxConcurrentJobs: limits how many Jobs run at once - quota: limits how quickly new Jobs can start.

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

Sessions configures session hosting (A2A, web terminal, preview ports, instructions, supervisor options); allowed when sessions are hosted.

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

## spec.standby

Standby configures automatic suspend/resume lifecycle management. When configured, the controller automatically: - Suspends the Agent (sets spec.suspend=true) after idleTimeout with no active Jobs - Resumes the Agent (sets spec.suspend=false) when a new Job arrives Without standby, spec.suspend is controlled only by the user.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `idleTimeout` | `string` | yes | — | — | IdleTimeout is the duration after which the Agent is automatically suspended when there are no running or queued Jobs. |

## spec.teamRef

TeamRef references the Team in the same namespace that this Agent belongs to.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1 | Name is the name of the Team resource. |

## spec.templateRef

TemplateRef references the AgentTemplate this Agent is an instance of. The Agent takes every setting from the template that it does not set itself; named list entries of both are combined, and the Agent's entry wins on the same name. The engine and the role of both must agree, and a template of a team or project is only for its members; otherwise the condition TemplateValid is False and the Agent keeps running as it is.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the AgentTemplate. |
| `omit` | array of `string` | no | — | max items 64 | Omit names entries of the template's lists (contexts, skills, plugins, mcpServers, credentials, extraPorts, imagePullSecrets) that this Agent does not take. |

## spec.updatePolicy

UpdatePolicy controls when the controller applies pending pod-template updates to the Agent's Deployment. By default the controller holds an update while jobs are running on the Agent and applies it once they finish (or after maxWait at the latest).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `maxWait` | `string` | no | `60m` | — | MaxWait is the maximum time the controller holds a pending pod-template update while jobs are running on the Agent. Once exceeded, the update is applied even if jobs are still running; running jobs are interrupted and can continue on the new pod. Set to "0s" to apply updates immediately without waiting for running jobs. Defaults to 60m when unset. |

## spec.worker

Worker configures the kubeadp-agent worker daemon settings. Mirrors SPEC 9.2 [common] and [worker] configuration keys. Rendered into ConfigMap &lt;agent&gt;-worker-config mounted at /etc/kubeadp-agent/config.toml.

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


Status represents the current status of the Agent.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the Agent's state. |
| `deploymentName` | `string` | no | — | — | DeploymentName is the name of the Kubernetes Deployment running the Agent. Format: "\{agent-name\}-server". |
| `engine` | `string` | no | — | `opencode`, `antigravity`, `claude-code` | Engine is the effective execution engine for this Agent (spec.engine when set, else inherited from template / KubeadpConfig workerDefaults / built-in default "opencode"). |
| `hindsightMemory` | [status.hindsightMemory](#statushindsightmemory) | no | — | — | HindsightMemory reports the worker's Hindsight memory save status: the targeted bank, the last successful save, items waiting to be sent and the last error. |
| `hosts` | array of `string` | no | — | — | Hosts reports the effective workload kinds hosted by this Agent. |
| `idleSince` | `string` | no | — | — | IdleSince records when the Agent became idle (no running or queued Jobs). Nil when Jobs are active. Used with spec.standby to determine when to auto-suspend. |
| `inherited` | array of [status.inherited](#statusinherited) | no | — | — | Inherited lists what the Agent takes from its template and from the platform defaults. |
| `jobStartHistory` | array of [status.jobStartHistory](#statusjobstarthistory) | no | — | — | JobStartHistory tracks recent Job starts for quota enforcement. The controller prunes entries older than the quota window automatically. This is only populated when quota is configured on the Agent. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the most recent generation observed by the controller. |
| `orchestrator` | [status.orchestrator](#statusorchestrator) | no | — | — | Orchestrator reports the operator-managed components of an orchestrator Agent. |
| `quota` | [status.quota](#statusquota) | no | — | — | Quota contains the observed provider quota state of the Agent, mirrored from the worker's /quota response. This is only populated when spec.quota.provider is configured. |
| `ready` | `boolean` | no | — | — | Ready indicates whether the Agent's Deployment is ready to accept jobs. |
| `serviceName` | `string` | no | — | — | ServiceName is the name of the Kubernetes Service exposing the Agent. Format: "\{agent-name\}". |
| `suspended` | `boolean` | no | — | — | Suspended mirrors spec.suspend for observability. When true, Ready is always false. Use this to distinguish "suspended" from "not ready due to an issue". |
| `team` | [status.team](#statusteam) | no | — | — | Team reports the team (spec.teamRef) this Agent belongs to and its members. Populated for every Agent with a teamRef. |
| `url` | `string` | no | — | — | URL is the in-cluster URL to reach the Agent's OpenCode server. Format: "http://\{service-name\}.\{namespace\}.svc.cluster.local:\{port\}" The controller submits jobs to this URL. |
| `worker` | [status.worker](#statusworker) | no | — | — | Worker contains the observed status of the kubeadp-agent worker daemon. Mirrored from the worker API. |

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

## status.hindsightMemory

HindsightMemory reports the worker's Hindsight memory save status: the targeted bank, the last successful save, items waiting to be sent and the last error.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bank` | `string` | no | — | — | Bank is the Hindsight memory bank targeted by the most recent save. |
| `lastError` | `string` | no | — | — | LastError is the most recent save error, if any. |
| `lastSuccessfulSave` | `string` | no | — | — | LastSuccessfulSave is the RFC3339 time of the last successful save. |
| `waitingItems` | `integer` | no | — | — | WaitingItems is the number of documents waiting to be sent. |

## status.inherited[]

InheritedValue is one value an Agent does not set itself.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `field` | `string` | yes | — | — | Field is the path of the value below spec; an entry of a named list is written as "credentials/github". |
| `from` | `string` | yes | — | `template`, `platform` | From is the source of the value: the template or the platform defaults (KubeadpConfig). |

## status.jobStartHistory[]

JobStartRecord represents a record of a Job start for quota tracking. Stored in AgentStatus to persist across controller restarts.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `jobName` | `string` | yes | — | — | JobName is the name of the Job that was started. |
| `jobNamespace` | `string` | yes | — | — | JobNamespace is the namespace of the Job. |
| `startTime` | `string` | yes | — | — | StartTime is when the Job transitioned to Running phase. |

## status.orchestrator

Orchestrator reports the operator-managed components of an orchestrator Agent.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `a2aURL` | `string` | no | — | — | A2AURL is the in-cluster URL peers use (KUBEADP_A2A_URL). |
| `configHash` | `string` | no | — | — | ConfigHash is the hash of the generated supervisor configuration. |
| `deploymentReady` | `boolean` | no | — | — | DeploymentReady reports whether the orchestrator Deployment has fully rolled out. |
| `observedAt` | `string` | no | — | — | ObservedAt is the time the component status was last observed. |
| `previewServiceName` | `string` | no | — | — | PreviewServiceName is the name of the preview Service, if any. |
| `pvcs` | array of `string` | no | — | — | PVCs lists the persistent volume claims created for the orchestrator Agent. |
| `repoSyncReady` | `boolean` | no | — | — | RepoSyncReady reports whether the repo-sync sidecar container is ready in the running pod. Absent when no repo-sync sidecar is configured. |
| `repoSyncRepos` | `integer` | no | — | — | RepoSyncRepos is the number of repositories synced by the repo-sync sidecar. |
| `services` | array of `string` | no | — | — | Services lists the Services the operator created for the orchestrator Agent. |
| `sessions` | `integer` | no | — | — | Sessions is the number of AgentSessions rendered into the supervisor configuration. |

## status.quota

Quota contains the observed provider quota state of the Agent, mirrored from the worker's /quota response. This is only populated when spec.quota.provider is configured.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `auditWouldDenyCount` | `integer` | no | — | — | AuditWouldDenyCount is how many times enforcement=Audit recorded a would-deny. |
| `blocked` | `boolean` | no | — | — | Blocked is whether a start is blocked right now according to the last mirrored snapshot. It is a mode-independent fact: the enforcement mode decides what happens (refused, held or accepted with a warning). |
| `blockedMessage` | `string` | no | — | — | BlockedMessage is the human-readable reason for Blocked, including the current numbers. It is empty when Blocked is false. |
| `canUsePercent` | `integer` | no | — | min 0; max 100 | CanUsePercent is the operator's computed can-use percentage (0-100) from the latest decision. 100 means fully usable. |
| `denyCount` | `integer` | no | — | — | DenyCount is how many times enforcement=Strict refused a start. |
| `enforcement` | `string` | no | — | — | Enforcement is the effective enforcement mode. |
| `fetchedAt` | `string` | no | — | — | FetchedAt is when the snapshots were last fetched from the worker. |
| `holdCount` | `integer` | no | — | — | HoldCount is how many times enforcement=Warn held a Job. |
| `lastDecision` | [status.quota.lastDecision](#statusquotalastdecision) | no | — | — | LastDecision is the last decision the operator made. |
| `lastFailedReadAt` | `string` | no | — | — | LastFailedReadAt is when the last failed provider quota read happened. |
| `lastReadError` | `string` | no | — | — | LastReadError is the error of the last failed provider quota read; it is empty when the last read succeeded. |
| `overrideCount` | `integer` | no | — | — | OverrideCount is how many times a start went through despite a provider quota violation via the kubeadp.io/quota-override annotation. |
| `snapshots` | array of [status.quota.snapshots](#statusquotasnapshots) | no | — | — | Snapshots are the last mirrored provider snapshots, one per engine/account. |

## status.quota.lastDecision

LastDecision is the last decision the operator made.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `allowed` | `boolean` | no | — | — | Allowed is whether the Job/session was admitted. |
| `reason` | `string` | no | — | — | Reason is a human-readable summary of the decision. |
| `time` | `string` | no | — | — | Time is when the decision was made. |
| `wouldDeny` | `boolean` | no | — | — | WouldDeny is whether the provider would have denied without enforcement. |

## status.quota.snapshots[]

QuotaSnapshotStatus is one mirrored provider snapshot.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `accountKey` | `string` | no | — | — | AccountKey is the provider account the snapshot belongs to. |
| `engine` | `string` | no | — | — | Engine is the worker engine the snapshot belongs to. |
| `fetchedAt` | `string` | no | — | — | FetchedAt is when the snapshot was fetched. |
| `note` | `string` | no | — | — | Note is an optional provider note. |
| `provider` | `string` | no | — | — | Provider is the provider the snapshot was obtained from. |
| `source` | `string` | no | — | — | Source is how the snapshot was obtained: native, ledger or none. |
| `stale` | `boolean` | no | — | — | Stale is true when the snapshot is expired: it is older than the stale threshold or any of its windows has passed its reset time. A stale snapshot is never used for pacing or admission. |
| `via` | `string` | no | — | — | Via is the mechanism that produced the snapshot: probe, passive or ledger. |
| `windows` | array of [status.quota.snapshots.windows](#statusquotasnapshotswindows) | no | — | — | Windows are the normalised quota windows. |

## status.quota.snapshots.windows[]

QuotaWindowStatus is one normalised quota window in a snapshot.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `group` | `string` | no | — | — | Group is the provider group the window belongs to. |
| `name` | `string` | no | — | `five_hour`, `weekly`, `weekly_opus`, `weekly_sonnet`, `weekly_oauth_apps`, `extra_usage`, `requests_per_minute`, `tokens_per_minute`, `budget` | Name is the window name. |
| `providerStatus` | `string` | no | — | `allowed`, `rejected`, `unknown` | ProviderStatus is the provider's reported status for the window. |
| `remainingPercent` | `integer` | no | — | min 0; max 100 | RemainingPercent is the remaining percentage (0-100). |
| `resetsAt` | `string` | no | — | — | ResetsAt is when the window resets. |
| `stale` | `boolean` | no | — | — | Stale is true when the window's reset time has already passed: the usage values describe a finished period. |
| `usedPercent` | `integer` | no | — | min 0; max 100 | UsedPercent is the used percentage (0-100). |

## status.team

Team reports the team (spec.teamRef) this Agent belongs to and its members. Populated for every Agent with a teamRef.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `group` | `string` | no | — | — | Group is the team name (spec.teamRef.name). |
| `members` | array of [status.team.members](#statusteammembers) | no | — | — | Members lists the Agents of the namespace that share the same team. |
| `secretName` | `string` | no | — | — | SecretName is the name of the Agent's kubeadp Secret holding its api-token (KubeadpSecretNameFor). Rotate the token by deleting the Secret; the operator recreates it with a new one. |

## status.team.members[]

TeamMember describes one member of a peer group.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `hosts` | array of `string` | no | — | — | Hosts lists the workload kinds hosted by this member (jobs, sessions, or both). |
| `name` | `string` | yes | — | — | Name is the Agent name. |
| `ready` | `boolean` | no | — | — | Ready indicates whether the member's server Deployment is ready. |

## status.worker

Worker contains the observed status of the kubeadp-agent worker daemon. Mirrored from the worker API.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `auth` | [status.worker.auth](#statusworkerauth) | no | — | — | Auth reports auth state overall and per engine. |
| `bootId` | `string` | no | — | — | BootID is the worker's current boot_id from /api/v1/info. |
| `capabilities` | array of [status.worker.capabilities](#statusworkercapabilities) | no | — | — | Capabilities matrix per engine. |
| `capabilitiesRevision` | `string` | no | — | — | CapabilitiesRevision is the revision (worker boot id plus the hash of the server Deployment's Pod template) the capabilities matrix and features were last fetched for. A change of either part invalidates the cached capabilities. |
| `capacity` | [status.worker.capacity](#statusworkercapacity) | no | — | — | Capacity holds running and maximum parallel job counts. |
| `disk` | [status.worker.disk](#statusworkerdisk) | no | — | — | Disk reports total and free disk bytes on worker storage. |
| `features` | array of `string` | no | — | — | Features advertised by the daemon on GET /api/v1/capabilities. |
| `instructions` | [status.worker.instructions](#statusworkerinstructions) | no | — | — | Instructions reports the state of the worker's global instructions file (state: loaded / not_configured / missing / unreadable), its path and, when loaded, its size in bytes. Contents are never mirrored. |
| `lastOOMKillAt` | `string` | no | — | — | LastOOMKillAt is when the server container was last killed by the kernel out-of-memory killer. |
| `lastSyncTime` | `string` | no | — | — | LastSyncTime is when status was last refreshed from the worker. |
| `models` | array of `string` | no | — | max items 200 | Models available on the worker, capped at 200 entries. |
| `observedPodUid` | `string` | no | — | — | ObservedPodUID is the UID of the worker Pod last observed for this Agent. |
| `oomKillCount` | `integer` | no | — | — | OOMKillCount counts the observed out-of-memory kills of the server container (read from the Pod status, one per distinct kill). |
| `projects` | array of [status.worker.projects](#statusworkerprojects) | no | — | — | Projects tracked in the worker workspace. |
| `quota` | array of [status.worker.quota](#statusworkerquota) | no | — | — | Quota usage across engines and groups. |
| `ready` | `boolean` | no | — | — | Ready indicates worker is ready to accept jobs (passing /readyz). |
| `storage` | [status.worker.storage](#statusworkerstorage) | no | — | — | Storage reports the measured use of the persistent volumes (sessions and workspace) against their requested size, plus the use per engine. It is mirrored from the worker's GET /api/v1/info `storage` section. |
| `toolchains` | object | no | — | — | Toolchains reports installed toolchain versions/paths. |
| `version` | `string` | no | — | — | Version of kubeadp-agent worker. |

## status.worker.auth

Auth reports auth state overall and per engine.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `engines` | array of [status.worker.auth.engines](#statusworkerauthengines) | no | — | — | Engines reports auth status per engine. |
| `lastError` | `string` | no | — | — | LastError records the last probe error message, if any. |
| `nextTryUnix` | `integer` | no | — | — | NextTryUnix is the Unix timestamp (seconds) when the next probe will run. |
| `signedOut` | `boolean` | no | — | — | SignedOut reports whether the engine probe detected a signed-out state. |
| `state` | `string` | no | — | — | State represents overall auth status summary. |

## status.worker.auth.engines[]

WorkerEngineAuthState describes authentication state for a specific engine.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `engine` | `string` | yes | — | — | Engine name (e.g., opencode, antigravity, claude-code). |
| `state` | `string` | yes | — | — | State of engine authentication. |

## status.worker.capabilities[]

WorkerCapability describes engine capability matrix.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `endpoints` | map[string]`string` | no | — | — | Endpoints maps endpoint keys to support level: native, emulated, or unsupported. |
| `engine` | `string` | yes | — | — | Engine name. |
| `transport` | `string` | no | — | — | Transport mechanism. |

## status.worker.capacity

Capacity holds running and maximum parallel job counts.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `maxParallel` | `integer` | no | — | — | MaxParallel is maximum allowed parallel jobs. |
| `running` | `integer` | no | — | — | Running is current count of running jobs. |

## status.worker.disk

Disk reports total and free disk bytes on worker storage.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `freeBytes` | `integer` | no | — | — | FreeBytes of available storage. |
| `totalBytes` | `integer` | no | — | — | TotalBytes of storage. |

## status.worker.instructions

Instructions reports the state of the worker's global instructions file (state: loaded / not_configured / missing / unreadable), its path and, when loaded, its size in bytes. Contents are never mirrored.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `limitBytes` | `integer` | no | — | — | LimitBytes is the per-file byte limit enforced by the engine, if any. |
| `path` | `string` | no | — | — | Path is the instructions file the worker resolved. |
| `reason` | `string` | no | — | — | Reason explains an unreadable state (directory, permissions,...). |
| `sizeBytes` | `integer` | no | — | — | SizeBytes is the size of the loaded file in bytes. |
| `state` | `string` | yes | — | — | State is loaded, not_configured, missing or unreadable. |

## status.worker.projects[]

WorkerProjectStatus represents a project tracked in the worker.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `branch` | `string` | no | — | — | Branch currently checked out. |
| `head` | `string` | no | — | — | Head commit hash. |
| `jobs` | `integer` | no | — | — | Jobs count for this project. |
| `lastSync` | `string` | no | — | — | LastSync time. |
| `name` | `string` | yes | — | — | Name of the project. |

## status.worker.quota[]

WorkerQuotaStatus represents quota tracking per group/window.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `group` | `string` | yes | — | — | Group name for quota bucket. |
| `remainingPercent` | `integer` | no | — | — | RemainingPercent of quota remaining (0-100). |
| `resetsAt` | `string` | no | — | — | ResetsAt indicates when the quota window resets. |
| `stale` | `boolean` | no | — | — | Stale is true when the window's reset time has already passed: the usage values describe a finished period. |
| `window` | `string` | no | — | — | Window duration label. |

## status.worker.storage

Storage reports the measured use of the persistent volumes (sessions and workspace) against their requested size, plus the use per engine. It is mirrored from the worker's GET /api/v1/info `storage` section.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `engines` | map[string]`integer` | no | — | — | Engines reports measured bytes per engine home (opencode, antigravity, claude-code) and `base` for space not attributed to an engine. |
| `measuredAt` | `string` | no | — | — | MeasuredAt is when the worker last measured the volumes. |
| `sessions` | [status.worker.storage.sessions](#statusworkerstoragesessions) | no | — | — | Sessions is the measured use of the sessions volume. |
| `totalBytes` | `integer` | no | — | — | TotalBytes is the total measured use across both volumes. |
| `workspace` | [status.worker.storage.workspace](#statusworkerstorageworkspace) | no | — | — | Workspace is the measured use of the workspace volume. |

## status.worker.storage.sessions

Sessions is the measured use of the sessions volume.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `requestedBytes` | `integer` | no | — | — | RequestedBytes is the size requested on the volume's claim. |
| `usedBytes` | `integer` | no | — | — | UsedBytes is the number of bytes in use on the volume (sum of file blocks, not following symlinks). |

## status.worker.storage.workspace

Workspace is the measured use of the workspace volume.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `requestedBytes` | `integer` | no | — | — | RequestedBytes is the size requested on the volume's claim. |
| `usedBytes` | `integer` | no | — | — | UsedBytes is the number of bytes in use on the volume (sum of file blocks, not following symlinks). |

