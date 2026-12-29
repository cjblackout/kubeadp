---
title: Memory (Hindsight)
description: "Connect Agents and Projects to Hindsight memory, understand what is stored where, and configure bank resolution."
sidebar_position: 13
---

# Memory (Hindsight)

Hindsight is an external semantic memory service that lets Jobs recall past decisions, errors, and repository facts and retain new learnings automatically. You need it when repeated Jobs on the same Project benefit from shared context across runs; if you leave it disabled, every Job starts fresh from its prompt, repository, and Contexts.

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

If two Projects share the same repository name with different banks, the unambiguous `<project>/<repo>` key picks the right bank.

## Common memory settings

The table below answers when to change each Hindsight setting.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `worker.hindsight.enabled` | Unset (disabled) | Turn memory on for an Agent, template, or the whole cluster. |
| `worker.hindsight.url` | Empty | Point Agents to your Hindsight server endpoint. |
| `worker.hindsight.apiKeySecretRef` | Unset | Your Hindsight server requires bearer authentication. |
| `worker.hindsight.profile` | Empty | Select a specific recall/retain profile on the Hindsight server. |
| `worker.hindsight.tag` | Empty | Separate memories by subsystem or environment inside one bank. |
| `worker.hindsight.autoRecall` | Unset | Disable automatic recall for Jobs that should run strictly from prompt and repo. |
| `worker.hindsight.autoRetain` | Unset | Disable automatic retention for scratch or exploratory runs. |
| `worker.hindsight.turnSync` | `false` | Turn on per-turn saving on Jobs when intermediate findings matter (adds latency). |
| `Project.spec.hindsight.bank` | Normalized Project name | Share one memory bank across multiple Projects or pick a custom name. |
| `Job.spec.hindsight.enabled` | Project/Agent default | Toggle memory on or off for a single Job run. |

## Limits

- `Project.spec.hindsight.bank` and `tag` are limited to 64 characters.
- When memory is disabled on a Job, any `hindsight.query` or bank value is cleared before submission.
- If the referenced Project cannot be read, bank resolution fails rather than falling back to the Project name.

## Related pages

- [Projects and teams](./projects-and-teams.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Manage Agents](./agents.md)
