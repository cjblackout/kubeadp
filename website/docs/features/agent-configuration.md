# Agent Configuration

Agent centralizes execution environment configuration:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: default
spec:
  profile: "Default development agent with org standards and GitHub access"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  command: ["opencode", "serve"]
  port: 4096

  # Additional ports (DinD, VS Code, etc.)
  extraPorts:
    - name: docker
      port: 2375
      targetPort: 2375
      protocol: TCP

  # Default contexts for all jobs (inline ContextItems)
  contexts:
    - type: Text
      text: |
        # Organization Standards
        - Use signed commits
        - Follow Go conventions

  # Skills from external Git repos
  skills:
    - name: team-skills
      git:
        repository: https://github.com/my-org/ai-skills.git
        ref: main
        path: skills/

  # OpenCode plugins (installed via npm at pod startup)
  plugins:
    - name: cc-safety-net
    - name: "@nicholasgriffintn/opencode-plugin-otel"
      options:
        endpoint: "http://otel-collector:4318"

  # OpenCode configuration (inline YAML object)
  config:
    $schema: https://opencode.ai/config.json
    model: google/gemini-2.5-pro
    small_model: google/gemini-2.5-flash

  # Credentials (secrets as env vars or file mounts)
  credentials:
    - name: github-token
      secretRef:
        name: github-creds
        key: token
      env: GITHUB_TOKEN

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

  # Shareable terminal link
  share:
    enabled: true
    expiresAt: "2026-12-31T23:59:59Z"
    allowedIPs:
      - "10.0.0.0/8"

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
| `kubeadpImage` | string | `ghcr.io/cjblackout/kubeadp-agent:2026.12.4` | Image of the Agent (server container) |
| `agentImage` | string | - | Deprecated, ignored |
| `kubeadpImage` | string | `kubeadpImage` | Main worker container image (runs `kubeadp-agent worker`) |
| `attachImage` | string | - | Deprecated, ignored |
| `workspaceDir` | string | `/workspace` | Agent working directory |
| `command` | []string | `kubeadp-agent worker` (default) | Command to run in the worker container |
| `port` | int32 | 4096 | OpenCode server port |
| `teamRef` | object | - | Team membership (`{name}`, a `Team` in the same namespace); required on every Agent, also when created from an `AgentTemplate` (`templateRef`). Every Agent has its own API token Secret (`<name>-kubeadp`, key `api-token`) read only by the controller, the server and that Agent; an orchestrator starts jobs on its workers and A2A verifies across them over the server as the central authority. See [Teams](teams.md) |

### Context and Knowledge

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `contexts` | []ContextItem | - | Inline context definitions (Text, ConfigMap, Git, Runtime, URL). See [Context System](context-system.md) |
| `skills` | []SkillSource | - | External SKILL.md sources from Git repos. See [Skills](skills.md) |

### Configuration and Extensibility

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `plugins` | []PluginSpec | - | OpenCode plugins to install and load. See [Plugins](plugins.md) |
| `config` | *runtime.RawExtension | - | Inline OpenCode configuration (YAML/JSON object). Mutually exclusive with `configRef` |
| `configRef` | *OpenCodeConfigSource | - | Reference a ConfigMap or Secret containing the OpenCode config JSON. Mutually exclusive with `config` |

### Security and Authentication

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `credentials` | []Credential | - | Secrets mounted as env vars or file mounts. See [Security](../security.md) |
| `caBundle` | *CABundleConfig | - | Custom CA certificates for TLS. See [Enterprise](enterprise.md) |
| `proxy` | *ProxyConfig | - | HTTP/HTTPS proxy settings. See [Enterprise](enterprise.md). The proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, lowercase too) are also passed through the job sandbox. `worker.sandbox.envAllow` adds further environment variable names (patterns such as `MY_*` are allowed) that reach job processes; `OPENCODE_*` and the env names of `credentials` are always allowed. |
| `imagePullSecrets` | []LocalObjectReference | - | Private registry authentication |

**Per-Agent ServiceAccount.** The operator always creates and owns a dedicated ServiceAccount `kubeadp-agent-<name>` for every Agent and runs the Agent's server pod with it (token automount disabled, so no Kubernetes token is mounted unless a manifest itself mounts one via `podSpec`). Grant an Agent extra rights by binding a Role to that account — never by setting `serviceAccountName` on the pod. See [Security](../security.md).

