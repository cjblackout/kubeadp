# Agent Configuration

An `Agent` centralizes the execution environment: the engine, the image, the workspace, plugins, credentials, concurrency and pod-level customization. Every Agent belongs to a `Team` (`spec.teamRef`) and names at least one `Project` (`spec.projects`); both must exist before the Agent is created. One image serves the Agent, and one `spec.engine` selects the engine (OpenCode, Claude Code or Antigravity).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: web-agent
spec:
  profile: "Default development agent with org standards and GitHub access"
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  workspaceDir: /workspace
  engine: opencode
  port: 4096

  # Additional ports (DinD, VS Code, etc.)
  extraPorts:
    - name: docker
      port: 2375
      protocol: TCP

  # OpenCode plugins (installed via npm at pod startup)
  plugins:
    - name: cc-safety-net

  # OpenCode configuration (inline YAML object)
  config:
    $schema: https://opencode.ai/config.json
    model: google/gemini-2.5-pro
    small_model: google/gemini-2.5-flash

  # Credentials for the engine sign-in (Secrets as env vars or file mounts)
  credentials:
    - name: gemini-api
      secretRef:
        name: gemini-creds
        key: token
      env: GEMINI_API_KEY
    - name: ssh-key
      secretRef:
        name: ssh-keys
        key: id_rsa
      mountPath: /home/agent/.ssh/id_rsa
      fileMode: 0400

  # Custom CA certificates
  caBundle:
    configMapRef:
      name: corporate-ca-bundle
      key: ca-bundle.crt

  # HTTP/HTTPS proxy
  proxy:
    httpProxy: "http://proxy.corp.example.com:8080"
    httpsProxy: "http://proxy.corp.example.com:8080"
    noProxy: "localhost,127.0.0.1,.svc,.cluster.local"

  # Private registry authentication
  imagePullSecrets:
    - name: my-registry-secret

  # Job concurrency control
  maxConcurrentJobs: 3
  quota:
    maxJobStarts: 20
    windowSeconds: 3600

  # Pod-level customization
  podSpec:
    labels:
      team: platform
    runtimeClassName: sysbox
    securityContext:
      runAsNonRoot: true
      allowPrivilegeEscalation: false
    extraEnv:
      - name: NODE_OPTIONS
        value: "--max-old-space-size=4096"
    extraVolumes:
      - name: docker-sock
        hostPath:
          path: /var/run/docker.sock
    extraVolumeMounts:
      - name: docker-sock
        mountPath: /var/run/docker.sock
