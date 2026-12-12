---
sidebar_position: 3
title: Resources
description: What each kubeadp resource is for, one short section each
---

This page describes each kubeadp resource and what it is for. All of them are Kubernetes CRDs in the `kubeadp.io/v1alpha1` API group.

## Job

A **Job** is a single job execution, and is the primary API. It is bound one to one to a job on its Agent's `kubeadp-agent` worker, and the two share one lifecycle.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: hello-world
spec:
  agentRef:
    name: dev-agent
  description: "Say hello and tell me what tools you have available"
```

You describe *what* to do; the referenced Agent describes *how* to execute it. See [Job model](job-model.md) and [Job control](../guides/job-control.md).

## Agent

An **Agent** is a long-lived, isolated instance of an agent harness running on the cluster. The controller always creates a Deployment and a Service for it, and the Agent's server pod runs either `kubeadp-agent worker` (the default role) or `kubeadp-agent orchestrate` (the orchestrator role).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
spec:
  engine: opencode
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
```

See [Agent lifecycle](agent-lifecycle.md) and [Agent roles](agent-roles.md).

## AgentTemplate

An **AgentTemplate** is a reusable blueprint that serves two roles:

1. Base configuration for Agents, referenced via `spec.templateRef.name`
2. Blueprint for ephemeral Jobs referenced via `Job.spec.templateRef`

The merge strategy: for scalars the Agent wins; for lists the Agent **replaces** the template. See [Agent templates](../reference/agent-templates.md).

## CronJob

A **CronJob** schedules recurring job execution and creates Jobs on a cron schedule, with a concurrency policy and `maxRetainedJobs`. The relationship is CronJob to Job as Kubernetes CronJob is to Job. See [CronJobs](../guides/cronjobs.md).

## AgentSession

An **AgentSession** is a supervised interactive session on an **orchestrator** Agent — not a Job. It always runs with the engine of the Agent it references. See [Sessions](sessions.md).

## Team

A **Team** is a named Kubernetes resource that gives a group of Agents in one namespace a stable identity: a display name, declared defaults and A2A policy, and a controller-maintained status. The runtime mesh between members is driven by the Agents' `spec.teamRef`. See [Teams](teams.md).

## Project

A **Project** bundles configuration that several Agents in one namespace share: metadata, Git repositories, contexts, skills, plugins, credentials and ExternalSecrets. Every Agent belongs to at least one project. See [Projects](projects.md).

## KubeadpConfig

A **KubeadpConfig** is the cluster-scoped system-level configuration, a singleton named `cluster`. It holds settings for container images, Job cleanup, cluster-wide proxy and observability. See [Architecture](architecture.md#kubeadpconfig).

## Registry

A **Registry** is a catalog of images, skills and plugins for assembling Agents, covering enterprise catalog and marketplace use cases. It is in alpha.

## Stability

| Resource | Stability |
|----------|-----------|
| Job | Stable |
| CronJob | Stable |
| Agent | Stable |
| AgentTemplate | Stable |
| KubeadpConfig | Stable |
| Project | Alpha |
| Team | Alpha |
| AgentSession | Alpha |
| Registry | Alpha |
