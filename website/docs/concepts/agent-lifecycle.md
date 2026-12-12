---
sidebar_position: 4
title: Agent lifecycle
description: How an Agent is created, run, suspended, resumed and removed
---

This page describes the lifecycle of an Agent: how the controller turns an Agent resource into a running Deployment, and how suspension, standby and deletion work.

## From resource to running Agent

An **Agent** is a long-lived, isolated instance of an agent harness — the controller always creates a Deployment and a Service for it, no matter whether it is a worker or an orchestrator.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
spec:
  profile: "A lightweight development agent"
  engine: antigravity
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
```

The controller watches the Agent resource and keeps the Deployment, Service, ConfigMaps and volumes in step with the spec. The Agent's server pod runs the `kubeadp-agent` worker for its role: `kubeadp-agent worker` for a worker, or `kubeadp-agent orchestrate` for an orchestrator. The worker runs the configured harness (Antigravity, Claude Code or OpenCode) inside it.

The Agent's status mirrors the live state of the worker or orchestrator. Conditions such as `WorkerReachable` tell you whether the controller can reach the worker; jobs and sessions defer to this condition instead of probing the worker themselves.

## Configuration sources

An Agent can be configured directly, or take a base configuration from a template and extend it:

- **`spec.templateRef`** — Reference an `AgentTemplate` for the base configuration. Scalars come from the Agent, lists are replaced.
- **`spec.projects`** — The projects whose shared configuration (repositories, contexts, skills, plugins, credentials) is prepended to the Agent's own. Defaults to the project `default`.

See [Resources](resources.md), [Projects](projects.md) and [Agent templates](../reference/agent-templates.md).

## Starter configuration

A complete walkthrough of configuring an Agent — engine, model, credentials, workspace, and optional features — is on [Create your first Agent](../getting-started/first-agent.md). The full list of accepted fields is in the [Agent configuration reference](../reference/agent-spec.md).

## Suspending and resuming

You can stop an Agent without deleting it by scaling its Deployment to zero replicas:

```bash
# Suspend
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":true}}'
# Resume
kubectl patch agent my-agent --type merge -p '{"spec":{"suspend":false}}'
```

A suspended Agent does not accept new Jobs; existing Jobs finish their admission wait and time out after a bounded period. The REST API exposes the same `suspend` and `resume` actions.

## Standby (auto suspend/resume)

Instead of suspending by hand, you can let the Agent suspend itself when idle and resume when work arrives:

```yaml
spec:
  standby:
    idleTimeout: "30m"   # Suspend after 30 minutes with no active Jobs
```

When a new Job arrives, the Agent resumes automatically. Standby is connection-aware: active web terminal or CLI attach sessions prevent auto-suspend.

## Persistence

By default, Agent pods use ephemeral storage and everything is lost on restart. Enable persistence to keep conversation history (sessions) and workspace files:

```yaml
spec:
  persistence:
    sessions:
      size: "1Gi"       # Conversation history survives restarts
    workspace:
      size: "10Gi"      # Workspace files survive restarts
```

The controller creates a PersistentVolumeClaim for each part, using your cluster's default StorageClass, or the `storageClassName` you set. See [Persistence & lifecycle](../guides/persistence.md).

## Deleting an Agent

Deleting an Agent removes its Deployment, Service, ConfigMaps and its session/workspace PVCs (unless you retain them). If you only want to stop work, prefer `spec.suspend` over deletion.
