---
sidebar_position: 5
title: Roadmap
description: Future directions for kubeadp
---

# Roadmap

:::caution Alpha project

kubeadp is in early alpha (v0.2.x). The API (`v1alpha1`) may introduce breaking changes between releases. See [Getting Started](../getting-started/install.md) for details.

:::

## Direction 1: Instant messaging integration

Make AI agents part of the team's daily communication workflow — bi-directional Slack integration (receive commands from channels, push job results and notifications back), other IM platforms (Microsoft Teams, Lark/Feishu), and ChatOps patterns that let you trigger jobs and review results without leaving your messaging app. The plugin infrastructure is implemented; the Slack integration is pending.

## Direction 2: Kubernetes ecosystem integration

Production-grade stability and security through deeper Kubernetes integration:

- **GitOps** — native integration with ArgoCD and Flux for declarative agent management
- **Policy engines** — OPA/Gatekeeper and Kyverno integration for agent governance
- **Network security** — NetworkPolicy templates, service mesh integration
- **Multi-tenancy** — namespace-level isolation, resource quotas, priority classes

## Direction 3: Observability

Full observability for AI agent workloads — understand what agents are doing, how they perform, and where they fail:

- **OpenTelemetry** — instrument controller and agent lifecycle with OTel traces, metrics, and logs
- **Job execution tracing** — end-to-end distributed traces from Job creation to completion
- **Prometheus metrics** — job duration, success/failure rates, queue depth, agent utilization
- **Structured logging** — consistent, queryable log format across controller, init containers, and agents
- **Dashboard templates** — pre-built Grafana dashboards for job throughput, agent health, and error analysis

## Direction 4: Container-in-Container (DinD)

Enable agent workloads that require running Docker, Podman, or Kind clusters inside containers — without compromising cluster security. kubeadp itself needs no code changes: the Agent `podSpec` already passes through `runtimeClassName`. What is needed is cluster configuration guidance: documentation and best practices to enable DinD with Sysbox, Rootless Podman, or Kata Containers, depending on your security and platform requirements.

## Direction 5: Agent registry (in progress)

An enterprise agent catalog and visual assembly marketplace:

- **Visual agent builder** — a UI for assembling agents from templates, skills, and plugins
- **Public registry** — a community-driven catalog of AgentTemplates, skills, and plugins
- **Private registry** — an enterprise registry for internal team templates and credentials

## Deferred

### Token usage tracking and cost reporting

Track per-Job token consumption and estimated cost. Blocked on upstream OpenCode lacking machine-readable output for token statistics.
