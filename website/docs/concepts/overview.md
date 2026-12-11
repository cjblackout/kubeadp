---
slug: /features
sidebar_position: 1
title: How kubeadp works
sidebar_label: How kubeadp works
description: "The core model of kubeadp: Agents, Jobs, sessions, and how they fit together"
---

This page gives you the big picture of kubeadp: what the platform does, the resources it manages, and how they relate. The next pages in this section go deeper into each area.

kubeadp brings Agentic AI capabilities into the Kubernetes ecosystem. By leveraging Kubernetes, it enables AI agents to be deployed as services, run in isolated environments, and integrate with enterprise management and governance frameworks.

## Core resources

kubeadp models your AI workloads with a small set of Kubernetes resources:

- **Job** — One job execution on a worker (the primary API). It describes *what* to do.
- **Agent** — The configuration of a running AI agent instance. It describes *how* to execute.
- **AgentTemplate** — A reusable base configuration for Agents and a blueprint for ephemeral Jobs.
- **AgentSession** — A supervised interactive session on an orchestrator Agent.
- **CronJob** — Scheduled, recurring job execution that creates Jobs on a cron schedule.
- **Team** — A named group of Agents in a namespace backed by shared credentials.
- **Project** — A namespaced bundle of shared Agent configuration (repositories, contexts, skills, plugins, credentials).
- **KubeadpConfig** — Cluster-scoped system-level configuration (a singleton named `cluster`).
- **Registry** — A catalog of images, skills and plugins for assembling Agents.

See [Resources](resources.md) for what each one is for, in one short section apiece.

## Two roles: worker and orchestrator

An Agent's server Pod runs one of two daemons, chosen by `spec.role`:

- A **worker** runs the jobs that Jobs describe.
- An **orchestrator** supervises interactive sessions (`AgentSession`) and agent-to-agent communication.

See [Agent roles](agent-roles.md) and [Sessions](sessions.md).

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
