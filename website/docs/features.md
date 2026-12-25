
## Job execution on the kubeadp-agent worker

An Agent's server Pod runs `kubeadp-agent run` (supporting OpenCode, Antigravity, and Claude Code engines). The operator submits a Job directly to the worker's `/api/v1/jobs` API over HTTP (the Job UID is the idempotency key); no separate Job Pod is created.

- **Where the work happens.** Every job runs in its own git worktree of a named *project* under the Agent `workspaceDir`. The project is `spec.project` (a plain name); it must name a Project attached to the Agent, and each Agent names at least one Project in `spec.projects` (there is no default). The patch is available via `/api/v1/jobs/{id}/diff` and mirrored in `Job.status.job.diff`.
- **Project layout.** Project checkouts live in the `projects/` directory of the workspace (`<workspaceDir>/projects/<name>`): the checkout of every Git context with a relative mount path, and one empty repository per Project that has no repositories. The old direct path `<workspaceDir>/<name>` is kept as a symlink, so existing references keep working; absolute mount paths are unchanged. Only repositories under `projects/` (plus explicitly configured projects) are listed as projects — a stray git directory in the workspace root is not a project. Each listed project shows its path and its source (the repository URL without credentials, or “created in the workspace”). See [Projects](features/projects.md).
- **Engine Selection.** Each Agent or AgentTemplate can specify `spec.engine` (`opencode`, `antigravity`, or `claude-code`).
- **Worker Configuration.** Agents and AgentTemplates define typed daemon configuration in `spec.worker` (e.g. `gcMaxAgeDays`, `stallMinutes`/`stallPolicy`, `defaultModel`/`defaultEffort`, `maxRuntime`, `proxy`, `hindsight`, `a2a`); the concurrency limit is the top-level `spec.maxConcurrentJobs`.
- **Declarative actions.** `spec.actionRequests` asks for retry, kill, commit, discard, clean, review, message, interrupt, pause, resume, compact, fork, revert or unrevert; the controller executes each request once and records it in `status.actions`. Pausing stops the running turn (keeping worktree and conversation), persists `paused` across worker restarts, frees the parallel slot, pauses stall and timeout clocks, and holds messages until resume; resuming requires a free slot like retry and delivers held messages once in order. The REST API and the UI write the same requests, each authorized per capability with Kubernetes RBAC. See [Job actions](features/job-actions.md).
- **Hosts.** An Agent hosts `jobs`, `sessions`, or both (`spec.hosts`, default both); see [Agent roles](features/agent-roles.md).
- **Model and Effort.** Configured via `spec.model` and `spec.effort`, overriding worker defaults.
- **Timeout and stop.** `spec.timeout` is sent to the worker as `max_runtime`. Stopping a Job signals the worker to terminate the underlying job.
- **Live Status Mirroring.** `Job.status.jobId` (the worker job id) and `Job.status.worker` reflect real-time job state, branch, commit, diff statistics, and todo items.
- **Display names.** A Job and an AgentSession can carry `spec.displayName`, a human-readable name (at most 128 chars) that is independent of the object Name and can be changed at any time without restarting the object. When a create request supplies a display name and no explicit name, the server derives the object Name as `<display name as DNS label>-<agent name>` (shortened with a deterministic hash suffix over 63 chars); an explicit name is always kept.
- **Web terminal.** The terminal opens a shell in the server container for direct workspace access.

### Persistent Volume Permissions (`fsGroup`)

