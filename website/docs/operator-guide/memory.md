---
title: Memory (Hindsight)
description: "Connect Agents and Projects to Hindsight memory, understand what is stored where, and configure bank resolution."
sidebar_position: 13
---

# Memory (Hindsight)

Hindsight is a separate, self-hosted semantic memory service that lets Jobs recall past decisions, errors, and repository facts and retain new learnings automatically. kubeadp does not bundle or deploy Hindsight; deploy it separately in your cluster (or use an existing instance) and point Agents to its HTTP URL. Enabling memory on a `Project` alone is **not** enough: `Project.spec.hindsight` has no server URL or API key field, so you must also configure `url` (and optional `apiKeySecretRef`) on the `Agent`, `AgentTemplate`, or `KubeadpConfig/cluster`.

## What is stored where

kubeadp stores **no** memory data in etcd or on Agent PVCs. All recalled and retained memories live in your external Hindsight server, organized into **banks**:

- Each `Project` maps to one memory bank (`Project.spec.hindsight.bank`, or the normalized Project name when unset).
- **Jobs** recall relevant memories at start and on retry, and retain learnings at completion.
- **AgentSessions** do not recall memory for themselves; when Project memory is enabled, they save the user message and final assistant answer at the end of each turn unless `turnSync: false` is set.
- API tokens live in Kubernetes Secrets in the Agent's namespace (`apiKeySecretRef`).

## Configure the connection on an Agent

Use `KubeadpConfig.spec.workerDefaults.hindsight` when all Agents share one Hindsight server, or set `spec.worker.hindsight` on a single Agent or template:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: memory-agent
  namespace: platform
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  worker:
    hindsight:
      enabled: true
      url: http://hindsight.memory.svc:8888
      apiKeySecretRef:
        name: hindsight-token
        key: api-key
      autoRecall: true
      autoRetain: true
      turnSync: false
```

Check `kubectl get agent memory-agent -o jsonpath='{.status.conditions[?(@.type=="MemoryReady")]}'` to confirm the Agent can reach the Hindsight server.

## Address of the memory server

Jobs and Sessions use the same address: `spec.worker.hindsight.url` of the Agent, then of its `AgentTemplate`, then `KubeadpConfig.spec.workerDefaults.hindsight.url`. Without any of them the Agent uses `http://hindsight-api.default.svc.cluster.local:8888`. The Agent reads the address at its start, so a change restarts its pod; Sessions continue afterwards.

The condition `Memory` of an AgentSession shows whether its turns are saved:

| Status and reason | Meaning |
|---|---|
| `True`, `Configured` | Turns are saved. |
| `True`, `NotEnabled` | Saving turns is off for this Session. |
| `Unknown`, `NothingSavedYet` | The session has not saved a turn yet and no address is configured: the agent uses its built-in address. |
| `False`, `AddressMissing` | No address is configured and the built-in address fails. The message names the fields to set. |
| `False`, `SavesFailing` | The configured address fails; see `status.hindsightMemory.lastError`. |

## Configure bank and defaults on a Project

Override enablement or share one bank across related Projects with `Project.spec.hindsight`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: platform
spec:
  hindsight:
    enabled: true
    bank: web-app-prod
    tag: frontend
    autoRecall: true
    autoRetain: true
    turnSync: false
```

## Common memory settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `worker.hindsight.enabled` | Unset (disabled) | Turn memory on for an Agent, template, or the whole cluster. |
| `worker.hindsight.url` | Empty (no server configured) | Point Agents to your Hindsight server endpoint. |
| `worker.hindsight.apiKeySecretRef` | Unset (no auth header sent) | Your Hindsight server requires bearer authentication. |
| `worker.hindsight.profile` | Empty (server default profile) | Select a specific recall/retain profile on the Hindsight server. |
| `worker.hindsight.tag` | Empty (untagged) | Separate memories by subsystem or environment inside one bank. |
| `worker.hindsight.autoRecall` | Unset (defaults off unless enabled) | Disable automatic recall for Jobs that should run strictly from prompt and repo. |
| `worker.hindsight.autoRetain` | Unset (defaults off unless enabled) | Disable automatic retention for scratch or exploratory runs. |
| `worker.hindsight.turnSync` | `false` | Turn on per-turn saving on Jobs when intermediate findings matter (adds latency). |
| `Project.spec.hindsight.bank` | Normalized Project name | Share one memory bank across multiple Projects or pick a custom name. |
| `Job.spec.hindsight.enabled` | Project/Agent default | Toggle memory on or off for a single Job run. |

## Limits

- `Project.spec.hindsight.bank` and `tag` are limited to 64 characters.
- If the referenced Project cannot be read, bank resolution fails rather than falling back to the Project name.

## Related pages

- [Projects and teams](./projects-and-teams.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Manage Agents](./agents.md)
