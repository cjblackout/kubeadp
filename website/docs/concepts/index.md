---
title: Concepts
description: Short definitions of the eight core kubeadp concepts and how they relate.
---

These eight concepts appear across the kubeadp console and API, and show which resource holds repositories, which one runs work, and which one controls access.

## Agent

An **Agent** (`Agent`) is a long-running Kubernetes Deployment running `kubeadp-agent` with one engine (OpenCode, Claude Code, or Antigravity). It executes Jobs, hosts interactive Sessions, or both, depending on its Hosted Workloads setting.

## Job

A **Job** (`Job`) is one unit of work assigned to an Agent. It runs in its own Git worktree (an isolated checkout on a dedicated branch) so you can follow progress, inspect the diff, and apply actions such as message, retry, fork, compact, or stop.

## Session

A **Session** (`AgentSession`) is a supervised interactive conversation attached to an Agent that hosts sessions. You work in it live through the browser terminal or `kubeadp-cli`, and you can optionally expose a share link for others.

## Cron Job

A **Cron Job** (`CronJob`) creates Jobs on a recurring cron schedule with optional time zone, concurrency policy, and retention limit. You can suspend it or trigger a run manually at any time.

## Project

A **Project** (`Project`) is a namespaced bundle of shared configuration: Git repositories, contexts, skills, [MCP servers](../user-guide/skills-mcp-credentials.md), sandbox grants, instructions, plugins, and credentials. Every Agent attaches at least one Project, and every run of that Agent inherits the Project settings unless the run overrides a same-named entry.

## Team

A **Team** (`Team`) is a namespaced group of Agents that toggles agent-to-agent (A2A) messaging within the Team (enabled by default) and lists member Agents in status. Every Agent must belong to one Team, and you cannot delete a Team while Agents still reference it.

## Template

A **Template** (`AgentTemplate`) is a reusable base configuration for Agents in a namespace, optionally scoped to one Team or Project. Agents inherit engine, hosted workloads, settings, and named lists from their Template while overriding only what differs.

## Role

A **Role** (Kubernetes `Role` or `ClusterRole`) defines which actions users, groups, or run ServiceAccounts may perform on kubeadp resources. The server checks every REST API request against these roles with Kubernetes `SubjectAccessReview`.

## How they relate

```mermaid
flowchart TB
  Team["Team"] --> Agent["Agent"]
  Project["Project"] --> Agent
  Template["Template (optional)"] -.-> Agent
  Agent --> Job["Job"]
  Agent --> Session["Session"]
  CronJob["Cron Job"] --> Job
  Role["Role / ClusterRole"] -.-> User["Users & run identities"]
```

| Resource | Requires | Creates or governs |
| --- | --- | --- |
| Project | Nothing (must exist before Agent) | Shared repos, contexts, skills, MCP servers, credentials |
| Team | Nothing (must exist before Agent) | Membership and messaging policy for Agents |
| Template | Optional; may reference Team or Project | Default configuration inherited by Agents |
| Agent | One Team, at least one Project | Deployment and Service hosting Jobs and/or Sessions |
| Job | One Agent, one attached Project | One worker job and Git worktree |
| Session | One Agent hosting sessions | One interactive terminal conversation |
| Cron Job | Job template (Agent, Project, Model) | Scheduled Jobs |
| Role | Namespace (or cluster for ClusterRole) | Console, CLI, API, and run permissions |

## Related pages

- [Architecture](architecture.md) — control plane, Agent pod layout, and communication paths.
- [Job lifecycle](job-lifecycle.md) — states, liveness checks, stalls, and retry decisions.
- [Workspace layout](workspace-layout.md) — directories and Git worktree structure inside an Agent.
- [Security model](security-model.md) — credentials, sandboxing, and trust boundaries.
