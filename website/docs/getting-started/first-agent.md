---
slug: /setting-up-agent
sidebar_position: 2
title: Create your first Agent
sidebar_label: Create your first Agent
description: "Configure a working Agent: model, credentials, workspace, and the features that make it production-ready"
---

This page walks you through configuring a fully functional Agent on Kubernetes — from choosing your AI model to enabling persistence, skills, and context.

:::tip Prerequisites
Make sure kubeadp is installed on your cluster. See [Install kubeadp](install.md) for installation instructions.
:::

## Overview

An Agent in kubeadp is a persistent, running AI service on Kubernetes. Configuring one involves:

1. **Model & provider** — Which AI model powers the Agent (most important)
2. **Workspace** — Where the Agent works
3. **Features** — Persistence, standby, skills, context, and more

## Step 1: Configure the AI model

kubeadp runs [OpenCode](https://opencode.ai) under the hood, so model configuration follows the OpenCode config format. You provide it via the Agent's `config` field as an inline YAML object.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
```

The `config` field is serialized to a config file inside the container, and `OPENCODE_CONFIG` is set automatically.

The worker reads every opencode config file it can find — the Agent's own config file (`OPENCODE_CONFIG`) and the global config (`$XDG_CONFIG_HOME/opencode/opencode.json`, default `~/.config/opencode/opencode.json`) — and merges the models declared in each with the engine's own listing, de-duplicating by model id. The Models tab and any model dropdown therefore show configured models even before the engine has finished its first (cold) listing.

On a cold start the engine's listing may time out while the worker is still warming up. In that case the worker answers the models endpoint with `503 { "code": "not_ready" }`, the operator passes that through unchanged, and the dashboard shows **"Model list not ready yet"** and retries automatically — it does not claim the worker has no models. A listing that succeeds with no models stays an empty (successful) result.

### Model format

Models use the format **`provider/model-id`**:

| Provider | Example Model ID | API Key Env Var |
|----------|-----------------|-----------------|
| Anthropic | `anthropic/claude-sonnet-4-5` | `ANTHROPIC_API_KEY` |
| Google | `google/gemini-2.5-pro` | `GOOGLE_API_KEY` |
| OpenAI | `openai/gpt-5.1-codex` | `OPENAI_API_KEY` |
| DeepSeek | `deepseek/deepseek-chat` | `DEEPSEEK_API_KEY` |
| OpenCode Zen (free) | `opencode/big-pickle` | *(none required)* |

For the full list of supported providers and model options, see the [OpenCode Providers](https://opencode.ai/docs/providers) and [OpenCode Models](https://opencode.ai/docs/models) documentation.

### Providing API keys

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
  serviceAccountName: kubeadp-agent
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

See [Credentials](../reference/security/credentials.md) for more ways to inject secrets.

### Advanced config options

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

For the full configuration reference, see the [OpenCode Config documentation](https://opencode.ai/docs/config). For the complete list of fields an Agent accepts (including images, credentials and proxy), see [Agent configuration reference](../reference/agent-spec.md).

## Step 2: Set the workspace directory

The `workspaceDir` field defines where the Agent works inside the container. This is where code gets cloned, files get created, and the Agent does its work.

```yaml
spec:
  workspaceDir: /workspace
```

**Relationship with context:** When you add Git contexts, they are cloned into subdirectories of `workspaceDir`. For example, a Git context with `mountPath: my-repo` is available at `/workspace/my-repo`. See [Contexts](../guides/contexts.md).

**Relationship with persistence:** If you enable workspace persistence, `workspaceDir` is backed by a PersistentVolumeClaim, so files survive pod restarts. See [Persistence](../guides/persistence.md).

## Step 3: Enable Agent features

With model and workspace configured, your Agent is ready to run. The following features are optional but recommended for production.

### Persistence

By default, Agent pods use ephemeral storage (EmptyDir) — everything is lost on restart. Enable persistence to preserve:

- **Sessions** — Conversation history (the engine's SQLite database)
- **Workspace** — Cloned repos, generated files, build artifacts

```yaml
spec:
  persistence:
    sessions:
      size: "1Gi"       # Conversation history survives restarts
    workspace:
      size: "10Gi"      # Workspace files survive restarts
```

Both fields are optional — you can persist sessions only, workspace only, or both. See [Persistence & lifecycle](../guides/persistence.md).

### Standby (auto suspend/resume)

Save cluster resources by automatically suspending idle Agents:

```yaml
spec:
  standby:
    idleTimeout: "30m"   # Suspend after 30 minutes with no active Jobs
```

When a new Job arrives, the Agent resumes automatically. Active web terminal or CLI sessions prevent auto-suspend. You can also manually suspend or resume an Agent:

```bash
# Suspend
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":true}}'
# Resume
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":false}}'
```

See [Persistence & lifecycle](../guides/persistence.md) for details.

### Contexts

Contexts provide knowledge to the Agent — codebases, documentation, configuration. kubeadp supports multiple context types:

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
```

**Context vs workspace:** Contexts are *inputs* — they provide information the Agent needs. The workspace is the *working area* — where the Agent reads contexts and creates output. Git contexts support auto-sync to keep code up to date without pod restarts. See [Contexts](../guides/contexts.md) and [Git sync](../guides/git-sync.md).

### Skills and plugins

- **Skills** are reusable AI capabilities defined as `SKILL.md` files. They teach the Agent *how to do things* (as opposed to contexts, which tell the Agent *what it knows*). See [Skills](../guides/skills.md).
- **Plugins** extend Agent behavior at a deeper level — custom tools, auth providers, message interception, event handling, and more. See [Plugins](../guides/plugins.md).

### Concurrency and quota

Control how many Jobs can run simultaneously and limit the rate of job creation:

```yaml
spec:
  maxConcurrentJobs: 3      # Max 3 jobs running at once
  quota:
    maxJobStarts: 20        # Max 20 jobs per hour
    windowSeconds: 3600
```

See [Quota and concurrency](../reference/quota-and-concurrency.md).

## Complete example

Here is a production-ready Agent combining the key features:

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
  profile: "Full-stack development agent for the platform team"
  config:
    $schema: https://opencode.ai/config.json
    model: anthropic/claude-sonnet-4-5
    small_model: anthropic/claude-haiku-4-5
  credentials:
    - name: anthropic
      secretRef:
        name: ai-credentials
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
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
```

## Share common config with AgentTemplates

If multiple Agents share common configuration (images, credentials, model), extract it into an AgentTemplate and each Agent references it with `templateRef`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: team-base
  namespace: my-team
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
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
  contexts:
    - name: frontend-repo
      type: Git
      git:
        repository: https://github.com/your-org/frontend.git
        ref: main
      mountPath: frontend/
```

Agent fields override template fields for scalars. For lists (contexts, credentials), the Agent **replaces** the template list entirely. See [Agent templates](../reference/agent-templates.md).

## Submit jobs to your Agent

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

## Further reading: the repo-as-agent pattern

The kubeadp team's own agent follows the **Repo-as-Agent** pattern: a dedicated Git repository that *is* the agent, containing its identity, cross-repo context, team knowledge, skills, and scheduled workflows. The Agent you configure with kubeadp is designed to work this way. Read more about this pattern: [Whatever You Want to Build, Build an Agent First](/blog/repo-as-agent).

## Next steps

- [Concepts overview](../concepts/overview.md) — How kubeadp models Agents, Jobs and sessions
- [Architecture](../concepts/architecture.md) — System design and API reference
- [Job control](../guides/job-control.md) — Manage and monitor Jobs
- [Security](../reference/security/index.md) — RBAC, credential management, and network proxy
