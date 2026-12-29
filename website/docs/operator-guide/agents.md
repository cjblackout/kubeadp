---
title: Manage Agents
description: "Decide when to run one Agent or several, configure Hosted Workloads, and control suspend, standby, and rollout updates."
sidebar_position: 6
---

# Manage Agents

An `Agent` runs a single Deployment and Service backed by the `kubeadp-agent` daemon. Every Agent belongs to one `Team`, attaches to at least one `Project`, uses one execution engine, and hosts `jobs`, `sessions`, or both. If you do not specify `spec.hosts`, the Agent accepts both Jobs and AgentSessions.

## One Agent or several

Start with **one Agent per engine and Team** when Projects share similar toolchains and security boundaries; all attached Projects share the pod's CPU, memory, and workspace volume. Create **separate Agents** when you need:

- A different engine (`opencode`, `claude-code`, or `antigravity`), because an Agent runs only one engine.
- Stronger isolation (for example separate pods, node selectors, `gvisor`, or team credentials).
- Dedicated capacity so long-running interactive sessions do not compete with batch build Jobs.

## Create an Agent

Create the `Team` and `Project` first, then apply the Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  engine: opencode
  hosts: [jobs, sessions]
  workspaceDir: /workspace
  maxConcurrentJobs: 4
```

Run `kubectl get agent my-agent` and wait until `READY` shows `True` and `WorkerReachable=True`. You can also create and edit Agents from the dashboard under **Agents**.

![New Agent form with name, namespace, projects and team](/img/console/new-agent.jpg)

## Choose Hosted Workloads

The table below answers which workloads an Agent accepts for each `spec.hosts` value.

| Value | Behavior | Situation to use it |
| --- | --- | --- |
| `[jobs, sessions]` (default) | Runs both Jobs and AgentSessions in one pod. | Small teams or simple single-Agent setups. |
| `[jobs]` | Runs only Jobs; rejects AgentSessions. | Dedicated CI/batch workers or autoscaled standby pools. |
| `[sessions]` | Runs only AgentSessions; rejects Jobs. | Interactive supervisor or pairing environments. |

The effective value appears in `status.hosts`. Removing `jobs` or `sessions` waits until no matching Job or AgentSession remains, setting condition `HostsChangeBlocked=True`.

## Suspend, standby, and rollout updates

Use these controls to save cluster resources and roll out changes without interrupting active work:

- **Manual suspend (`spec.suspend: true`):** scales the Agent Deployment to zero replicas immediately. Running Jobs fail or become `lost` if persistence is disabled, so wait for active work to finish before suspending manually. Set `false` to resume.
- **Automatic standby (`spec.standby.idleTimeout`):** suspends the Agent only when no Jobs are running or queued for the full timeout (and no active web terminal or CLI attach heartbeat updates `kubeadp.io/last-connection-active`). When a new Job arrives, the controller resumes the Agent automatically.
- **Rollout updates (`spec.updatePolicy.maxWait`):** when a pod-template change occurs while Jobs are running, the controller holds the rollout and sets `UpdatePending=True`. Running Jobs finish undisturbed, and the update applies immediately afterward (or after `maxWait` expires). Annotate `kubeadp.io/update-now: "true"` to force an immediate rollout.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: burst-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  standby:
    idleTimeout: 30m
```

## Common Agent settings

The table below answers when to change the most common Agent fields.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `spec.engine` | Template or `opencode` | Run `antigravity` or `claude-code` instead of OpenCode. |
| `spec.hosts` | `[jobs, sessions]` | Isolate batch Job workers from interactive session hosts. |
| `spec.workspaceDir` | `/workspace` | Match a custom workspace path expected by your container image. |
| `spec.port` | `4096` | Avoid a port conflict in your environment. |
| `spec.extraPorts` | Empty | Expose additional container ports (for example DinD or a browser editor). |
| `spec.suspend` | `false` | Pause an Agent manually during maintenance or to free compute. |
| `spec.standby.idleTimeout` | Unset | Reclaim resources automatically on intermittently used Agents. |
| `spec.updatePolicy.maxWait` | Default hold | Cap how long urgent updates wait for long-running Jobs. |
| `spec.engineTerms` | Unset | Change engine usage data-sharing choice (`dataSharing: false` by default). |

See [Templates and defaults](./templates-and-defaults.md) for inheritance rules and [Agent resource reference](../reference/resources/agent.md) for every field.

## Limits

- `spec.teamRef` and at least one entry in `spec.projects` are required.
- Every Agent receives its own `<agent>-kubeadp` Secret and `kubeadp-agent-<name>` ServiceAccount; run tokens are never accepted on the Agent HTTP listener.

## Related pages

- [Projects and teams](./projects-and-teams.md)
- [Engines and models](./engines-and-models.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Storage and cleanup](./storage-and-cleanup.md)
