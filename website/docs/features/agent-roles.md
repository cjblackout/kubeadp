# Agent Roles and Sessions

An Agent's server pod runs one of two daemons, chosen by `spec.role` (immutable after creation):

| Role | Daemon | Use |
|------|--------|-----|
| `worker` (default) | `kubeadp-agent worker` | Runs the jobs of [Jobs](job-actions.md): worktrees, conversations, the job API |
| `orchestrator` | `kubeadp-agent orchestrate` | Supervises **interactive sessions** (`AgentSession`): long-lived engine sessions with a terminal, agent-to-agent (A2A) messaging, preview ports |

A worker executes work that Jobs describe. An orchestrator keeps people-facing sessions alive and restarts them when they crash; it does not run Jobs. Both roles use the same `kubeadp-agent` image.

## Orchestrator Agent

```yaml
apiVersion: kubeopencode.io/v1alpha1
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
apiVersion: kubeopencode.io/v1alpha1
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

The controller renders every AgentSession of the Agent into the orchestrator's supervisor configuration (the pod rolls when it changes) and mirrors the session's live state from the supervisor's sessions API (`phase`, `pid`, `uptimeSecs`, `restartCount`, `lastExitReason`, health) into the status. `spec.suspended: true` stops the session without restarting the pod; the supervisor's crash handling (`maxCrashes`, `crashWindowSecs`, `failedCooldownSecs`, `hangTimeoutSecs`) is tunable per session.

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

### Which jobset a job presents

A job holds the jobsets of its credential file: its own default jobset and, when an agent started it, the starter's default jobset. A start that names a jobset (`--jobset`, `jobset_id`) needs the starter's creator proof, which `agent-run` inside a session sends from its own credential file; the API token alone is refused with `403 jobset_creator_required` and only makes the job a member of its own default jobset. So start jobs from a session without `--jobset`: the job joins the session's jobset automatically.

When the job messages another agent, `mcp-a2a` presents one of its jobsets. A recipient on another pod cannot be recognised from the sender's own registry, so the credentials are tried in order until the peer accepts one: a jobset the sender knows the recipient in, then the starter's, then the job's own default. A refused credential is not counted against the recipient's message budget. A peer that answers `authentication required` for every jobset has a different root key (see peer groups above) or no row for the starter's jobset.

## From the dashboard

The **Sessions** page lists and creates sessions; a session page shows its state, restarts, output ring log, lets you send a message into the session and start, stop or restart it. The Agent page shows an orchestrator's role, its settings and its sessions, and hides the worker-only tabs (jobs).

## Access control

Sessions are authorized per capability (`agentsessions`, with subresources `input` and `logs`); see the [authorization matrix](../security.md#rest-api-authorization-matrix).