```

## Field Reference

### Core Fields

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `profile` | string | - | Brief human-readable summary (informational only) |
| `kubeadpImage` | string | `ghcr.io/cjblackout/kubeadp-agent:2026.12.2` | Image that runs the kubeadp-agent daemon (one image per Agent) |
| `workspaceDir` | string | `/workspace` | Agent working directory |
| `port` | int32 | 4096 | Listen port of the daemon API for an Agent that hosts only `jobs`. An Agent that hosts `sessions` listens instead on `spec.sessions.a2a.port` (default 8002) |
| `engine` | string | - | The engine: `opencode`, `claude-code` or `antigravity` |
| `engineTerms` | object | - | Data sharing with the provider of Antigravity (`dataSharing`, default `false`). See [Engine setup](engine-setup.md) |
| `hosts` | []string | `[jobs, sessions]` | What the Agent hosts: `jobs`, `sessions`, or both. See [Agent roles](agent-roles.md) |
| `teamRef` | object | - | Team membership (`{name}`, a `Team` in the same namespace); required on every Agent, also when created from an `AgentTemplate` (`templateRef`). Every Agent has its own API token Secret (`<name>-kubeadp`, key `api-token`) read only by the controller, the server and that Agent; an orchestrator starts jobs on its workers and A2A verifies across them over the server as the central authority. See [Teams](teams.md) |
| `projects` | []object | - | Projects attached to the Agent (each `{name}`); required, at least one. Only the repositories and plugins of a Project go into the shared Agent pod; the other Project settings (contexts, skills, MCP servers, instructions, grants, credentials) go to each run that names the Project. See [Projects](projects.md) |

### Configuration and Extensibility

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `plugins` | []PluginSpec | - | OpenCode plugins to install and load. See [Plugins](plugins.md) |
| `config` | *runtime.RawExtension | - | Inline OpenCode configuration (YAML/JSON object). Mutually exclusive with `configRef` |
| `configRef` | *OpenCodeConfigSource | - | Reference a ConfigMap or Secret containing the OpenCode config JSON. Mutually exclusive with `config` |

### Security and Authentication

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `credentials` | []Credential | - | Agent credentials for the engine sign-in, mounted as env vars or file mounts. See [Security](../security.md) |
| `caBundle` | *CABundleConfig | - | Custom CA certificates for TLS. See [Enterprise](enterprise.md) |
| `proxy` | *ProxyConfig | - | HTTP/HTTPS proxy settings. See [Enterprise](enterprise.md) |
| `imagePullSecrets` | []LocalObjectReference | - | Private registry authentication |

**Per-Agent ServiceAccount.** The operator always creates and owns a dedicated ServiceAccount `kubeadp-agent-<name>` for every Agent and runs the Agent's server pod with it (token automount disabled, so no Kubernetes token is mounted unless a manifest itself mounts one via `podSpec`). Grant an Agent extra rights by binding a Role to that account — never by setting `serviceAccountName` on the pod. Kubernetes access for a *run* (Job or AgentSession) is separate: it is declared on the Job or AgentSession and each run gets its own ServiceAccount token. See [Security](../security.md).

Credential mounting:

| `secretRef.key` | `mountPath` | `env` | Result |
|-----------------|-------------|-------|--------|
| omitted | omitted | - | every key of the Secret becomes an environment variable |
| omitted | set | - | whole Secret mounted as a directory (each key a file) |
| set | omitted | set | single key as an environment variable |
| set | set | - | single key mounted as a file (`fileMode` defaults to `0600`) |

### Concurrency Control

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `maxConcurrentJobs` | *int32 | - | Maximum number of Jobs running simultaneously. See [Concurrency & Quota](concurrency-quota.md) |
| `quota` | *QuotaConfig | - | Rate limiting for Job starts. See [Concurrency & Quota](concurrency-quota.md) |
| `worker.stallPolicy` | *StallPolicy | - | How stalled Jobs on this Agent are retried and aborted (threshold, retries, backoff). Jobs and the KubeadpConfig can override it. See [Job Actions](job-actions.md#stalled-jobs-automatic-retry-backoff-and-abort) |

### Persistence and Lifecycle

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `persistence` | *PersistenceConfig | - | Session/workspace PVCs. See [Persistence](persistence.md) |
| `suspend` | bool | false | Scale Deployment to 0 replicas. See [Persistence](persistence.md) |
| `standby` | *StandbyConfig | - | Automatic suspend/resume lifecycle. See [Persistence](persistence.md) |
| `updatePolicy.maxWait` | duration | `60m` | How long an update of the pod waits for running jobs. See [Persistence](persistence.md#updates-wait-for-running-jobs) |

### Session Hosting

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `sessions` | *OrchestratorConfig | - | Settings for hosted sessions: A2A (`a2a`), preview ports (`preview`), instruction mounts (`instructions`) and supervisor options (`supervisor`). See [Agent roles](agent-roles.md) |
| `instructions` | object | - | Managed global instructions for every job (`instructions.global`, a `ConfigMapKeySelector` mounted at `/etc/kubeadp-agent/instructions/global.md`); the pod rolls when the ConfigMap changes |

### Networking

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `extraPorts` | []ExtraPort | - | Additional Service/Deployment ports (DinD, VS Code, etc.); each has `name`, `port` and `protocol` |

### Pod Customization

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `podSpec` | *AgentPodSpec | - | Pod-level customization (security, scheduling, volumes, etc.). See [Pod Configuration](pod-configuration.md) |
| `templateRef` | *AgentTemplateReference | - | The template the Agent is an instance of. See [Agent Templates](agent-templates.md) |

## OpenCode Configuration

The `config` field provides OpenCode configuration as an inline YAML object:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  engine: opencode
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
```

