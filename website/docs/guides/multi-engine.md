---
slug: /features/multi-ai
sidebar_position: 9
title: Multi-Engine
description: Run OpenCode, Antigravity, and Claude Code agents side by side, one engine per Agent
---

# Multi-AI Support

Use different Agents with different executorImages for various use cases:

```yaml
# Standard OpenCode agent with devbox
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-devbox
spec:
  profile: "Standard OpenCode agent with devbox environment"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
---
# Job sent to a running Agent
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: job-with-opencode
spec:
  agentRef:
    name: opencode-devbox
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
    name: team-config
  description: "Run linting and formatting checks"
```

## Engines

The engine (`opencode`, `antigravity`, or `claude-code`) is chosen on the Agent or AgentTemplate with `spec.engine`; a Job and an AgentSession always run the engine of the Agent they reference (there is no per-job or per-session override). Each engine answers its own login flow from the Agent page (OAuth for Antigravity, device code for OpenCode, a terminal flow for Claude Code), and an engine surface another engine would provide answers `501` rather than shelling out to a different engine.
