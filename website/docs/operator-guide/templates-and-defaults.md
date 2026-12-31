---
title: Templates and defaults
description: "Check which value applies when a setting exists on a Job, AgentSession, Agent, AgentTemplate, or KubeadpConfig."
sidebar_position: 8
---

# Templates and defaults

You define shared settings once in a `KubeadpConfig` (named `cluster`) or an `AgentTemplate` instead of repeating them on every `Agent`, `AgentSession`, or `Job`. Use this page when a run behaves unexpectedly and you need to trace where a setting came from. If you do not create a template or edit `KubeadpConfig`, kubeadp uses its built-in defaults.

## Which value applies

When the same setting exists at several levels, the most specific level wins:

**Job or AgentSession > Agent > AgentTemplate > KubeadpConfig (`cluster`) > built-in default**

| Setting | Job | Session | Agent | Template | Cluster (`KubeadpConfig`) | Built-in default | Rule |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Engine | — | — | `spec.engine` | `spec.engine` | `spec.agentDefaults.engine` | `opencode` | First set wins |
| Hosted workloads | — | — | `spec.hosts` | `spec.hosts` | — | `["jobs", "sessions"]` | First set wins |
| Working directory | — | — | `spec.workspaceDir` | `spec.workspaceDir` | `spec.agentDefaults.workspaceDir` | `/workspace` | First set wins |
| Agent image | — | — | `spec.kubeadpImage` | `spec.kubeadpImage` | — | Chart default image | First set wins |
| Max concurrent Jobs | — | — | `spec.maxConcurrentJobs` | `spec.maxConcurrentJobs` | — | Unset (unlimited) | First set wins |
| Effort | `spec.effort` | — | `spec.worker.defaultEffort` | `spec.worker.defaultEffort` | `spec.workerDefaults.defaultEffort`, then `spec.jobDefaults.effort` | Engine default | First set wins |
| Engine sandbox of a Job (the sandbox of kubeadp is always on) | `spec.sandbox` | — | — | — | `spec.jobDefaults.sandbox` | `false` | First set wins |
| Session sandbox | — | `spec.sandbox` | `spec.sessions.supervisor.defaultSandbox` | `spec.sessions.supervisor.defaultSandbox` | — | `true` | First set wins |
| Proxy | `spec.proxy` | — | `spec.proxy` / `spec.worker.proxy` | `spec.proxy` / `spec.worker.proxy` | `spec.workerDefaults.proxy` / `spec.jobDefaults.proxy` | Unset (direct egress) | Field by field |
| CA bundle | — | — | `spec.caBundle` | `spec.caBundle` | `spec.agentDefaults.caBundle` | Unset (system CAs) | First set wins |
| Memory (Hindsight) | `spec.hindsight` | `spec.hindsight` | `spec.worker.hindsight` | `spec.worker.hindsight` | `spec.workerDefaults.hindsight`, then `spec.jobDefaults.hindsight` | Disabled | Field by field; Project can override enablement |
| Runtime limit | `spec.maxRuntime` / `spec.timeout` | — | `spec.worker.maxRuntime` | `spec.worker.maxRuntime` | `spec.workerDefaults.maxRuntime` | Unset (no limit) | First set wins |
| Stall policy | `spec.stallPolicy` | — | `spec.worker.stallPolicy` | `spec.worker.stallPolicy` | `spec.workerDefaults.stallPolicy` | Enabled, `20m`, `2` retries, `1m`–`10m` backoff | Field by field |
| Compaction | `spec.compaction.beforeRetry` | Applies from Agent | `spec.compaction` | `spec.compaction` | `spec.agentDefaults.compaction` | `auto: true`, `beforeRetry: true` | Field by field |
| Engine config | — | — | `spec.config` / `spec.configRef` | `spec.config` / `spec.configRef` | — | Unset (engine defaults) | Replaces template |
| Persistence | — | — | `spec.persistence` | `spec.persistence` | — | Ephemeral | Field by field |
| Quota | — | — | `spec.quota` | `spec.quota` | — | Unset (no quota gate) | Field by field |
| Session settings | — | — | `spec.sessions` | `spec.sessions` | — | Unset (defaults) | Block by block |
| Pod spec | — | — | `spec.podSpec` | `spec.podSpec` | `spec.agentDefaults.podSpec` | Unset (controller defaults: `1Gi`/`4Gi` memory, restricted `securityContext`) | Maps and named lists combine; scalars first set wins |
| Named lists (`credentials`, `plugins`, `extraPorts`, `imagePullSecrets`) | — | — | Agent list | Template list | `imagePullSecrets` only in `agentDefaults` | Empty | Combined; Agent wins on conflict |

