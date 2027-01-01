# Job

Job represents a single job execution. Job is the primary API for users who want to execute AI-powered jobs.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `kj`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: hello-world
  namespace: demo
spec:
  agentRef:
    name: dev-agent
  project: sandbox
  model: opencode/big-pickle
  description: Say hello and list the tools available in this environment.
```

See also: [Jobs](../../user-guide/jobs.md)

## Spec


Spec defines the desired state of Job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `access` | [spec.access](#specaccess) | no | — | — | Access declares the Kubernetes access granted to this Job's own ServiceAccount. The accessed role bindings must exist before the Job starts. The referenced Agent's access is not inherited. |
| `actionRequests` | array of [spec.actionRequests](#specactionrequests) | no | — | max items 100 | ActionRequests is an append-only list of declarative lifecycle/git actions to execute on the worker job. Each request is executed once per unique ID. |
| `addDirs` | array of `string` | no | — | max items 32 | AddDirs specifies additional directories to make available in the job worktree. |
| `agentRef` | [spec.agentRef](#specagentref) | yes | — | — | AgentRef references a running Agent in the same namespace. It is required for a new Job and immutable: a Job stays bound to the Agent that ran it (it matters most for attached jobs, whose lifecycle follows that Agent). |
| `compaction` | [spec.compaction](#speccompaction) | no | — | — | Compaction configures compaction for this Job only. It only carries beforeRetry and overrides the value of the Agent for this Job; a field that is not set follows the Agent. A CronJob reaches it through spec.jobTemplate.spec.compaction. |
| `contexts` | array of [spec.contexts](#speccontexts) | no | — | — | Contexts provides additional context for the job. A context with a mountPath becomes a file or directory of the job's worktree (mountPath is relative to it); a context without one is added to the instructions of the job. The contexts of the Agent apply in addition. A Secret named by a context must be one the Agent uses itself. A context that cannot be resolved fails the Job with reason ContextError. |
| `credentials` | array of [spec.credentials](#speccredentials) | no | — | max items 12 | Credentials attach Secrets of the namespace to this Job only, over the daemon's private per-run directory. They are never mounted into the Agent pod, stored in the state database, or written to logs. |
| `description` | `string` | no | — | — | Description is the job instruction/prompt. This is the primary way to tell the agent what to do. |
| `displayName` | `string` | no | — | max length 128 | DisplayName is a human readable name, shown in the console and CLI. It is independent of the object Name: it may be changed at any time without restarting or renaming the Job. When a Job is created through the server with a display name but no explicit name, the server derives the object Name from the display name. |
| `effort` | `string` | no | — | `low`, `medium`, `high`, `max` | Effort specifies the reasoning effort level (e.g. low, medium, high, max). |
| `fromPatch` | [spec.fromPatch](#specfrompatch) | no | — | — | FromPatch specifies a patch to apply to the repository before the job runs. |
| `fromWorktree` | `string` | no | — | max length 512 | FromWorktree specifies an existing worktree path or job ID to branch from. |
| `gitRef` | `string` | no | — | — | GitRef specifies the git ref (branch, tag, commit) to checkout for the job. |
| `grants` | [spec.grants](#specgrants) | no | — | — | Grants re-expose selected resources (env, roPaths, rwPaths) to a sandboxed Job. |
| `hindsight` | [spec.hindsight](#spechindsight) | no | — | — | Hindsight specifies Hindsight memory parameters for this job. |
| `instructions` | [spec.instructions](#specinstructions) | no | — | — | Instructions selects a ConfigMap key holding instructions for this Job, appended after Agent and Project instructions. |
| `maxRuntime` | `string` | no | — | — | MaxRuntime specifies the maximum runtime for the worker job (maps to max_runtime). If set, takes precedence over Timeout for the worker's max_runtime parameter. |
| `mcpServers` | array of [spec.mcpServers](#specmcpservers) | no | — | — | MCPServers configures MCP servers for this Job. |
| `model` | `string` | yes | — | — | Model specifies the LLM model to use for this job execution. A Job must name one. |
| `plan` | `boolean` | no | — | — | Plan specifies whether the agent should run in plan-only mode. |
| `printTimeout` | `string` | no | — | — | PrintTimeout specifies the timeout for printing job output. |
| `project` | `string` | yes | — | — | Project names the Project this Job belongs to. The Project must be attached to the Agent named in agentRef, otherwise the Job fails with condition reason ProjectNotAttached. |
| `proxy` | `string` | no | — | max length 512 | Proxy specifies an explicit HTTP proxy URL for this job. |
| `repository` | `string` | no | — | — | Repository names one repository of the Project this Job runs on. When empty, the Project must have exactly one repository, otherwise the Job fails with condition reason RepositoryRequired. |
| `sandbox` | `boolean` | no | — | — | Sandbox adds the sandbox of the engine inside the one of kubeadp, which is always on. |
| `skills` | array of [spec.skills](#specskills) | no | — | — | Skills configures external skills for this Job. |
| `stallPolicy` | [spec.stallPolicy](#specstallpolicy) | no | — | — | StallPolicy configures how the controller reacts when a Running Job is stalled (its worker reports the job process alive but idle with no busy child for longer than threshold). When enabled (default), the controller stops the run and retries the same worker job with a short follow-up prompt that keeps the worktree and conversation, backing off between attempts; after maxRetries stalls the Job is aborted and ends Failed with reason JobStalled. Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (workerDefaults.stallPolicy) &gt; KubeadpConfig (workerDefaults.stallPolicy) &gt; built-in defaults. When disabled, the controller only reports the stall (WorkerSyncStale condition + Warning event) exactly as today. |
| `timeout` | `string` | no | — | — | Timeout specifies the maximum duration for job execution (maps to max_runtime). The timeout clock starts when the Job enters the Running phase (status.startTime), not when the Job is created. Queue time (Pending/Queued phases) is excluded. If the Job is still running after this duration, the controller stops it on the worker. The Job transitions to Completed with condition Stopped, reason "Timeout". If not set, the Job runs indefinitely (no timeout). |

## spec.access

Access declares the Kubernetes access granted to this Job's own ServiceAccount. The accessed role bindings must exist before the Job starts. The referenced Agent's access is not inherited.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `roles` | array of [spec.access.roles](#specaccessroles) | no | — | max items 12 | Roles binds existing Roles or ClusterRoles to the run's ServiceAccount. |
| `rules` | array of [spec.access.rules](#specaccessrules) | no | — | max items 12 | Rules declares own permissions rendered as a Role (with namespace) or ClusterRole (without) owned by this object and bound to its ServiceAccount. |

## spec.access.roles[]

AccessRole references an existing Role or ClusterRole whose permissions are granted to the run's ServiceAccount.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `kind` | `string` | yes | — | `Role`, `ClusterRole` | Kind is the role kind: Role or ClusterRole. |
| `name` | `string` | yes | — | min length 1; max length 253 | Name is the name of the Role or ClusterRole. |
| `namespace` | `string` | no | — | min length 1; max length 253 | Namespace is required for a Role. For a ClusterRole it may be set to bind the ClusterRole in that namespace only; when empty the ClusterRole is bound cluster-wide. |

## spec.access.rules[]

AccessRule declares one own permission granted to the run's ServiceAccount. When Namespace is set the operator creates a Role there; without it the operator creates a ClusterRole. Either way the created role is owned by this object and bound to its ServiceAccount only.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `apiGroups` | array of `string` | no | — | — | APIGroups lists the API groups the rule applies to. Empty means the core group. "*" matches all groups. |
| `namespace` | `string` | no | — | min length 1; max length 253 | Namespace is the namespace for a namespaced Role. When empty the rule is rendered as a ClusterRole. |
| `resourceNames` | array of `string` | no | — | — | ResourceNames restricts the rule to the named resource instances. Empty matches all names. |
| `resources` | array of `string` | no | — | — | Resources lists the resources the rule applies to. "*" matches all. |
| `verbs` | array of `string` | no | — | — | Verbs lists the verbs the rule permits. |

## spec.actionRequests[]

JobActionRequest represents a declarative action to execute on a Job's worker job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `by` | `string` | no | — | — | By records the identity that requested this action. |
| `commit` | `string` | no | — | max length 2000 | Commit is the checkpoint to revert to. Empty reverts to the latest committed checkpoint and is the same as the unrevert action. |
| `compact` | `boolean` | no | — | — | Compact controls whether a retry compacts the conversation before it starts. Only used by the retry action: unset follows the rule (the effective compaction.beforeRetry), false starts the retry without a compaction. |
| `exclude` | array of `string` | no | — | — | Exclude excludes these file paths from commit. |
| `files` | array of `string` | no | — | — | Files specifies file paths for discard. |
| `force` | `boolean` | no | — | — | Force forces a clean even when the worker job is still running. |
| `hindsight` | `string` | no | — | `on`, `off` | Hindsight toggles hindsight for a retry (on\|off). off disables hindsight even if the worker has it enabled. |
| `hindsightQuery` | `string` | no | — | max length 2000 | HindsightQuery is a hindsight search query for a retry. |
| `hindsightTurnSync` | `boolean` | no | — | — | HindsightTurnSync controls whether a retry stores its turns as they end. |
| `id` | `string` | yes | — | min length 1; max length 128 | ID is a unique identifier for this action request (e.g. UUID or nonce). The controller executes each ID at most once. |
| `model` | `string` | no | — | — | Model optionally overrides the model for retry or review. |
| `only` | array of `string` | no | — | — | Only restricts commit to these file paths. |
| `prompt` | `string` | no | — | — | Prompt is an optional prompt or message (used by retry, resume, message, fork, commit, revert). For revert it is kept as a fallback for manifests that predate the commit field and is deprecated there. |
| `purgeLog` | `boolean` | no | — | — | PurgeLog also purges the worker job's log on clean. |
| `type` | `string` | yes | — | `retry`, `kill`, `interrupt`, `pause`, `resume`, `message`, `compact`, `fork`, `revert`, `unrevert`, `commit`, `discard`, `review`, `clean` | Type is the action to perform on the worker job. |

## spec.agentRef

AgentRef references a running Agent in the same namespace. It is required for a new Job and immutable: a Job stays bound to the Agent that ran it (it matters most for attached jobs, whose lifecycle follows that Agent).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Agent. |

## spec.compaction

Compaction configures compaction for this Job only. It only carries beforeRetry and overrides the value of the Agent for this Job; a field that is not set follows the Agent. A CronJob reaches it through spec.jobTemplate.spec.compaction.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `beforeRetry` | `boolean` | no | — | — | BeforeRetry compacts the conversation before this Job is continued with a retry. An unset value follows the Agent's compaction.beforeRetry. |

## spec.contexts[]

ContextItem defines context with content and mount path. Used directly in Job/Agent specs to provide additional context for job execution.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMap` | [spec.contexts.configMap](#speccontextsconfigmap) | yes | — | — | ConfigMap context (required when Type == "ConfigMap") |
| `description` | `string` | no | — | — | Description provides human-readable documentation for this context. This is purely for documentation purposes and does not affect behavior. Useful for explaining why a context is included or what it provides. |
| `fileMode` | `integer` | no | — | — | FileMode is the file permission mode for the mounted file (e.g., 0755 for executable scripts). Only applicable when MountPath is specified. If not specified, defaults to 0644. |
| `git` | [spec.contexts.git](#speccontextsgit) | yes | — | — | Git context (required when Type == "Git") |
| `mountPath` | `string` | yes | — | — | MountPath specifies where the content of this context is placed. On an Agent, a relative path is below the workspaceDir of the Agent and an absolute path is used as it is. On a Job, the path is below the worktree of the job. If not specified, the content is added to the instructions of the engine with XML tags. A Runtime context has no path. |
| `name` | `string` | no | — | — | Name is an optional identifier for this context. Used for: - Logging and debugging (clearer error messages) - XML tag generation (contexts without a mountPath) - Context deduplication (same-named contexts can override each other) If not specified, a default name is generated based on the context type and index. |
| `runtime` | object | no | — | — | Runtime context (optional when Type == "Runtime") Enables kubeadp platform awareness. The controller injects a system prompt that explains the runtime environment to the agent. |
| `skill` | [spec.contexts.skill](#speccontextsskill) | yes | — | — | Skill context (required when Type == "Skill") References a Git repository containing SKILL.md files. |
| `text` | `string` | yes | — | — | Text is the text content (required when Type == "Text"). Contains text content defined directly in YAML. |
| `type` | `string` | yes | — | `Text`, `ConfigMap`, `Git`, `Runtime`, `URL`, `Skill` | Type of context source: Text, ConfigMap, Git, Runtime, Secret, or URL. |
| `url` | [spec.contexts.url](#speccontextsurl) | yes | — | — | URL context (required when Type == "URL") Fetches content from a remote HTTP/HTTPS URL at job execution time. |

## spec.contexts.configMap

ConfigMap context (required when Type == "ConfigMap")

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key specifies a single key to mount as a file. If not specified, all keys are mounted as files in the directory. |
| `name` | `string` | yes | — | — | Name of the ConfigMap. |
| `optional` | `boolean` | no | — | — | Optional specifies whether the ConfigMap must exist. |

## spec.contexts.git

Git context (required when Type == "Git")

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest), 0 means full clone. Defaults to 1 for efficiency. |
| `path` | `string` | no | — | — | Path is the path within the repository to mount. Can be a file or directory. If empty, the entire repository is mounted. Note on.git directory: - If Path is empty (entire repo): The mounted directory WILL contain.git/ - If Path is specified (subdirectory): The mounted directory will NOT contain.git/. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. If true, submodules are initialized and cloned along with the repository. Defaults to false (submodules are not cloned). |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. |
| `secretRef` | [spec.contexts.git.secretRef](#speccontextsgitsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. |
| `sync` | [spec.contexts.git.sync](#speccontextsgitsync) | no | — | — | Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote. |

## spec.contexts.git.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.contexts.git.sync

Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled enables periodic sync of the Git repository. When true, the repo-sync sidecar keeps the Git content up to date; without it the repository is refreshed once a day. |
| `interval` | `string` | no | — | — | Interval is the polling interval for checking remote changes. Default: "5m"; the minimum is 30s. |
| `policy` | `string` | no | `HotReload` | `HotReload`, `Rollout` | Policy determines how changes are applied. HotReload (default): the repo-sync sidecar pulls changes in-place, no Pod restart. Rollout is accepted for compatibility and behaves like HotReload. |

## spec.contexts.skill

Skill context (required when Type == "Skill") References a Git repository containing SKILL.md files.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest, default), 0 means full clone. |
| `names` | array of `string` | no | — | — | Names selects specific skill directories under Path. Each name corresponds to a skill folder name containing SKILL.md. If omitted, ALL skills found under Path are included. Each name must be a simple directory name (no path separators or ".." allowed). |
| `path` | `string` | no | — | — | Path is the base directory within the repository where skills are located. For example, "skills/" for the anthropics/skills repo structure, or "engineering/" for domain-organized repos. If omitted, the repository root is used as the base directory. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference to checkout (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. Supported protocols: https://, http://, git@ (SSH). |
| `secretRef` | [spec.contexts.skill.secretRef](#speccontextsskillsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git. |

## spec.contexts.skill.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.contexts.url

URL context (required when Type == "URL") Fetches content from a remote HTTP/HTTPS URL at job execution time.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `headers` | map[string]`string` | no | — | — | Headers specifies HTTP headers to include in the request. Useful for authentication tokens or custom headers. |
| `insecureSkipTLSVerify` | `boolean` | no | — | — | InsecureSkipTLSVerify skips TLS certificate verification. WARNING: This is insecure and should only be used for testing or with self-signed certificates in controlled environments. |
| `secretRef` | [spec.contexts.url.secretRef](#speccontextsurlsecretref) | no | — | — | SecretRef references a Secret containing authentication credentials. The Secret can contain: - "token": Used as Bearer token in Authorization header - "username" + "password": Used for HTTP Basic authentication If both Headers["Authorization"] and SecretRef are specified, SecretRef takes precedence. |
| `source` | `string` | yes | — | max length 2048 | Source is the URL to fetch content from. Must be a valid HTTP or HTTPS URL. Credentials belong in secretRef, an address with user information is refused. |
| `timeout` | `integer` | no | `30` | min 1 | Timeout specifies the request timeout in seconds. Defaults to 30 seconds if not specified. |

## spec.contexts.url.secretRef

SecretRef references a Secret containing authentication credentials. The Secret can contain: - "token": Used as Bearer token in Authorization header - "username" + "password": Used for HTTP Basic authentication If both Headers["Authorization"] and SecretRef are specified, SecretRef takes precedence.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing authentication credentials. |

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

## spec.fromPatch

FromPatch specifies a patch to apply to the repository before the job runs.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMapKeyRef` | [spec.fromPatch.configMapKeyRef](#specfrompatchconfigmapkeyref) | no | — | — | ConfigMapKeyRef selects a key of a ConfigMap containing the patch content. |
| `text` | `string` | no | — | — | Text contains the patch content directly inline. |

## spec.fromPatch.configMapKeyRef

ConfigMapKeyRef selects a key of a ConfigMap containing the patch content.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.grants

Grants re-expose selected resources (env, roPaths, rwPaths) to a sandboxed Job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | array of `string` | no | — | max items 128 | Env lists environment variable names or trailing-star globs passed into the sandbox. |
| `roPaths` | array of `string` | no | — | max items 64 | ROPaths are absolute paths readable inside the sandbox. |
| `rwPaths` | array of `string` | no | — | max items 64 | RWPaths are absolute paths writable inside the sandbox. |

## spec.hindsight

Hindsight specifies Hindsight memory parameters for this job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled toggles Hindsight memory for this job run. |
| `query` | `string` | no | — | — | Query specifies a custom query to prime Hindsight context. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |

## spec.instructions

Instructions selects a ConfigMap key holding instructions for this Job, appended after Agent and Project instructions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.mcpServers[]

MCPServerSpec defines a Model Context Protocol server that is installed from the npm registry and wired into every engine of the Agent. The controller installs the package with the same plugin-init container and shared /plugins volume used for plugins, and passes the server list to the worker, which resolves the package's bin entry and starts it with `node`. Each engine receives the server in its own configuration format (opencode `mcp`, claude-code and antigravity `mcpServers`), so one declaration works for all three engines. Prefer a shared HTTP MCP server when one is available: several Agents then share one running server, and no per-Agent install or process is needed. Use spec.mcpServers for servers that must run next to the Agent (local files, private network, npm-only distribution).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `args` | array of `string` | no | — | max items 32 | Args are passed to the server entry point after it. |
| `env` | map[string]`string` | no | — | — | Env sets environment variables for the server process. The server also inherits the environment of its engine (including the Agent's spec.credentials env vars). |
| `name` | `string` | yes | — | min length 1; max length 63 | Name is the identifier of the MCP server in the engine configuration. Engines list servers under this name; it must be a unique identifier made of letters, digits, hyphens and underscores. |
| `package` | `string` | yes | — | min length 1 | Package is the npm package specifier of the MCP server. Supports standard npm specifier formats: "server-filesystem" — latest version "server-filesystem@0.3.0" — specific version "@org/server-filesystem" — scoped package "@org/server-filesystem@^1.2.0" — version range The package must ship a `bin` entry; the server is started as `node <bin-entry>` from the shared /plugins volume. |

## spec.skills[]

SkillSource defines a source of skills for an agent. Each SkillSource references a Git repository containing SKILL.md files organized as one-folder-per-skill. The controller clones the repository, optionally filters specific skill directories, and auto-injects the mount paths into OpenCode's skills.paths configuration. OpenCode then discovers and loads the skills automatically.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `git` | [spec.skills.git](#specskillsgit) | no | — | — | Git specifies a Git repository containing skills. |
| `name` | `string` | yes | — | min length 1; max length 63 | Name is a unique identifier for this skill source. Used for logging, mount path generation (/skills/\{name\}), and deduplication. Must be a valid DNS label (lowercase alphanumeric with hyphens). |

## spec.skills.git

Git specifies a Git repository containing skills.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest, default), 0 means full clone. |
| `names` | array of `string` | no | — | — | Names selects specific skill directories under Path. Each name corresponds to a skill folder name containing SKILL.md. If omitted, ALL skills found under Path are included. Each name must be a simple directory name (no path separators or ".." allowed). |
| `path` | `string` | no | — | — | Path is the base directory within the repository where skills are located. For example, "skills/" for the anthropics/skills repo structure, or "engineering/" for domain-organized repos. If omitted, the repository root is used as the base directory. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference to checkout (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. Supported protocols: https://, http://, git@ (SSH). |
| `secretRef` | [spec.skills.git.secretRef](#specskillsgitsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git. |

## spec.skills.git.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.stallPolicy

StallPolicy configures how the controller reacts when a Running Job is stalled (its worker reports the job process alive but idle with no busy child for longer than threshold). When enabled (default), the controller stops the run and retries the same worker job with a short follow-up prompt that keeps the worktree and conversation, backing off between attempts; after maxRetries stalls the Job is aborted and ends Failed with reason JobStalled. Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (workerDefaults.stallPolicy) &gt; KubeadpConfig (workerDefaults.stallPolicy) &gt; built-in defaults. When disabled, the controller only reports the stall (WorkerSyncStale condition + Warning event) exactly as today.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `backoff` | `string` | no | — | — | Backoff is the initial delay between detecting a stall and acting on it (stopping the run and retrying). Each further stall doubles the delay up to BackoffMax. Defaults to 1m. |
| `backoffMax` | `string` | no | — | — | BackoffMax caps the backoff delay between stall actions. Defaults to 10m. |
| `enabled` | `boolean` | no | — | — | Enabled toggles automated stall recovery. Defaults to true. When false the controller only flags the stall (WorkerSyncStale condition + Warning event) and never touches the worker job. |
| `maxRetries` | `integer` | no | — | min 0; max 10 | MaxRetries is how many times a stalled job is retried before it is aborted (Failed, reason JobStalled). Defaults to 2. |
| `threshold` | `string` | no | — | — | Threshold is how long a job must be idle (with no busy child process) before it is considered stalled. Defaults to 20m. |

## Status


Status represents the current status of the Job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `access` | [status.access](#statusaccess) | no | — | — | Access reports the observed state of the Kubernetes access granted to this Job's ServiceAccount. |
| `actions` | array of [status.actions](#statusactions) | no | — | — | Actions records the history of executed declarative actionRequests. |
| `agentRef` | [status.agentRef](#statusagentref) | no | — | — | AgentRef is the resolved Agent reference used for this job. Only set when the job was created with agentRef. |
| `completionTime` | `string` | no | — | — | Completion time. |
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Kubernetes standard conditions. |
| `credentials` | array of [status.credentials](#statuscredentials) | no | — | — | Credentials reports the effective per-run credentials and their origins (project or job). Secret values are never stored here. |
| `effective` | [status.effective](#statuseffective) | no | — | — | Effective reports the resolved settings and their origins (job &gt; project &gt; agent &gt; config). |
| `hindsightBank` | `string` | no | — | — | HindsightBank is the effective Hindsight memory bank for this Job (from its Project). |
| `hindsightMemory` | [status.hindsightMemory](#statushindsightmemory) | no | — | — | HindsightMemory reports Hindsight memory save status for this Job. |
| `jobId` | `string` | no | — | — | JobID is the identifier of the worker job this Job is bound to. It is assigned by the worker when the job is started. The Job and the worker job share one lifecycle. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the most recent generation observed by the controller. |
| `phase` | `string` | no | — | `Pending`, `Queued`, `Running`, `Completed`, `Failed` | Execution phase. |
| `queuedAt` | `string` | no | — | — | QueuedAt is when the Job first started to wait for its Agent. It is set the first time the Job is queued (for any reason) and kept unchanged while it keeps waiting, so the Job's place in the FIFO queue is stable across queue-reason changes and across the admission round trip. It is cleared when the Job is admitted to a slot. |
| `quotaNextCheck` | `string` | no | — | — | QuotaNextCheck is when the operator will next re-check the provider quota for this held Job. It is set while the Job is held for provider quota and cleared when the Job is released. It tells the dashboard when the Job can next start on its own. |
| `quotaOverridePending` | `boolean` | no | — | — | QuotaOverridePending is set by admission when the start would be blocked by the provider quota and the override annotation lets it through. It is consumed (event plus the Agent's override counter) when the start actually happens, so each start is recorded exactly once. |
| `session` | [status.session](#statussession) | no | — | — | Session contains information about the OpenCode session created for this Job. Only populated for agentRef Jobs where the session can be resolved. |
| `stall` | [status.stall](#statusstall) | no | — | — | Stall records the operator's stall-recovery state machine. It is written only while stallPolicy.enabled is true and is what lets the controller survive restarts without re-retrying or double-retrying: it is neither reset by worker activity nor by a restart. Worker activity only cancels a pending backoff wait (the fields are left in place). |
| `startTime` | `string` | no | — | — | Start time. |
| `worker` | [status.worker](#statusworker) | no | — | — | Worker holds the state mirrored from the kubeadp-agent worker job. |

## status.access

Access reports the observed state of the Kubernetes access granted to this Job's ServiceAccount.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bindings` | array of [status.access.bindings](#statusaccessbindings) | no | — | — | Bindings is the observed state of each requested role binding and rule. |
| `serviceAccountName` | `string` | no | — | — | ServiceAccountName is the ServiceAccount created for the run. |

## status.access.bindings[]

AccessBinding describes the observed state of one role binding or own-rule.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `kind` | `string` | yes | — | `Role`, `ClusterRole` | Kind is the role kind for a role binding, or "Role"/"ClusterRole" for an own rule depending on whether the rule carries a namespace. |
| `name` | `string` | yes | — | — | Name is the Role or ClusterRole name. |
| `namespace` | `string` | no | — | — | Namespace is the namespace in which a Role is bound, or the namespace in which a ClusterRole is bound; empty for a cluster-wide binding. |
| `reason` | `string` | no | — | — | Reason explains a refused or pending state. |
| `state` | `string` | yes | — | `granted`, `pending`, `refused` | State is granted, pending or refused. |

## status.actions[]

JobAction records an administrative action performed on a job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `by` | `string` | no | — | — | By indicates the identity that initiated the action. |
| `error` | `string` | no | — | — | Error message if the action failed. |
| `id` | `string` | no | — | — | ID is the unique identifier from the JobActionRequest. |
| `result` | `string` | no | — | — | Result summary of the action. |
| `time` | `string` | yes | — | — | Time when the action was executed. |
| `type` | `string` | yes | — | — | Type of action (e.g. retry, kill, commit, discard, review, interrupt, pause). |

## status.agentRef

AgentRef is the resolved Agent reference used for this job. Only set when the job was created with agentRef.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Agent. |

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

## status.credentials[]

RunCredentialStatus reports the effective metadata and origin of a credential delivered to a single run. Secret values are never stored here.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | `string` | no | — | — | Env is the environment variable name exposed to the run, if any. |
| `key` | `string` | no | — | — | Key is the referenced Secret key, if a single key was selected. |
| `message` | `string` | no | — | — | Message explains a pending, missing, or invalid credential (never a value). |
| `mountPath` | `string` | no | — | — | MountPath is the requested file or directory path, if any. |
| `name` | `string` | yes | — | — | Name is the credential name. |
| `origin` | `string` | yes | — | — | Origin records whether the credential came from project, session, or job. |
| `secretName` | `string` | yes | — | — | SecretName is the referenced Kubernetes Secret name. |
| `state` | `string` | yes | — | — | State is the delivery state of this credential. |

## status.effective

Effective reports the resolved settings and their origins (job &gt; project &gt; agent &gt; config).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `contexts` | array of [status.effective.contexts](#statuseffectivecontexts) | no | — | — | Contexts lists effective context names and their origins. |
| `credentials` | array of [status.effective.credentials](#statuseffectivecredentials) | no | — | — | Credentials lists effective credential names and their origins. |
| `grants` | [status.effective.grants](#statuseffectivegrants) | no | — | — | Grants lists the effective sandbox grants (names/paths only, never values). |
| `grantsOrigin` | `string` | no | — | — | GrantsOrigin reports which layer supplied the effective sandbox grants, if any. |
| `instructionsOrigins` | array of `string` | no | — | — | InstructionsOrigins lists the instruction layers joined in order (agent, project, run). |
| `mcpServers` | array of [status.effective.mcpServers](#statuseffectivemcpservers) | no | — | — | MCPServers lists effective MCP server names and their origins. |
| `skills` | array of [status.effective.skills](#statuseffectiveskills) | no | — | — | Skills lists effective skill names and their origins. |

## status.effective.contexts[]

RunSettingEntry records the name and winning origin of one merged list entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name is the entry identifier (credential, context, skill, or MCP server name). |
| `origin` | `string` | yes | — | — | Origin is the layer that supplied the winning entry. |

## status.effective.credentials[]

RunSettingEntry records the name and winning origin of one merged list entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name is the entry identifier (credential, context, skill, or MCP server name). |
| `origin` | `string` | yes | — | — | Origin is the layer that supplied the winning entry. |

## status.effective.grants

Grants lists the effective sandbox grants (names/paths only, never values).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | array of `string` | no | — | max items 128 | Env lists environment variable names or trailing-star globs passed into the sandbox. |
| `roPaths` | array of `string` | no | — | max items 64 | ROPaths are absolute paths readable inside the sandbox. |
| `rwPaths` | array of `string` | no | — | max items 64 | RWPaths are absolute paths writable inside the sandbox. |

## status.effective.mcpServers[]

RunSettingEntry records the name and winning origin of one merged list entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name is the entry identifier (credential, context, skill, or MCP server name). |
| `origin` | `string` | yes | — | — | Origin is the layer that supplied the winning entry. |

## status.effective.skills[]

RunSettingEntry records the name and winning origin of one merged list entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name is the entry identifier (credential, context, skill, or MCP server name). |
| `origin` | `string` | yes | — | — | Origin is the layer that supplied the winning entry. |

## status.hindsightMemory

HindsightMemory reports Hindsight memory save status for this Job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bank` | `string` | no | — | — | Bank is the Hindsight memory bank targeted by the most recent save. |
| `lastError` | `string` | no | — | — | LastError is the most recent save error, if any. |
| `lastSuccessfulSave` | `string` | no | — | — | LastSuccessfulSave is the RFC3339 time of the last successful save. |
| `waitingItems` | `integer` | no | — | — | WaitingItems is the number of documents waiting to be sent. |

## status.session

Session contains information about the OpenCode session created for this Job. Only populated for agentRef Jobs where the session can be resolved.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `id` | `string` | no | — | — | ID is the OpenCode session ID (e.g., "ses_ff34a1b2..."). |
| `summary` | [status.session.summary](#statussessionsummary) | no | — | — | Summary is populated when the Job completes with session statistics. |
| `title` | `string` | no | — | — | Title is the session title used when creating the session. Format: "kubeadp/&lt;namespace&gt;/&lt;job-name&gt;". |

## status.session.summary

Summary is populated when the Job completes with session statistics.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `additions` | `integer` | no | — | — | Additions is the total lines added. |
| `cost` | `string` | no | — | — | Cost is the total estimated cost in USD (as string for precision). |
| `deletions` | `integer` | no | — | — | Deletions is the total lines deleted. |
| `filesChanged` | `integer` | no | — | — | FilesChanged is the number of files modified during the session. |
| `messageCount` | `integer` | no | — | — | MessageCount is the total number of messages in the session. |
| `tokenUsage` | [status.session.summary.tokenUsage](#statussessionsummarytokenusage) | no | — | — | TokenUsage is the total token consumption. |

## status.session.summary.tokenUsage

TokenUsage is the total token consumption.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `cache` | `integer` | no | — | — | Cache tokens (cache hits). |
| `input` | `integer` | no | — | — | Input tokens consumed. |
| `output` | `integer` | no | — | — | Output tokens generated. |
| `reasoning` | `integer` | no | — | — | Reasoning tokens used (for models that support reasoning). |

## status.stall

Stall records the operator's stall-recovery state machine. It is written only while stallPolicy.enabled is true and is what lets the controller survive restarts without re-retrying or double-retrying: it is neither reset by worker activity nor by a restart. Worker activity only cancels a pending backoff wait (the fields are left in place).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `abortedAt` | `string` | no | — | — | AbortedAt is when the Job was aborted because attempts exceeded maxRetries. The Job ends Failed with reason JobStalled. |
| `attempt` | `integer` | no | — | — | Attempt is how many stall reactions have been performed so far (each = one stop-run-and-retry). Starts at 0 while still within the first backoff wait; incremented after each retry is issued. When Attempt &gt; maxRetries was reached the job is aborted. |
| `enabled` | `boolean` | no | — | — | Enabled is the resolved stallPolicy.enabled for this Job (from Job &gt; Agent &gt; config &gt; default). It is recorded so the status readers (dashboard, CLI) can show the effective behaviour. |
| `lastRecoveredAt` | `string` | no | — | — | LastRecoveredAt is when worker activity cancelled a pending backoff wait (the stall resolved on its own). Kept for audit. |
| `lastStalledAt` | `string` | no | — | — | LastStalledAt is when the stall was first detected for the current attempt (the start of the current backoff wait). |
| `maxRetries` | `integer` | no | — | — | MaxRetries is the resolved stallPolicy.maxRetries. |
| `message` | `string` | no | — | — | Message is a short human-readable description of the current state. |
| `nextActionAt` | `string` | no | — | — | NextActionAt is when the next stall action (stop-run-and-retry, or abort) is due. It is nil while the job is not waiting on a stall. |
| `phase` | `string` | no | — | — | Phase is the stall state machine phase: "" (inactive), "Waiting", "Recovered", "Restarting", "Aborted". |

## status.worker

Worker holds the state mirrored from the kubeadp-agent worker job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bootId` | `string` | no | — | — | BootID is the worker boot_id observed when this job status was fetched. |
| `branch` | `string` | no | — | — | Branch created for this job worktree. |
| `commit` | `string` | no | — | — | Commit hash produced by this job. |
| `commits` | array of `string` | no | — | — | Commits lists commit SHAs produced by this job. |
| `conversationId` | `string` | no | — | — | ConversationID associated with this job run. |
| `cost` | `string` | no | — | — | Cost is the estimated cost in USD (as string for precision). |
| `deliveredMessages` | array of [status.worker.deliveredMessages](#statusworkerdeliveredmessages) | no | — | — | DeliveredMessages records the recent queue messages that were injected into a turn, with the channel they went out on and when. |
| `diff` | [status.worker.diff](#statusworkerdiff) | no | — | — | Diff summarizes files changed, additions and deletions. |
| `elapsedSeconds` | `integer` | no | — | — | ElapsedSeconds is the duration of job execution in seconds. |
| `engine` | `string` | no | — | — | Engine executing this job (e.g. opencode, antigravity, claude-code). |
| `finishedAt` | `string` | no | — | — | FinishedAt is when the job finished on the worker. |
| `lastAction` | [status.worker.lastAction](#statusworkerlastaction) | no | — | — | LastAction records the last action performed on this job. |
| `live` | [status.worker.live](#statusworkerlive) | no | — | — | Live summarizes the worker's liveness evidence for this job. |
| `model` | `string` | no | — | — | Model used for execution. |
| `observedAt` | `string` | no | — | — | ObservedAt is when the controller last observed this job on the worker. |
| `pausedAt` | `string` | no | — | — | PausedAt is when the controller first saw the job paused. It is unset while the job runs. |
| `pendingPermissions` | `integer` | no | — | — | PendingPermissions count awaiting approval. |
| `queuedMessages` | array of [status.worker.queuedMessages](#statusworkerqueuedmessages) | no | — | — | QueuedMessages are messages queued for this job that have not yet been injected into a turn; they are delivered at the next resume or retry. |
| `reason` | `string` | no | — | — | Reason is the worker-reported termination reason for a terminal job (for example why a job was interrupted or failed), surfaced from the worker's job record. |
| `result` | `string` | no | — | — | Result is the job's final response summary text (size-capped). |
| `startedAt` | `string` | no | — | — | StartedAt is when the job started on the worker. |
| `status` | `string` | no | — | `running`, `waiting`, `paused`, `interrupted`, `done`, `failed`, `self-terminated`, `killed`, `incomplete`, `quota-exhausted`, `lost` | Status of the job on the worker daemon. It is unset until the controller has heard from the worker (a status written before that would be rejected by the enum below and block every later status update of the Job). |
| `todo` | array of [status.worker.todo](#statusworkertodo) | no | — | — | Todo items reported by the agent. |
| `usage` | [status.worker.usage](#statusworkerusage) | no | — | — | Usage holds token usage for this job. |
| `worktree` | `string` | no | — | — | Worktree directory path on the worker filesystem. |

## status.worker.deliveredMessages[]

WorkerDeliveredMessage is a queue message that was injected into a turn.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `at` | `integer` | yes | — | — | At is the Unix seconds the message was injected. |
| `channel` | `string` | yes | — | — | Channel is how the message reached the engine (store, resume, drain, turn). |

## status.worker.diff

Diff summarizes files changed, additions and deletions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `additions` | `integer` | no | — | — | Additions line count. |
| `deletions` | `integer` | no | — | — | Deletions line count. |
| `files` | `integer` | no | — | — | Files modified count. |

## status.worker.lastAction

LastAction records the last action performed on this job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `by` | `string` | no | — | — | By indicates the identity that initiated the action. |
| `error` | `string` | no | — | — | Error message if the action failed. |
| `id` | `string` | no | — | — | ID is the unique identifier from the JobActionRequest. |
| `result` | `string` | no | — | — | Result summary of the action. |
| `time` | `string` | yes | — | — | Time when the action was executed. |
| `type` | `string` | yes | — | — | Type of action (e.g. retry, kill, commit, discard, review, interrupt, pause). |

## status.worker.live

Live summarizes the worker's liveness evidence for this job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `childCount` | `integer` | no | — | — | ChildCount is the number of live (non-zombie) descendant processes observed at the sample time, when known. |
| `compacting` | `boolean` | no | — | — | Compacting is true while the worker compacts the conversation before a retry starts. The Job is running and holds its slot, but has no process yet. |
| `hasBusyChild` | `boolean` | no | — | — | HasBusyChild reports whether the worker observed at least one live (non-zombie) descendant process of the job process at the sample time. A job with a busy child is never considered stalled even when idle: the child is the evidence of ongoing work. Nil means the worker could not assess children (e.g. /proc unavailable) -- then stall detection falls back to the idle-time rule and treats the job conservatively. |
| `lastActivityAt` | `string` | no | — | — | LastActivityAt is the last time the worker observed activity for the job. |
| `pidAlive` | `boolean` | no | — | — | PIDAlive reports whether the worker process is alive, when known. |
| `pidStartTimeMatch` | `boolean` | no | — | — | PIDStartTimeMatch reports whether the process start time matches the recorded job. |

## status.worker.queuedMessages[]

WorkerQueuedMessage is a message queued for a job, awaiting its next turn.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `messageId` | `string` | yes | — | — | MessageID is the queue entry id minted by the worker. |
| `queuedAt` | `integer` | yes | — | — | QueuedAt is the Unix seconds the message was queued. |

## status.worker.todo[]

TodoItemStatus represents a todo item returned from the running agent.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `content` | `string` | yes | — | — | Content of the todo item. |
| `status` | `string` | no | — | — | Status of the todo item (e.g. pending, in_progress, done). |

## status.worker.usage

Usage holds token usage for this job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `cache` | `integer` | no | — | — | Cache tokens (cache hits). |
| `input` | `integer` | no | — | — | Input tokens consumed. |
| `output` | `integer` | no | — | — | Output tokens generated. |
| `reasoning` | `integer` | no | — | — | Reasoning tokens used (for models that support reasoning). |

