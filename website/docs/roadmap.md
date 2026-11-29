---
sidebar_position: 8
title: Roadmap
description: Future directions for kubeadp
---

# Roadmap

:::caution Alpha Project
kubeadp is in **early alpha** (v0.2.x). The API (`v1alpha1`) may introduce breaking changes between releases. We do not guarantee backward compatibility at this stage. See [Getting Started](getting-started.md) for details.
:::

## Direction 1: Instant Messaging Integration

**Goal**: Make AI agents part of your team's daily communication workflow.

- **Slack integration** — Bi-directional: receive commands from Slack channels, push job results and notifications back
- **Other IM platforms** — Microsoft Teams, Lark/Feishu, and other enterprise messaging tools
- **ChatOps patterns** — Trigger jobs, check agent status, and review results without leaving your messaging app

Plugin infrastructure ([ADR 0034](https://github.com/kubeopencode/kubeopencode/blob/main/docs/adr/0034-plugin-support-and-slack-integration.md) Part 1) is implemented. Slack integration (Part 2) is pending.

This direction focuses on **usability** — reducing the friction between "I need an AI agent to do something" and getting the result.

## Direction 2: Kubernetes Ecosystem Integration

**Goal**: Production-grade stability and security through deeper integration with the Kubernetes ecosystem.

- **GitOps** — Native integration with ArgoCD, Flux for declarative agent management
- **Policy engines** — OPA/Gatekeeper, Kyverno integration for agent governance
- **Network security** — NetworkPolicy templates, service mesh integration
- **Multi-tenancy** — Namespace-level isolation, resource quotas, priority classes

This direction focuses on **stability and security** — making kubeadp ready for production environments.

## Direction 3: Observability (OpenTelemetry)

**Goal**: Full observability for AI agent workloads — understand what agents are doing, how they perform, and where they fail.

- **OpenTelemetry integration** — Instrument controller and agent lifecycle with OTel traces, metrics, and logs
- **Job execution tracing** — End-to-end distributed traces from Job creation through agent execution to completion
- **Prometheus metrics** — Job duration, success/failure rates, queue depth, agent utilization, token usage
- **Structured logging** — Consistent, queryable log format across controller, init containers, and agents
- **Dashboard templates** — Pre-built Grafana dashboards for job throughput, agent health, and error analysis

This direction focuses on **operational insight** — giving platform teams the data they need to run AI agents reliably at scale.

## Direction 4: Container-in-Container (DinD) Support

**Goal**: Enable agent workloads that require running Docker, Podman, or Kind clusters inside containers — without compromising cluster security.

AI agents often need to run E2E tests against Kind clusters, build container images, or operate full development environments. These workloads require nested container runtimes inside the agent pod, which standard Kubernetes does not support out of the box.

kubeadp itself does not need code changes — the Agent `podSpec` already supports `runtimeClassName` passthrough. What's needed is **cluster configuration guidance**: documentation and best practices for administrators to enable DinD capabilities using approaches like Sysbox, Rootless Podman, or Kata Containers, depending on their security and platform requirements.

See [ADR 0029](https://github.com/kubeopencode/kubeopencode/blob/main/docs/adr/0029-sysbox-dind-support.md) for the full evaluation of approaches and phased adoption strategy.

## Recently Added

These features have been implemented and are available in the current release:

| Feature | Description | Docs |
|---------|-------------|------|
| **Job = one worker job** | Jobs bind to the real job on the Agent's worker (`status.jobId`, `status.worker`), attach to existing jobs, clean up with a finalizer | [Job actions](features/job-actions.md) |
| **Declarative Job actions** | Retry, kill, message, commit, fork, ... as `spec.actionRequests`, identical in `kubectl`, REST and the UI | [Job actions](features/job-actions.md) |
| **Agent roles and sessions** | `worker` and `orchestrator` Agents, `AgentSession` | [Agent roles](features/agent-roles.md) |
| **Per-capability RBAC and OIDC login** | Default-deny REST authorization with Kubernetes RBAC, login with an external OIDC provider | [Security](security.md) |
| **Plugin Support** | First-class OpenCode plugin support with npm-based installation | [Plugins](features/plugins.md) |
| **Job Session Integration** | Session info, token usage, and cost in Job status | [Job Session](features/job-session.md) |
| **Job Timeout** | Automatic timeout for long-running jobs | [Job Timeout](features/job-timeout.md) |
| **Job Stop** | Stop running jobs via annotation | [Job Stop](features/job-stop.md) |
| **Agent Share Link** | Share terminal access via URL | [Share Link](features/share-link.md) |
| **Git Sync (repo-sync)** | Git contexts kept current by the repo-sync sidecar | [Git Sync](features/git-auto-sync.md) |
| **CronJob** | Scheduled and recurring job execution | [CronJob](features/cronjob.md) |
| **Standby Mode** | Automatic suspend/resume for idle agents | [Persistence](features/persistence.md) |
| **Extra Env & System Containers** | Additional environment variables and sidecar containers | [Pod Configuration](features/pod-configuration.md) |

## Direction 5: Agent Registry (In Progress)

**Goal**: Enterprise agent catalog and visual agent assembly marketplace.

- **Visual Agent Builder** — UI for assembling agents from templates, skills, and plugins
- **Public Registry** — Community-driven catalog of AgentTemplates, skills, and plugins
- **Private Registry** — Enterprise registry for internal team templates and credentials

See [ADR 0036](https://github.com/kubeopencode/kubeopencode/blob/main/docs/adr/0036-agent-registry.md) for the design.

## Deferred

### Token Usage Tracking & Cost Reporting

**Status**: Waiting for upstream OpenCode support

Track per-Job token consumption and estimated cost. Blocked on OpenCode lacking machine-readable output for token statistics. See [ADR 0013](https://github.com/kubeopencode/kubeopencode/blob/main/docs/adr/0013-defer-token-usage-tracking.md) for details.
