---
slug: /features/agent-roles
sidebar_position: 6
title: Agent roles
description: The worker and orchestrator roles of an Agent, and what each one does
---

This page describes the two roles an Agent can take — **worker** and **orchestrator** — and what each one does. Interactive sessions are described on [Sessions](sessions.md).

## The two roles

An Agent's server pod runs one of two processes, chosen by `spec.role` (immutable after creation):

| Role | Process | Use |
|------|---------|-----|
| `worker` (default) | `kubeadp-agent worker` | Runs the jobs of [Jobs](job-model.md): worktrees, conversations, the job API. The harness (Antigravity, Claude Code or OpenCode) runs inside it, one sandboxed git worktree per job |
| `orchestrator` | `kubeadp-agent orchestrate` | Supervises **interactive sessions** (`AgentSession`): long-lived harness sessions with a terminal, agent-to-agent communication, preview ports |

A worker executes work that Jobs describe. An orchestrator keeps people-facing sessions alive and restarts them when they crash; it does not run Jobs. Both roles use the same `kubeadp-agent` image.

## Orchestrator Agent

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: orchestrator, namespace: agents}
spec:
  role: orchestrator
  engine: claude-code                # default session engine
  workspaceDir: /workspace
  serviceAccountName: orchestrator
  persistence:
    sessions: {size: 50Gi}
    workspace: {size: 50Gi}
  contexts:                       # synced by the repo-sync sidecar (read-only)
    - name: homepage
      type: Git
      git: {repository: https://github.com/org/repo.git, ref: main, sync: {enabled: true}}
      mountPath: repos/homepage
  orchestrator:
    webTerminal: {enabled: true, port: 8443}    # ttyd, opt-in
    preview: {portStart: 18080, portEnd: 18099} # extra Service <agent>-preview
    instructions:
      global: {name: orchestrator-instructions, key: global.md}
      sessionsFrom: {name: orchestrator-instructions}   # keys session-<name>.md
    supervisor:
      defaultSandbox: true
      heartbeatIntervalSecs: 30
      # legacySessionPrefix: old-prefix   # keep pre-scheme session ids/prefixes for old workspaces
```

The controller manages the pieces of the orchestrator and keeps them in step with the spec:

- the Deployment (role process, repo-sync sidecar for the Git contexts),
- the supervisor configuration (a generated ConfigMap, hash-annotated so the pod rolls when it changes),
- the Services (the session service, optional ttyd port, preview Service) and the persistent volumes,
- the instruction files mounted read-only at `/etc/kubeadp-agent/instructions`.

`status.orchestrator` reports the preview Service name, the configuration hash, the number of sessions and the number of synced repositories.

## Sessions on orchestrators

An `AgentSession` declares one session on an orchestrator Agent and always runs with the **engine of the Agent it references** — there is no per-session engine override. A session on a `worker` Agent is refused. See [Sessions](sessions.md) for how sessions are declared, applied and driven through their terminal.

## Worker Agents

A worker Agent runs `kubeadp-agent worker` and serves the job API: it runs the worktrees and conversations of the Jobs that reference it, and it exposes the live state of those jobs through its API (which the controller mirrors into Job status). See [Job model](job-model.md) and [Job control](../guides/job-control.md).

Workers can also be reached directly: the worker plane of `kubeadp-cli` (its `job`, `worker` and `quota` verbs) talks to a worker through `--remote` (or `AGENT_RUN_REMOTE`) and runs inside agent sandboxes. Start jobs, stream logs and diffs, and inspect the worktree without going through the cluster.

## The dashboard

Worker and orchestrator Agents expose different tabs. The **Agent page** shows the role and settings: worker-only tabs (jobs) are hidden for orchestrators, and the session cockpit appears on the orchestrator's page. When creating an Agent or AgentTemplate with `role: orchestrator`, worker-only settings do not apply and are hidden in the form; orchestrator-specific settings are shown instead.

### Engine login on the Agent page

Each engine signs in through its **own** login flow, proxied by the server to the Agent's worker surface: Antigravity opens its OAuth flow, OpenCode uses a device code you enter on the provider page, and Claude Code runs a guided flow in the terminal. The **Auth** tab on the Agent page shows the login state per engine and walks through the flow of the Agent's engine. A login surface an engine does not support answers `501` — there is no fallback to another engine's flow.

## A2A messaging

Agents, their sessions and their jobs can talk to each other over the agent-to-agent (A2A) mesh. Every principal — an Agent, an `AgentSession` or a `Job` — gets a mesh token that identifies it, and every message and job action is checked against an `A2APolicy` before it is allowed. See [A2A messaging](../guides/a2a-messaging.md) for how the mesh works and [A2A policy](../reference/a2apolicy.md) for the policy reference.

Put the Agents that should work together into one **team** (the same namespace, the same `spec.teamRef`):

```yaml
spec:
  role: orchestrator     # on the orchestrator Agent
  teamRef:
    name: team
---
spec:
  teamRef:
    name: team        # on each worker Agent of the team
```

Membership is what lets members talk to each other. The operator generates the policies that wire the mesh: `team-<team>` lets team members message each other, and `lineage-<uid>` lets a job or session reach the principal that created it. You never edit the generated policies — copy their rules into your own `A2APolicy` to customize them.

A session of the orchestrator can start jobs on a worker through the worker plane of `kubeadp-cli`: the orchestrator's policy grants it `jobs:start` and `jobs:control` on the team's workers. To let a session itself issue worker-plane calls, grant it the Agent's api token with `grants.team: true` (a sandbox setting on the `AgentSession`); the messaging between the session and its workers does not need that grant.

Each job and session runs under its own ServiceAccount (`kubeadp-job-<name>` and `kubeadp-session-<name>`), whose token names the caller and expires when the job or session ends — deleting a session or job immediately stops its caller.

See [Teams](teams.md) for the Team resource, its generated policy and its status.

### Adopted jobs

Jobs that an orchestrator session starts on a worker live only in the worker's state, invisible to the dashboard, quota, retention, `kubectl` and RBAC. For every worker Agent whose team contains an orchestrator, the controller lists the worker's jobs periodically and creates a `Job` for each one that has no `Job` yet:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: adopted-worker-4f2a1c09   # adopted-<agent>-<jobid>
  labels:
    kubeadp.io/agent: worker
    kubeadp.io/adopted: "true"
spec:
  agentRef: {name: worker}
  attach: {jobId: 4f2a1c09}       # the worker's job id
```

Adoption is idempotent per worker job: a job that already has a `Job` is never adopted again. A finished worker job older than the worker's retention (or older than 24 hours) is not adopted; a still-running one is. Jobs created in the last 24 hours are always candidates. Deleting an adopted `Job` removes it from the dashboard without re-adoption: the deletion handler records the worker job id in a tombstone, and the adoption loop skips tombstoned ids while the worker job still exists. Adopted jobs are labelled with their origin so it survives after the session is gone.

The per-team cap is `spec.orchestrator.adoption`; beyond the cap new adoptions pause and the orchestrator Agent reports condition `AdoptionCapped` (reason `CapReached`). Only adopt the jobs you meant to: adoption surfaces every external worker job, including unfinished experiments, in the cluster.