For `persistence`, each volume resolves `deletionPolicy` as `agent.<vol> > agent.deletionPolicy > template.<vol> > template.deletionPolicy > Delete`. For `podSpec.scheduling`, `nodeSelector` maps combine (Agent wins), `tolerations` append (template first), and `affinity` takes the first non-nil block.

Use `KubeadpConfig` for cluster-wide defaults (such as corporate proxy or CA bundle) so templates stay short. Use an `AgentTemplate` for role or team defaults rather than duplicating them on every Agent.

## Create a template and reference it

Use a namespace-wide template unless you want to restrict it to one Team (`spec.teamRef`) or one Project (`spec.projectRef`).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: opencode-worker
spec:
  engine: opencode
  hosts: [jobs]
  maxConcurrentJobs: 3
  credentials:
    - name: model-key
      env: MODEL_API_KEY
      secretRef:
        name: model-creds
        key: api-key
```

Reference the template from an Agent. Add `spec.templateRef.omit` when one Agent should skip an inherited entry (plugins match with or without version).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: web-worker
spec:
  templateRef:
    name: opencode-worker
    omit: ["model-key"]
  teamRef:
    name: platform
  projects:
    - name: web-app
```

## Find out why an Agent has a value

### Example 1: Trace an inherited field

1. Print the Agent's `status.inherited` table:

   ```bash
   kubectl get agent web-worker -o jsonpath='{range .status.inherited[*]}{.from}{"\t"}{.field}{"\n"}{end}'
   ```

   You see one line per inherited field, starting with `template` or `platform` (meaning `KubeadpConfig/cluster`). For example, `template	maxConcurrentJobs` means `maxConcurrentJobs` comes from `opencode-worker`.

2. On the dashboard, open the Agent overview to inspect the same inherited list.

### Example 2: Trace a stall timeout on a Job

1. Check `Job.spec.stallPolicy` first. If unset, check `Agent.spec.worker.stallPolicy`, then the template's `spec.worker.stallPolicy`, then `KubeadpConfig/cluster` under `spec.workerDefaults.stallPolicy`.
2. If none of them set `threshold`, the built-in value `20m` applies.

## Common template settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `spec.engine` | Cluster default (`opencode`) | Pin a template to `antigravity`, `claude-code`, or `opencode` so matching Agents cannot drift. |
| `spec.hosts` | `["jobs", "sessions"]` | Separate dedicated Job workers from interactive session hosts. |
| `spec.teamRef` | Unset (any Team in namespace may use it) | Prevent other Teams in the same namespace from referencing this template. |
| `spec.projectRef` | Unset (any Project in namespace may use it) | Restrict the template to Agents attached to a specific Project. |
| `spec.templateRef.omit` | Empty (inherit all entries) | Drop a single inherited credential, plugin, context, port, or pull secret on one Agent. |
| `spec.config` / `spec.configRef` | Unset (engine defaults) | Supply baseline engine JSON; never set both on the same object after merging. |

## Limits

- `spec.config` and `spec.configRef` are mutually exclusive after merging.
- If an Agent mismatches its template's engine, team scope, or project scope, `TemplateValid` turns `False` and the running pod is left untouched until you fix it.
- These fields can only be set on an `Agent`, never on an `AgentTemplate`: `templateRef`, `teamRef` (membership), `projects`, `profile`, `port`, `suspend`, and `standby`.

## Related pages

- [Manage Agents](./agents.md)
- [Capacity and quota](./capacity-and-quota.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
