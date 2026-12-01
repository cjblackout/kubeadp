# Agent Roles and Sessions

An Agent's server pod runs one of two daemons, chosen by `spec.role` (immutable after creation):

| Role | Daemon | Use |
|------|--------|-----|
| `worker` (default) | `kubeadp-agent worker` | Runs the jobs of [Jobs](job-actions.md): worktrees, conversations, the job API |
| `orchestrator` | `kubeadp-agent orchestrate` | Supervises **interactive sessions** (`AgentSession`): long-lived engine sessions with a terminal, agent-to-agent (A2A) messaging, preview ports |

A worker executes work that Jobs describe. An orchestrator keeps people-facing sessions alive and restarts them when they crash; it does not run Jobs. Both roles use the same `kubeadp-agent` image.

## Orchestrator Agent

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: orchestrator, namespace: agents}
spec:
  role: orchestrator
  engine: claude                  # default session engine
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
    a2a:
      enabled: true
      port: 8002
      labels: {a2a.example.com/agent: "true"}   # peer discovery label on the Service
    webTerminal: {enabled: true, port: 8443}    # ttyd, opt-in
    preview: {portStart: 18080, portEnd: 18099} # extra Service <agent>-preview
    instructions:
      global: {name: orchestrator-instructions, key: global.md}
      sessionsFrom: {name: orchestrator-instructions}   # keys session-<name>.md
    supervisor:
      defaultSandbox: true
      heartbeatIntervalSecs: 30
```

The controller manages the pieces of the orchestrator and keeps them in step with the spec:

- the Deployment (role daemon, repo-sync sidecar for the Git contexts),
- the supervisor configuration (a generated ConfigMap, hash-annotated so the pod rolls when it changes),
- the Service (A2A port, optional ttyd port), the preview Service, and the persistent volumes,
- the instruction files mounted read-only at `/etc/kubeadp-agent/instructions`.

`status.orchestrator` reports the A2A URL, the preview Service name, the configuration hash, the number of sessions and the number of synced repositories.

## AgentSession

An `AgentSession` declares one session on an orchestrator Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata: {name: homepage, namespace: agents}
spec:
  agentRef: {name: orchestrator}      # immutable
  engine: claude
  repo: {url: https://github.com/org/repo.git, ref: main}   # a real clone used as the session's workdir
  sandbox: true
  grants:                             # what a sandboxed session may still use
    serviceAccount: true              # a read-only ServiceAccount token
    roPaths: [/etc/kubeadp-agent/api-token]
    rwPaths: [/workspace, /home/agent]
    env: [GH_TOKEN, EXAMPLE_*]
  instructions: {name: orchestrator-instructions, key: session-homepage.md}
```

The controller mirrors the session's live state from the supervisor's sessions API (`phase`, `pid`, `uptimeSecs`, `restartCount`, `lastExitReason`, health) into the status. When the orchestrator daemon advertises the `sessions.apply` feature (`Agent.status.worker.features`), the controller applies session configuration live via `PUT /api/v1/sessions/{name}` and deletes it via `DELETE /api/v1/sessions/{name}` without rolling the orchestrator pod (except for changes to `spec.repo` or `spec.instructions`, which require pod resources/mounts). The `Applied` condition reports `Applied`, `AppliedPendingRestart` (during migration from file-defined sessions), `RequiresPodRoll`, or `ApplyFailed`. On older daemons without `sessions.apply`, the controller renders every AgentSession into the orchestrator's supervisor ConfigMap (the pod rolls when it changes). `spec.suspended: true` stops the session without restarting the pod; the supervisor's crash handling (`maxCrashes`, `crashWindowSecs`, `failedCooldownSecs`, `hangTimeoutSecs`) is tunable per session.

A session on a `worker` Agent is refused (condition `AgentReady=False`, reason `NotOrchestrator`).

## Orchestrator and workers: `peerGroup`

By default every Agent has its own API token and jobset root key (Secret `<agent>-kubeadp`), so no other Agent can call it: an orchestrator session that starts a job on a worker gets `401`, and agent-to-agent messages are refused because the two sides verify credentials under different keys.

Put the Agents that should work together into one **peer group**:

```yaml
spec:
  role: orchestrator     # on the orchestrator Agent
  peerGroup: team
---
spec:
  peerGroup: team        # on each worker Agent of the group
```

The members of a namespace's `team` group share the Secret `kubeadp-group-team` (API token and jobset root key). It is created by the first member, owned by all members and deleted with the last one. An Agent that joins a group drops its own `<agent>-kubeadp` Secret. Every member can authenticate to every other member, so group only Agents that trust each other.

A session of the orchestrator then starts jobs on a worker with `agent-run --remote http://<worker>.<namespace>.svc:4096 start ...`. The sandbox hides the API token from the session by default; grant the token file read-only (`grants.roPaths: [/etc/kubeadp/api-token]`, mount path of the Agent's Secret) and pass `KUBEADP_API_TOKEN_FILE` (`grants.env`) to the session. Jobs on the workers send A2A messages to the orchestrator because both verify the same jobset keys.

## Teams

A **team** is the set of Agents in one namespace that share a `spec.peerGroup` — one shared Secret, one trust domain — typically a single orchestrator (sessions, A2A) and the workers it dispatches to. A team is not a resource: it is computed on demand from the Agents, AgentSessions and Jobs of the namespace, so there is no `Team` object to create or update.

The operator adopts jobs that an orchestrator session starts as ordinary `Job` resources, labelled so their origin survives after the session is gone:

- `kubeadp.io/origin` — `session` (started by an orchestrator session) or `external` (started from outside a session but attributed to the team),
- `kubeadp.io/team` — the `peerGroup` the job belongs to,
- `kubeadp.io/origin-session` — the name of the `AgentSession` that started it.

The **Teams** page lists the teams of the namespace (or all namespaces) and each team's detail page renders the topology: orchestrators with their sessions (phase, restarts) and the jobs those sessions adopted, then the workers with their readiness and active jobs. Every node links to its own page, and every job that carries an origin label shows an origin chip (session / external / direct) that links to the originating session. The **Agents** page shows a team panel on the detail of every member, and the dashboard home carries a small teams summary.

From the REST API, teams are read-only and live under the `agents` subresource `teams`:

```
GET /api/v1/namespaces/{ns}/teams          # list the teams of a namespace
GET /api/v1/namespaces/{ns}/teams/{group}  # one team (its members, sessions, jobs, health)
```

From the CLI:

```
kubeoc team ls [-n ns]                 # list teams
kubeoc team describe <group> [-n ns]   # members, sessions, jobs and health of one team
kubeoc session ls|get|start|stop|restart|logs <name> [-n ns]   # manage an AgentSession
```

## From the dashboard

The **Sessions** page lists and creates sessions; a session page shows its state, restarts, output ring log, lets you send a message into the session and start, stop or restart it. The Agent page shows an orchestrator's role, its settings and its sessions, and hides the worker-only tabs (jobs). When creating an Agent or AgentTemplate with `role: orchestrator`, worker-only settings (`spec.worker`) do not apply and are hidden in the form; orchestrator-specific settings (`spec.orchestrator`) are shown instead.

The REST API maps Kubernetes API status errors to standard HTTP status codes (`422` for validation/Invalid errors, `409` for AlreadyExists/Conflict, `404` for NotFound, `400` for BadRequest, `403` for Forbidden, `429` for TooManyRequests).

## Access control

Sessions are authorized per capability (`agentsessions`, with subresources `input` and `logs`); see the [authorization matrix](../security.md#rest-api-authorization-matrix).
