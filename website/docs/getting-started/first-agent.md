---
slug: /setting-up-agent
sidebar_position: 2
title: Create your first Agent
sidebar_label: Create your first Agent
description: "Configure a working Agent: engine, model, credentials, workspace, and the features that make it production-ready"
---

An **Agent** is a long-lived, isolated instance of an agent harness on Kubernetes. This page walks you through configuring a fully functional one — from choosing the harness engine and model to enabling persistence, skills and context.

:::tip Prerequisites
Make sure kubeadp is installed on your cluster. See [Install kubeadp](install.md) for installation instructions.
:::

## Overview

Configuring an Agent involves:

1. **Engine & model** — Which agent harness and which model power the Agent
2. **Workspace** — Where the Agent works
3. **Features** — Persistence, standby, skills, context, and more

## Step 1: Choose a harness engine

kubeadp runs agent harnesses behind one API. The `spec.engine` field picks the harness — `antigravity`, `claude-code` or `opencode` — and every other part of the platform (Jobs, sessions, quota, credentials, sandbox) behaves the same whichever you choose.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  engine: antigravity
```

One example for each engine:

```yaml
# Antigravity
spec:
  engine: antigravity

# Claude Code
spec:
  engine: claude-code

# OpenCode
spec:
  engine: opencode
```

The engine is selected on the Agent or AgentTemplate only — never per Job and never per AgentSession. A Job runs with the engine of the Agent it references; a session always runs with the engine of its orchestrator Agent. See [Multi-engine](../guides/multi-engine.md) for how the engines compare, and [Agent roles](../concepts/agent-roles.md) for sessions.

## Step 2: Configure the model

Model ids use the format **`provider/model-id`** — for example `anthropic/claude-sonnet-4-5` or `google/gemini-2.5-pro`. How you configure the default differs slightly per engine, but the per-Job override is always the same.

Set a default model on the Agent or AgentTemplate, used by every Job that does not name one:

```yaml
spec:
  engine: antigravity
  worker:
    defaultModel: anthropic/claude-sonnet-4-5
```

Override the model for a single Job with `spec.model`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: quick-review
spec:
  agentRef:
    name: my-agent
  model: google/gemini-2.5-pro
  description: "Review the latest changes"
```

Per engine, the default model can also come from the harness's own configuration:

- **Antigravity** — the `defaultModel` above; the model is passed to the harness with `--model`.
- **Claude Code** — the `defaultModel` is written to the harness config (`default_model`); the harness also honours `ANTHROPIC_MODEL` and `CLAUDE_MODEL` in the environment.
- **OpenCode** — the Agent's `config` field (an inline OpenCode config object) declares the model; the `defaultModel` is used as the fallback when no model is configured.

See [Agent configuration reference](../reference/agent-spec.md) for the full field list, and [Multi-engine](../guides/multi-engine.md) for the engine-by-engine table.

### Providing API keys

Providers require an API key, and each engine signs in with its own flow as well: Antigravity uses OAuth, OpenCode uses a device code you enter on the provider page, and Claude Code runs a guided flow in the terminal. The Agent page drives whichever flow the engine uses.

For key-based providers, mount a Kubernetes Secret as environment variables with the `credentials` field:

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
  engine: claude-code
  worker:
    defaultModel: anthropic/claude-sonnet-4-5
  credentials:
    - name: anthropic
      secretRef:
        name: ai-credentials
```

When no `key` or `mountPath` is specified, all keys in the Secret are injected as environment variables. The environment variable name is the one the harness expects — `ANTHROPIC_API_KEY` for Anthropic models, and the provider-specific name for others.

See [Credentials](../reference/security/credentials.md) for more ways to inject secrets.

## Step 3: Set the workspace directory

The `workspaceDir` field defines where the Agent works inside the container. This is where code gets cloned, files get created, and the Agent does its work.

```yaml
spec:
  workspaceDir: /workspace
```

**Relationship with context:** When you add Git contexts, they are cloned into subdirectories of `workspaceDir`. For example, a Git context with `mountPath: my-repo` is available at `/workspace/my-repo`. See [Contexts](../guides/contexts.md).

**Relationship with persistence:** If you enable workspace persistence, `workspaceDir` is backed by a PersistentVolumeClaim, so files survive pod restarts. See [Persistence](../guides/persistence.md).

## Step 4: Enable Agent features

With engine, model and workspace configured, your Agent is ready to run. The following features are optional but recommended for production.

### Persistence

By default, Agent pods use ephemeral storage (EmptyDir) — everything is lost on restart. Enable persistence to preserve:

- **Sessions** — Conversation history and worker job records (the harness's own storage)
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

- **Skills** are reusable capabilities defined as `SKILL.md` files. They teach the Agent *how to do things* (as opposed to contexts, which tell the Agent *what it knows*). See [Skills](../guides/skills.md).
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
  engine: claude-code
  worker:
    defaultModel: anthropic/claude-sonnet-4-5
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

If multiple Agents share common configuration (engine, images, credentials, model), extract it into an AgentTemplate and each Agent references it with `templateRef`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: team-base
  namespace: my-team
spec:
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  engine: antigravity
  worker:
    defaultModel: anthropic/claude-sonnet-4-5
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

## Next steps

- [Concepts overview](../concepts/overview.md) — How kubeadp models Agents, Jobs and sessions
- [Architecture](../concepts/architecture.md) — System design and API reference
- [Multi-engine](../guides/multi-engine.md) — How Antigravity, Claude Code and OpenCode compare
- [Job control](../guides/job-control.md) — Manage and monitor Jobs
- [Security](../reference/security/index.md) — RBAC, credential management, and network proxy
