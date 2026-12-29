# Project

Project holds configuration (repositories, contexts, skills, plugins) that every Agent it is attached to (Agent.spec.projects) receives, and groups the Jobs run for it.

- **Group/Version:** `kubeadp.io/v1alpha1`
- **Scope:** Namespaced

## Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: sandbox
  namespace: demo
spec:
  displayName: Sandbox
```

See also: [Projects and teams](../../operator-guide/projects-and-teams.md)

## Spec


ProjectSpec defines the configuration a Project gives to every Agent it is attached to.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `contexts` | array of [spec.contexts](#speccontexts) | no | — | — | Contexts are added to every attached Agent, before the Agent's own contexts. |
| `credentials` | array of [spec.credentials](#speccredentials) | no | — | — | Credentials attach Secrets of the namespace to every run (Job or AgentSession) of this Project over the daemon's private per-run directory. They are not mounted into attached Agent pods. The Secret can be one of ExternalSecrets below. |
| `description` | `string` | no | — | — | Description of the Project. |
| `displayName` | `string` | no | — | — | DisplayName is a human readable name. |
| `externalSecrets` | array of [spec.externalSecrets](#specexternalsecrets) | no | — | — | ExternalSecrets are Secrets synchronised from an external secret store (OpenBao, Vault, Bitwarden,...) by the External Secrets Operator: the controller creates one ExternalSecret per entry, owned by the Project, and ESO writes the Secret &lt;project&gt;-&lt;name&gt;. Reference that Secret from Credentials. Needs the External Secrets Operator in the cluster. |
| `grants` | [spec.grants](#specgrants) | no | — | — | Grants specifies default sandbox grants (env, roPaths, rwPaths) for every run of this Project. |
| `hindsight` | [spec.hindsight](#spechindsight) | no | — | — | Hindsight configures Hindsight memory defaults for this Project. |
| `instructions` | [spec.instructions](#specinstructions) | no | — | — | Instructions selects a ConfigMap key holding project-wide instructions, joined between the Agent's instructions and the run's instructions. |
| `mcpServers` | array of [spec.mcpServers](#specmcpservers) | no | — | — | MCPServers configures MCP servers for every run of this Project. |
| `plugins` | array of [spec.plugins](#specplugins) | no | — | — | Plugins are added to every attached Agent, before the Agent's own plugins. |
| `repos` | array of [spec.repos](#specrepos) | no | — | — | Repos are the repositories of the Project. Every attached Agent gets all of them. |
| `skills` | array of [spec.skills](#specskills) | no | — | — | Skills are added to every attached Agent, before the Agent's own skills. |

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

## spec.externalSecrets[]

ProjectExternalSecret describes a Secret kept in sync from an external store by the External Secrets Operator.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `data` | array of [spec.externalSecrets.data](#specexternalsecretsdata) | no | — | — | Data maps keys of the store to keys of the Secret. |
| `dataFrom` | array of [spec.externalSecrets.dataFrom](#specexternalsecretsdatafrom) | no | — | — | DataFrom copies every key of the given store entries into the Secret. |
| `name` | `string` | yes | — | max length 40 | Name of the entry; the Secret is named &lt;project&gt;-&lt;name&gt;. |
| `refreshInterval` | `string` | no | — | — | RefreshInterval is how often the store is read again (default 1h). |
| `storeRef` | [spec.externalSecrets.storeRef](#specexternalsecretsstoreref) | yes | — | — | StoreRef selects the (Cluster)SecretStore, for example a ClusterSecretStore backed by OpenBao. |

## spec.externalSecrets.data[]

ExternalSecretData maps one value of the store to one key of the Secret.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | Key is the path of the entry in the store (for OpenBao KV: the secret path). |
| `property` | `string` | no | — | — | Property selects one field of the entry (for OpenBao KV: the key inside the secret). |
| `secretKey` | `string` | yes | — | — | SecretKey is the key in the Kubernetes Secret. |
| `version` | `string` | no | — | — | Version of the entry. |

## spec.externalSecrets.dataFrom[]

ExternalSecretExtract copies all keys of one store entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `key` | `string` | yes | — | — | Key is the path of the entry in the store. |

## spec.externalSecrets.storeRef

StoreRef selects the (Cluster)SecretStore, for example a ClusterSecretStore backed by OpenBao.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `kind` | `string` | no | `ClusterSecretStore` | `SecretStore`, `ClusterSecretStore` | Kind of the store. |
| `name` | `string` | yes | — | — | Name of the store. |

## spec.grants

Grants specifies default sandbox grants (env, roPaths, rwPaths) for every run of this Project.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `env` | array of `string` | no | — | max items 128 | Env lists environment variable names or trailing-star globs passed into the sandbox. |
| `roPaths` | array of `string` | no | — | max items 64 | ROPaths are absolute paths readable inside the sandbox. |
| `rwPaths` | array of `string` | no | — | max items 64 | RWPaths are absolute paths writable inside the sandbox. |

## spec.hindsight

Hindsight configures Hindsight memory defaults for this Project.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `autoRecall` | `boolean` | no | — | — | AutoRecall specifies whether Hindsight context should automatically be recalled at job start. |
| `autoRetain` | `boolean` | no | — | — | AutoRetain specifies whether Hindsight memory should automatically retain learnings at job end. |
| `bank` | `string` | no | — | max length 64 | Bank is the Hindsight memory bank name. Defaults to the Project name when empty. |
| `enabled` | `boolean` | no | — | — | Enabled toggles Hindsight memory for this Project (inherits worker default when unset). |
| `tag` | `string` | no | — | max length 64 | Tag specifies the project tag used for Hindsight recall/retain filtering. |
| `turnSync` | `boolean` | no | — | — | TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default). |

## spec.instructions

Instructions selects a ConfigMap key holding project-wide instructions, joined between the Agent's instructions and the run's instructions.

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

## spec.plugins[]

PluginSpec defines an OpenCode plugin to install from the npm registry. OpenCode plugins are async TypeScript functions that extend Agent capabilities. OpenCode supports two plugin targets: - server: backend hooks (tools, auth, events, message interception) — runs in `opencode serve` - tui: terminal UI extensions (commands, themes, UI slots) — runs during interactive sessions The controller creates a plugin-init container that runs `npm install` to download the plugin and all its dependencies into a shared /plugins volume. OpenCode loads plugins from file:///plugins/node_modules/\{package\} — the executor container does not need npm installed.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | min length 1 | Name is the npm package specifier of the plugin. Supports standard npm specifier formats: "cc-safety-net" — latest version "cc-safety-net@0.8.2" — specific version "@aexol/opencode-tui" — scoped package "@aexol/opencode-tui@^1.0.0" — version range. |
| `options` | object | no | — | — | Options is an arbitrary JSON object passed to the plugin function as the second argument (PluginOptions). Each plugin defines its own options schema. |
| `target` | `string` | no | `server` | `server`, `tui` | Target specifies which OpenCode plugin runtime to load this plugin into. - "server" (default): loaded by `opencode serve`, provides backend hooks - "tui": loaded during interactive terminal sessions, provides UI extensions. |

## spec.repos[]

ProjectRepo is one Git repository of a Project. Every Agent the Project is attached to checks it out at $\{WORKSPACE_DIR\}/&lt;name&gt; and keeps it current, and the name is the worker project name that Jobs use (Job.spec.project).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `baseBranch` | `string` | no | — | max length 256 | BaseBranch is the default base branch for jobs that do not set spec.gitRef. When unset, the worker starts from the default branch of the remote. |
| `description` | `string` | no | — | — | Description documents what the repository is for. |
| `git` | [spec.repos.git](#specreposgit) | yes | — | — | Git is the repository (URL, ref, depth, credentials Secret, sync). |
| `name` | `string` | yes | — | max length 63 | Name of the repository inside the Project; also its directory under the workspace. |

## spec.repos.git

Git is the repository (URL, ref, depth, credentials Secret, sync).

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `depth` | `integer` | no | `1` | — | Depth specifies the clone depth for shallow cloning. 1 means shallow clone (fastest), 0 means full clone. Defaults to 1 for efficiency. |
| `path` | `string` | no | — | — | Path is the path within the repository to mount. Can be a file or directory. If empty, the entire repository is mounted. Note on.git directory: - If Path is empty (entire repo): The mounted directory WILL contain.git/ - If Path is specified (subdirectory): The mounted directory will NOT contain.git/. |
| `recurseSubmodules` | `boolean` | no | — | — | RecurseSubmodules enables recursive cloning of Git submodules. If true, submodules are initialized and cloned along with the repository. Defaults to false (submodules are not cloned). |
| `ref` | `string` | no | `HEAD` | — | Ref is the Git reference (branch, tag, or commit SHA). Defaults to "HEAD" if not specified. |
| `repository` | `string` | yes | — | max length 2048 | Repository is the Git repository URL. |
| `secretRef` | [spec.repos.git.secretRef](#specreposgitsecretref) | no | — | — | SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted. |
| `sync` | [spec.repos.git.sync](#specreposgitsync) | no | — | — | Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote. |

## spec.repos.git.secretRef

SecretRef references a Secret containing Git credentials. The Secret should contain one of: - "username" + "password": For HTTPS token-based auth (password can be a PAT) - "ssh-privatekey": For SSH key-based auth If not specified, anonymous clone is attempted.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `name` | `string` | yes | — | — | Name of the Secret containing Git credentials. |

## spec.repos.git.sync

Sync configures automatic synchronization of the Git repository. Only effective for Agent contexts (ignored for Job contexts). When enabled, the repository content is kept up-to-date with the remote.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `enabled` | `boolean` | no | — | — | Enabled enables periodic sync of the Git repository. When true, the repo-sync sidecar keeps the Git content up to date; without it the repository is refreshed once a day. |
| `interval` | `string` | no | — | — | Interval is the polling interval for checking remote changes. Default: "5m"; the minimum is 30s. |
| `policy` | `string` | no | `HotReload` | `HotReload`, `Rollout` | Policy determines how changes are applied. HotReload (default): the repo-sync sidecar pulls changes in-place, no Pod restart. Rollout is accepted for compatibility and behaves like HotReload. |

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


ProjectStatus is the observed state of a Project.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `agents` | array of `string` | no | — | — | Agents are the Agents of the namespace the Project is attached to. |
| `conditions` | array of [status.conditions](#statusconditions) | no | — | — | Conditions of the Project. |
| `hindsightBank` | `string` | no | — | — | HindsightBank is the effective default Hindsight memory bank for this Project. |
| `observedGeneration` | `integer` | no | — | — | ObservedGeneration is the generation the status describes. |
| `secrets` | array of [status.secrets](#statussecrets) | no | — | — | Secrets reports the synchronisation of each ExternalSecret entry. |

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

## status.secrets[]

ProjectSecretStatus is the state of one ExternalSecret entry.

| Field | Type | Required | Default | Allowed values or limits | Description |
|---|---|---|---|---|---|
| `message` | `string` | no | — | — | Message explains a Secret that is not ready. |
| `name` | `string` | yes | — | — | Name of the entry. |
| `ready` | `boolean` | yes | — | — | Ready is true once the Secret has been synchronised. |
| `secretName` | `string` | yes | — | — | SecretName is the Secret the entry produces. |

