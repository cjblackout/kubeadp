---
sidebar_position: 2
title: Setting Up an Agent
description: Step-by-step guide to configure a production-ready AI agent on Kubernetes
---

# Setting Up an Agent

This guide walks you through configuring a fully functional Agent — from choosing your AI model to enabling persistence, skills, and context. By the end, you'll have a production-ready Agent running on Kubernetes.

:::tip Prerequisites
Make sure kubeadp is installed on your cluster. See [Getting Started](getting-started.md) for installation instructions.
:::

## Overview

An Agent in kubeadp is a persistent, running AI service on Kubernetes. Configuring one involves:

1. **Model & Provider** — Which AI model powers the agent (most important)
2. **Images** — The runtime environment (init container + executor)
3. **Workspace** — Where the agent works
4. **Features** — Persistence, standby, skills, context, and more

## Step 1: Configure the AI Model

This is the most critical step. kubeadp runs [OpenCode](https://opencode.ai) under the hood, so model configuration follows the OpenCode config format. You provide this via the Agent's `config` field as an inline YAML object.

### Minimal Configuration

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
```

The `config` field is serialized to a config file inside the container. The `OPENCODE_CONFIG` environment variable is set automatically — you don't need to do anything else.

The worker reads every opencode config file it can find — the Agent's own config file (`OPENCODE_CONFIG`) and the global config (`$XDG_CONFIG_HOME/opencode/opencode.json`, default `~/.config/opencode/opencode.json`) — and merges the models declared in each (as `provider/models/*` or a top-level `model`) with the engine's own `opencode models` listing, de-duplicating by model id. The Models tab and any model dropdown therefore show configured models even before the engine has finished its first (cold) listing.

On a cold start the engine's listing may time out while the worker is still warming up. In that case the worker answers the models endpoint with `503 { "code": "not_ready" }`, the operator passes that through unchanged, and the dashboard shows **"Model list not ready yet"** and retries automatically — it does not claim the worker has no models. A listing that succeeds with no models stays an empty (successful) result.

### Model Format

Models use the format **`provider/model-id`**:

| Provider | Example Model ID | API Key Env Var |
|----------|-----------------|-----------------|
| Anthropic | `anthropic/claude-sonnet-4-5` | `ANTHROPIC_API_KEY` |
| Google | `google/gemini-2.5-pro` | `GOOGLE_API_KEY` |
| OpenAI | `openai/gpt-5.1-codex` | `OPENAI_API_KEY` |
| DeepSeek | `deepseek/deepseek-chat` | `DEEPSEEK_API_KEY` |
| OpenCode Zen (free) | `opencode/big-pickle` | *(none required)* |

For the full list of 75+ supported providers, see the [OpenCode Providers documentation](https://opencode.ai/docs/providers).

For model selection and configuration options, see the [OpenCode Models documentation](https://opencode.ai/docs/models).

### Providing API Keys

Most providers require an API key. Use the `credentials` field to mount a Kubernetes Secret as environment variables:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: ai-credentials
  namespace: test
type: Opaque
stringData:
  ANTHROPIC_API_KEY: "sk-ant-xxxxx"
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
  credentials:
    - name: anthropic
      secretRef:
        name: ai-credentials
```

When no `key` or `mountPath` is specified, all keys in the Secret are injected as environment variables. This is the simplest way to provide API keys.

### Advanced Config Options

The `config` field supports the full [OpenCode configuration schema](https://opencode.ai/config.json). Common options:

```yaml
config:
  $schema: https://opencode.ai/config.json
  model: anthropic/claude-sonnet-4-5
  small_model: anthropic/claude-haiku-4-5
  share: disabled
  autoupdate: false
  provider:
    anthropic:
      options:
        baseURL: https://your-proxy.example.com/v1
```

For full configuration reference, see the [OpenCode Config documentation](https://opencode.ai/docs/config).

## Step 2: Choose Your Images

kubeadp uses a **single-server pattern**:

| Container | Field | Role |
|-----------|-------|------|
| **Server Container** | `kubeadpImage` (default: `kubeadpImage`) | Runs `kubeadp-agent worker`. Defaults to the `kubeadp-agent` image, which bundles the `kubeadp-agent` binary, `kubeadp-cli` and the `opencode` CLI under `/usr/local/bin`. |
| **Kubeadp Init Container** | `kubeadpImage` (only when explicit `kubeadpImage`) | Copies `kubeadp-agent`, `kubeadp-cli` and `opencode` to the shared `/tools` volume so a custom agent image can run the worker. |

:::info How the single-server pattern works
By default the Agent Deployment runs the `kubeadp-agent` image directly: no init container is needed because that image already contains the `kubeadp-agent` binary and the `opencode` CLI. When you set an explicit `kubeadpImage` (your own development environment), a `kubeadp-init` container copies the three binaries to `/tools` and the worker runs from `/tools/kubeadp-agent`.
:::

### Available Images

| Image | Type | Description |
|-------|------|-------------|
| `kubeadp-agent` | Server | Runs `kubeadp-agent worker`; bundles `kubeadp-agent`, `kubeadp-cli`, `opencode` (see `docker/kubeadp-agent/`) |
| `kubeadp-agent` | Worker (Executor) | Universal development environment with Go, Node.js, Python, kubectl, helm |
| `echo` | Testing | Minimal Alpine image for E2E testing |

### Default Images

Default server and agent images are configured cluster-wide in the Helm chart (`agent.image` and `agent.image` in `charts/kubeadp/values.yaml`):

- **Server (`agent.image`)**: `ghcr.io/cjblackout/kubeadp-agent` pinned by `agent.image.digest` in each release (set `agent.image.digest=""` to select by `agent.image.tag` instead; `digest` wins when both are set).
- **Agent executor (`agent.image`)**: `ghcr.io/cjblackout/kubeadp-agent:latest` (overridable via `agent.kubeadpImage.repository`, `digest`, or `tag`).

For most users, the chart defaults work out of the box — images are managed at the cluster level in Helm values rather than in the dashboard UI. Explicit `Agent.spec.kubeadpImage` / `Agent.spec.kubeadpImage` fields still override the chart defaults for API compatibility.

### Image Resolution

When configuring an Agent, the controller resolves images as follows:

| Configuration | Server Container | Init Container |
|--------------|------------------|----------------|
| Only `kubeadpImage` set | `kubeadpImage` (runs `kubeadp-agent worker`) | None |
| Explicit `kubeadpImage` set | `kubeadpImage` (runs `/tools/kubeadp-agent worker`) | `kubeadpImage` (copies binaries to `/tools`) |
| Neither set | Default kubeadp-agent image | None |

### Deprecated Fields

`agentImage` and `attachImage` are deprecated and **ignored**: Job Pods that reference an Agent run `kubeadp job-submit` from the kubeadp system image and submit a job to the Agent's kubeadp-agent worker. The fields are still accepted for compatibility.

### System Containers and Extra Environment Variables

The `podSpec` field supports adding system container overrides and extra environment variables. This is useful for:

- **OpenShift SCC compatibility**: Override `HOME` for `git-init` containers that need a writable home directory
- **Private npm registries**: Inject authentication tokens into all containers
- **Corporate CA bundles**: Mount certificates into specific init containers

```yaml
spec:
  podSpec:
    # Extra env vars injected into ALL containers (init + worker)
    extraEnv:
      - name: NODE_OPTIONS
        value: "--max-old-space-size=4096"

    # Per-container-type overrides for system containers
    systemContainers:
      gitInit:
        extraEnv:
          - name: HOME
            value: /tmp
      repoSync:
        extraEnv:
          - name: HOME
            value: /tmp
        extraVolumeMounts:
          - name: corp-ca
            mountPath: /etc/ssl/corp
            readOnly: true
```

The `systemContainers` field has keys for each container type:
- `openCodeInit` — Copies the `kubeadp-agent`, `kubeadp-cli` and `opencode` binaries to `/tools`
- `contextInit` — Copies ConfigMap content into the workspace
- `gitInit` — Clones Git repositories (all `git-init-*` containers)
- `repoSync` — The repo-sync init container and sidecar (clone and periodic sync of Git contexts)
- `pluginInit` — Installs OpenCode plugins via npm

See [Pod Configuration](features/pod-configuration.md) for detailed examples.

### Custom Agent Images

The default `kubeadp-agent` image includes Go, Node.js, and Python. If your project needs a different runtime (Rust, Java, Ruby, etc.), build a custom agent image:

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:latest

# Add your language runtime
RUN apt-get update && apt-get install -y \
    rustc cargo

# Add project-specific tools
RUN pip install your-framework
```

Then reference it in your Agent:

```yaml
spec:
  kubeadpImage: your-registry.example.com/custom-kubeadp-agent:v1.0
```

### Building Agent Images

For local development (Kind clusters):

```bash
# Build executor containers
make agent-build AGENT=kubeadp-agent

# Customize registry and version
make agent-build AGENT=kubeadp-agent IMG_REGISTRY=docker.io IMG_ORG=myorg VERSION=v1.0.0
```

For remote/production clusters (OpenShift, EKS, GKE, etc.):

```bash
# Multi-arch build and push
make agent-buildx AGENT=kubeadp-agent
```

For detailed guidance on building custom agent images, see the [Agent Developer Guide](https://github.com/cjblackout/kubeadp/tree/main/agents).

## Step 3: Set the Workspace Directory

The `workspaceDir` field defines where the agent works inside the container. This is where code gets cloned, files get created, and the agent does its work.

```yaml
spec:
  workspaceDir: /workspace
```

**Relationship with Context:** When you add [Git contexts](#context), they are cloned into subdirectories of `workspaceDir`. For example, a Git context with `mountPath: my-repo` will be available at `/workspace/my-repo`.

**Relationship with Persistence:** If you enable [workspace persistence](#persistence), the `workspaceDir` is backed by a PersistentVolumeClaim. Files in this directory survive pod restarts.

## Step 4: Enable Agent Features

With model, images, and workspace configured, your Agent is ready to run. The following features are optional but highly recommended for production use.

### Per-Agent ServiceAccount

The operator always creates and owns a dedicated ServiceAccount `kubeadp-agent-<name>` for your Agent and runs the Agent's server pod and job pods with it (token automount disabled). You do not set a ServiceAccount anywhere in the Agent spec. To grant the Agent extra rights — for example reading a Secret — bind a Role to that account:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: my-agent-extra
  namespace: default
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    resourceNames: ["my-credentials"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: my-agent-extra
  namespace: default
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: my-agent-extra
subjects:
  - kind: ServiceAccount
    name: kubeadp-agent-my-agent
    namespace: default
```

### Persistence

By default, Agent pods use ephemeral storage (EmptyDir) — everything is lost on restart. Enable persistence to preserve:

- **Sessions** — Conversation history (OpenCode's SQLite database)
- **Workspace** — Cloned repos, generated files, build artifacts

```yaml
spec:
  persistence:
    sessions:
      size: "1Gi"       # Conversation history survives restarts
    workspace:
      size: "10Gi"      # Workspace files survive restarts
```

Both fields are optional — you can persist sessions only, workspace only, or both. The controller automatically creates a PersistentVolumeClaim (PVC) for each, using your cluster's default StorageClass. To use a specific StorageClass, set `storageClassName`:

```yaml
spec:
  persistence:
    workspace:
      storageClassName: "fast-ssd"
      size: "10Gi"
```

See [Persistence & Lifecycle](features/persistence.md) for the full explanation of how Kubernetes storage works with kubeadp.

### Standby (Auto Suspend/Resume)

Save cluster resources by automatically suspending idle Agents:

```yaml
spec:
  standby:
    idleTimeout: "30m"   # Suspend after 30 minutes with no active Jobs
```

When a new Job arrives, the Agent resumes automatically. Active web terminal or CLI sessions prevent auto-suspend.

You can also manually suspend/resume an Agent:

```bash
# Suspend
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":true}}'
# Resume
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":false}}'
```

See [Persistence & Lifecycle — Suspend/Resume](features/persistence.md#suspendresume) for details.

### Context

Contexts provide knowledge to the agent — codebases, documentation, configuration. kubeadp supports multiple context types:

```yaml
spec:
  contexts:
    # Clone a Git repository into the workspace
    - name: my-codebase
      description: "Main application codebase"
      type: Git
      git:
        repository: https://github.com/your-org/your-repo.git
        ref: main
      mountPath: code/         # Available at /workspace/code/

    # Inline text context (written to .kubeadp/context.md)
    - name: coding-standards
      description: "Team coding guidelines"
      type: Text
      text: |
        Always use TypeScript strict mode.
        Follow the repository's existing patterns.

    # Reference a ConfigMap
    - name: project-config
      description: "Shared project configuration"
      type: ConfigMap
      configMap:
        name: project-docs
        key: guidelines.md
```

**Context vs Workspace:** Contexts are *inputs* — they provide information the agent needs. The workspace is the *working area* — it's where the agent reads contexts and creates output.

Git contexts support **auto-sync** to keep code up-to-date without pod restarts:

```yaml
contexts:
  - name: my-repo
    type: Git
    git:
      repository: https://github.com/your-org/repo.git
      ref: main
      sync:
        enabled: true
        interval: "5m"
        policy: HotReload    # Update in-place, no restart
    mountPath: repo/
```

See [Flexible Context System](features/context-system.md) for all context types and examples.

### Skills

Skills are reusable AI capabilities defined as `SKILL.md` files. They teach the agent *how to do things* (as opposed to contexts, which tell the agent *what it knows*).

```yaml
spec:
  skills:
    - name: community-skills
      git:
        repository: https://github.com/anthropics/skills.git
        ref: main
        path: skills/
        names:              # Optional: pick specific skills
          - frontend-design
          - skill-creator
```

kubeadp automatically clones the skill repos and injects the paths into the OpenCode config. See [Skills](features/skills.md) for private repos and advanced usage.

### Plugins

Plugins extend Agent behavior at a deeper level — custom tools, auth providers, message interception, event handling, and more. They are OpenCode TypeScript plugins declared on the Agent spec. The controller creates a plugin-init container that runs `npm install` to download plugins into a shared volume — the executor container loads them without needing npm:

```yaml
spec:
  plugins:
    - name: "cc-safety-net"
    - name: "@nicholasgriffintn/opencode-plugin-otel"
      options:
        endpoint: "http://otel-collector:4318"
```

The controller installs plugins to `/plugins/node_modules/` and merges `file://` paths into the OpenCode `plugin` array. Plugin credentials are provided via `spec.credentials`. See [Plugins](features/plugins.md) for options, templates, and field reference.

### Concurrency & Quota

Control how many Jobs can run simultaneously and limit job creation rate:

```yaml
spec:
  maxConcurrentJobs: 3      # Max 3 jobs running at once
  quota:
    maxJobStarts: 20        # Max 20 jobs per hour
    windowSeconds: 3600
```

See [Concurrency & Quota](features/concurrency-quota.md) for details.

## Complete Example

Here's a production-ready Agent combining all the key features:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: ai-credentials
  namespace: my-team
type: Opaque
stringData:
  ANTHROPIC_API_KEY: "sk-ant-xxxxx"
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: team-agent
  namespace: my-team
spec:
  # Profile: human-readable description (informational only)
  profile: "Full-stack development agent for the platform team"

  # Step 1: AI Model Configuration
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
    share: disabled
    autoupdate: false
  credentials:
    - name: anthropic
      secretRef:
        name: ai-credentials

  # Step 2: Images (optional — defaults work for most cases)
  # kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.4
  # kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest

  # Step 3: Workspace
  workspaceDir: /workspace

  # Step 4: Features
  persistence:
    sessions:
      size: "1Gi"
    workspace:
      size: "10Gi"

  standby:
    idleTimeout: "30m"

  maxConcurrentJobs: 3

  contexts:
    - name: platform-repo
      description: "Platform service codebase"
      type: Git
      git:
        repository: https://github.com/your-org/platform.git
        ref: main
        sync:
          enabled: true
          interval: "5m"
          policy: HotReload
      mountPath: platform/

  skills:
    - name: team-skills
      git:
        repository: https://github.com/your-org/ai-skills.git
        ref: main
        path: skills/
```

## Using AgentTemplate for Team Sharing

If multiple Agents share common configuration (images, credentials, model), extract it into an AgentTemplate:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: team-base
  namespace: my-team
spec:
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
  credentials:
    - name: anthropic
      secretRef:
        name: ai-credentials
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: frontend-agent
  namespace: my-team
spec:
  templateRef:
    name: team-base
  profile: "Frontend development specialist"
  # Override or extend template settings
  contexts:
    - name: frontend-repo
      type: Git
      git:
        repository: https://github.com/your-org/frontend.git
        ref: main
      mountPath: frontend/
  persistence:
    sessions:
      size: "1Gi"
  standby:
    idleTimeout: "1h"
```

Agent fields override template fields for scalars. For lists (contexts, credentials), the Agent **replaces** the template list entirely.

See [Agent Templates](features/agent-templates.md) for merge behavior details.

## Submitting Jobs to Your Agent

Once your Agent is running, submit Jobs to it:

```bash
kubectl apply -n my-team -f - <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: fix-login-bug
spec:
  agentRef:
    name: team-agent
  description: "Fix the login timeout bug in src/auth/handler.go"
EOF

# Watch progress
kubectl get job -n my-team -w
```

## Further Reading: Repo-as-Agent Pattern

The kubeadp team's own agent follows the **Repo-as-Agent** pattern: a dedicated Git repository that *is* the agent, containing its identity, cross-repo context, team knowledge, skills, and scheduled workflows. The Agent you configure with kubeadp is designed to work this way.

Read more about this pattern and how we built it: [Whatever You Want to Build, Build an Agent First](/blog/repo-as-agent).

## Next Steps

- [Features](features/index.md) — Deep dive into all Agent capabilities
- [Security](security.md) — RBAC, credential management, and network proxy
- [Architecture](architecture.md) — System design and complete API reference
