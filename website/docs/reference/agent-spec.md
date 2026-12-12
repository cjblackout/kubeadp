---
title: "Agent specification"
sidebar_position: 1
slug: /features/agent-configuration
description: Every field of the Agent resource, grouped into topics with examples.
---

# Agent specification

The `Agent` resource centralizes the execution environment of a kubeadp Agent: which harness engine runs, what image and sandbox it uses, how jobs start, what they can see, and how the Agent behaves under load. This page is the field reference for `spec`; topics such as credentials, pod customization and quota link out to their dedicated pages.

## Quick tour

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: default
spec:
  profile: "Default development agent with org standards and GitHub access"
  engine: claude-code
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  port: 4096
  serviceAccountName: kubeadp-agent

  extraPorts:
    - name: docker
      port: 2375
      targetPort: 2375
      protocol: TCP

  contexts:
    - type: Text
      text: |
        # Organization Standards
        - Use signed commits
        - Follow Go conventions

  skills:
    - name: team-skills
      git:
        repository: https://github.com/my-org/ai-skills.git
        ref: main
        path: skills/

  credentials:
    - name: github-token
      secretRef:
        name: github-creds
        key: token
      env: GITHUB_TOKEN

  caBundle:
    configMapRef:
      name: corporate-ca-bundle
      key: ca-bundle.crt

  proxy:
    httpProxy: "http://proxy.corp.example.com:8080"
    httpsProxy: "http://proxy.corp.example.com:8080"
    noProxy: "localhost,127.0.0.1,.svc,.cluster.local"

  imagePullSecrets:
    - name: my-registry-secret

  maxConcurrentJobs: 3
  quota:
    maxJobStarts: 20
    windowSeconds: 3600

  share:
    enabled: true
    expiresAt: "2026-12-31T23:59:59Z"
    allowedIPs:
      - "10.0.0.0/8"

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

## Table of contents