### Concurrency Control

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `maxConcurrentJobs` | *int32 | - | Maximum number of Jobs running simultaneously. See [Concurrency & Quota](concurrency-quota.md) |
| `quota` | *QuotaConfig | - | Rate limiting for Job starts. See [Concurrency & Quota](concurrency-quota.md) |
| `stallPolicy` | *StallPolicy | - | How stalled Jobs on this Agent are retried and aborted (threshold, retries, backoff). Jobs and the KubeadpConfig can override it. See [Job Actions](job-actions.md#stalled-jobs-automatic-retry-backoff-and-abort) |

### Persistence and Lifecycle

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `persistence` | *PersistenceConfig | - | Session/workspace PVCs. See [Persistence](persistence.md) |
| `suspend` | bool | false | Scale Deployment to 0 replicas. See [Persistence](persistence.md) |
| `standby` | *StandbyConfig | - | Automatic suspend/resume lifecycle. See [Persistence](persistence.md) |
| `updatePolicy.maxWait` | duration | `60m` | How long an update of the pod waits for running jobs. See [Persistence](persistence.md#updates-wait-for-running-jobs) |

### Networking

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `extraPorts` | []ExtraPort | - | Additional Service/Deployment ports (DinD, VS Code, etc.) |
| `share` | *ShareConfig | - | Shareable terminal link. See [Share Link](share-link.md) |
| `webTerminal` | *WebTerminalConfig | enabled, port 8443 | Authenticated web terminal for the Agent (ttyd). Set `enabled: false` to turn it off or change `port`. |

### Pod Customization

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `podSpec` | *AgentPodSpec | - | Pod-level customization (security, scheduling, volumes, etc.). See [Pod Configuration](pod-configuration.md) |
| `templateRef` | *AgentTemplateReference | - | The template the Agent is an instance of. See [Agent Templates](agent-templates.md) |

## OpenCode Configuration

The `config` field allows you to provide OpenCode configuration as an inline YAML object:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  profile: "OpenCode agent with custom model configuration"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
```

The configuration is serialized to a config file inside the container and the `OPENCODE_CONFIG` environment variable is set automatically. See [OpenCode configuration schema](https://opencode.ai/config.json) for available options.

### MCP servers

MCP servers are part of the engine configuration. For OpenCode, prefer one shared server that all agents reach over HTTP:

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

### External Configuration (configRef)

Alternatively, you can reference a ConfigMap or Secret containing the OpenCode config JSON using `configRef`. This is useful when you want to manage the config separately, share it across multiple Agents, or store sensitive values in Secrets:

**From a ConfigMap:**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  profile: "OpenCode agent with ConfigMap-based config"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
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
  profile: "OpenCode agent with Secret-based config"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  configRef:
    secretRef:
      name: my-opencode-config-secret
      # key defaults to "opencode.json" if omitted
```

`configRef` fields:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `configMapRef` | *OpenCodeConfigMapReference | - | Reference a ConfigMap containing the OpenCode config JSON. Mutually exclusive with `secretRef` |
| `secretRef` | *OpenCodeConfigSecretReference | - | Reference a Secret containing the OpenCode config JSON. Mutually exclusive with `configMapRef` |

Nested reference fields (`configMapRef` / `secretRef`):

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | Name of the ConfigMap/Secret in the same namespace |
| `key` | string | `opencode.json` | Key in the ConfigMap/Secret containing the OpenCode config JSON |

> **Note**: `config` and `configRef` are mutually exclusive. The controller enforces this at reconcile time (since the `config` field uses `x-kubernetes-preserve-unknown-fields`, CRD-level CEL validation cannot reference it). If both are set, the Agent will fail to reconcile and no Deployment will be created.

## Agent-Only Fields

The following fields can only be set on Agent (not on AgentTemplate):

| Field | Description |
|-------|-------------|
| `profile` | Human-readable agent summary |
| `port` | OpenCode server port |
| `persistence` | Session/workspace PVCs |
| `suspend` | Manual suspend flag |
| `standby` | Auto suspend/resume config |
| `share` | Shareable terminal link config |
| `templateRef` | Reference to AgentTemplate |

See [Agent Templates](agent-templates.md) for merge behavior when using `templateRef`.

## Global Instructions for Worker Jobs

Every Worker Agent's job process is started with a set of "global instructions" that the
agent embeds into each job's context (an `AGENTS.md`-style block). This is how you give
every job the same organizational rules — code style, commit conventions, security
reminders — without repeating them per Job.

The instructions are read by `kubeadp-agent worker` from the file named by the
`KUBEADP_INSTRUCTIONS_FILE` environment variable, defaulting to
`/etc/kubeadp-agent/instructions/global.md`. When the file is present it is loaded as the
global block; when it is absent the worker logs
`instructions: global file ... not present; continuing without it` and jobs simply run
without a global block.

On a Worker Agent, use the managed `spec.instructions.global` field — it mounts a
user-owned ConfigMap key read-only at `/etc/kubeadp-agent/instructions/global.md` (the
worker's default path), and rolls the pod when the referenced ConfigMap changes (the
controller tracks it with the `kubeadp.io/instructions-hash` annotation). On an
orchestrator Agent, use the `orchestrator.instructions` field instead, which also
supports per-session files (see [Agent roles](agent-roles.md)):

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
  profile: "Worker agent with global instructions for every job"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  instructions:
    global:
      name: agent-global-instructions
      key: global.md
```

The `global` selector is a `ConfigMapKeySelector`: `name` and `key` are required,
`optional` is accepted. Only the `global` key is honoured on a Worker Agent; the
`sessionsFrom` field of the `instructions` object is ignored there (per-session files
exist on orchestrator Agents only).

With `podSpec.extraVolumes` + `podSpec.extraVolumeMounts` you can still hand-mount a
ConfigMap at the default path yourself (for example to combine several keys, or when you
need the file somewhere other than the default global path):

Notes:

- With the manual `subPath: global.md` line the single ConfigMap key is mounted as a
  regular file at the exact default path. Without `subPath` the ConfigMap would be mounted
  as a directory and the worker would report the file as unreadable. The managed
  `spec.instructions.global` field handles this for you.
- Point `KUBEADP_INSTRUCTIONS_FILE` at a different path via `podSpec.extraEnv` if you
  prefer to keep the file outside `/etc/kubeadp-agent` (for example to avoid clashing with
  a managed mount), then mount the ConfigMap there instead.
- The instructions file is read by the worker control plane, **not** by the job's sandbox,
  so it does not need to be listed in `worker.sandbox.roPaths`.
- Per-engine materialization details are in the agent documentation
  (`src/kubeadp-agent/DOCS.md`) and its specification (`src/kubeadp-agent/SPEC.md`); per-session
  instruction files under
  `/etc/kubeadp-agent/instructions/sessions/` (or `KUBEADP_INSTRUCTIONS_SESSIONS_DIR`) are
  layered on top of the global file.

## Job Sandbox Visibility (`roPaths` and `envAllow`)

A Job runs inside a sandbox with **its own `HOME` and a private `/tmp`**. The sandbox is
separate from the Agent pod's filesystem and environment:

- Files you plant under the pod's `/tmp`, or under the server container's `HOME`, are
  **not** visible inside a job — the job has its own private `/tmp` and its own `HOME`
  (`/data/sessions/home` with `persistence.sessions`, else `/tmp`, ephemeral).
- An environment variable set on the worker pod is only passed to the job process when its
  name is on the sandbox allow-list.

To give jobs a file, mount it **outside `/tmp`** and (for read access from inside the job)
list its directory in `worker.sandbox.roPaths`; to give jobs an environment variable, list
its name in `worker.sandbox.envAllow`. Example — a kubeconfig for a CI cluster:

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
        user:
          token: REDACTED

---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ci-agent
spec:
  profile: "Worker agent with CI kubeconfig available to jobs"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  worker:
    sandbox:
      # The directory holding the kubeconfig is mounted read-only into the job sandbox.
      roPaths:
        - /etc/ci-kubeconfig
      # The variable pointing at the kubeconfig reaches the job process.
      envAllow:
        - CI_KUBECONFIG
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
```

A job can then run `kubectl --kubeconfig "$CI_KUBECONFIG" get nodes`.

Rules of thumb:

- Mount paths are directories; list the mount **directory** (here `/etc/ci-kubeconfig`),
  not the file, in `roPaths`. Paths must be absolute and must not contain `..`.
- `envAllow` accepts exact names or trailing-star patterns such as `MY_*`.
- `OPENCODE_*`, the `env` names of `credentials`, and the proxy variables of `spec.proxy`
  reach jobs without listing them. Git tokens of Git contexts never reach jobs.
- Values set via `podSpec.extraEnv` with `valueFrom` (Secrets/ConfigMaps) that you want in
  jobs work the same way: put the variable's *name* in `envAllow`; the sandbox passes the
  value through, it is never written to a file or logged.

## Agent Roles (`worker` vs `orchestrator`) and `repo-sync`

Agents support `spec.hosts`:
- `worker` (default): runs `kubeadp-agent worker` to execute Jobs.
- `orchestrator`: runs `kubeadp-agent orchestrator` with `AGENT_ORCHESTRATE_CONFIG=/etc/agent-orchestrate/config.json`, managing `AgentSession`s, optional A2A (`spec.orchestrator.a2a`), web terminal (`spec.orchestrator.webTerminal`), preview ports (`spec.orchestrator.preview`), instruction mounts (`spec.orchestrator.instructions`) and supervisor options (`spec.orchestrator.supervisor`). Persistent storage for an orchestrator Agent is configured with the Agent-level `spec.persistence`. See [Agent roles](agent-roles.md).

Git contexts on all Agents are synced by `kubeadp-agent repo-sync` (configured via `/etc/kubeadp-agent/repo-sync.toml` from `<agent>-repo-sync` ConfigMap): an init container (`--once`) prepares the repositories and a `repo-sync` sidecar keeps them updated.
