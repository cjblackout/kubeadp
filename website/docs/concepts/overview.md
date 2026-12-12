---
slug: /features
sidebar_position: 1
title: How kubeadp works
sidebar_label: How kubeadp works
description: "The core model of kubeadp: harness engines, Agents, Jobs, sessions, and how they fit together"
---

kubeadp runs **agent harnesses** on Kubernetes. A harness is a coding agent — a CLI that wraps a model with tools, a loop, sessions and permissions. kubeadp supports three of them — Antigravity, Claude Code and OpenCode — all behind the same API and the same operating model.

An Agent is a long-lived, isolated instance of a harness (a Deployment plus a Service) on the cluster, with its own workspace, credentials, projects, skills, plugins, quota and sandbox. A Job is one unit of work that an Agent runs. Sessions are supervised interactive conversations on orchestrator Agents. Teams group Agents that trust each other, and CronJobs schedule work. The dashboard and the `kubeadp-cli` command-line client drive it all.

```mermaid
graph TB
    Agent["Agent<br/><i>a harness instance (Deployment + Service)</i>"] --> Harness["Harness<br/><i>Antigravity · Claude Code · OpenCode</i>"]
    Job["Job<br/><i>one unit of work</i>"] --> Agent
    AgentSession["AgentSession<br/><i>supervised interactive session</i>"] --> Agent
    Team["Team<br/><i>Agents that trust each other</i>"] --> Agent
    CronJob["CronJob<br/><i>scheduled Jobs</i>"] --> Job
    Project["Project<br/><i>shared config for a namespace</i>"] --> Agent
```

## Core resources

kubeadp models your workloads with a small set of Kubernetes resources in the `kubeadp.io/v1alpha1` API group:

- **Job** — One unit of work executed by an Agent (the primary API). It describes *what* to do.
- **Agent** — A long-lived instance of a harness. It describes *how* to execute.
- **AgentTemplate** — A reusable base configuration for Agents and a blueprint for ephemeral Jobs.
- **AgentSession** — A supervised interactive session on an orchestrator Agent.
- **CronJob** — Scheduled, recurring job execution that creates Jobs on a cron schedule.
- **Team** — A named group of Agents in a namespace backed by shared credentials.
- **Project** — A namespaced bundle of shared Agent configuration (repositories, contexts, skills, plugins, credentials).
- **KubeadpConfig** — Cluster-scoped system-level configuration (a singleton named `cluster`).
- **Registry** — A catalog of images, skills and plugins for assembling Agents.

See [Resources](resources.md) for what each one is for, in one short section apiece.

## Two roles: worker and orchestrator

An Agent runs one of two daemons, chosen by `spec.role`:

- A **worker** runs the jobs that Jobs describe.
- An **orchestrator** supervises interactive sessions (`AgentSession`) and agent-to-agent communication.

See [Agent roles](agent-roles.md) and [Sessions](sessions.md).

## One engine API

Whichever harness you choose, the platform behaves the same: Jobs, sessions, credentials, quota, sandbox and status all work identically. The engine is selected on the Agent or AgentTemplate (`spec.engine`). Where behaviour differs per engine — the login flow, the terminal transport, how the default model is configured — the docs call it out in a small per-engine table. See [Multi-engine](../guides/multi-engine.md).

## How execution works

A Job that references an Agent runs a small `job-submit` Pod, which submits the job to the Agent's worker over its job API, streams the job log into the Pod log and exits with a code that reflects the final job status. Jobs that use an AgentTemplate instead create ephemeral standalone Pods. The Job and the job on the worker are bound one to one and share one lifecycle.

See [Job model](job-model.md) for the full story.

## A note on the upstream

kubeadp is a fork of the upstream KubeOpenCode project (MIT). It continues that project's approach of running AI coding agents on Kubernetes with a Kubernetes-native API.

## Explore further

The sections below go deeper:

- [Architecture](architecture.md) — System overview, components, and the key design decisions
- [Resources](resources.md) — What each CRD is for
- [Agent lifecycle](agent-lifecycle.md) — How an Agent is created, maintained, suspended and removed
- [Job model](job-model.md) — The lifecycle of a Job and its binding to a worker job
- [Agent roles](agent-roles.md) — Worker and orchestrator roles
- [Teams](teams.md) — Groups of Agents that trust each other
- [Projects](projects.md) — Shared configuration for the Agents of a namespace
- [Sessions](sessions.md) — Interactive sessions on orchestrator Agents