- [Identity and runtime](#identity-and-runtime)
- [Context and knowledge](#context-and-knowledge)
- [Configuration and extensibility](#configuration-and-extensibility)
- [Engine](#engine)
- [Engine configuration](#engine-configuration)
- [Security and authentication](#security-and-authentication)
- [Concurrency control](#concurrency-control)
- [Persistence and lifecycle](#persistence-and-lifecycle)
- [Networking](#networking)
- [Pod customization](#pod-customization)
- [Agent-only fields](#agent-only-fields)
- [Global instructions](#global-instructions)
- [Job sandbox visibility](#job-sandbox-visibility)
- [Roles and repo-sync](#roles-and-repo-sync)

## Identity and runtime

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `profile` | string | - | Brief human-readable summary (informational only) |
| `kubeadpImage` | string | `ghcr.io/cjblackout/kubeadp-agent:2026.12.4` | kubeadp-agent image; the server container by default, `/tools` provisioning when an explicit `executorImage` is set |
| `agentImage` | string | - | Deprecated, ignored |
| `executorImage` | string | `kubeadpImage` | Main worker container image (runs `kubeadp-agent worker`) |
| `attachImage` | string | - | Deprecated, ignored |
| `workspaceDir` | string | `/workspace` | Agent working directory |
| `command` | []string | `kubeadp-agent worker` (default) | Command to run in the worker container |
| `engine` | *Engine | `opencode` (platform default) | Harness engine that runs every Job and AgentSession on this Agent: `opencode`, `antigravity` or `claude-code` (see [Engine](#engine)). Must match `worker.defaultEngine` when both are set |
| `port` | int32 | 4096 | Port the Agent's worker service listens on (Jobs and the CLI reach the worker API through it) |
| `serviceAccountName` | string | `default` | Kubernetes ServiceAccount for the Agent pod (the namespace's `default` ServiceAccount when neither the Agent nor its template names one) |
| `teamRef` | object | - | References a `Team` in the same namespace (`name`). Agents with the same `teamRef` share one API token and jobset root key (Secret `kubeadp-group-<team>`), so an orchestrator can start jobs on its workers and A2A messages verify across them. See [Teams](../concepts/teams.md) |

## Context and knowledge

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `contexts` | []ContextItem | - | Inline context definitions (Text, ConfigMap, Git, Runtime, URL). See [Context System](../guides/contexts.md) |
| `skills` | []SkillSource | - | External SKILL.md sources from Git repos. See [Skills](../guides/skills.md) |

## Configuration and extensibility

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `plugins` | []PluginSpec | - | OpenCode engine plugins to install and load. See [Plugins](../guides/plugins.md) |
| `config` | *runtime.RawExtension | - | Inline engine configuration (the OpenCode engine: a YAML/JSON object written to the OpenCode config file). Mutually exclusive with `configRef`. See [Engine configuration](#engine-configuration) |
| `configRef` | *OpenCodeConfigSource | - | Reference a ConfigMap or Secret containing the engine config. Mutually exclusive with `config`. See [Engine configuration](#engine-configuration) |

## Engine

kubeadp runs agent harnesses — coding CLIs that wrap a model with tools, a loop, sessions and permissions. An Agent pins exactly one harness with `spec.engine`, and every Job and AgentSession on that Agent runs with it. The supported engines are:

| Engine | `spec.engine` | Notes |
|--------|---------------|-------|
| Antigravity | `antigravity` | Google's agentic CLI |
| Claude Code | `claude-code` | Anthropic's agentic CLI |
| OpenCode | `opencode` | An open-source harness; supports server plugins via `plugin` in the config |

The engine your Agent actually runs is resolved in this order:

1. `spec.engine`, when set.
2. `spec.worker.defaultEngine`, when set.
3. The platform default, `opencode`.

`spec.engine` must match `spec.worker.defaultEngine` when both are set; the API rejects an Agent that sets them to different values. A Job never picks its own engine — the engine is a property of the Agent (or AgentTemplate) it runs on, so describe the engine on the Agent and keep the Job free of it.

Teams may declare a default engine for their members (`spec.engine`); it acts as a template default that an Agent can override.

## Engine configuration

Each engine is configured through its own configuration file; kubeadp passes one engine-neutral field through the spec:

- **OpenCode**: the `config` field (or `configRef`) provides the OpenCode configuration as an inline YAML/JSON object. The controller serializes it to a config file and sets `OPENCODE_CONFIG` so the engine loads it; skills and plugins are merged into the same file. Keys default to `opencode.json` in the ConfigMap or Secret.
- **Antigravity** and **Claude Code**: configure the engine with its own configuration files and environment variables on the Agent pod (`podSpec.extraEnv` and `worker.sandbox.envAllow` when the value must reach jobs). kubeadp does not inject engine config for these engines; it treats them as black-box harnesses.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: antigravity-agent
spec:
  engine: antigravity
  profile: "Antigravity agent"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
```

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  engine: opencode
  profile: "OpenCode agent"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  config:
    model: anthropic/claude-sonnet-4-5
```

### External configuration (configRef)

Alternatively, reference a ConfigMap or Secret containing the OpenCode config with `configRef`. This is useful when you manage the config separately, share it across multiple Agents, or store sensitive values in Secrets.

**From a ConfigMap:**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  profile: "OpenCode agent with ConfigMap-based config"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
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
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  configRef:
    secretRef:
      name: my-opencode-config-secret
      # key defaults to "opencode.json" if omitted
```

`configRef` fields:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `configMapRef` | *OpenCodeConfigMapReference | - | Reference a ConfigMap containing the OpenCode config. Mutually exclusive with `secretRef` |
| `secretRef` | *OpenCodeConfigSecretReference | - | Reference a Secret containing the OpenCode config. Mutually exclusive with `configMapRef` |

Nested reference fields (`configMapRef` / `secretRef`):

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | (required) | Name of the ConfigMap/Secret in the same namespace |
| `key` | string | `opencode.json` | Key in the ConfigMap/Secret containing the engine config |

:::note
`config` and `configRef` are mutually exclusive. The controller enforces this at reconcile time (since the `config` field uses `x-kubernetes-preserve-unknown-fields`, CRD-level CEL validation cannot reference it). If both are set, the Agent fails to reconcile and no Deployment is created.
:::

These fields configure the OpenCode engine specifically. Antigravity and Claude Code do not read `config`/`configRef`; configure them through their own files and environment variables.

## Security and authentication

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `credentials` | []Credential | - | Secrets mounted as env vars or file mounts. See [Credentials](../reference/security/credentials.md) |
| `caBundle` | *CABundleConfig | - | Custom CA certificates for TLS. See [Enterprise](../reference/enterprise.md) |
| `proxy` | *ProxyConfig | - | HTTP/HTTPS proxy settings. See [Enterprise](../reference/enterprise.md). The proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, lowercase too) are also passed through the job sandbox. `worker.sandbox.envAllow` adds further environment variable names (patterns such as `MY_*` are allowed) that reach job processes; `OPENCODE_*` and the env names of `credentials` are always allowed. |
| `imagePullSecrets` | []LocalObjectReference | - | Private registry authentication |

## Concurrency control

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `maxConcurrentJobs` | *int32 | - | Maximum number of Jobs running simultaneously. See [Quota and concurrency](../reference/quota-and-concurrency.md) |
| `quota` | *QuotaConfig | - | Rate limiting for Job starts. See [Quota and concurrency](../reference/quota-and-concurrency.md) |
| `stallPolicy` | *StallPolicy | - | How stalled Jobs on this Agent are retried and aborted (threshold, retries, backoff). Jobs and the KubeadpConfig can override it. See [Job control](../guides/job-control.md) |

## Persistence and lifecycle

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `persistence` | *PersistenceConfig | - | Session/workspace PVCs. See [Persistence](../guides/persistence.md) |
| `suspend` | bool | false | Scale Deployment to 0 replicas. See [Persistence](../guides/persistence.md) |
| `standby` | *StandbyConfig | - | Automatic suspend/resume lifecycle. See [Persistence](../guides/persistence.md) |

## Networking

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `extraPorts` | []ExtraPort | - | Additional Service/Deployment ports (DinD, VS Code, etc.) |
| `share` | *ShareConfig | - | Shareable terminal link. See [Share Link](../guides/share-link.md) |
| `webTerminal` | *WebTerminalConfig | enabled, port 8443 | Authenticated web terminal for the Agent (ttyd). Set `enabled: false` to turn it off or change `port`. |

## Pod customization

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `podSpec` | *AgentPodSpec | - | Pod-level customization (security, scheduling, volumes, etc.). See [Pod configuration](../reference/pod-configuration.md) |
| `templateRef` | *AgentTemplateReference | - | Inherit base config from an AgentTemplate. See [Agent templates](../reference/agent-templates.md) |

## Agent-only fields

The following fields can be set only on an Agent (not on an AgentTemplate):

| Field | Description |
|-------|-------------|
| `profile` | Human-readable agent summary |
| `port` | Port the worker service listens on |
| `persistence` | Session/workspace PVCs |
| `suspend` | Manual suspend flag |
| `standby` | Auto suspend/resume config |
| `share` | Shareable terminal link config |
| `templateRef` | Reference to AgentTemplate |

See [Agent templates](../reference/agent-templates.md) for merge behavior when using `templateRef`.

## Global instructions

Every worker Agent's job process starts with a set of "global instructions" that the agent embeds into each job's context (an `AGENTS.md`-style block). This is how you give every job the same organizational rules — code style, commit conventions, security reminders — without repeating them per Job.

The instructions are read by `kubeadp-agent worker` from the file named by the `KUBEADP_INSTRUCTIONS_FILE` environment variable, defaulting to `/etc/kubeadp-agent/instructions/global.md`. When the file is present it is loaded as the global block; when it is absent the worker logs `instructions: global file ... not present; continuing without it` and jobs run without a global block.

On a worker Agent, use the managed `spec.instructions.global` field — it mounts a user-owned ConfigMap key read-only at `/etc/kubeadp-agent/instructions/global.md` (the worker's default path), and rolls the pod when the referenced ConfigMap changes (the controller tracks it with the `kubeadp.io/instructions-hash` annotation). On an orchestrator Agent, use the `orchestrator.instructions` field instead, which also supports per-session files (see [Agent roles](../concepts/agent-roles.md)):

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
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  instructions:
    global:
      name: agent-global-instructions
      key: global.md
```

The `global` selector is a `ConfigMapKeySelector`: `name` and `key` are required, `optional` is accepted. Only the `global` key is honoured on a worker Agent; the `sessionsFrom` field of the `instructions` object is ignored there (per-session files exist on orchestrator Agents only).

With `podSpec.extraVolumes` + `podSpec.extraVolumeMounts` you can still hand-mount a ConfigMap at the default path yourself (for example to combine several keys, or when you need the file somewhere other than the default global path).

Notes:

- With the manual `subPath: global.md` line the single ConfigMap key is mounted as a regular file at the exact default path. Without `subPath` the ConfigMap would be mounted as a directory and the worker would report the file as unreadable. The managed `spec.instructions.global` field handles this for you.
- Point `KUBEADP_INSTRUCTIONS_FILE` at a different path via `podSpec.extraEnv` if you prefer to keep the file outside `/etc/kubeadp-agent` (for example to avoid clashing with a managed mount), then mount the ConfigMap there instead.
- The instructions file is read by the worker control plane, **not** by the job's sandbox, so it does not need to be listed in `worker.sandbox.roPaths`.
- Per-engine materialization details are in the agent documentation (`src/kubeadp-agent/DOCS.md`) and its specification (`src/kubeadp-agent/SPEC.md`); per-session instruction files under `/etc/kubeadp-agent/instructions/sessions/` (or `KUBEADP_INSTRUCTIONS_SESSIONS_DIR`) are layered on top of the global file.

## Job sandbox visibility

A Job runs inside a sandbox with **its own `HOME` and a private `/tmp`**. The sandbox is separate from the Agent pod's filesystem and environment:

- Files you plant under the pod's `/tmp`, or under the server container's `HOME`, are **not** visible inside a job — the job has its own private `/tmp` and its own `HOME` (`/data/sessions/home` with `persistence.sessions`, else `/tmp`, ephemeral).
- An environment variable set on the worker pod is only passed to the job process when its name is on the sandbox allow-list.

To give jobs a file, mount it **outside `/tmp`** and (for read access from inside the job) list its directory in `worker.sandbox.roPaths`; to give jobs an environment variable, list its name in `worker.sandbox.envAllow`. Example — a kubeconfig for a CI cluster:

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
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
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

- Mount paths are directories; list the mount **directory** (here `/etc/ci-kubeconfig`), not the file, in `roPaths`. Paths must be absolute and must not contain `..`.
- `envAllow` accepts exact names or trailing-star patterns such as `MY_*`.
- `OPENCODE_*`, the `env` names of `credentials`, and the proxy variables of `spec.proxy` reach jobs without listing them. Git tokens of Git contexts never reach jobs.
- Values set via `podSpec.extraEnv` with `valueFrom` (Secrets/ConfigMaps) that you want in jobs work the same way: put the variable's *name* in `envAllow`; the sandbox passes the value through, it is never written to a file or logged.

## Roles and repo-sync

Agents support `spec.role`:
- `worker` (default): runs `kubeadp-agent worker` to execute Jobs.
- `orchestrator`: runs `kubeadp-agent orchestrator` with `AGENT_ORCHESTRATE_CONFIG=/etc/agent-orchestrate/config.json`, managing `AgentSession`s, optional A2A (`spec.orchestrator.a2a`), web terminal (`spec.orchestrator.webTerminal`), preview ports (`spec.orchestrator.preview`), instruction mounts (`spec.orchestrator.instructions`), supervisor options (`spec.orchestrator.supervisor`) and job adoption (`spec.orchestrator.adoption`). Persistent storage for an orchestrator Agent is configured with the Agent-level `spec.persistence`. See [Agent roles](../concepts/agent-roles.md).

Git contexts on all Agents are synced by `kubeadp-agent repo-sync` (configured via `/etc/kubeadp-agent/repo-sync.toml` from the `<agent>-repo-sync` ConfigMap): an init container (`--once`) prepares the repositories and a `repo-sync` sidecar keeps them updated.
