# API Reference

This document specifies the HTTP wire protocols, REST endpoints, Server-Sent Events schemas, and error definitions for the kubeadp-agent server.

## Contents
- [Transport and conventions](#transport-and-conventions) · [Error model and taxonomy](#error-model-and-taxonomy) · [Endpoint index](#endpoint-index)
- [Job lifecycle endpoints](#job-lifecycle-endpoints) · [Worktree endpoints](#worktree-endpoints) · [Server introspection endpoints](#server-introspection-endpoints) · [Remote control endpoints](#remote-control-endpoints) · [Authentication and health endpoints](#authentication-and-health-endpoints) · [Server-sent events](#server-sent-events) · [Concurrency guarantees](#concurrency-guarantees)

## Transport and Conventions

- **Base URL**: Default in-cluster endpoint `http://kubeadp-agent-worker.default.svc:8002`.
- **Content types**: Standard endpoints accept and return `application/json`. Log and diff return `text/plain; charset=utf-8`. Export returns `application/octet-stream`. Events stream as `text/event-stream`.
- **Asynchronous model**: `POST /api/v1/jobs` starts an agent process in the background and returns immediately with `CommandOutput`. Subsequent monitoring is handled via polling (`/status`, `/wait`, `/log`) or SSE (`/events`).
- **Response envelope**: Standard JSON responses serialize `CommandOutput`:
  ```json
  {"stdout_lines": ["..."], "stderr_lines": ["..."], "exit_code": 0, "data": {}}
  ```

## Error Model and Taxonomy

Failed requests return JSON with HTTP status 400, 401, 403, 404, 409, 413, 415, 422, 429, 500, 501, or 503:
```json
{"error": "<human readable message>", "code": "<machine_readable_code>"}
```
`EngineError::Unsupported` (501) and `EngineError::UnknownEngine` (400) additionally include `"engine": "<id>"`. `ErrorKind` (`core/error.rs`) maps `Invalid` -> 400, `Forbidden` -> 403, `NotFound` -> 404, `Conflict` -> 409, `TooManyRequests` -> 429 (`provider_quota_denied`), `Internal` -> 500.

### Rejection Shape 

Every extractor rejection -- an invalid JSON body, a wrong content type, an
oversized body, or a malformed query/path parameter -- also answers the same
`{"error","code"}` JSON shape, keeping the status code axum chose:

| Status | Code | Cause |
| :--- | :--- | :--- |
| 400 | `invalid_body` | Body is not valid JSON or the request body was unreadable. |
| 400 | `invalid_query` | Query string fails to parse (bad percent-encoding, wrong types). |
| 400 | `invalid_path` | Path parameter fails to parse. |
| 413 | `too_large` | Request body exceeds the server's body limit. |
| 415 | `invalid_content_type` | Body is present without `application/json` content type. |
| 422 | `invalid_body` | Well-formed JSON whose fields do not match the handler. |

### Complete Error Code Reference

| Status | Code | Meaning |
| :--- | :--- | :--- |
| 400 | `discard_no_paths` | Discard request contained an empty paths list. |
| 400 | `discard_refused` | Named file is tracked, outside worktree, contains `..`, or is a directory. |
| 400 | `duration_negative` | Negative duration string provided for GC threshold. |
| 400 | `export_empty` | No changes found to export into patch or tar archive. |
| 400 | `export_too_large` | Uncompressed export exceeds 50 MiB without `allow_large = true`. |
| 400 | `export_uncommitted` | Worktree has uncommitted modifications and no commit message was supplied. |
| 400 | `git_ref_not_found` | Branch or ref specified by `--ref` does not exist in the repository. |
| 400 | `hindsight_query_empty` | `--hindsight-query` text is empty after trimming. |
| 400 | `hindsight_query_too_long` | `--hindsight-query` text exceeds 2,000 characters. |
| 400 | `hindsight_query_without_recall` | `--hindsight-query` is combined with `--hindsight off`. |
| 400 | `invalid_duration` | Malformed duration string syntax. |
| 400 | `invalid_pathspec` | Pathspec contains empty, absolute, or escaping `..` segments. |
| 400 | `invalid_query` | Query parameter contains malformed percent-encoding. |
| 400 | `invalid_body` | Request body is not valid JSON (or unreadable); also used for 422 well-formed-but-invalid fields. |
| 400 | `invalid_request` | Malformed JSON request body or unresolvable client payload. |
| 400 | `invalid_status` | Status filter value unrecognized by state machine. |
| 400 | `job_id_already_exists`| Generated or requested job ID collides with existing row. |
| 400 | `job_id_ambiguous` | Hexadecimal prefix matches multiple active or historical jobs. |
| 400 | `job_running` | Mutating operation refused because target job PID is active. |
| 400 | `must_be_provided_together` | `--from-env` and `--to` must be supplied simultaneously. |
| 400 | `not_a_git_checkout` | Project directory is not a working Git checkout. |
| 400 | `not_a_git_repository` | Project directory lacks a valid `.git` repository. |
| 400 | `parallel_limit` | Running jobs count reaches `max_parallel` limit. |
| 400 | `patch_apply_failed` | Git failed to apply `--from-patch` contents to clean worktree. |
| 400 | `patch_file_not_found` | Patch file path does not exist on disk. |
| 400 | `path_not_found` | Target path does not exist inside worktree. |
| 400 | `project_not_a_directory`| Project path exists but is not a directory. |
| 400 | `project_not_found` | Target project directory does not exist under workspace root. |
| 400 | `prompt_empty` | Prompt text contains only whitespace or is empty. |
| 400 | `prompt_file_not_found` | File referenced by `@<path>` does not exist. |
| 400 | `prompt_path_is_directory` | File referenced by `@<path>` is a directory. |
| 400 | `retry_already_completed` | Retry refused because job finished in `Done` state without follow-up prompt. |
| 400 | `retry_duplicate_attempt`| Retry collision: attempt counter was incremented concurrently. |
| 400 | `retry_no_conversation`| Job log contains no UUID conversation identifier to resume. |
| 400 | `retry_worktree_missing`| Worktree directory missing from disk; retry impossible. |
| 400 | `review_no_diff` | Target job worktree contains no diff to review. |
| 400 | `selection_matched_nothing` | Filter pathspecs matched no modified files. |
| 400 | `worktree_in_use` | Worktree path is currently checked out by another process. |
| 400 | `worktree_not_found` | Worktree directory does not exist. |
| 400 | `worktree_removal_failed`| Worktree deletion left non-bookkeeping files on disk. |
| 403 | `jobset_creator_required` | `jobset_id` supplied without valid jobset creator proof. |
| 403 | `jobset_route_forbidden` | Jobset-authenticated caller attempted a route outside job control. |
| 403 | `job_not_controlled` | Jobset-authenticated caller does not control the target job or jobset. |
| 403 | `remote_control_disabled` | Remote control daemon management is disabled on the server (`AGENT_RUN_REMOTE_CONTROL`). |
| 404 | `auth_not_in_progress` | No interactive OAuth process is currently parked. |
| 404 | `job_not_found` | Job ID or prefix does not match any database record. |
| 404 | `jobset_not_found` | Jobset ID has no registered members in this process. |
| 404 | `log_not_found` | No log file exists on disk for the specified job. |
| 404 | `not_found` | Unknown `/api/v1/*` path or missing run/session. |
| 404 | `session_not_found` | Named session does not exist on the orchestrator. |
| 409 | `auth_in_progress` | An interactive OAuth flow is already active on the server. |
| 409 | `not_attachable` | Session engine does not support WebSocket terminal attach. |
| 409 | `not_running` | `mode=rw` attach attempted while session is not running. |
| 409 | `session_defined_in_file` | `PUT`/`DELETE` attempted on a config-file-defined session. |
| 409 | `too_many_sessions` | Maximum of 256 API-applied sessions reached. |
| 409 | `writer_busy` | Another `rw` attachment is already active on the session. |
| 413 | `too_large` | Request body exceeds the server's body-size limit. |
| 415 | `invalid_content_type` | Body present without `application/json` content type. |
| 422 | `invalid_body` | Well-formed JSON with missing or invalid handler fields. |
| 429 | `provider_quota_denied` | Quota policy (`strict`) denied job start or retry. |
| 429 | `rate_limited` | Auth failures, quota refresh (`1/5s`), session apply (`60/min`), or message injection (`30/min`) exceeded threshold (with `Retry-After`). |
| 429 | `too_many_attachments` | Maximum of 4 concurrent WebSocket attachments per session reached. |
| 500 | `internal` | Unclassified I/O, database, or process failure. |
| 500 | `remote_control_failed` | Remote control daemon execution failed or timed out. |
| 501 | `unsupported` | Engine does not support the requested run-control endpoint (includes `"engine"`). |
| 503 | `not_ready` | `/readyz` reports the server cannot serve (`{"error","code":"not_ready"}`). |
| 503 | `too_many_streams` | Active SSE connections have reached the 64-stream capacity limit. |
| 401 | `unauthorized` | Bearer token or jobset credential missing or invalid. |

## Endpoint Index

| Method | Path | Purpose |
| :--- | :--- | :--- |
| `POST` | `/api/v1/jobs` | Launch a new background agent job. |
| `GET` | `/api/v1/jobs` | List historical and running jobs with optional filters (`project`, `status`, `engine`). |
| `POST` | `/api/v1/jobs/wait` | Block until one or all jobs reach a terminal state. |
| `POST` | `/api/v1/jobs/repair` | Repair all dangling job worktrees. |
| `GET` | `/api/v1/jobs/{job_id}` | Retrieve status and metadata for a job. |
| `DELETE` | `/api/v1/jobs/{job_id}/clean` | Remove worktree, branch, and metadata row. |
| `POST` | `/api/v1/jobs/{job_id}/kill` | Terminate running job process group. |
| `POST` | `/api/v1/jobs/{job_id}/retry` | Resume or retry execution in existing worktree. |
| `POST` | `/api/v1/jobs/{job_id}/repair` | Repair a single job's orphaned worktree. |
| `POST` | `/api/v1/jobs/{job_id}/commit` | Commit worktree changes. |
| `POST` | `/api/v1/jobs/{job_id}/discard` | Delete named untracked files from worktree. |
| `GET` | `/api/v1/jobs/{job_id}/export` | Export committed changes as patch or tar stream. |
| `POST` | `/api/v1/jobs/{job_id}/review` | Spawn review agent over job worktree diff. |
| `GET` | `/api/v1/jobs/{job_id}/log` | Read raw captured stdout/stderr log bytes. |
| `GET` | `/api/v1/jobs/{job_id}/diff` | Retrieve unified diff or diffstat. |
| `GET` | `/api/v1/jobs/{job_id}/files` | List files and directories in worktree. |
| `GET` | `/api/v1/jobs/{job_id}/cat` | Stream text file content from worktree. |
| `GET` | `/api/v1/jobs/{job_id}/result` | Fetch structured result response text. |
| `GET` | `/api/v1/jobs/{job_id}/events` | Stream real-time Server-Sent Events. |
| `POST` | `/api/v1/jobs/{job_id}/interrupt` | Interrupt running job. |
| `POST` | `/api/v1/jobs/{job_id}/pause` | Pause or resume job. |
| `POST` | `/api/v1/jobs/{job_id}/message` | Queue/deliver a message to a running job. |
| `POST` | `/api/v1/jobs/{job_id}/compact` | Compact job context. |
| `POST` | `/api/v1/jobs/{job_id}/fork` | Fork job worktree into a new run. |
| `POST` | `/api/v1/jobs/{job_id}/revert` | Revert or unrevert job worktree to checkpoint. |
| `GET` | `/api/v1/jobs/{job_id}/todo` | Get structured todo list for a job. |
| `GET` | `/api/v1/jobs/{job_id}/permissions` | Get permissions list for a job. |
| `GET` | `/api/v1/capabilities` | Return per-engine capability tables and server `features` list. |
| `POST` | `/api/v1/runs/{run_id}/interrupt` | Interrupt a run in `RunRegistry`. |
| `POST` | `/api/v1/runs/{run_id}/pause` | Pause or resume a run in `RunRegistry`. |
| `POST` | `/api/v1/runs/{run_id}/compact` | Compact a run in `RunRegistry`. |
| `POST` | `/api/v1/runs/{run_id}/fork` | Fork a run in `RunRegistry`. |
| `POST` | `/api/v1/runs/{run_id}/revert` | Revert or unrevert a run in `RunRegistry`. |
| `GET` | `/api/v1/runs/{run_id}/todo` | Get structured todo list for a run. |
| `GET` | `/api/v1/runs/{run_id}/permissions` | Get permissions list for a run. |
| `GET` | `/api/v1/sessions` | List supervised orchestrator sessions (orchestrator only). |
| `GET` | `/api/v1/sessions/{name}` | Get status and metadata for a session (orchestrator only). |
| `PUT` | `/api/v1/sessions/{name}` | Create or update a dynamic session (orchestrator only). |
| `DELETE` | `/api/v1/sessions/{name}` | Delete a dynamic session (orchestrator only). |
| `POST` | `/api/v1/sessions/{name}/start` | Start or resume a session (orchestrator only). |
| `POST` | `/api/v1/sessions/{name}/stop` | Stop/pause a session (orchestrator only). |
| `POST` | `/api/v1/sessions/{name}/restart` | Stop and respawn a session (orchestrator only). |
| `GET` | `/api/v1/sessions/{name}/log` | Read redacted session ring-buffer tail (orchestrator only). |
| `POST` | `/api/v1/sessions/{name}/message` | Inject a sanitized message into a session (orchestrator only). |
| `GET` | `/api/v1/sessions/{name}/attach` | WebSocket terminal attach to a session (orchestrator only). |
| `GET` | `/api/v1/projects` | List available workspace repository projects. |
| `GET` | `/api/v1/projects/{name}/branches` | List local and origin branches of a workspace project repository. |
| `POST` | `/api/v1/gc` | Garbage collect terminal jobs. |
| `POST` | `/api/v1/init` | Verify/initialize state and extract secret files. |
| `GET` | `/api/v1/auth/status` | Query whether the engine's stored credentials are valid. |
| `GET` | `/api/v1/info` | Snapshot server capability, config, and disk health. |
| `GET` | `/api/v1/models` | List supported agent model aliases. |
| `GET` | `/api/v1/quota` | Read cached quota snapshots and policy decision (no provider calls). |
| `POST` | `/api/v1/quota/refresh` | Refresh provider quota snapshots (rate-limited 1/5s per account). |
| `GET` | `/api/v1/quota/decisions` | Return the last 100 quota admission decisions. |
| `POST` | `/api/v1/remote-control/enable` | Enable and start the engine remote-control daemon. |
| `POST` | `/api/v1/remote-control/disable` | Stop the engine remote-control daemon. |
| `GET` | `/api/v1/remote-control/status` | Query status of the engine remote-control daemon. |
| `POST` | `/api/v1/auth` | Start the engine's native login flow (`{"provider":"<id>","method":"<label>"}` for `opencode`). |
| `POST` | `/api/v1/auth/code` | Submit a login/verification code to complete the flow. |
| `POST` | `/api/v1/auth/cancel` | Abort the parked auth process and free the lock. |
| `GET` | `/healthz` | Unauthenticated liveness probe. |
| `GET` | `/readyz` | Unauthenticated readiness probe: `{"status": "ready"}` when the server can serve, else `503` `not_ready`. |
| `GET` | `/metrics` | Prometheus text metrics. When a bearer token is configured it sits behind the same auth as `/api/v1`. |

---

## Job Lifecycle Endpoints

### `POST /api/v1/jobs`
Request fields (JSON): `project` (string, required), `prompt` (string, required), `git_ref` (string), `model` (string), `effort` (string), `sandbox` (bool), `add_dirs` (string[]), `print_timeout` (string), `hindsight` (`"on"`\|`"off"`), `hindsight_bank` (string), `hindsight_query` (string), `proxy` (string), `from_worktree` (string), `from_patch_content` (string), `plan` (bool), `max_runtime` (string), `jobset_id` (string), `engine` (string).
Success: 200 OK with `CommandOutput.data` carrying `job_id`, `project`, `branch`, `worktree`, `status`, `pid`.
Errors: 400 `parallel_limit`, `prompt_empty`, `project_not_found`, `patch_apply_failed`.

### `GET /api/v1/jobs`
Query parameters: `project` (string), `status` (string, repeatable or comma-separated), `engine` (string).
Success: 200 OK with `CommandOutput.data.jobs` array.
Errors: 400 `invalid_status`, `invalid_query`.

### `POST /api/v1/jobs/wait`
Request fields (JSON): `job_ids` (string[], required), `any` (bool), `all` (bool), `timeout` (string).
Success: 200 OK with `CommandOutput.data` mapping job IDs to final statuses (`exit_code`: 0 = all Done, 2 = terminal not Done, 3 = timeout).

### `GET /api/v1/jobs/{job_id}`
Path: `{job_id}` (exact ID or unique prefix).
Success: 200 OK with `CommandOutput.data` (`job_id`, `status`, `elapsed_seconds`, `worktree`, optional activity fields).
Errors: 404 `job_not_found`, 400 `job_id_ambiguous`.

### `DELETE /api/v1/jobs/{job_id}/clean`
Query parameters: `force` (bool), `purge_log` (bool).
Success: 200 OK with `CommandOutput.data.job_id`.
Errors: 400 `job_running`, `worktree_removal_failed`, 404 `job_not_found`.

### `POST /api/v1/jobs/{job_id}/kill`
Success: 200 OK with `CommandOutput.data.job_id`.
Errors: 404 `job_not_found`.

### `POST /api/v1/jobs/{job_id}/retry`
Request fields (JSON): `hindsight` (`"on"`\|`"off"`), `prompt` (string).
Success: 200 OK with `CommandOutput.data` (`job_id`, `retry_count`, `pid`, `status`).
Errors: 400 `job_running`, `retry_already_completed`, `retry_no_conversation`, `retry_worktree_missing`.

### `GET /api/v1/jobs/{job_id}/result`
Success: 200 OK with `CommandOutput.data` (`job_id`, `status`, `response`).
Errors: 404 `job_not_found`.

---

## Worktree Endpoints

### `POST /api/v1/jobs/{job_id}/commit`
Request fields (JSON): `message` (string), `only` (string[]), `exclude` (string[]).
Success: 200 OK with `CommandOutput.data` (`commit_sha`, `files_committed`).
Errors: 400 `job_running`, `invalid_pathspec`, `selection_matched_nothing`.

### `POST /api/v1/jobs/{job_id}/discard`
Request fields (JSON): `paths` (string[], required).
Success: 200 OK with `CommandOutput.data.discarded` string array.
Errors: 400 `discard_no_paths`, `discard_refused`, `job_running`.

### `GET /api/v1/jobs/{job_id}/export`
Query parameters: `format` (`"patch"`\|`"tar"`), `message` (string), `only` (repeatable), `exclude` (repeatable), `allow_large` (bool).
Success: 200 OK with `application/octet-stream` body and summary headers (`X-Agent-Run-Export-Commits`, `X-Agent-Run-Export-Files`, `X-Agent-Run-Export-Insertions`, `X-Agent-Run-Export-Deletions`, `X-Agent-Run-Export-Deleted`, `X-Agent-Run-Export-Committed-Files`, `X-Agent-Run-Export-Project`).
Errors: 400 `export_empty`, `export_too_large`, `export_uncommitted`, `job_running`.

### `POST /api/v1/jobs/{job_id}/review`
Request fields (JSON): `reviewer_model` (string).
Success: 200 OK with `CommandOutput.data` (`review_job_id`, `target_job_id`, `status`).
Errors: 400 `worktree_not_found`, `review_no_diff`.

### `GET /api/v1/jobs/{job_id}/log`
Query parameters: `offset` (integer, default 0), `limit` (bytes; default none, at most 4 MiB; the read is cut at a full line).
Success: 200 OK with `text/plain; charset=utf-8` body, `Agent-Run-Log-Offset` (offset of the next read) and `Agent-Run-Log-Has-More` (`true`/`false`) headers. `format=json&plane=data` returns a JSON `{entries, offset, has_more, unknown_lines}` object.
Errors: 404 `log_not_found`, `job_not_found`.

### `GET /api/v1/jobs/{job_id}/diff`
Query parameters: `base` (bool), `stat` (bool), `only` (repeatable), `exclude` (repeatable).
Success: 200 OK. If `stat=true`, returns JSON `CommandOutput`. Otherwise returns `text/plain; charset=utf-8` patch with optional `Agent-Run-Diff-Note` header.
Errors: 400 `invalid_pathspec`, 404 `job_not_found`.

### `GET /api/v1/jobs/{job_id}/files`
Query parameters: `path` (string), `depth` (integer, 1..=4).
Success: 200 OK with JSON array of `{path, is_dir, size}`.
Errors: 400 `path_not_found`, `worktree_not_found`.

### `GET /api/v1/jobs/{job_id}/cat`
Query parameters: `path` (string, required), `lines` (string `A:B`), `max_bytes` (integer).
Success: 200 OK with `CommandOutput.stdout_lines` containing requested file lines.
Errors: 400 `path_not_found`, `worktree_not_found`.

---

## Server Introspection Endpoints

- `GET /api/v1/projects`: Returns list of available Git repos with checkout branch, head commit, and job count.
- `GET /api/v1/info`: Returns server version, roots, memory status, disk space, and toolchain versions, plus an `instructions` section reporting the global-instructions state (`loaded`/`not_configured`/`missing`/`unreadable`), the resolved global path, `size_bytes` when loaded and `reason` when unreadable — never the file contents.
- `GET /api/v1/models`: Returns list of models supported by the configured engine. Dispatches through the target engine's native facility (`antigravity models`, `opencode models`, or claude's environment-only catalog), resolved from `default_engine`/request engine.
- `GET /api/v1/quota`: Read-only cached quota snapshots and current policy decision (`{"buckets":[],"fetched_at":null,"pacing":[],"snapshots":[...],"decision":{...}}`). Never calls a provider.
- `POST /api/v1/quota/refresh`: Optional JSON body `{"engine":"...","account_key":"..."}`. Refreshes provider quota snapshots (rate-limited to 1 request per 5 seconds per `(engine, account_key)`). Returns `{"snapshots":[...]}`.
- `GET /api/v1/quota/decisions`: Returns `{"decisions":[...]}` with the last 100 quota admission decisions.
- `GET /api/v1/capabilities`: Returns `{"capabilities":[...],"features":[...]}` (`features` always includes `"quota.v2"`, and `"sessions.apply"`, `"session.attach"` on orchestrators).
- `POST /api/v1/gc`: Request fields: `older_than`, `project`, `max_jobs`, `dry_run`, `purge_logs`. Deletes expired jobs.

---

## Remote Control Endpoints

- `POST /api/v1/remote-control/enable`: Enables and starts the configured engine's remote-control daemon. For `antigravity` this is the `agy remote-control` background daemon registered under a static name matching the server hostname; for `claude`/`opencode` the engine spawns its own daemon (`claude remote-control`, `opencode serve`) tracked by a pid file under the state root. Dispatches through the target engine (`supports_remote_control` must be true, else `501`). Idempotent if already active. Returns 200 with `CommandOutput.data` carrying `active` (true), `pid` (integer), `instance_name` (string), `message` (string). Errors: 403 `remote_control_disabled` (antigravity, when `AGENT_RUN_REMOTE_CONTROL` is unset or false), 501 `unsupported` (engine without the surface), 500 `remote_control_failed`.
- `POST /api/v1/remote-control/disable`: Stops the configured engine's remote-control daemon. Idempotent if already inactive. Returns 200 with `CommandOutput.data` carrying `active` (false), optional `instance_name` (string), `message` (string). Errors: 500 `remote_control_failed`.
- `GET /api/v1/remote-control/status`: Queries the status of the configured engine's remote-control daemon. Returns 200 with `CommandOutput.data` carrying `active` (bool), optional `pid` (integer), optional `instance_name` (string, omitted when not assigned yet), `message` (string). Errors: 500 `remote_control_failed`.

---

## Authentication and Health Endpoints

- **Bearer security**: Every `/api/v1/*` route lives in one authenticated sub-router. Servers refuse to start without a bearer token (`KUBEADP_API_TOKEN_FILE` / `AGENT_ORCHESTRATE_TOKEN_FILE`) unless `KUBEADP_API_ALLOW_UNAUTHENTICATED` is enabled. When a token is configured, every `/api/v1` route -- read and write alike -- requires `Authorization: Bearer <token>` (or jobset identity headers `X-Jobset-Id`, `X-Jobset-Secret`, `X-Agent-Id`, `X-Agent-Proof` on allowed job-control routes) and answers `401 {"error":"unauthorized","code":"unauthorized"}` otherwise; comparison is constant-time and repeated failures are throttled per peer to `429 rate_limited` with `Retry-After`. The `/healthz` and `/readyz` probes are never gated.
- `GET /api/v1/auth/status`: Returns `{"authenticated": bool, "engine": "<id>"}` without spawning an agent. The engine resolved is the default for job runs unless one is configured. Answered by the engine: `antigravity` checks the stored credentials in the home, `opencode` runs `opencode auth list`, `claude` runs `claude auth status` (0 = logged in).
- `POST /api/v1/auth`: Starts the engine's native login flow. Returns 200 with `{"authenticated": true, "engine": "<id>"}` when the engine is already authenticated (no-op), or `{"authenticated": false, "engine": "<id>", "oauth_url": "...", "code": "..."}` plus `stdout_lines` carrying the engine's prompt. `antigravity` runs the OAuth device flow manager; `opencode` requires `{"provider": "<id>", "method": "<label>"}` in the body and runs `opencode auth login -p <provider> -m <method>` (the flow is a self-completing browser/device-code flow); `claude` runs `claude auth login` on a PTY (the browser flow prints a login URL and, where the browser shows a code instead of redirecting, a "Paste code here if prompted" prompt — the pasted code is handed to the child's PTY). Returns 409 `auth_in_progress` if a flow is already parked. An engine without auth support answers `501 {"error":"...","code":"unsupported","engine":"<id>"}`.
- `POST /api/v1/auth/code`: Body `{"code": "..."}`. `antigravity` relays the authorization code to the parked process and returns `{"authenticated": true, "engine": "<id>"}`. `claude` hands the code to the parked `claude auth login` PTY and waits for the child to exit ("Login successful"). `opencode`'s flow is self-completing (nothing to paste); the call reports that and must not be used to cancel. Returns 404 `auth_not_in_progress` if no flow is parked.
- `POST /api/v1/auth/cancel`: Aborts the parked auth child process. Returns 200 `{cancelled: true, engine: "<id>"}`. Returns 404 `auth_not_in_progress` if no flow is active.
- `POST /api/v1/init`: Sets up directories and writes `--from-env` to `--to`.
- `GET /healthz`: Unauthenticated liveness probe. Returns `{"status": "ok"}`.
- `GET /readyz`: Unauthenticated readiness probe. Returns `{"status": "ready"}` when the server is ready to serve (the workspace/state directory is usable). Returns `503` with `{"error":"not ready","code":"not_ready"}` otherwise.
- `GET /metrics`: Prometheus text format (`agent_process_uptime_seconds`, `agent_state{status="..."}` gauges of jobs by status / sessions by state, and `agent_requests_total{class="..."}` request counters by status class). When a bearer token is configured `/metrics` requires it, exactly like `/api/v1`.
- **Server-side paths never leak**: the `job_not_found` / `session_not_found` bodies carry only `{"error":"job not found","code":"job_not_found"}` / `{"error":"no session named '...'","code":"session_not_found"}`; the server-side `state.sqlite` path is logged server-side and never sent to the client.

---

## Server-Sent Events

`GET /api/v1/jobs/{job_id}/events` streams job progress as `text/event-stream`. Optional query `?offset=<n>` resumes log streaming from byte offset `n`.

Wire event types:
- `event: status`: Initial connection frame and any subsequent status change.
  ```text
  event: status
  data: {"status":"running","elapsed_seconds":12}
  ```
- `event: log`: Emitted every 500ms when new log bytes arrive (capped at 64 KiB per frame).
  ```text
  event: log
  data: {"offset":1048,"text":"Compiling kubeadp-cli v0.1.0\n"}
  ```
- `event: end`: Emitted once upon reaching a terminal state; connection closes immediately after.
  ```text
  event: end
  data: {"status":"done"}
  ```
- `: keepalive`: SSE comment sent every 15 seconds to prevent intermediate proxy timeouts.

Capacity limit: Server allows at most 64 concurrent streams. Excess requests receive 503 `too_many_streams`.

## Concurrency Guarantees

- State updates use atomic SQLite single-row conditional UPDATEs guarded by `retry_count` and state checks.
- Exactly one interactive OAuth flow can be in-progress simultaneously across the entire server (enforced by `AuthManager`).
- Job launches serialize `max_parallel` checks against active PID table rows.

## State-Loss Hardening Additions

- `GET /api/v1/info`: includes `boot_id`.
- `GET /api/v1/capabilities`: includes `boot_id`.
- Job objects (`data.job`, `list`, `result`): include `live: { pid_alive, pid_start_time_match, last_activity_at }` for non-terminal jobs, or `live: null` for terminal jobs.