The configuration is serialized to a config file inside the container and the `OPENCODE_CONFIG` environment variable is set automatically. See the [OpenCode configuration schema](https://opencode.ai/config.json) for available options.

### MCP Servers

Engine MCP servers are part of the engine configuration. For OpenCode, prefer one shared server that all agents reach over HTTP:

```yaml
spec:
  config:
    mcp:
      browser:
        type: remote
        url: http://browser-mcp.tools.svc.cluster.local:8931/mcp
        enabled: true
```

A local server (`type: local`) runs once for every job. Started with `npx`, it also keeps an npm process in memory next to the server (together about 300 MB per job) and needs the npm registry at every start. Use a local server only when it must see the worktree of the job.

Servers that must run next to the Agent (private network, npm-only distribution) are declared per run with `mcpServers` on the Project, Job or AgentSession, and the same declaration is wired into every engine.

### External Configuration (configRef)

Alternatively, reference a ConfigMap or Secret containing the OpenCode config JSON using `configRef`. This is useful when you want to manage the config separately, share it across multiple Agents, or store sensitive values in Secrets:

**From a ConfigMap:**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  engine: opencode
  configRef:
    configMapRef:
      name: my-opencode-config
      # key defaults to "opencode.json" if omitted
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: my-opencode-config
data:
  opencode.json: |
    {
      "$schema": "https://opencode.ai/config.json",
      "model": "anthropic/claude-sonnet-4-5",
      "small_model": "anthropic/claude-haiku-4-5"
    }
```

**From a Secret** (useful when the config contains sensitive values like API keys):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  engine: opencode
  configRef:
    secretRef:
      name: my-opencode-config-secret
      # key defaults to "opencode.json" if omitted
```

`configRef` fields:

| Field | Type | Description |
|-------|------|-------------|
| `configMapRef` | *OpenCodeConfigMapReference | Reference a ConfigMap containing the OpenCode config JSON. Mutually exclusive with `secretRef` |
| `secretRef` | *OpenCodeConfigSecretReference | Reference a Secret containing the OpenCode config JSON. Mutually exclusive with `configMapRef` |

Nested reference fields (`configMapRef` / `secretRef`):

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | Name of the ConfigMap/Secret in the same namespace |
| `key` | string | `opencode.json` | Key in the ConfigMap/Secret containing the OpenCode config JSON |

> **Note**: `config` and `configRef` are mutually exclusive. The controller enforces this at reconcile time (since the `config` field uses `x-kubernetes-preserve-unknown-fields`, CRD-level CEL validation cannot reference it). If both are set, the Agent fails to reconcile and no Deployment is created.

## Global Instructions for Every Run

Every run (job or session) is started with a set of "global instructions" that the daemon embeds into the run's context. This is how you give every run the same organizational rules — code style, commit conventions, security reminders — without repeating them per Job.

The instructions are read by the daemon from the file named by `KUBEADP_INSTRUCTIONS_FILE`, defaulting to `/etc/kubeadp-agent/instructions/global.md`. When the file is present it is loaded as the global block; when it is absent jobs simply run without a global block.

Use the managed `spec.instructions.global` field — it mounts a user-owned ConfigMap key read-only at `/etc/kubeadp-agent/instructions/global.md` (the default path), and rolls the pod when the referenced ConfigMap changes (the controller tracks it with the `kubeadp.io/instructions-hash` annotation):

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: agent-global-instructions
data:
  global.md: |
    # Global instructions

    Always prefix commit messages with the ticket id.
    Run `go test ./...` before opening a PR in this repo.
    Never print or log API tokens.

---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: instructed-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  instructions:
    global:
      name: agent-global-instructions
      key: global.md
```

The `global` selector is a `ConfigMapKeySelector`: `name` and `key` are required, `optional` is accepted.

Notes:

- With the manual `subPath: global.md` line (via `podSpec.extraVolumeMounts`) a single ConfigMap key is mounted as a regular file at the exact default path. Without `subPath` the ConfigMap would be mounted as a directory and the worker would report the file as unreadable. The managed `spec.instructions.global` field handles this for you.
- Point `KUBEADP_INSTRUCTIONS_FILE` at a different path via `podSpec.extraEnv` if you prefer to keep the file outside `/etc/kubeadp-agent` (for example to avoid clashing with a managed mount), then mount the ConfigMap there instead.
- The instructions file is read by the daemon control plane, **not** by the run's sandbox, so it needs no grant to be seen.
- Per-engine materialization details are in the agent documentation (`src/kubeadp-agent/DOCS.md`) and its specification (`src/kubeadp-agent/SPEC.md`).

## Sandbox Visibility (`grants`)

A Job or AgentSession runs inside a sandbox with **its own `HOME` and a private `/tmp`**. The sandbox is separate from the Agent pod's filesystem and environment:

- Files planted under the pod's `/tmp`, or under the daemon container's `HOME`, are **not** visible inside a run — the run has its own private `/tmp` and its own `HOME`.
- An environment variable set with `podSpec.extraEnv` on the Agent is passed into a run's sandbox automatically (its name is added to the sandbox allow-list). A pod variable set some other way must be granted by name.

What a sandboxed run may see beyond its own places is declared with `grants` (read-only paths, read-write paths, environment variable names) on the **Project, Job or AgentSession** — not on the Agent. Example — a kubeconfig for a CI cluster, mounted into the Agent pod and granted to one Job:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: ci-kubeconfig
data:
  kubeconfig: |
    apiVersion: v1
    clusters:
      - cluster:
          server: https://ci.example.com
        name: ci
    contexts:
      - context:
          cluster: ci
          user: agent
        name: ci
    current-context: ci
    users:
      - name: agent
        user: {}

---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ci-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  podSpec:
    extraVolumes:
      - name: ci-kubeconfig
        configMap:
          name: ci-kubeconfig
          items:
            - key: kubeconfig
              path: kubeconfig
    extraVolumeMounts:
      - name: ci-kubeconfig
        mountPath: /etc/ci-kubeconfig/kubeconfig
        subPath: kubeconfig
        readOnly: true
    extraEnv:
      - name: CI_KUBECONFIG
        value: /etc/ci-kubeconfig/kubeconfig
        # set via extraEnv: reaches the run automatically, no env grant needed

---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ci-checks
spec:
  agentRef:
    name: ci-agent
  project: web-app
  model: opencode/big-pickle
  description: "Run kubectl against the CI cluster."
  grants:
    roPaths:
      - /etc/ci-kubeconfig
```

The job can then run `kubectl --kubeconfig "$CI_KUBECONFIG" get nodes`.

Rules of thumb:

- Mount paths are directories; grant the mount **directory** (here `/etc/ci-kubeconfig`), not the file, in `roPaths`. Paths must be absolute and must not contain `..`.
- `env` accepts exact variable names or trailing-star patterns such as `MY_*`.
- The env names of the run's `credentials` and the variables set with `podSpec.extraEnv` reach the sandbox without a grant; Git tokens of Git contexts never reach a run. Kubeadp-internal variables (for example `KUBEADP_API_TOKEN*`, opencode passwords, or values pointing at kubeadp's own token files) are filtered even when set through `extraEnv`.
- Grants on a Project apply to every run that names the Project; a Job or AgentSession can extend them for that run. A `grant` that needs write access uses `rwPaths`.

## Jobs, Sessions and `repo-sync`

`spec.hosts` says what an Agent hosts (default: both):

- `jobs`: the Agent executes Jobs.
- `sessions`: the Agent hosts `AgentSession`s, optional A2A (`spec.sessions.a2a`), preview ports (`spec.sessions.preview`), instruction mounts (`spec.sessions.instructions`) and supervisor options (`spec.sessions.supervisor`). Persistent storage is configured with the Agent-level `spec.persistence`. See [Agent roles](agent-roles.md).

Project repositories on all Agents are synced by `kubeadp-agent repo-sync` (configured via `/etc/kubeadp-agent/repo-sync.toml` from the `<agent>-repo-sync` ConfigMap): an init container (`--once`) prepares the repositories and a `repo-sync` sidecar keeps them updated.
