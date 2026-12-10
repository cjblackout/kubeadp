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
      # legacySessionPrefix: old-prefix   # keep pre-scheme session ids/prefixes for old workspaces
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
  repo: {url: https://github.com/org/repo.git, ref: main}   # a real clone used as the session's workdir
  sandbox: true
  grants:                             # what a sandboxed session may still use
    serviceAccount: true              # a read-only ServiceAccount token
    team: true                        # the peer-group API token file + KUBEADP_API_TOKEN_FILE
    roPaths: [/etc/kubeadp-agent/api-token]
    rwPaths: [/workspace, /home/agent]
    env: [GH_TOKEN, EXAMPLE_*]
  instructions: {name: orchestrator-instructions, key: session-homepage.md}
```

The controller mirrors the session's live state from the supervisor's sessions API (`phase`, `pid`, `uptimeSecs`, `restartCount`, `lastExitReason`, health) into the status. When the orchestrator daemon advertises the `sessions.apply` feature (`Agent.status.worker.features`), the controller applies session configuration live via `PUT /api/v1/sessions/{name}` and deletes it via `DELETE /api/v1/sessions/{name}` without rolling the orchestrator pod (except for changes to `spec.repo` or `spec.instructions`, which require pod resources/mounts). The `Applied` condition reports `Applied`, `AppliedPendingRestart` (during migration from file-defined sessions), `RequiresPodRoll`, or `ApplyFailed`. On older daemons without `sessions.apply`, the controller renders every AgentSession into the orchestrator's supervisor ConfigMap (the pod rolls when it changes). `spec.suspended: true` stops the session without restarting the pod; the supervisor's crash handling (`maxCrashes`, `crashWindowSecs`, `failedCooldownSecs`, `hangTimeoutSecs`) is tunable per session.

A session always runs with the **engine of the Agent it references** — there is no per-session engine override. The Agent's `spec.engine` is the single source of truth (it must match `spec.worker.defaultEngine` when both are set); the session status reports the engine the supervisor actually uses in `status.engine` and whether it is ready in `status.engineReady`.

A session on a `worker` Agent is refused (condition `AgentReady=False`, reason `NotOrchestrator`).

### Session names

A session's name is unique **per orchestrator**: the dashboard and the REST API accept a
session name (the display name) and derive the resource name from it — the first session
with that name keeps it, and if another orchestrator in the namespace already has a session
with the same name the new resource is named `<agent>-<name>`. The display name travels in
the `kubeadp.io/session-name` label; creating a session with a name that already exists on
the same orchestrator answers `409 Conflict`. All sessions of one orchestrator share its
workspace, so their names must not collide there — this is what per-agent naming guarantees.

A **stop** persists: stopping a session (dashboard or `kubeoc session stop`, the sessions
API) records the desired state, and the supervisor does not respawn the session after a
crash or an orchestrator restart until it is started again.

### Legacy session prefix

A workspace that stored its transcripts and state under a pre-scheme prefix can keep its old session id and remote prefix after an upgrade: set `orchestrator.supervisor.legacySessionPrefix` on the orchestrator Agent to the prefix the workspace used. New workspaces always use the current derivation, so only set this on Agents whose sessions were created before the current scheme. The field is unset by default and has no effect on new sessions.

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

A session of the orchestrator then starts jobs on a worker with `agent-run --remote http://<worker>.<namespace>.svc:4096 start ...`. The sandbox hides the API token from the session by default; grant it team access with `grants.team: true` (see below), which adds the read-only API token file (`/etc/kubeadp/api-token`, the mount path of the Agent's Secret — never the jobset root key file) to `roPaths` and passes `KUBEADP_API_TOKEN_FILE` in `env`. Jobs on the workers send A2A messages to the orchestrator because both verify the same jobset keys.

### Team status

Every Agent with a `peerGroup` gets a refreshed team status. `status.team` reports the peer group:

```yaml
status:
  team:
    group: team
    secretName: kubeadp-group-team
    tokenEpoch: 0f9e2a1c        # changes when the group Secret is rotated
    members:
      - {name: orchestrator, role: orchestrator, ready: true}
      - {name: worker, role: worker, ready: true}
```

The Agent controller recomputes `status.team` from the Agents of the namespace that share the same `peerGroup` (from the informer cache, every reconcile). It is informational only and never blocks. A `TeamValid` condition accompanies it:

| Condition | Status | Reason | Meaning |
|-----------|--------|--------|---------|
| `TeamValid` | `True` | `Valid` | at least one orchestrator and one worker in the group |
| `TeamValid` | `False` | `NoOrchestrator` | group has workers but no orchestrator |
| `TeamValid` | `False` | `NoWorker` | group has orchestrators but no workers |
| `TeamValid` | `False` | `SingleMember` | group has a single member |
| `TeamValid` | `False` | `NoTeam` | the Agent has no `peerGroup` |

### Team access grant

Instead of hand-writing the `roPaths`/`env` recipe, opt a session into the team token:

```yaml
spec:
  sandbox: true
  grants:
    team: true          # read the shared API token: roPath /etc/kubeadp/api-token + env KUBEADP_API_TOKEN_FILE
```

When `grants.team: true` and the orchestrator Agent has a `peerGroup`, the rendered supervisor grants add the read-only API token file (the mount path of the Agent's Secret, `KubeadpSecretMountPath/api-token`) to `roPaths` and `KUBEADP_API_TOKEN_FILE` to `env`. The jobset root key file is never granted. The grant is ignored when the Agent has no `peerGroup`; the other grants validations (`sandbox: true` required, absolute paths, no `/proc`/`/dev`, env name pattern) still apply, and a session granted team access can impersonate the group, so only grant it to sessions you trust.

### Rotating the team Secret

To rotate the shared API token and jobset root key of a peer group, delete the group Secret:

```bash
kubectl delete secret kubeadp-group-team
```

The controller recreates it with fresh credentials the next reconcile, kicks the members' pods to pick up the new keys (the orchestrator and session pods roll when the Secret they mount changes), and `status.team.tokenEpoch` on every member changes to the fingerprint of the new token. Members keep the ability to call each other because they all read the same recreated Secret; any long-lived session holding the old token loses access and must be restarted. Because every member shares the group Secret, **each member trusts every other member** of the group.

### Adopted jobs

Jobs that an orchestrator session starts on a worker (via `agent-run --remote ... start`) live only in the worker's state, invisible to the dashboard, quota, retention, `kubectl` and RBAC. For every worker Agent whose peer group contains an orchestrator, the controller lists the worker's jobs every 30 seconds and creates a `Job` for each one that has no `Job` yet:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: adopted-worker-4f2a1c09   # adopted-<agent>-<jobid>
  labels:
    kubeadp.io/agent: worker
    kubeadp.io/adopted: "true"
    kubeadp.io/origin: session
    kubeadp.io/team: team
spec:
  agentRef: {name: worker}
  attach: {jobId: 4f2a1c09}       # the worker's job id
```

Adoption is idempotent per `(agent, jobId)`: a job that already has a `Job` (matched through `status.jobId`/`attach.jobId`) is never adopted again. A finished worker job older than the worker's retention (or older than 24 h) is not adopted; a still-running one is. Jobs created in the last 24 h are always candidates. `origin` is `session` when the worker reports the job came from an orchestrator session, `external` otherwise; the `adopted-from` annotation carries the worker's reported jobset id when it provides one, and an annotation holds the first line of the job prompt.

Deleting an adopted `Job` removes it from the dashboard without re-adoption: the deletion handler records the worker job id in the tombstone ConfigMap `<agent>-adoption-tombstones` (bounded, oldest ids dropped), and the adoption loop skips tombstoned ids while the worker job still exists.

The per-team cap is `spec.orchestrator.adoption`:

```yaml
spec:
  orchestrator:
    adoption:
      enabled: true        # default
      maxActiveJobs: 200   # default; adopted worker jobs per peer group
```

Beyond the cap new adoptions pause and the orchestrator Agent reports condition `AdoptionCapped=True` (reason `CapReached`), staying informational.<br>
Only adopt the jobs you meant to: adoption surfaces every external worker job, including unfinished experiments, in the cluster.

## Teams

A **team** is the set of Agents in one namespace that share a `spec.peerGroup` — one shared Secret, one trust domain — typically a single orchestrator (sessions, A2A) and the workers it dispatches to. The dashboard and REST views over these Agents, AgentSessions and Jobs are computed on demand. In addition, a [`Team` resource](teams.md) can record the team: its display name, declared A2A policy and defaults, and a controller-maintained membership status keyed by each Agent's `spec.teamRef`.

The operator adopts jobs that an orchestrator session starts as ordinary `Job` resources, labelled so their origin survives after the session is gone:

- `kubeadp.io/origin` — `session` (started by an orchestrator session) or `external` (started from outside a session but attributed to the team),
- `kubeadp.io/team` — the `peerGroup` the job belongs to,
- `kubeadp.io/origin-session` — the name of the `AgentSession` that started it.

The **Teams** page lists the teams of the namespace (or all namespaces) and each team's detail page renders the topology: orchestrators with their sessions (phase, restarts) and the jobs those sessions adopted, then the workers with their readiness and active jobs. Every node links to its own page, and every job that carries an origin label shows an origin chip (session / external / direct) that links to the originating session. The **Agents** page shows a team panel on the detail of every member, and the dashboard home carries a small teams summary.

From the REST API, the computed team views are read-only and live under the `agents` subresource `teams`; the `Team` resource itself is created, updated and deleted under the `teams` resource (see [Teams](teams.md#rest-api)):

```
GET /api/v1/namespaces/{ns}/teams          # list the teams of a namespace
GET /api/v1/namespaces/{ns}/teams/{group}  # one team (its members, sessions, jobs, health)
```

From the CLI:

```
kubeoc team ls [-n ns]                 # list teams
kubeoc team describe <group> [-n ns]   # members, sessions, jobs and health of one team
kubeoc session ls|get|start|stop|restart|logs <name> [-n ns]   # manage an AgentSession
kubeoc session apply <name> --agent <orchestrator> [-n ns]     # create a session (server route, same as the dashboard)
kubeoc session delete <name> [-n ns]   # delete a session (server route, same as the dashboard)
```

### Which jobset a job presents

A job holds the jobsets of its credential file: its own default jobset and, when an agent started it, the starter's default jobset. A start that names a jobset (`--jobset`, `jobset_id`) needs the starter's creator proof, which `agent-run` inside a session sends from its own credential file; the API token alone is refused with `403 jobset_creator_required` and only makes the job a member of its own default jobset. So start jobs from a session without `--jobset`: the job joins the session's jobset automatically.

When the job messages another agent, `mcp-a2a` presents one of its jobsets. A recipient on another pod cannot be recognised from the sender's own registry, so the credentials are tried in order until the peer accepts one: a jobset the sender knows the recipient in, then the starter's, then the job's own default. A refused credential is not counted against the recipient's message budget. A peer that answers `authentication required` for every jobset has a different root key (see peer groups above) or no row for the starter's jobset.

## From the dashboard

Sessions live on the **Agent page** of the orchestrator they belong to: a **Sessions** tab lists the agent's sessions as collapsible sections, one per session. Each section header shows the session's name, status (phase), engine and the session actions (start/stop, restart, delete). Opening a section expands it and shows a **terminal cockpit** inline; only one section is open at a time, and closing or switching a section disconnects its terminal. The **New session** action in the agent header opens the inline create form. The Agent page also shows the orchestrator's role and settings, and hides the worker-only tabs (jobs). When creating an Agent or AgentTemplate with `role: orchestrator`, worker-only settings (`spec.worker`) do not apply and are hidden in the form; orchestrator-specific settings (`spec.orchestrator`) are shown instead.

### Engine login on the Agent page

Each engine signs in through its **own** login flow, proxied by the server to the Agent's worker surface (`worker/auth/start`, `auth/code`, `auth/cancel`): Antigravity opens its OAuth flow, OpenCode uses a device code you enter on the provider page, and Claude Code runs a guided flow in the terminal. The **Auth** tab on the Agent page shows the login state per engine (`status.worker.auth`) and walks through the flow of the Agent's engine. A surface an engine does not support answers `501` — there is no fallback to another engine's flow.

The REST API maps Kubernetes API status errors to standard HTTP status codes (`422` for validation/Invalid errors, `409` for AlreadyExists/Conflict, `404` for NotFound, `400` for BadRequest, `403` for Forbidden, `429` for TooManyRequests).

### Session terminal cockpit

Opening a session's section on the Agent page shows a **terminal cockpit** that attaches to the session's live terminal through the server route `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal` (WebSocket). The server proxies the session to the orchestrator's attach endpoint and forwards frames unchanged: the server first replays the session's output ring, then streams live output as binary frames.

- **Read-only by default.** Keystrokes are dropped while in read-only mode. Toggle **Take control** to attach read-write (`mode=rw`); releasing returns to read-only. If another client already holds write control the terminal stays read-only and shows a banner.
- **Status line.** The orchestrator pushes `{type: state}` frames (status, pid, restart count, last exit reason, uptime) that render as a status line above the terminal, for example `restarting (3) · last exit: exit status 1`.
- **Reconnects.** On a dropped connection the cockpit reconnects with exponential backoff (1s to 30s) while the session exists. A not-running or deleted session shows an explanatory empty state with a fallback to the ring log.
- **Tabs.** The cockpit also hosts the ring **Log** (manual refresh), the **Message** form, and a **Config** view rendering the session spec, `status.configHash`, and conditions.
- **One section open at a time.** Expanding one session collapses the others, which disconnects their terminals; only the open section has a live terminal attached. Orchestrator Agents hide the worker pod-shell terminal tab (workers keep it).

From the command line, `kubeoc session attach <session-name> [-n ns] [--rw] [--server URL]` attaches the same terminal over WebSocket using the kubeconfig bearer token (Ctrl-] detaches).

## Access control

Sessions are authorized per capability (`agentsessions`, with subresources `input`, `logs`, and `terminal`); see the [authorization matrix](../security.md#rest-api-authorization-matrix). The terminal subresource requires `get` to attach read-only and additionally `update` to attach read-write.
