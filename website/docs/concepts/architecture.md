---
title: Architecture
description: Control plane, data plane, Agent pod layout, and communication paths in kubeadp.
---

kubeadp stores all desired and observed state in Kubernetes custom resources (`kubeadp.io/v1alpha1`) with no external database. Read this page when you need to understand which component handles a request, why Agent pods stay running, or where to look when a call fails. Without this mental model, it is easy to expect one pod per Job instead of long-running Agent pods hosting worktrees.

## System components

```mermaid
flowchart TB
  subgraph Clients
    UI["Web console"]
    CLI["kubeadp-cli"]
    Kubectl["kubectl / GitOps"]
  end

  subgraph ControlPlane["Control plane (kubeadp-system)"]
    Server["kubeadp server"]
    Controller["kubeadp controller"]
  end

  API["Kubernetes API (etcd)"]

  subgraph AgentPod["Agent pod (user namespace)"]
    Daemon["kubeadp-agent run"]
    RepoSync["repo-sync sidecar"]
    Engines["OpenCode / Claude Code / Antigravity"]
  end

  UI --> Server
  CLI --> Server
  Kubectl --> API
  Server --> API
  Controller --> API
  Controller --> Daemon
  Server --> Daemon
  Daemon --> Engines
  RepoSync -.-> Daemon
```

This table describes what each runtime component owns.

| Component | Responsibility |
| --- | --- |
| **kubeadp controller** | Watches `Agent`, `AgentTemplate`, `Project`, `Team`, `Job`, `CronJob`, `AgentSession`, and `KubeadpConfig`. Submits Jobs directly to the Agent HTTP API using the Job UID as idempotency key, checks liveness and stalls, and mirrors Agent status. |
| **kubeadp server** | Serves the web console and REST API. Authenticates callers (Kubernetes bearer token or OIDC), checks `SubjectAccessReview` on every route, bridges interactive terminal WebSockets and share links, and brokers agent-to-agent messaging. |
| **kubeadp-agent run** | Runs inside each Agent Deployment. Hosts Jobs, Sessions, or both based on `KUBEADP_HOSTS`, launches engine subprocesses in isolated sandboxes, and serves local status, logs, diffs, and worktrees. |
| **repo-sync sidecar** | Keeps Git repositories from attached Projects up to date inside the shared workspace. An init container runs the first clone before the Agent starts. |

## Single source of truth for reachability

The controller polls each Agent's `/api/v1/info` endpoint and writes capacity, disk usage, toolchains, engine capabilities, sign-in state, models, quota, instructions, and sandbox readiness into `Agent.status.worker`. It sets the `WorkerReachable` condition on the Agent. The Job and Session controllers read that condition instead of probing the Agent independently, so status stays consistent across resources.

## Hosted workloads

An Agent's `spec.hosts` setting chooses whether it runs `jobs`, `sessions`, or both (default: both). Use separate Agents for `jobs` and `sessions` when interactive sessions should not compete with batch Jobs for memory or slots; keep both enabled for small teams to save cluster capacity. Removing a workload type waits until no matching active Job or Session remains (`HostsChangeBlocked`).

## Related pages

- [Concepts](../concepts/index.md) — short definitions of every core resource.
- [Job lifecycle](job-lifecycle.md) — phases, liveness evidence, and stall recovery.
- [Workspace layout](workspace-layout.md) — directory tree and Git worktree sharing inside an Agent.
- [Security model](security-model.md) — caller authentication, per-Agent secrets, and sandboxing.
