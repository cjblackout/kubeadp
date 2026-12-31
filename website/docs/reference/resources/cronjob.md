# CronJob

CronJob defines a scheduled Job execution. CronJob is a Job factory that creates Job objects on a cron schedule. It is analogous to Kubernetes CronJob, but creates Jobs instead of Jobs.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `kcj`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: nightly-deps
  namespace: demo
spec:
  schedule: "0 2 * * 1-5"
  timeZone: Europe/Berlin
  concurrencyPolicy: Forbid
  maxRetainedJobs: 10
  jobTemplate:
    spec:
      agentRef:
        name: backend
      project: web-app
      model: opencode/big-pickle
      description: Check for security updates in dependencies and summarize findings.
```

See also: [Cron jobs](../../user-guide/cron-jobs.md)

## Spec


Spec defines the desired state of CronJob.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `concurrencyPolicy` | `string` | no | `Forbid` | `Allow`, `Forbid`, `Replace` | ConcurrencyPolicy specifies how to handle concurrent executions of Jobs created by this CronJob. - "Allow": allows concurrent Job executions (multiple Jobs can run simultaneously) - "Forbid": skips the new Job if the previous one is still running (default) - "Replace": stops the running Job and creates a new one. |
| `jobTemplate` | [spec.jobTemplate](#specjobtemplate) | yes | — | — | JobTemplate is the template for Jobs created by this CronJob. |
| `maxRetainedJobs` | `integer` | no | `10` | min 1 | MaxRetainedJobs is the maximum number of child Jobs (in any state) that can exist for this CronJob. When the limit is reached, new scheduled Jobs are skipped until existing Jobs are cleaned up (by global KubeadpConfig cleanup or manual deletion). This acts as a safety valve to prevent unbounded Job accumulation. Defaults to 10. |
| `schedule` | `string` | yes | — | — | Schedule in Cron format. Uses standard 5-field cron syntax: minute hour day-of-month month day-of-week. |
| `skipOnFailure` | `boolean` | no | — | — | SkipOnFailure controls what happens when a scheduled run is refused at submission, for example by the provider-quota admission check. When true, a refused run creates no Job and is recorded on the CronJob (condition and event) with the refusal message; the next scheduled run tries again. When false (the default), the Job is created as usual and the provider-quota gate at job start applies (a Warn-mode Job is held, a Strict-mode Job fails). |
| `startingDeadlineSeconds` | `integer` | no | — | min 0 | StartingDeadlineSeconds is the deadline in seconds for starting the Job if it misses its scheduled time for any reason. Missed Jobs past this deadline are counted as missed and skipped. If not specified, there is no deadline. |
| `suspend` | `boolean` | no | — | — | Suspend tells the controller to suspend subsequent executions. Existing running Jobs are not affected. Defaults to false. |
| `timeZone` | `string` | no | — | — | TimeZone is the IANA timezone for the cron schedule. If not specified, UTC is used. |

## spec.jobTemplate

JobTemplate is the template for Jobs created by this CronJob.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `metadata` | [spec.jobTemplate.metadata](#specjobtemplatemetadata) | no | — | — | Metadata is the metadata to apply to created Jobs. Only labels and annotations are supported. |
| `spec` | [spec.jobTemplate.spec](#specjobtemplatespec) | yes | — | — | Spec is the JobSpec for created Jobs. |

## spec.jobTemplate.metadata

Metadata is the metadata to apply to created Jobs. Only labels and annotations are supported.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `annotations` | map[string]`string` | no | — | — | Annotations to apply to the created Job. |
| `labels` | map[string]`string` | no | — | — | Labels to apply to the created Job. |

## spec.jobTemplate.spec

Spec is the JobSpec for created Jobs.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `access` | [spec.jobTemplate.spec.access](#specjobtemplatespecaccess) | no | — | — | Access declares the Kubernetes access granted to this Job's own ServiceAccount. The accessed role bindings must exist before the Job starts. The referenced Agent's access is not inherited. |
| `actionRequests` | array of [spec.jobTemplate.spec.actionRequests](#specjobtemplatespecactionrequests) | no | — | max items 100 | ActionRequests is an append-only list of declarative lifecycle/git actions to execute on the worker job. Each request is executed once per unique ID. |
| `addDirs` | array of `string` | no | — | max items 32 | AddDirs specifies additional directories to make available in the job worktree. |
| `agentRef` | [spec.jobTemplate.spec.agentRef](#specjobtemplatespecagentref) | yes | — | — | AgentRef references a running Agent in the same namespace. It is required for a new Job and immutable: a Job stays bound to the Agent that ran it (it matters most for attached jobs, whose lifecycle follows that Agent). |
| `compaction` | [spec.jobTemplate.spec.compaction](#specjobtemplatespeccompaction) | no | — | — | Compaction configures compaction for this Job only. It only carries beforeRetry and overrides the value of the Agent for this Job; a field that is not set follows the Agent. A CronJob reaches it through spec.jobTemplate.spec.compaction. |
| `contexts` | array of [spec.jobTemplate.spec.contexts](#specjobtemplatespeccontexts) | no | — | — | Contexts provides additional context for the job. A context with a mountPath becomes a file or directory of the job's worktree (mountPath is relative to it); a context without one is added to the instructions of the job. The contexts of the Agent apply in addition. A Secret named by a context must be one the Agent uses itself. A context that cannot be resolved fails the Job with reason ContextError. |
| `credentials` | array of [spec.jobTemplate.spec.credentials](#specjobtemplatespeccredentials) | no | — | max items 12 | Credentials attach Secrets of the namespace to this Job only, over the daemon's private per-run directory. They are never mounted into the Agent pod, stored in the state database, or written to logs. |
| `description` | `string` | no | — | — | Description is the job instruction/prompt. This is the primary way to tell the agent what to do. |
| `displayName` | `string` | no | — | max length 128 | DisplayName is a human readable name, shown in the console and CLI. It is independent of the object Name: it may be changed at any time without restarting or renaming the Job. When a Job is created through the server with a display name but no explicit name, the server derives the object Name from the display name. |
| `effort` | `string` | no | — | `low`, `medium`, `high`, `max` | Effort specifies the reasoning effort level (e.g. low, medium, high, max). |
| `fromPatch` | [spec.jobTemplate.spec.fromPatch](#specjobtemplatespecfrompatch) | no | — | — | FromPatch specifies a patch to apply to the repository before the job runs. |
| `fromWorktree` | `string` | no | — | max length 512 | FromWorktree specifies an existing worktree path or job ID to branch from. |
| `gitRef` | `string` | no | — | — | GitRef specifies the git ref (branch, tag, commit) to checkout for the job. |
| `grants` | [spec.jobTemplate.spec.grants](#specjobtemplatespecgrants) | no | — | — | Grants re-expose selected resources (env, roPaths, rwPaths) to a sandboxed Job. |
| `hindsight` | [spec.jobTemplate.spec.hindsight](#specjobtemplatespechindsight) | no | — | — | Hindsight specifies Hindsight memory parameters for this job. |
| `instructions` | [spec.jobTemplate.spec.instructions](#specjobtemplatespecinstructions) | no | — | — | Instructions selects a ConfigMap key holding instructions for this Job, appended after Agent and Project instructions. |
| `maxRuntime` | `string` | no | — | — | MaxRuntime specifies the maximum runtime for the worker job (maps to max_runtime). If set, takes precedence over Timeout for the worker's max_runtime parameter. |
| `mcpServers` | array of [spec.jobTemplate.spec.mcpServers](#specjobtemplatespecmcpservers) | no | — | — | MCPServers configures MCP servers for this Job. |
| `model` | `string` | yes | — | — | Model specifies the LLM model to use for this job execution. A Job must name one. |
| `plan` | `boolean` | no | — | — | Plan specifies whether the agent should run in plan-only mode. |
| `printTimeout` | `string` | no | — | — | PrintTimeout specifies the timeout for printing job output. |
| `project` | `string` | yes | — | — | Project names the Project this Job belongs to. The Project must be attached to the Agent named in agentRef, otherwise the Job fails with condition reason ProjectNotAttached. |
| `proxy` | `string` | no | — | max length 512 | Proxy specifies an explicit HTTP proxy URL for this job. |
| `repository` | `string` | no | — | — | Repository names one repository of the Project this Job runs on. When empty, the Project must have exactly one repository, otherwise the Job fails with condition reason RepositoryRequired. |
| `sandbox` | `boolean` | no | — | — | Sandbox adds the sandbox of the engine inside the one of kubeadp, which is always on. |
| `skills` | array of [spec.jobTemplate.spec.skills](#specjobtemplatespecskills) | no | — | — | Skills configures external skills for this Job. |
| `stallPolicy` | [spec.jobTemplate.spec.stallPolicy](#specjobtemplatespecstallpolicy) | no | — | — | StallPolicy configures how the controller reacts when a Running Job is stalled (its worker reports the job process alive but idle with no busy child for longer than threshold). When enabled (default), the controller stops the run and retries the same worker job with a short follow-up prompt that keeps the worktree and conversation, backing off between attempts; after maxRetries stalls the Job is aborted and ends Failed with reason JobStalled. Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (workerDefaults.stallPolicy) &gt; KubeadpConfig (workerDefaults.stallPolicy) &gt; built-in defaults. When disabled, the controller only reports the stall (WorkerSyncStale condition + Warning event) exactly as today. |
| `timeout` | `string` | no | — | — | Timeout specifies the maximum duration for job execution (maps to max_runtime). The timeout clock starts when the Job enters the Running phase (status.startTime), not when the Job is created. Queue time (Pending/Queued phases) is excluded. If the Job is still running after this duration, the controller stops it on the worker. The Job transitions to Completed with condition Stopped, reason "Timeout". If not set, the Job runs indefinitely (no timeout). |

## spec.jobTemplate.spec.access

Access declares the Kubernetes access granted to this Job's own ServiceAccount. The accessed role bindings must exist before the Job starts. The referenced Agent's access is not inherited.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `roles` | array of [spec.jobTemplate.spec.access.roles](#specjobtemplatespecaccessroles) | no | — | max items 12 | Roles binds existing Roles or ClusterRoles to the run's ServiceAccount. |
| `rules` | array of [spec.jobTemplate.spec.access.rules](#specjobtemplatespecaccessrules) | no | — | max items 12 | Rules declares own permissions rendered as a Role (with namespace) or ClusterRole (without) owned by this object and bound to its ServiceAccount. |

## spec.jobTemplate.spec.access.roles[]

AccessRole references an existing Role or ClusterRole whose permissions are granted to the run's ServiceAccount.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `kind` | `string` | yes | — | `Role`, `ClusterRole` | Kind is the role kind: Role or ClusterRole. |
| `name` | `string` | yes | — | min length 1; max length 253 | Name is the name of the Role or ClusterRole. |
| `namespace` | `string` | no | — | min length 1; max length 253 | Namespace is required for a Role. For a ClusterRole it may be set to bind the ClusterRole in that namespace only; when empty the ClusterRole is bound cluster-wide. |

## spec.jobTemplate.spec.access.rules[]

AccessRule declares one own permission granted to the run's ServiceAccount. When Namespace is set the operator creates a Role there; without it the operator creates a ClusterRole. Either way the created role is owned by this object and bound to its ServiceAccount only.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `apiGroups` | array of `string` | no | — | — | APIGroups lists the API groups the rule applies to. Empty means the core group. "*" matches all groups. |
| `namespace` | `string` | no | — | min length 1; max length 253 | Namespace is the namespace for a namespaced Role. When empty the rule is rendered as a ClusterRole. |
| `resourceNames` | array of `string` | no | — | — | ResourceNames restricts the rule to the named resource instances. Empty matches all names. |
| `resources` | array of `string` | no | — | — | Resources lists the resources the rule applies to. "*" matches all. |
| `verbs` | array of `string` | no | — | — | Verbs lists the verbs the rule permits. |

## spec.jobTemplate.spec.actionRequests[]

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

## spec.jobTemplate.spec.agentRef

AgentRef references a running Agent in the same namespace. It is required for a new Job and immutable: a Job stays bound to the Agent that ran it (it matters most for attached jobs, whose lifecycle follows that Agent).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Agent. |

## spec.jobTemplate.spec.compaction

Compaction configures compaction for this Job only. It only carries beforeRetry and overrides the value of the Agent for this Job; a field that is not set follows the Agent. A CronJob reaches it through spec.jobTemplate.spec.compaction.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `beforeRetry` | `boolean` | no | — | — | BeforeRetry compacts the conversation before this Job is continued with a retry. An unset value follows the Agent's compaction.beforeRetry. |

## spec.jobTemplate.spec.contexts[]

ContextItem defines context with content and mount path. Used directly in Job/Agent specs to provide additional context for job execution.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMap` | [spec.jobTemplate.spec.contexts.configMap](#specjobtemplatespeccontextsconfigmap) | yes | — | — | ConfigMap context (required when Type == "ConfigMap") |
| `description` | `string` | no | — | — | Description provides human-readable documentation for this context. This is purely for documentation purposes and does not affect behavior. Useful for explaining why a context is included or what it provides. |
| `fileMode` | `integer` | no | — | — | FileMode is the file permission mode for the mounted file (e.g., 0755 for executable scripts). Only applicable when MountPath is specified. If not specified, defaults to 0644. |
| `git` | [spec.jobTemplate.spec.contexts.git](#specjobtemplatespeccontextsgit) | yes | — | — | Git context (required when Type == "Git") |
| `mountPath` | `string` | yes | — | — | MountPath specifies where the content of this context is placed. On an Agent, a relative path is below the workspaceDir of the Agent and an absolute path is used as it is. On a Job, the path is below the worktree of the job. If not specified, the content is added to the instructions of the engine with XML tags. A Runtime context has no path. |
| `name` | `string` | no | — | — | Name is an optional identifier for this context. Used for: - Logging and debugging (clearer error messages) - XML tag generation (contexts without a mountPath) - Context deduplication (same-named contexts can override each other) If not specified, a default name is generated based on the context type and index. |
| `runtime` | object | no | — | — | Runtime context (optional when Type == "Runtime") Enables kubeadp platform awareness. The controller injects a system prompt that explains the runtime environment to the agent. |
| `skill` | [spec.jobTemplate.spec.contexts.skill](#specjobtemplatespeccontextsskill) | yes | — | — | Skill context (required when Type == "Skill") References a Git repository containing SKILL.md files. |
| `text` | `string` | yes | — | — | Text is the text content (required when Type == "Text"). Contains text content defined directly in YAML. |
| `type` | `string` | yes | — | `Text`, `ConfigMap`, `Git`, `Runtime`, `URL`, `Skill` | Type of context source: Text, ConfigMap, Git, Runtime, Secret, or URL. |
| `url` | [spec.jobTemplate.spec.contexts.url](#specjobtemplatespeccontextsurl) | yes | — | — | URL context (required when Type == "URL") Fetches content from a remote HTTP/HTTPS URL at job execution time. |

## spec.jobTemplate.spec.contexts.configMap

ConfigMap context (required when Type == "ConfigMap")

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key specifies a single key to mount as a file. If not specified, all keys are mounted as files in the directory. |
| `name` | `string` | yes | — | — | Name of the ConfigMap. |
| `optional` | `boolean` | no | — | — | Optional specifies whether the ConfigMap must exist. |

## spec.jobTemplate.spec.contexts.git

Git context (required when Type == "Git")

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest), 0 means full clone. Defaults to 1 for efficiency. |
| `path` | `string` | no | — | — | Path is the path within the repository to mount. Can be a file or directory. If empty, the entire repository is mounted. Note on.git directory: - If Path is empty (entire repo): The mounted directory WILL contain.git/ - If Path is specified (subdirectory): The mounted directory will NOT contain.git/. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. If true, submodules are initialized and cloned along with the repository. Defaults to false (submodules are not cloned). |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. |
| `secretRef` | [spec.jobTemplate.spec.contexts.git.secretRef](#specjobtemplatespeccontextsgitsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. |
| `sync` | [spec.jobTemplate.spec.contexts.git.sync](#specjobtemplatespeccontextsgitsync) | no | — | — | Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote. |

## spec.jobTemplate.spec.contexts.git.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.jobTemplate.spec.contexts.git.sync

Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled enables periodic sync of the Git repository. When true, the repo-sync sidecar keeps the Git content up to date; without it the repository is refreshed once a day. |
| `interval` | `string` | no | — | — | Interval is the polling interval for checking remote changes. Default: "5m"; the minimum is 30s. |
| `policy` | `string` | no | `HotReload` | `HotReload`, `Rollout` | Policy determines how changes are applied. HotReload (default): the repo-sync sidecar pulls changes in-place, no Pod restart. Rollout is accepted for compatibility and behaves like HotReload. |

## spec.jobTemplate.spec.contexts.skill

Skill context (required when Type == "Skill") References a Git repository containing SKILL.md files.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest, default), 0 means full clone. |
| `names` | array of `string` | no | — | — | Names selects specific skill directories under Path. Each name corresponds to a skill folder name containing SKILL.md. If omitted, ALL skills found under Path are included. Each name must be a simple directory name (no path separators or ".." allowed). |
| `path` | `string` | no | — | — | Path is the base directory within the repository where skills are located. For example, "skills/" for the anthropics/skills repo structure, or "engineering/" for domain-organized repos. If omitted, the repository root is used as the base directory. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference to checkout (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. Supported protocols: https://, http://, git@ (SSH). |
| `secretRef` | [spec.jobTemplate.spec.contexts.skill.secretRef](#specjobtemplatespeccontextsskillsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git. |

## spec.jobTemplate.spec.contexts.skill.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.jobTemplate.spec.contexts.url

URL context (required when Type == "URL") Fetches content from a remote HTTP/HTTPS URL at job execution time.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `headers` | map[string]`string` | no | — | — | Headers specifies HTTP headers to include in the request. Useful for authentication tokens or custom headers. |
| `insecureSkipTLSVerify` | `boolean` | no | — | — | InsecureSkipTLSVerify skips TLS certificate verification. WARNING: This is insecure and should only be used for testing or with self-signed certificates in controlled environments. |
| `secretRef` | [spec.jobTemplate.spec.contexts.url.secretRef](#specjobtemplatespeccontextsurlsecretref) | no | — | — | SecretRef references a Secret containing authentication credentials. The Secret can contain: - "token": Used as Bearer token in Authorization header - "username" + "password": Used for HTTP Basic authentication If both Headers["Authorization"] and SecretRef are specified, SecretRef takes precedence. |
| `source` | `string` | yes | — | max length 2048 | Source is the URL to fetch content from. Must be a valid HTTP or HTTPS URL. Credentials belong in secretRef, an address with user information is refused. |
| `timeout` | `integer` | no | `30` | min 1 | Timeout specifies the request timeout in seconds. Defaults to 30 seconds if not specified. |

## spec.jobTemplate.spec.contexts.url.secretRef

SecretRef references a Secret containing authentication credentials. The Secret can contain: - "token": Used as Bearer token in Authorization header - "username" + "password": Used for HTTP Basic authentication If both Headers["Authorization"] and SecretRef are specified, SecretRef takes precedence.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing authentication credentials. |

## spec.jobTemplate.spec.credentials[]

Credential represents a secret that should be available to the agent. Each credential references a Kubernetes Secret and specifies how to expose it. Mounting behavior depends on whether SecretRef.Key is specified: 1. No Key specified + No MountPath: entire Secret as environment variables 2. No Key specified + MountPath: entire Secret as directory (each key becomes a file) 3. Key specified + Env: single key as environment variable 4. Key specified + MountPath: single key as file.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | `string` | no | — | — | Env specifies the environment variable name to expose the secret value. Only applicable when SecretRef.Key is specified. If specified, the secret key's value is set as this environment variable. |
| `fileMode` | `integer` | no | — | — | FileMode specifies the permission mode for mounted files. Only applicable when MountPath is specified. Defaults to 0600 (read/write for owner only) for security. Use 0400 for read-only files like SSH keys. |
| `mountPath` | `string` | no | — | — | MountPath specifies where to mount the secret. - If SecretRef.Key is specified: mounts the single key's value as a file at this path. |
| `name` | `string` | yes | — | — | Name is a descriptive name for this credential (for documentation purposes). |
| `secretRef` | [spec.jobTemplate.spec.credentials.secretRef](#specjobtemplatespeccredentialssecretref) | yes | — | — | SecretRef references the Kubernetes Secret containing the credential. |

## spec.jobTemplate.spec.credentials.secretRef

SecretRef references the Kubernetes Secret containing the credential.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | no | — | — | Key of the Secret to select. If not specified, the entire Secret is used: - With MountPath: mounted as a directory (each key becomes a file) - Without MountPath: all keys become environment variables When Key is omitted, the Env field on the Credential is ignored. |
| `name` | `string` | yes | — | — | Name of the Secret. |

## spec.jobTemplate.spec.fromPatch

FromPatch specifies a patch to apply to the repository before the job runs.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `configMapKeyRef` | [spec.jobTemplate.spec.fromPatch.configMapKeyRef](#specjobtemplatespecfrompatchconfigmapkeyref) | no | — | — | ConfigMapKeyRef selects a key of a ConfigMap containing the patch content. |
| `text` | `string` | no | — | — | Text contains the patch content directly inline. |

## spec.jobTemplate.spec.fromPatch.configMapKeyRef

ConfigMapKeyRef selects a key of a ConfigMap containing the patch content.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.jobTemplate.spec.grants

Grants re-expose selected resources (env, roPaths, rwPaths) to a sandboxed Job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | array of `string` | no | — | max items 128 | Env lists environment variable names or trailing-star globs passed into the sandbox. |
| `roPaths` | array of `string` | no | — | max items 64 | ROPaths are absolute paths readable inside the sandbox. |
| `rwPaths` | array of `string` | no | — | max items 64 | RWPaths are absolute paths writable inside the sandbox. |

## spec.jobTemplate.spec.hindsight

Hindsight specifies Hindsight memory parameters for this job.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled toggles Hindsight memory for this job run. |
| `query` | `string` | no | — | — | Query specifies a custom query to prime Hindsight context. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |

## spec.jobTemplate.spec.instructions

Instructions selects a ConfigMap key holding instructions for this Job, appended after Agent and Project instructions.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | The key to select. |
| `name` | `string` | no | `` | — | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `optional` | `boolean` | no | — | — | Specify whether the ConfigMap or its key must be defined. |

## spec.jobTemplate.spec.mcpServers[]

MCPServerSpec defines a Model Context Protocol server that is installed from the npm registry and wired into every engine of the Agent. The controller installs the package with the same plugin-init container and shared /plugins volume used for plugins, and passes the server list to the worker, which resolves the package's bin entry and starts it with `node`. Each engine receives the server in its own configuration format (opencode `mcp`, claude-code and antigravity `mcpServers`), so one declaration works for all three engines. Prefer a shared HTTP MCP server when one is available: several Agents then share one running server, and no per-Agent install or process is needed. Use spec.mcpServers for servers that must run next to the Agent (local files, private network, npm-only distribution).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `args` | array of `string` | no | — | max items 32 | Args are passed to the server entry point after it. |
| `env` | map[string]`string` | no | — | — | Env sets environment variables for the server process. The server also inherits the environment of its engine (including the Agent's spec.credentials env vars). |
| `name` | `string` | yes | — | min length 1; max length 63 | Name is the identifier of the MCP server in the engine configuration. Engines list servers under this name; it must be a unique identifier made of letters, digits, hyphens and underscores. |
| `package` | `string` | yes | — | min length 1 | Package is the npm package specifier of the MCP server. Supports standard npm specifier formats: "server-filesystem" — latest version "server-filesystem@0.3.0" — specific version "@org/server-filesystem" — scoped package "@org/server-filesystem@^1.2.0" — version range The package must ship a `bin` entry; the server is started as `node <bin-entry>` from the shared /plugins volume. |

## spec.jobTemplate.spec.skills[]

SkillSource defines a source of skills for an agent. Each SkillSource references a Git repository containing SKILL.md files organized as one-folder-per-skill. The controller clones the repository, optionally filters specific skill directories, and auto-injects the mount paths into OpenCode's skills.paths configuration. OpenCode then discovers and loads the skills automatically.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `git` | [spec.jobTemplate.spec.skills.git](#specjobtemplatespecskillsgit) | no | — | — | Git specifies a Git repository containing skills. |
| `name` | `string` | yes | — | min length 1; max length 63 | Name is a unique identifier for this skill source. Used for logging, mount path generation (/skills/\{name\}), and deduplication. Must be a valid DNS label (lowercase alphanumeric with hyphens). |

## spec.jobTemplate.spec.skills.git

Git specifies a Git repository containing skills.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest, default), 0 means full clone. |
| `names` | array of `string` | no | — | — | Names selects specific skill directories under Path. Each name corresponds to a skill folder name containing SKILL.md. If omitted, ALL skills found under Path are included. Each name must be a simple directory name (no path separators or ".." allowed). |
| `path` | `string` | no | — | — | Path is the base directory within the repository where skills are located. For example, "skills/" for the anthropics/skills repo structure, or "engineering/" for domain-organized repos. If omitted, the repository root is used as the base directory. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference to checkout (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. Supported protocols: https://, http://, git@ (SSH). |
| `secretRef` | [spec.jobTemplate.spec.skills.git.secretRef](#specjobtemplatespecskillsgitsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git. |

## spec.jobTemplate.spec.skills.git.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. Reuses the same Secret format as context Git.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.jobTemplate.spec.stallPolicy

StallPolicy configures how the controller reacts when a Running Job is stalled (its worker reports the job process alive but idle with no busy child for longer than threshold). When enabled (default), the controller stops the run and retries the same worker job with a short follow-up prompt that keeps the worktree and conversation, backing off between attempts; after maxRetries stalls the Job is aborted and ends Failed with reason JobStalled. Precedence: Job.spec.stallPolicy &gt; Agent/Template worker config (workerDefaults.stallPolicy) &gt; KubeadpConfig (workerDefaults.stallPolicy) &gt; built-in defaults. When disabled, the controller only reports the stall (WorkerSyncStale condition + Warning event) exactly as today.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `backoff` | `string` | no | — | — | Backoff is the initial delay between detecting a stall and acting on it (stopping the run and retrying). Each further stall doubles the delay up to BackoffMax. Defaults to 1m. |
| `backoffMax` | `string` | no | — | — | BackoffMax caps the backoff delay between stall actions. Defaults to 10m. |
| `enabled` | `boolean` | no | — | — | Enabled toggles automated stall recovery. Defaults to true. When false the controller only flags the stall (WorkerSyncStale condition + Warning event) and never touches the worker job. |
| `maxRetries` | `integer` | no | — | min 0; max 10 | MaxRetries is how many times a stalled job is retried before it is aborted (Failed, reason JobStalled). Defaults to 2. |
| `threshold` | `string` | no | — | — | Threshold is how long a job must be idle (with no busy child process) before it is considered stalled. Defaults to 20m. |

## Status


Status represents the current status of the CronJob.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `active` | `integer` | no | — | — | Active is the number of currently active (Pending/Queued/Running) Jobs created by this CronJob. |
| `activeRefs` | array of [status.activeRefs](#statusactiverefs) | no | — | — | ActiveRefs is the list of references to currently active Jobs. |
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the CronJob's state. |
| `lastScheduleTime` | `string` | no | — | — | LastScheduleTime is the last time a Job was successfully scheduled (created) by this CronJob. |
| `lastSuccessfulTime` | `string` | no | — | — | LastSuccessfulTime is the last time a Job created by this CronJob completed successfully (phase = Completed). |
| `nextScheduleTime` | `string` | no | — | — | NextScheduleTime is the next calculated schedule time. |
| `totalExecutions` | `integer` | no | — | — | TotalExecutions is the total number of Jobs created by this CronJob since its creation. |

## status.activeRefs[]

ObjectReference contains enough information to let you inspect or modify the referred object.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `apiVersion` | `string` | no | — | — | API version of the referent. |
| `fieldPath` | `string` | no | — | — | If referring to a piece of an object instead of an entire object, this string should contain a valid JSON/Go field access statement, such as desiredState.manifest.containers[2]. For example, if the object reference is to a container within a pod, this would take on a value like: "spec.containers\{name\}" (where "name" refers to the name of the container that triggered the event) or if no container name is specified "spec.containers[2]" (container with index 2 in this pod). This syntax is chosen only to have some well-defined way of referencing a part of an object. |
| `kind` | `string` | no | — | — | Kind of the referent. More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds. |
| `name` | `string` | no | — | — | Name of the referent. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names. |
| `namespace` | `string` | no | — | — | Namespace of the referent. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/namespaces/. |
| `resourceVersion` | `string` | no | — | — | Specific resourceVersion to which this reference is made, if any. More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#concurrency-control-and-consistency. |
| `uid` | `string` | no | — | — | UID of the referent. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#uids. |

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