When an Agent mounts operator-created persistence volumes (`spec.persistence.workspace` or `spec.persistence.sessions`), the operator automatically defaults `podSpec.podSecurityContext.fsGroup` if it is not already set (using `runAsGroup`, `runAsUser`, or `1000` to match the agent image's uid/gid). To override this behavior, set `spec.podSpec.podSecurityContext.fsGroup` explicitly on the Agent or AgentTemplate.

## Jobset Peer File Sharing

Members of the same jobset (orchestrator sessions and worker jobs, on the same worker or across agents) can inspect each other's uncommitted worktree files read-only without git:

- **MCP tools (`mcp-a2a`)**:
  - `peer_files(job, path?)` — list files in a peer job's worktree (`<job_id>` on the local worker, or `<agent>/<job_id>` on a peer worker).
  - `peer_cat(job, path, offset?, limit?)` — read a file from a peer job's worktree (size-capped, secret-masked, path-traversal rejected).
- **CLI**: `kubeadp-cli job files <job_id>` and `kubeadp-cli job cat <job_id> --path <path>` work from any jobset member.
- **REST**: the worker serves the same data per job — `GET /api/v1/jobs/{id}/files?path=&depth=`, `GET /api/v1/jobs/{id}/cat?path=&lines=&max_bytes=` and `GET /api/v1/jobs/{id}/diff`. Access stays inside the jobset; outsiders are refused (`403 jobset_route_forbidden`).

## Agent-to-Agent messaging

Sessions and jobs exchange A2A messages through the **operator-routed** transport: the kubeadp server is the single authority for A2A. A run never talks to another run peer-to-peer.

- **Send.** A run sends over a per-run private delivery socket (`KUBEADP_A2A_LOCAL_SOCKET`) exposed by its own Agent (`send`, `reply`, `list`, plus the `peek`/`claim`/`drain`/`ack` receive methods). The host fills the sender from the socket owner and **ignores any client-supplied sender**, so a run can never send as another run. The host authenticates to the server with the agent's **own** credential (hidden from every run) and `POST`s to `/api/v1/a2a/v1/messages` with a `from {kind: session|job, name}` that reflects the socket owner and a server-addressed `to {namespace, agent, kind, name}`. Stable error codes are surfaced to the caller: `policy_denied`, `unknown_target`, `duplicate`, `too_large`, `rate_limited`, `target_unreachable`, `server_unreachable`.
- **Authorize.** The server checks that the run belongs to the calling agent, applies the team's A2A policy, stamps the verified sender and records the audit row.
- **Receive.** The server delivers to the receiving agent's worker API `POST /api/v1/a2a/deliver` with the receiving agent's credential. The receiving agent enqueues the message (with the **server-stamped** sender) into the target run's durable inbox through the same `MessageSink` path as ingestion, so framing, hop limits, exactly-once delivery and the escalation ladder are shared. The worker advertises the `a2a.deliver` feature.
- **List.** `list` returns one compact line per reachable agent, session and running job from the server directory.

The pod-to-pod mesh transport (public A2A listener, mesh-token renewal, peer discovery) has been removed: the server-routed transport above is the only cross-agent path.

## Hindsight memory

Hindsight keeps a project's prior work available across runs and interactive sessions. The worker talks to the Hindsight HTTP API directly (no `hindsight` CLI program is needed); the base URL comes from `worker.hindsight.url` / `AGENT_RUN_HINDSIGHT_URL` and defaults to `http://hindsight-api.default.svc.cluster.local:8888`. An API key, when set, is sent as an `Authorization` header.

- **Per-project bank.** The memory bank of a job or session is always the bank of its Project (`Project.spec.hindsight.bank`, or the Project name when empty). There are no default banks on Agents, AgentTemplates, or `KubeadpConfig`, and no bank overrides on Jobs, CronJobs, or AgentSessions. The effective bank is visible as `Project.status.hindsightBank`, and the bank really used by a run is visible in `status.hindsightBank` on the **Job** and **AgentSession**. The operator gives each worker a hot-reloaded `project-banks.json` map (`<agent>-project-banks` ConfigMap) so jobs started directly on the worker use their Project's bank without restarting the Agent pod; a project whose bank the worker does not know saves nothing and logs a notice once. `hindsightMemory` (bank, last successful save, waiting items, last error) continues to be reported on the **Agent**, per **Job**, and per **AgentSession**.
- **What a job saves.** One document per job (document id = job id, so a retry replaces it): the task text, the final response, the result status, branch and changed files. Tags carry project, agent and `job` (plus `failed` with the reason for a failed job); killed jobs save nothing. Secrets are redacted and recalled blocks stripped before anything is sent.
- **Interactive session memory.** Sessions never recall Hindsight memory for themselves; at the start of a turn they only record the user's text, and at the end they save it with the final assistant answer. Saving is on by default once the project has memory switched on (`turnSync: false` switches it off). At most one document is saved per session every 10 minutes; the open segment is replaced, not multiplied, and rolls over past 64 KiB. It works on all three engines; sub-agent sessions and turns made only of other agents' messages are left out.
- **Durability.** Saves are queued durably at `<state_root>/hindsight/retain_queue.json` and drained on worker start, every minute, and when a job or session ends; 5xx, 408 and 429 are retried, other 4xx are set aside with their reason. An unreachable API leaves items waiting and they are delivered once it is reachable again. A `MemoryReady` condition on the Agent turns `False` (`SavesFailing`) when saves fail for more than 10 minutes.

## Per-Run Credentials

`Project`, `AgentSession`, `Job`, and `CronJob` (`spec.jobTemplate.spec`) accept `credentials`. They are never mounted into the Agent pod: the operator reads each Secret and delivers it over the daemon's private per-run tmpfs directory (`0700`/`0600`), renewing it when the Secret changes without restarting the pod.

Example exposing a Secret key as an environment variable and a binary Secret key as a read-only file:

```yaml
credentials:
  - name: api-token
    env: MY_API_TOKEN
    secretRef:
      name: app-secrets
      key: token
  - name: client-keystore
    mountPath: /etc/kubeadp-run/client.p12
    fileMode: 0400
    secretRef:
      name: app-tls
      key: keystore.p12
```

- Precedence: `Job` / `AgentSession` overrides `Project` for matching `name`.
- Paths under `/home/agent/` or `~/` are rewritten to the run's own `HOME` directory (so `~/.ssh/id_rsa` and `~/.aws/credentials` are found by programs inside the run).
- Engine sign-in and provider keys stay on `Agent.spec.credentials` (or `AgentTemplate.spec.credentials`).
- `AWS_*` environment variables are allowed for Terraform and AWS CLI runs.
- Non-UTF-8 or NUL-containing values are rejected for `env` and must use `mountPath`.
