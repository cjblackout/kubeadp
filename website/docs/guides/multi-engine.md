---
slug: /features/multi-ai
sidebar_position: 9
title: Multi-Engine
description: Run Antigravity, Claude Code and OpenCode harnesses side by side, one engine per Agent
---

# Multi-Engine

kubeadp supports three agent harnesses behind one API: **Antigravity**, **Claude Code** and **OpenCode**. You choose the harness with `spec.engine` on an Agent (or an AgentTemplate); everything else — Jobs, sessions, quota, credentials — behaves the same regardless of the harness.

## How the engine is chosen

The engine lives on the Agent (or AgentTemplate):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: antigravity-agent
spec:
  engine: antigravity
  profile: "Antigravity harness with a devbox environment"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
```

The same Agent with a different engine, for a Claude Code harness:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: claude-code-agent
spec:
  engine: claude-code
  profile: "Claude Code harness with a devbox environment"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
```

And for an OpenCode harness:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-agent
spec:
  engine: opencode
  profile: "OpenCode harness with a devbox environment"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
```

A Job and an AgentSession always run the engine of the Agent they reference: there is no per-job or per-session override. `spec.engine` must match `spec.worker.defaultEngine` when both are set.

## Run different engines side by side

You can run Agents with different engines in the same namespace, each with its own profile, workspace and credentials. A Job simply references the Agent that runs the harness you want:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: review-with-antigravity
spec:
  agentRef:
    name: antigravity-agent
  description: "Update dependencies and create a PR"
```

Jobs can also reference an AgentTemplate for ephemeral execution without a running Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ephemeral-job
spec:
  templateRef:
    name: lint-template
  description: "Run linting and formatting checks"
```

## How engines differ

Every engine exposes the same job and session API, but a few behaviors differ. The differences are called out on the page where they matter (skills, plugins, context loading, sessions, quota).

| Aspect | Antigravity | Claude Code | OpenCode |
|--------|-------------|-------------|----------|
| Job API (`job.*`) | Native | Native | Native |
| Interactive sessions | Emulated | Native | Emulated |
| Skills via CRD `skills[]` | Not wired (use repo files) | Not wired (use repo files) | Injected into `skills.paths` |
| Plugins via CRD `plugins[]` | Not wired (own extension mechanism) | Not wired (own extension mechanism) | npm plugins, `server`/`tui` targets |
| LLM-level OpenTelemetry spans | Not emitted | Not emitted | Emitted via the AI SDK |

An endpoint one engine would not provide answers `501` (`code: unsupported`) rather than silently shelling out to another engine's binary.

## Authentication

Each engine has its own login flow, started from the Agent page in the dashboard or from the worker API:

| Engine | Login flow |
|--------|-----------|
| Antigravity | OAuth, stored in `$HOME/.gemini/oauth_creds.json` |
| Claude Code | Interactive browser flow |
| OpenCode | Device-code / browser flow |
