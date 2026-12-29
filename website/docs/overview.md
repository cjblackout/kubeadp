---
title: Overview
description: What kubeadp is, how its parts fit together, and which guide to read first.
---

kubeadp runs AI coding agents on Kubernetes without an external database. You use it when you want a team to delegate coding tasks to OpenCode, Claude Code, or Antigravity, review the resulting Git changes, or work live in a browser terminal. Without kubeadp, each developer runs and authenticates agents separately on their own machine with no shared projects, limits, or review trail.

## How it works

```mermaid
flowchart TB
  User["User (Console, CLI, kubectl)"] --> Server["kubeadp server"]
  User --> K8s["Kubernetes API"]
  K8s --> Controller["kubeadp controller"]
  Server --> K8s
  Controller --> Agent["Agent pod (kubeadp-agent)"]
  Server --> Agent
  Agent --> Repos["Project Git repositories"]
  Agent --> Engines["OpenCode / Claude Code / Antigravity"]
```

You manage work as Kubernetes resources (`kubeadp.io/v1alpha1`) through the web console, `kubeadp-cli`, `kubectl`, or GitOps. The controller starts and tracks Agents, Projects, Teams, Templates, Jobs, Cron Jobs, and Sessions; the server handles console pages, sign-in, permissions, live terminal streams, and messaging between agents.

## What you can do

The table below summarizes the main capabilities kubeadp gives your team.

| Area | What it gives you |
| --- | --- |
| Jobs | Run one task in its own Git worktree, review the diff, and steer the run with message, retry, fork, compact, or stop. |
| Sessions | Work live with an Agent in the browser terminal or from `kubeadp-cli`, and optionally share a link. |
| Cron Jobs | Schedule recurring Jobs with cron expressions, time zones, overlap rules, and retention caps. |
| Engines | Run OpenCode, Claude Code, and Antigravity behind the same console, CLI, and API. |
| Projects and Teams | Define repositories, contexts, skills, MCP servers, and credentials once per Project, and group Agents into Teams with messaging rules. |
| Safety and limits | Run tasks inside isolated sandboxes with per-Agent identities, access rules, concurrency caps, and provider quotas. |

## Choose a guide

Use this table to jump to the section that matches your role.

| If you want to… | Start here |
| --- | --- |
| Learn the core names and how they connect | [Concepts](concepts/index.md) |
| Install kubeadp and finish your first Job | [Quick start](quick-start.md) |
| Start Jobs, review results, run Sessions, or schedule Cron Jobs | [Dashboard](user-guide/dashboard.md) |
| Install, secure, size, monitor, or upgrade a cluster | [Plan](operator-guide/plan.md) |
| Read how architecture, Job states, folders, and security work | [Architecture](concepts/architecture.md) |
| Follow step-by-step setups such as Docker in Docker, plugins, or Argo CD | [Docker in Docker](recipes/docker-in-docker.md) |

## Related pages

- [Concepts](concepts/index.md) — short definitions of every core resource.
- [Quick start](quick-start.md) — minimal installation to first finished Job.
- [Architecture](concepts/architecture.md) — control plane, Agent pod layout, and traffic paths.
