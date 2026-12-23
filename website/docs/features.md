
## Job execution on the kubeadp-agent worker

An Agent's server Pod runs `kubeadp-agent worker` (supporting OpenCode, Antigravity, and Claude Code engines). The operator submits a Job directly to the worker's `/api/v1/jobs` API over HTTP (the Job UID is the idempotency key); no separate Job Pod is created.

- **Where the work happens.** Every job runs in its own git worktree of a *project* under the Agent `workspaceDir`. The project is `spec.project` or the project annotation; without either it is the repository of the Agent git contexts when there is exactly one, and otherwise the empty default project `workspace`. The patch is available via `/api/v1/jobs/{id}/diff` and mirrored in `Job.status.job.diff`.
- **Project layout.** Project checkouts live in the `projects/` directory of the workspace (`<workspaceDir>/projects/<name>`): the checkout of every Git context with a relative mount path, and the empty default repository (a job without a project). The old direct path `<workspaceDir>/<name>` is kept as a symlink, so existing references keep working; absolute mount paths are unchanged. Only repositories under `projects/` (plus explicitly configured projects) are listed as projects — a stray git directory in the workspace root is not a project, and the empty default repository is not listed (jobs that run on it are shown as having no project). Each listed project shows its path and its source (the repository URL without credentials, or “created in the workspace”). See [Projects](features/projects.md).
- **Engine Selection.** Each Agent or AgentTemplate can specify `spec.engine` (`opencode`, `antigravity`, or `claude-code`).
- **Worker Configuration.** Agents and AgentTemplates define typed daemon configuration in `spec.worker` (e.g. `maxParallel`, `gcMaxAgeDays`, `stallMinutes`/`stallPolicy`, `sandbox`, `hindsight`, `a2a`).
- **Declarative actions.** `spec.actionRequests` asks for retry, kill, commit, discard, clean, review, message, interrupt, pause, resume, compact, fork, revert or unrevert; the controller executes each request once and records it in `status.actions`. Pausing stops the running turn (keeping worktree and conversation), persists `paused` across worker restarts, frees the parallel slot, pauses stall and timeout clocks, and holds messages until resume; resuming requires a free slot like retry and delivers held messages once in order. The REST API and the UI write the same requests, each authorized per capability with Kubernetes RBAC. See [Job actions](features/job-actions.md).
- **Attach.** `spec.attach.jobId` binds a Job to a job that already exists on the worker.
- **Roles.** An Agent can be a `worker` (jobs) or an `orchestrator` (interactive sessions); see [Agent roles](features/agent-roles.md).
- **Model and Effort.** Configured via `spec.model` and `spec.effort`, overriding worker defaults.
- **Timeout and stop.** `spec.timeout` is sent to the worker as `max_runtime`. Stopping a Job signals the worker to terminate the underlying job.
- **Live Status Mirroring.** `Job.status.jobId` (the worker job id) and `Job.status.worker` reflect real-time job state, branch, commit, diff statistics, and todo items.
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
