# AgentSession

AgentSession manages a long-running, supervised interactive agent session on an Agent pod.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced
- **Short names:** `ags`


## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: api-pairing
  namespace: demo
spec:
  agentRef:
    name: orchestrator
  project: web-app
  repository: api
  model: anthropic/claude-sonnet-4-5
  acceptTerms: true
```

See also: [Sessions](../../user-guide/sessions.md)

## Spec


AgentSessionSpec defines the desired state of an AgentSession. Sessions exist on orchestrator Agents only. Adding or changing a session rewrites the supervisor configuration, which the supervisor reads at start, so the orchestrator pod restarts.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `acceptTerms` | `boolean` | yes | `true` | — | AcceptTerms accepts the terms of service of the engine for this session. With false, an Antigravity session does not start (condition EngineSetupRequired of the Agent). Jobs always accept the terms of their engine. |
| `access` | [spec.access](#specaccess) | no | — | — | Access declares the Kubernetes access granted to this session's own ServiceAccount. The session's Agent access is not inherited. |
| `agentRef` | [spec.agentRef](#specagentref) | yes | — | — | AgentRef specifies the orchestrator Agent running the session. |
| `baseBranch` | `string` | no | — | max length 256 | BaseBranch is the branch the session starts from. Default: baseBranch of the repository in the Project. It is read once, when the session is created. |
| `claudeArgs` | array of `string` | no | — | max items 32 | ClaudeArgs are the engine arguments. Default: --dangerously-skip-permissions. Remote control is rendered separately (see RemoteControl); the engine adds its own option. |
| `contexts` | array of [spec.contexts](#speccontexts) | no | — | — | Contexts provides additional context for this session. |
| `crashWindowSecs` | `integer` | no | — | min 1 | CrashWindowSecs specifies the crash-threshold window in seconds. |
| `credentials` | array of [spec.credentials](#speccredentials) | no | — | max items 12 | Credentials attach Secrets of the namespace to this session only, over the daemon's private per-run directory. They are never mounted into the Agent pod, stored in the state database, or written to logs. |
| `displayName` | `string` | no | — | max length 128 | DisplayName is a human readable name, shown in the console and CLI. It is independent of the object Name: it may be changed at any time without restarting or renaming the session. When a session is created through the server with a display name but no explicit name, the server derives the object Name from the display name. |
| `failedCooldownSecs` | `integer` | no | — | min 1 | FailedCooldownSecs specifies how long a failed session stays failed before retrying. |
| `grants` | [spec.grants](#specgrants) | no | — | — | Grants re-expose selected resources to a sandboxed session. |
| `hangTimeoutSecs` | `integer` | no | — | min 0 | HangTimeoutSecs specifies silent-PTY seconds before kill+restart (0 = disabled). |
| `hindsight` | [spec.hindsight](#spechindsight) | no | — | — | Hindsight configures Hindsight memory for this session. |
| `instructions` | [spec.instructions](#specinstructions) | no | — | — | Instructions selects the per-session instruction file, mounted as /etc/kubeadp-agent/instructions/sessions/&lt;name&gt;.md. |
| `killGraceSecs` | `integer` | no | — | min 1 | KillGraceSecs specifies SIGTERM to SIGKILL grace period in seconds. |
| `maxCrashes` | `integer` | no | — | min 0 | MaxCrashes specifies crashes within crashWindowSecs before marking the session failed (0 = unlimited). |
| `mcpServers` | array of [spec.mcpServers](#specmcpservers) | no | — | — | MCPServers configures MCP servers for this session. |
| `model` | `string` | yes | — | min length 1; max length 256 | Model is the model of the session. A changed model restarts the session. |
| `project` | `string` | yes | — | min length 1 | Project names the Project this session belongs to. The Project must be attached to the Agent named in agentRef. |
| `readinessPollSecs` | `integer` | no | — | min 1 | ReadinessPollSecs specifies auth-readiness check interval in seconds. |
| `remoteControl` | `boolean` | no | — | — | RemoteControl enables the session's native remote-control pairing. The controller defaults it to true for the Claude Code and Antigravity engines and always keeps it off for OpenCode, so the field has no CRD default; set it to false to opt a supported session out. |
| `remoteName` | `string` | no | — | max length 128 | RemoteName is the remote-control name (default &lt;agent&gt;-&lt;name&gt;). Antigravity chooses its own name. |
| `repo` | [spec.repo](#specrepo) | no | — | — | Repo is the repository setting of 2026.12.1: a clone of this address at /workspace/sessions/&lt;name&gt;, independent of the Project. Use repository for new sessions. The clone init container keeps the folder in step with this setting: a changed url moves the old clone aside in the same directory (named with the time, never deleted) and clones the new repository, named on the Supervised condition (reason RepoMovedAside) and in one event; a changed ref is fetched and checked out only when nothing can be lost (otherwise Applied stays False, reason RefChangeBlocked, naming the reason and the way out); an unchanged repository is left untouched, and a clone cut off in the middle is repaired instead of re-cloned. |
| `repository` | `string` | no | — | max length 253 | Repository names the repository of the Project the session works on. The session gets its own copy, on its own branch. When empty, the Project must have exactly one repository, otherwise the session stays Pending with reason RepositoryRequired. |
| `sandbox` | `boolean` | no | — | — | Sandbox indicates whether the session runs under sandbox containment. Default true. |
| `sessionId` | `string` | no | — | — | SessionID is the id of the conversation in the engine, to continue an existing one. Default: derived from status.id. |
| `share` | [spec.share](#specshare) | no | — | — | Share configures a shareable terminal link for this AgentSession. When enabled, the controller generates a cryptographic share token and stores it in a Secret. The kubeadp server exposes a standalone terminal page at /s/\{token\} that requires no Kubernetes credentials. Read-only by default (readOnly defaults to true). |
| `skills` | array of [spec.skills](#specskills) | no | — | — | Skills configures external skills for this session. |
| `suspended` | `boolean` | no | — | — | Suspended stops the session through the supervisor sessions API (no pod restart). |

## spec.access

Access declares the Kubernetes access granted to this session's own ServiceAccount. The session's Agent access is not inherited.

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

## spec.agentRef

AgentRef specifies the orchestrator Agent running the session.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the referent. |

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

## spec.grants

Grants re-expose selected resources to a sandboxed session.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | array of `string` | no | — | max items 128 | Env lists environment variable names or trailing-star globs passed into the sandbox. |
| `roPaths` | array of `string` | no | — | max items 64 | ROPaths are absolute paths readable inside the sandbox. |
| `rwPaths` | array of `string` | no | — | max items 64 | RWPaths are absolute paths writable inside the sandbox. |

## spec.hindsight

Hindsight configures Hindsight memory for this session.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `autoRetain` | `boolean` | no | — | — | AutoRetain specifies whether Hindsight memory should automatically retain learnings at session end. |
| `enabled` | `boolean` | no | — | — | Enabled toggles Hindsight memory for this session (inherits Project/worker default when unset). |
| `tag` | `string` | no | — | max length 64 | Tag specifies the project tag used for Hindsight recall/retain filtering. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight retain is enabled. It defaults on once memory (Enabled) is switched on; an explicit false turns it off. Sessions never recall Hindsight context by themselves. |

## spec.instructions

Instructions selects the per-session instruction file, mounted as /etc/kubeadp-agent/instructions/sessions/&lt;name&gt;.md.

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

## spec.repo

Repo is the repository setting of 2026.12.1: a clone of this address at /workspace/sessions/&lt;name&gt;, independent of the Project. Use repository for new sessions. The clone init container keeps the folder in step with this setting: a changed url moves the old clone aside in the same directory (named with the time, never deleted) and clones the new repository, named on the Supervised condition (reason RepoMovedAside) and in one event; a changed ref is fetched and checked out only when nothing can be lost (otherwise Applied stays False, reason RefChangeBlocked, naming the reason and the way out); an unchanged repository is left untouched, and a clone cut off in the middle is repaired instead of re-cloned.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `ref` | `string` | no | — | max length 256 | Ref is the branch or tag to clone (default: the remote default branch). |
| `secretRef` | [spec.repo.secretRef](#specreposecretref) | no | — | — | SecretRef references a Secret with Git credentials (username/password or token keys, as for Git contexts). They reach git only through a credential helper environment, never through.git/config or the URL. |
| `url` | `string` | yes | — | min length 1; max length 2048 | URL of the Git repository. Credentials belong in secretRef, an http(s) address with user information is refused. |

## spec.repo.secretRef

SecretRef references a Secret with Git credentials (username/password or token keys, as for Git contexts). They reach git only through a credential helper environment, never through.git/config or the URL.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.share

Share configures a shareable terminal link for this AgentSession. When enabled, the controller generates a cryptographic share token and stores it in a Secret. The kubeadp server exposes a standalone terminal page at /s/\{token\} that requires no Kubernetes credentials. Read-only by default (readOnly defaults to true).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `allowedIPs` | array of `string` | no | — | — | AllowedIPs is an optional list of CIDR ranges allowed to access the share link. When set, the server validates the client IP against these ranges. Empty means all IPs are allowed. |
| `enabled` | `boolean` | yes | — | — | Enabled enables the share link feature. When set to true, the controller generates a share token and stores it in a Secret. When set to false (or the field is removed), the controller deletes the share Secret. |
| `expiresAt` | `string` | no | — | — | ExpiresAt is the optional expiry time for the share link. After this time, the link becomes invalid and the controller marks status.share.active as false. The token Secret is retained (not deleted) so re-enabling with a new expiresAt reuses the same token. |
| `readOnly` | `boolean` | no | `true` | — | ReadOnly keeps the shared terminal link read-only (default: true). Typing into the session terminal is allowed only when set to false. |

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

## Status


AgentSessionStatus defines the observed state of an AgentSession.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `access` | [status.access](#statusaccess) | no | — | — | Access reports the observed state of the Kubernetes access granted to this session's ServiceAccount. |
| `appliedAt` | `string` | no | — | — | AppliedAt is the timestamp when the session configuration was last applied live to the daemon. |
| `baseBranch` | `string` | no | — | — | BaseBranch is the branch the session was created from. |
| `branch` | `string` | no | — | — | Branch is the branch the session started on. |
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions represent the latest available observations of the session's state. |
| `configHash` | `string` | no | — | — | ConfigHash is the hash of this session's rendered supervisor entry. |
| `controlled` | `boolean` | no | — | — | Controlled indicates whether the session process is currently running under the supervisor's control. |
| `credentials` | array of [status.credentials](#statuscredentials) | no | — | — | Credentials reports the effective per-run credentials and their origins (project or session). Secret values are never stored here. |
| `effective` | [status.effective](#statuseffective) | no | — | — | Effective reports the resolved settings and their origins (session &gt; project &gt; agent &gt; config). |
| `engine` | `string` | no | — | — | Engine reported by the worker daemon. |
| `engineReady` | `boolean` | no | — | — | EngineReady is reported for server-backed engines requiring warm-up. |
| `hindsightBank` | `string` | no | — | — | HindsightBank is the effective Hindsight memory bank for this session (from its Project). |
| `hindsightMemory` | [status.hindsightMemory](#statushindsightmemory) | no | — | — | HindsightMemory reports Hindsight memory save status for this session. |
| `id` | `string` | no | — | — | ID is the id of the session. It names the folder and the branch. |
| `lastAppliedInstructions` | `string` | no | — | — | LastAppliedInstructions records the instructions selector the orchestrator pod last rolled with for this session (encoded as name\|key\|optional). A spec.instructions change that differs from it requires an orchestrator pod roll. |
| `lastAppliedRepo` | `string` | no | — | — | LastAppliedRepo records the repository the orchestrator pod last rolled with for this session (encoded as url\|ref\|secret). A spec.repo change that differs from it requires an orchestrator pod roll. |
| `lastExitReason` | `string` | no | — | — | LastExitReason describes the exit code or signal from the last termination. |
| `lastHealthResult` | `string` | no | — | — | LastHealthResult describes the outcome of the latest readiness/health check. |
| `paused` | `boolean` | no | — | — | Paused indicates if the session is currently paused. |
| `phase` | `string` | no | — | `Pending`, `Running`, `Stopped`, `Failed` | Phase is the high-level lifecycle status of the session. |
| `pid` | `integer` | no | — | — | PID is the operating system process ID on the agent container. |
| `remoteControl` | [status.remoteControl](#statusremotecontrol) | no | — | — | RemoteControl reports the state of the session's remote control. |
| `repository` | `string` | no | — | — | Repository is the repository of the Project the session has a copy of. |
| `restartCount` | `integer` | no | — | — | RestartCount is how many times the process has been restarted by the supervisor. |
| `sessionId` | `string` | no | — | — | SessionID is the id of the conversation in the engine. |
| `share` | [status.share](#statusshare) | no | — | — | Share contains the status of the share link feature. |
| `source` | `string` | no | — | — | Source indicates where the daemon loaded the session from ("file" or "api"). |
| `startTime` | `string` | no | — | — | StartTime is RFC3339 timestamp when the session started. |
| `uptimeSecs` | `integer` | no | — | — | UptimeSecs is the elapsed seconds the session has been continuously running. |
| `workDir` | `string` | no | — | — | WorkDir is the session workdir inside the orchestrator pod. |

## status.access

Access reports the observed state of the Kubernetes access granted to this session's ServiceAccount.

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

Effective reports the resolved settings and their origins (session &gt; project &gt; agent &gt; config).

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

HindsightMemory reports Hindsight memory save status for this session.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `bank` | `string` | no | — | — | Bank is the Hindsight memory bank targeted by the most recent save. |
| `lastError` | `string` | no | — | — | LastError is the most recent save error, if any. |
| `lastSuccessfulSave` | `string` | no | — | — | LastSuccessfulSave is the RFC3339 time of the last successful save. |
| `waitingItems` | `integer` | no | — | — | WaitingItems is the number of documents waiting to be sent. |

## status.remoteControl

RemoteControl reports the state of the session's remote control.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `message` | `string` | no | — | — | Message is a human-readable detail (for example why it is not supported). |
| `name` | `string` | no | — | — | Name is the remote-control name, known once the daemon reports it. |
| `state` | `string` | no | — | — | State is the remote-control state (NotSupported, Off, Pending, On, Unavailable). |
| `url` | `string` | no | — | — | URL is the remote-control URL, known once the daemon reports it. |

## status.share

Share contains the status of the share link feature.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `active` | `boolean` | no | — | — | Active indicates whether the share link is currently valid. False when: share is disabled, expired, or session is not running. |
| `secretName` | `string` | no | — | — | SecretName is the name of the Secret containing the share token. Format: "\{session-name\}-share". |
| `url` | `string` | no | — | — | URL is the full shareable URL. Only set when the server's external URL is configured in KubeadpConfig. |

