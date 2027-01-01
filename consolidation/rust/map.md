# Rust & Docker Module Map (`src/kubeadp-agent`, `docker/`)

Base commit: `a220c3d211533eed55eeb2a7e43768ad1ed9b5e9` (`job/int-98`).
Note: `src/vk` does not exist in this repository. Only `src/kubeadp-agent/` and `docker/kubeadp-agent/` exist.

Totals (see `lines.txt`, approximate brace-balanced `#[cfg(test)]` split):
- 285 tracked files (`files.txt`)
- 101,596 production lines
- 106,062 test lines (inline `#[cfg(test)]` + 29,632 lines under `tests/`)
- 3,660 generated lines (`Cargo.lock`)
- 6,176 doc/config lines (`SPEC.md`, `DOCS.md`, `README.md`, `SPEC-CLI.md`, `docs/`, `Cargo.toml`)

## 1. Entrypoints & Top-Level Modules

| Module | Prod | Tests | Purpose | Callers | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `src/bin/kubeadp-agent.rs` | 300 | 49 | Binary dispatcher for `run`, `worker`, `orchestrator`, `sandbox-exec`, `sandbox-probe`, `relay-inner`, `relay-connect`, `mcp-a2a`, `a2a-hook`, `repo-sync`, `version`, and `KUBEADP_ROLE` fallback. | Container entrypoint, sandbox/MCP/hook subprocesses | Daemon CLI dispatch | Reads `KUBEADP_ROLE`, `KUBEADP_HOSTS`, CLI args |
| `src/bin/kubeadp-cli.rs` | 17 | 0 | Thin entrypoint invoking `kubeadp_agent::cli::run`. | Users, scripts, `kubeadp-agent` image | Remote CLI binary | None |
| `src/lib.rs` | 63 | 0 | Library root exporting feature-gated modules (`cli`, `core`, `daemon`, `engine`, `liveness`, `logging`, `mcp_a2a`, `orchestrate`, `sandbox`, `server`, `state`, `worker`). | Both binaries, `tests/` | Crate module graph | None |
| `src/daemon.rs` | 634 | 179 | Unified `kubeadp-agent run` host coordinating jobs, sessions, A2A, storage usage, quota, and graceful shutdown on one listen socket and one SQLite store. | `bin/kubeadp-agent.rs` | Hosted-role lifecycle (`jobs`, `sessions`, both) | Reads `KUBEADP_HOSTS`, config; starts loops writing `state.sqlite` |
| `src/config_file.rs` | 684 | 593 | Loads TOML config file and maps sections/keys into environment variables for `core::config` and `orchestrate::config`. | `bin/kubeadp-agent.rs`, `daemon.rs`, `worker/entry.rs`, `orchestrate/entry.rs` | TOML-to-env config mapping | Reads config TOML file; sets process env |
| `src/logging.rs` | 734 | 275 | Structured JSON stderr logging (`tracing_subscriber`), secret masking regexes, UTF-8 truncation, panic hook, and rate-limited failure episodes. | All daemon subcommands | Structured logging & redaction | Reads `KUBEADP_LOG_LEVEL`, `RUST_LOG`; writes stderr |
| `src/liveness.rs` | 186 | 134 | Standalone `/healthz`/`/readyz` listener for non-HTTP daemon modes (e.g. `repo-sync`). | `daemon.rs`, `core/reposync.rs` | Liveness probe HTTP | None |

## 2. `src/state/` — Unified SQLite State Store (2,641p / 427t)

| Module | Prod | Tests | Purpose | Callers | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `state/mod.rs` | 191 | 0 | Opens `<state_root>/state.sqlite` with WAL, 5s busy timeout, `synchronous=NORMAL`, and runs migrations. | `core`, `server`, `orchestrate`, `worker`, `daemon` | Database connection & pool | Creates/opens `state.sqlite` |
| `state/migrations.rs` | 834 | 315 | Additive numbered schema migrations 1..18 tracked via `PRAGMA user_version` (refuses newer DB versions). | `state/mod.rs`, `core/migrations.rs` shim | SQLite schema evolution | Migrates all tables in `state.sqlite` |
| `state/jobs.rs` | 610 | 0 | CRUD and queries for the `jobs` table (`JobMetadata`, idempotency key, continuation count, compact-before-retry). | `core/job.rs`, `core/commands/*`, `server/mod.rs` | Job persistence | Reads/writes `jobs` table |
| `state/sessions.rs` | 482 | 90 | CRUD for `supervisor_state`, `session_state`, and `applied_sessions`. | `orchestrate/state.rs`, `server/sessions.rs` | Session persistence | Reads/writes `supervisor_state`, `session_state`, `applied_sessions` |
| `state/runs.rs` | 524 | 22 | `RunRegistry` union view over `jobs`/`session_state` joined with `run_meta` (pause, compaction, fork). | `server/runs.rs`, `engine/emulate.rs` | Run metadata & control state | Reads/writes `run_meta` |

## 3. `src/core/` — Job Model, Git, Hindsight, Quota, A2A, Commands (48,801p / 40,688t)

| Module | Prod | Tests | Purpose | Callers | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `core/mod.rs` | 88 | 4 | Module exports plus `normalize_engine` (`agy`->`antigravity`, `claude`->`claude-code`) and `engine_display_name`. | Whole crate | Engine ID normalization | None |
| `core/job.rs` | 2,728 | 3,514 | `JobStatus`, `JobMetadata`, log-plane classification (`classify_log_line`), status/quota signal scanning, PID identity check, `compute_status`. | `core/commands/*`, `core/runner.rs`, `server/mod.rs`, `engine/*` | Job state & status classification | Reads job logs, `/proc`; reads/writes `jobs` via `state/jobs.rs` |
| `core/job_data.rs` | 232 | 133 | Shared read-only inspection helpers for job metadata/log/result payloads. | `core/commands/*`, `server/mod.rs` | Job data projection | Reads job logs & worktrees |
| `core/runner.rs` | 1,986 | 2,763 | Job launcher (`build_command`, `launch_background_job`, `setsid`, launch timeout confirmation) and monitor thread (`run_internal_runner`, retry/continuation, max_runtime, auto-retain). | `core/commands/{start,retry}.rs`, `worker/recovery.rs` | Job process lifecycle | Spawns child processes; writes logs & `jobs` |
| `core/config.rs` | 1,728 | 835 | Worker/job `Config` struct loaded from env vars (`AGENT_RUN_*`, `KUBEADP_*`), defaults, validation, path helpers. | Whole crate | Worker/job configuration | Reads env vars |
| `core/args.rs` | 755 | 0 | Clap argument structs for worker/job commands (`StartArgs`, `RetryArgs`, `GcArgs`, etc.). | `cli/kubeadp_cli.rs`, `core/commands/*`, `server/mod.rs` | Job CLI options | None |
| `core/git.rs` | 2,642 | 2,684 | Worktree create/remove/reset, diff, status, commit, discard, export, archive, patch materialization, checkpoint refs, branch queries. | `core/commands/*`, `engine/emulate/*`, `core/repos.rs` | Git worktree operations | Reads/writes Git repos & worktrees |
| `core/repos.rs` | 742 | 756 | Project repository discovery, bare/empty repo init, URL/host credential helpers. | `core/commands/projects.rs`, `core/workspace_layout.rs`, `core/reposync.rs` | Project repository model | Reads/writes `<workspace>/projects/` |
| `core/reposync.rs` | 1,733 | 717 | `kubeadp-agent repo-sync` subcommand cloning and periodically syncing project Git repos from TOML config. | `bin/kubeadp-agent.rs` | Git repo sync daemon | Reads `repo-sync.toml`; clones/fetches repos |
| `core/workspace_layout.rs` | 189 | 155 | Ensures `<workspaceDir>/projects/` layout, creates empty project repos, migrates legacy checkouts to symlinks. | `daemon.rs`, `worker/entry.rs`, `orchestrate/entry.rs` | Workspace directory layout | Moves/symlinks dirs under `<workspaceDir>` |
| `core/contexts.rs` | 448 | 207 | Materializes job/session `contexts` (text, file, Git, URL) into worktree first commit or prompt notes. | `core/commands/start.rs`, `orchestrate/session.rs` | Run contexts | Fetches Git/URL; writes worktree files |
| `core/instructions.rs` | 862 | 802 | Reads global/project instruction files, computes `/api/v1/info` `instructions` status, materializes engine witness files. | `core/runner.rs`, `core/commands/info.rs`, `orchestrate/session.rs` | Instruction files | Reads `/etc/kubeadp-agent/instructions`; writes witness files |
| `core/auth.rs` | 955 | 1,308 | Engine interactive login manager (`AuthManager`, `AuthStart`, code/cancel/methods/credentials) delegating per engine. | `server/mod.rs` | Engine auth flows | Reads/writes engine credential files |
| `core/access_token.rs` | 308 | 266 | Stores short-lived per-run Kubernetes API token + `ca.crt` + `kubeconfig` on private tmpfs dir (`0700`/`0600`). | `server/mod.rs`, `server/sessions.rs`, `core/runner.rs` | Per-run K8s access token | Writes/deletes tmpfs token dirs |
| `core/run_creds.rs` | 837 | 185 | Manages per-run injected credentials (`PUT/DELETE /jobs/{id}/credentials`, `/sessions/{name}/credentials`) on private tmpfs dirs. | `server/mod.rs`, `server/sessions.rs` | Per-run credentials | Writes/deletes tmpfs cred dirs |
| `core/run_home.rs` | 374 | 205 | Builds per-job private `HOME` and `/tmp` directory layout inside sandbox. | `core/runner.rs`, `orchestrate/session.rs` | Per-run HOME isolation | Creates/cleans per-run home dirs |
| `core/run_settings.rs` | 480 | 107 | Shared per-run settings (skills, MCP servers, grants, compaction, engine terms) merged for jobs/sessions. | `core/commands/start.rs`, `server/sessions.rs` | Run settings payload | None |
| `core/activity.rs` | 699 | 658 | Tracks process tree liveness (`live`), `child_count`, `busy_child` (excluding `sandbox-exec`/MCP), and last activity timestamps. | `core/commands/{status,info,list}.rs` | Job liveness evidence | Reads `/proc` |
| `core/reaper.rs` | 503 | 550 | Targeted PID-1 zombie reaper thread (`track_child`/`untrack_child`) + `PR_SET_CHILD_SUBREAPER`. | `daemon.rs`, `worker/entry.rs`, `core/runner.rs` | Child process reaping | Calls `waitpid` |
| `core/max_runtime.rs` | 336 | 240 | Enforces hard wall-clock `max_runtime` deadline on running jobs across restarts. | `daemon.rs`, `worker/entry.rs` | Max runtime backstop | Reads `jobs`; kills expired PIDs |
| `core/storage_usage.rs` | 111 | 42 | Measures workspace/state disk usage for `/api/v1/info` and `StorageBounded` reporting. | `daemon.rs`, `core/commands/info.rs` | Storage accounting | Walks workspace/state dirs |
| `core/backoff.rs` | 57 | 27 | Small exponential backoff helper. | `core`, `orchestrate` | Retry backoff | None |
| `core/compacting.rs` | 110 | 39 | Shared compaction request/config resolution helpers (`compact_before_retry`). | `core/commands/retry.rs`, `engine/*` | Compaction policy | Reads/writes `jobs.compact_before_retry` |
| `core/antigravity_home.rs` | 447 | 269 | Prepares Antigravity home dir, settings, terms acceptance, and witness paths. | `worker/antigravity_home.rs`, `engine/antigravity.rs` | Antigravity home layout | Reads/writes `~/.antigravity` or sandbox home |
| `core/antigravity_conversations.rs` | 386 | 518 | Recovers Antigravity `conversation_id` by matching `[agent-run ref <id>#<n>]` in SQLite/JSON DBs. | `core/runner.rs`, `engine/antigravity.rs` | Antigravity conversation ID | Reads Antigravity conversation DBs |
| `core/antigravity_cleanup.rs` | 256 | 168 | Cleans stale Antigravity conversation DBs/dirs during GC. | `core/commands/gc.rs` | Antigravity GC | Deletes Antigravity artifacts |
| `core/hindsight.rs` | 780 | 489 | Blocking `ureq` client for Hindsight memory API (`recall`, `retain`, URL encoding, bank rules). | `core/commands/{start,retry}.rs`, `core/runner.rs`, `core/hindsight_queue.rs` | Hindsight HTTP client | HTTP to Hindsight server |
| `core/hindsight_queue.rs` | 916 | 582 | Durable/background retry queue for failed Hindsight retains + health/status reporting (`hindsight_memory`). | `daemon.rs`, `worker/entry.rs`, `core/commands/info.rs` | Hindsight retry queue | In-memory/queued retain items |
| `core/hindsight_session.rs` | 454 | 250 | Session-turn Hindsight save logic (records user turn text, saves user+assistant at turn end, never recalls). | `orchestrate/hindsight.rs`, `core/a2a/hindsight_hook.rs` | Session turn memory sync | Sends retain calls via `hindsight.rs` |
| `core/hindsight_mock.rs` | 197 | 0 | `#[cfg(test)]` mock HTTP server for Hindsight unit tests. | `#[cfg(test)]` only | Test fixture | Binds ephemeral localhost port |
| `core/proxy.rs` | 329 | 249 | HTTP proxy URL parsing, validation, and credential redaction. | `core/job.rs`, `core/runner.rs`, `core/config.rs` | Proxy URL handling | None |
| `core/redact.rs` | 225 | 109 | Redacts secrets/URL credentials in structured job/API outputs. | `core/job.rs`, `core/a2a/*`, `mcp_a2a/mod.rs` | Output secret redaction | None |
| `core/crypto.rs` | 67 | 99 | `ring`-backed SHA-256, HMAC-SHA256, and constant-time comparison. | `server/auth.rs`, `core/a2a/*` | Crypto primitives | None |
| `core/error.rs` | 94 | 79 | Typed `CoreError` codes and HTTP status mapping. | `core/commands/*`, `server/mod.rs` | Error taxonomy | None |
| `core/output.rs` | 73 | 84 | Uniform `CommandOutput` envelope shared by CLI and HTTP server. | `core/commands/*`, `cli/kubeadp_cli.rs`, `server/mod.rs` | Command output envelope | None |
| `core/program.rs` | 133 | 156 | Resolves and validates configured engine binary paths. | `core/runner.rs`, `engine/*` | Executable validation | Stats binary path |
| `core/pty.rs` | 41 | 0 | Small low-level PTY helper shared across modules. | `orchestrate/pty.rs`, `engine/claude_code/session_pty.rs` | PTY utility | Allocates PTY fds |
| `core/spawn.rs` | 125 | 86 | Helper wrappers for detached process spawning and `setsid`. | `core/runner.rs`, `engine/*` | Process spawn | Spawns OS processes |
| `core/a2a_live.rs` | 469 | 270 | Live A2A state/registry helpers bridging running jobs/sessions and delivery. | `worker/a2a.rs`, `orchestrate/a2a.rs` | Live A2A peer view | Reads `jobs`/`session_state` |
| `core/migrations.rs` | 4 | 0 | Backwards-compat shim (`pub use crate::state::migrations::*`). | Doc comments only | Shim (duplicate path) | None |
| `core/server.rs` | 3 | 0 | Backwards-compat shim (`pub use crate::server::*`). | `orchestrate/*`, `worker/*` | Shim (duplicate path) | None |

### `core/commands/` — Job Command Implementations (26 files, ~10,368p / 11,452t)

| Module(s) | Prod | Tests | Purpose | Concept Owned |
|---|---:|---:|---|---|
| `mod.rs` | 25 | 0 | Module declarations. | Command index |
| `start.rs` | 1,146 | 2,258 | Start a job: validate options, idempotency key, quota check, contexts, worktree, Hindsight recall, spawn runner. | Job creation |
| `retry.rs` | 1,099 | 2,029 | Retry/resume a job with optional compact-before-retry and prompt recall. | Job retry |
| `gc.rs` | 1,192 | 1,538 | Reclaim finished jobs, worktrees, logs, and Antigravity conversation dirs by age/retention. | Job garbage collection |
| `info.rs` | 823 | 182 | Build `/api/v1/info` payload (boot_id, capacity, disk, toolchains, engine auth/capabilities, models, quota, projects, instructions, hindsight_memory, sandbox error). | Daemon status report |
| `export.rs` | 643 | 473 | Export job diff/log/metadata bundle. | Job export |
| `kill.rs` | 555 | 887 | PID-identity-verified signal escalation (TERM->KILL) to kill a job process group. | Job kill |
| `files.rs` | 517 | 449 | List and read (`cat`) files inside a job worktree with path-traversal protection. | Worktree file read |
| `quota.rs` | 419 | 518 | Format/refresh provider quota snapshot and recent decisions. | Quota command |
| `projects.rs` | 370 | 342 | List projects and their Git branches. | Project query |
| `models.rs` | 358 | 359 | Query available models for the target engine. | Model discovery |
| `list.rs` | 344 | 557 | List jobs with filters and computed status/liveness. | Job listing |
| `discard.rs` | 324 | 461 | Discard uncommitted changes / reset job worktree. | Worktree discard |
| `clean.rs` | 322 | 503 | Remove a single job record, worktree, and logs. | Job cleanup |
| `archive.rs` | 302 | 111 | Create tar archive of a job worktree/artifacts. | Job archive |
| `status.rs` | 286 | 567 | Return `data.status` (`compute_status`) and `data.job` (`JobMetadata`). | Job status |
| `review.rs` | 255 | 87 | Start/run a review job referencing a source job. | Job review |
| `diff.rs` | 222 | 407 | Return Git diff for a job worktree. | Worktree diff |
| `wait.rs` | 215 | 197 | Block until job(s) reach terminal status or timeout. | Job wait |
| `commit.rs` | 196 | 284 | Commit changes in a job worktree to its branch. | Worktree commit |
| `result.rs` | 192 | 592 | Extract final structured response/result and optionally clean non-read-only job. | Job result |
| `init.rs` | 168 | 172 | Initialize worker state directory / workspace. | Worker init |
| `shutdown.rs` | 148 | 323 | Graceful shutdown draining running jobs within grace period. | Shutdown |
| `repair.rs` | 128 | 0 | Repair stale/inconsistent job rows (missing worktrees, dead PIDs). | Job repair |
| `log.rs` | 37 | 0 | Read byte-offset job log slice. | Job log read |
| `tail.rs` | 34 | 53 | Tail job log output. | Job log tail |

### `core/a2a/` — A2A Mesh, Policy, Inbox, Delivery (22 files, ~11,769p / 6,073t)

| Module(s) | Prod | Tests | Purpose | Concept Owned |
|---|---:|---:|---|---|
| `mod.rs` | 173 | 80 | Feature-gated A2A exports and shared types. | A2A module root |
| `inbox.rs` | 1,478 | 686 | Durable per-run inbox backed by `a2a_message`/`a2a_expiry` (dedupe, TTL, queue bounds, metadata-only nulling of `framed` after 60s). | A2A inbox |
| `policy.rs` | 1,304 | 369 | Offline policy bundle storage, verification, and rule evaluation (deny-wins). | A2A policy evaluation |
| `client.rs` | 1,170 | 723 | A2A outbound HTTP/JSON-RPC client to kubeadp server relay. | A2A client |
| `receive.rs` | 964 | 208 | Receive/peek/claim/wait_message logic for run inboxes. | A2A receive |
| `local_api.rs` | 871 | 249 | Unix-socket local API handler for sandboxed hooks/MCP (`list_agents`, `send_message`, `peer_*`, `wait_message`). | Local A2A socket API |
| `inject.rs` | 714 | 435 | Formats framed A2A messages and marks injection channel (`hook`, `tool_result`, `idle_turn`). | A2A message framing & injection |
| `ingress.rs` | 685 | 373 | Validates incoming A2A deliveries (size cap, hop cap, sender, target). | A2A ingress validation |
| `hindsight_hook.rs` | 625 | 689 | `a2a-hook` Hindsight turn capture hook integration. | Hook memory capture |
| `outbound.rs` | 552 | 260 | Relays outbound peer sends and peer worktree reads through operator server. | A2A outbound relay |
| `http.rs` | 520 | 833 | Pod-local `/a2a-inbox/{peek,claim,mark-injected}` axum routes. | A2A inbox HTTP API |
| `delivery.rs` | 430 | 228 | Delivery ladder selecting injection channel and retry/expiry behaviour. | A2A delivery ladder |
| `handler.rs` | 410 | 0 | `a2a-server-lf` `RequestHandler` adapter. | A2A JSON-RPC handler |
| `delivery_sock.rs` | 372 | 541 | Unix domain socket listener/client for sandboxed runs. | Delivery Unix socket |
| `stream.rs` | 377 | 285 | Streaming/SSE helpers for A2A tasks. | A2A streaming |
| `audit.rs` | 313 | 133 | Metadata-only `a2a_audit` store (14-day retention) and operator upload. | A2A audit |
| `sink.rs` | 221 | 247 | `MessageSink` trait abstracting job vs session delivery target. | A2A sink trait |
| `card.rs` | 184 | 172 | Builds public A2A agent card (`/.well-known/agent-card.json`). | A2A agent card |
| `backend.rs` | 180 | 40 | `TaskBackend` trait bridging A2A tasks to jobs/sessions. | A2A task backend |
| `deliver_message.rs` | 92 | 0 | Shared delivery helper used by worker/orchestrate. | A2A delivery helper |
| `auth.rs` | 91 | 0 | Mesh token / operator bearer verification helpers for A2A routes. | A2A auth |
| `mem.rs` | 87 | 0 | Shared in-memory SQLite connection helper for A2A inbox tests. | Test inbox DB |

### `core/quota/` — Provider Quota & Usage Ledger (11 files, ~2,844p / 1,183t)

| Module(s) | Prod | Tests | Purpose | Concept Owned |
|---|---:|---:|---|---|
| `mod.rs` | 10 | 0 | Module exports. | Quota root |
| `model.rs` | 78 | 47 | Quota snapshot, window, and decision structs. | Quota data model |
| `pacing.rs` | 129 | 53 | Window pacing/burn-rate calculations. | Quota pacing |
| `policy.rs` | 443 | 297 | Enforcement modes (`off|audit|warn|strict`), staleness, reserves, decision ring buffer (cap 100). | Quota policy & enforcement |
| `ledger.rs` | 274 | 172 | Writes/queries `quota_snapshots` and `usage_ledger` (dedup by `(job_id, retry_count)`). | Quota SQLite ledger |
| `tap.rs` | 434 | 81 | Local HTTP reverse-proxy tap (`/{provider_id}/{*rest}`) capturing upstream rate-limit headers. | Quota header tap proxy |
| `providers/mod.rs` | 5 | 0 | Provider module exports. | Provider root |
| `providers/headers.rs` | 438 | 125 | Parses provider rate-limit HTTP headers into quota snapshots. | Header parsing |
| `providers/claude.rs` | 369 | 88 | Claude Code quota refresh / snapshot builder. | Claude quota |
| `providers/opencode.rs` | 323 | 66 | OpenCode quota refresh / snapshot builder. | OpenCode quota |
| `providers/antigravity.rs` | 100 | 29 | Antigravity quota refresh / snapshot builder. | Antigravity quota |
| `providers/ledger.rs` | 163 | 225 | Computes synthetic quota snapshots from `usage_ledger` + configured budgets. | Budget-based quota snapshot |

## 4. `src/engine/` — Pluggable Engine Layer (13,496p / 10,057t)

| Module | Prod | Tests | Purpose | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `engine/mod.rs` | 970 | 436 | `Engine` trait, `EngineRegistry`, `resolve`, built-in registration (`antigravity`, `claude-code`, `opencode`). | Engine trait & registry | None |
| `engine/capability.rs` | 334 | 473 | Static `ENDPOINTS` table (22 keys), `Capability` (`native`/`emulated`/`unsupported`), `InjectChannel`, `CapabilityTableBuilder`. | Engine capability vocabulary | None |
| `engine/run.rs` | 288 | 74 | `EngineId`, `Transport`, `LaunchPlan`, `ResumeMode`, engine-level `Run` model. | Engine run contract | None |
| `engine/errors.rs` | 148 | 64 | `EngineError` enum and HTTP status mapping (`400 unknown_engine`, `501 unsupported`, etc.). | Engine error mapping | None |
| `engine/agnostic.rs` | 33 | 0 | Small engine-agnostic helper types. | Shared helpers | None |
| `engine/logs.rs` | 268 | 219 | Log scanning helpers shared across engines. | Log extraction | Reads log strings |
| `engine/setup.rs` | 424 | 303 | Headless engine setup / terms acceptance check reported in `/api/v1/info` `engine_setup`. | Engine setup status | Checks engine state dirs/env |
| `engine/emulate.rs` | 1,355 | 1,323 | Wraps engines to emulate `interrupt`, `pause`, `fork`, `todo`, and session ops on CLI-only engines. | Engine emulation layer | Reads/writes `run_meta`, worktrees |
| `engine/emulate/compact.rs` | 128 | 0 | Emulated compaction helper. | Compaction emulation | Reads/writes `run_meta` |
| `engine/emulate/queue.rs` | 231 | 53 | Message queue held while a job is paused. | Pause message queue | Reads/writes `run_meta`/queue |
| `engine/emulate/revert.rs` | 422 | 287 | Checkpoint/revert/unrevert via Git refs. | Revert emulation | Reads/writes Git checkpoint refs |
| `engine/antigravity.rs` | 1,822 | 1,480 | Antigravity engine implementation (native jobs/compact/a2a.inject/workspace, emulated sessions/interrupt/pause/fork/revert/todo). | Antigravity harness | Spawns `antigravity` CLI |
| `engine/claude_code.rs` | 2,781 | 2,216 | Claude Code engine implementation (native jobs/sessions/compact/a2a.inject/workspace, emulated interrupt/pause/fork/revert/todo). | Claude Code harness | Spawns `claude` CLI |
| `engine/claude_code/session_pty.rs` | 162 | 60 | Claude Code PTY session delivery helper. | Claude PTY sessions | Writes PTY stdin |
| `engine/claude_code/stream_json.rs` | 394 | 321 | Parses Claude Code `stream-json` events, errors, usage, and final result. | Claude stream-json format | None |
| `engine/claude_code/transcript.rs` | 271 | 276 | Reads Claude Code JSONL transcripts. | Claude transcripts | Reads transcript files |
| `engine/opencode.rs` | 2,287 | 1,059 | OpenCode engine implementation (native jobs/compact/a2a.inject/workspace, emulated sessions/interrupt/pause/fork/revert/todo). | OpenCode harness | Spawns `opencode` CLI |
| `engine/opencode/events.rs` | 130 | 130 | Parses OpenCode JSON event stream. | OpenCode event format | None |
| `engine/opencode/serve.rs` | 1,048 | 1,283 | Manages OpenCode headless serve process and HTTP/SSE bridge. | OpenCode serve transport | Spawns `opencode serve` |

## 5. `src/server/` — Shared Axum HTTP API (7,892p / 6,005t)

| Module | Prod | Tests | Purpose | Callers | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `server/mod.rs` | 2,692 | 3,004 | Main `/api/v1` router (`router`, `router_with_rc`, `router_with_engines_and_runs`) and all job/info/auth/quota/project/gc/init handlers. | `daemon.rs`, `worker/entry.rs`, `orchestrate/http_server.rs` | Worker HTTP API | Reads/writes jobs, quota, auth, access tokens, creds |
| `server/sessions.rs` | 1,800 | 1,170 | `/api/v1/sessions/*` CRUD, start/stop/restart, log, message, access-token, credentials handlers (`router_with_sessions`). | `daemon.rs`, `orchestrate/http_server.rs` | Sessions HTTP API | Reads/writes `applied_sessions`, `session_state` |
| `server/attach.rs` | 784 | 244 | WebSocket terminal attach bridge (`/api/v1/sessions/{name}/attach`) with resize/input/state frames. | `server/sessions.rs` | Terminal attach WebSocket | Bridges PTY I/O |
| `server/runs.rs` | 661 | 295 | `/api/v1/runs/{id}/*` and `/api/v1/jobs/{id}/*` run-control handlers (interrupt, pause, message, compact, fork, revert, todo, permissions). | `server/mod.rs` | Run-control HTTP API | Delegates to `engine::emulate` & `state::runs` |
| `server/events.rs` | 500 | 789 | SSE `/api/v1/jobs/{id}/events` streaming job log/status updates. | `server/mod.rs` | Job SSE event stream | Tails job log & DB status |
| `server/auth.rs` | 373 | 65 | Bearer token authentication middleware for `/api/v1` and `/metrics`. | `server/obs.rs` | API bearer auth | Reads token file / `api_allow_unauthenticated` |
| `server/obs.rs` | 343 | 77 | Wraps router with bearer auth, request counter middleware, `/metrics` (3 Prometheus metrics), `/healthz`, `/readyz`. | `daemon.rs`, `worker/entry.rs`, `orchestrate/http_server.rs` | Observability & probes | In-memory `ServerMetrics` |
| `server/bind.rs` | 254 | 101 | TCP listener binding & graceful shutdown signal helpers. | `daemon.rs`, `worker/entry.rs`, `orchestrate/http_server.rs` | HTTP bind/shutdown | Binds TCP socket |
| `server/token.rs` | 202 | 242 | Reads/watches `API_TOKEN_FILE_ENV` token file. | `server/auth.rs`, `sandbox/policy.rs` | API bearer token loading | Reads token file |
| `server/reject.rs` | 189 | 0 | Rejects unknown JSON fields / bad payloads with typed errors. | `server/mod.rs`, `server/sessions.rs` | Request validation | None |
| `server/capabilities.rs` | 94 | 18 | `GET /api/v1/capabilities` returning `boot_id` and per-engine `CapabilityTable`. | `server/mod.rs` | Capabilities endpoint | Reads `EngineRegistry` |

## 6. `src/orchestrate/` — Session Supervisor (10,228p / 7,634t)

| Module | Prod | Tests | Purpose | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|
| `orchestrate/session.rs` | 3,214 | 1,574 | Supervised PTY session lifecycle: spawn, env/A2A_SELF_NAME, contexts, instructions, grants, message delivery, stop/restart, remote control. | Session supervision | Reads/writes `session_state`, PTY, session logs |
| `orchestrate/entry.rs` | 1,205 | 115 | Standalone `orchestrator` role entrypoint (also called by `daemon.rs`). | Orchestrator startup | Reads config; starts supervisor + HTTP |
| `orchestrate/a2a.rs` | 857 | 1,332 | Session-side A2A wiring: `POST /api/v1/a2a/deliver`, session message sink, task backend. | Session A2A delivery | Writes `a2a_message` |
| `orchestrate/config.rs` | 817 | 809 | `OrchestrateConfig` loaded from `AGENT_ORCHESTRATE_CONFIG` JSON and env vars. | Supervisor config | Reads config JSON & env |
| `orchestrate/pty.rs` | 553 | 317 | PTY allocation, resize, reader/writer threads, ring buffer feeding. | PTY transport | Reads/writes PTY master fd |
| `orchestrate/workspaces.rs` | 439 | 607 | Resolves/prepares session working directories and project symlinks. | Session workspace | Reads/creates dirs |
| `orchestrate/claude_code_config.rs` | 423 | 447 | Renders Claude Code session config/hooks JSON. | Claude session config | Writes session config files |
| `orchestrate/state.rs` | 385 | 457 | Wraps `state/sessions.rs` plus legacy JSON state migration. | Supervisor state | Reads/writes `supervisor_state`, `session_state` |
| `orchestrate/http_server.rs` | 373 | 80 | Composes shared `/api/v1` router + sessions router + A2A + `obs::add_observability`. | Orchestrator HTTP server | None |
| `orchestrate/remote_control.rs` | 337 | 426 | Remote control session toggle/status for Claude Code and Antigravity. | Remote control | Tracks session RC state |
| `orchestrate/readiness.rs` | 304 | 299 | Detects when a PTY session is ready for input. | Session readiness | Scans PTY output |
| `orchestrate/session_control.rs` | 289 | 110 | Start/stop/restart/signal control operations on a session. | Session control | Signals session PID |
| `orchestrate/hindsight.rs` | 226 | 331 | Session-side wrapper calling `core/hindsight_session.rs`. | Session memory hook | Calls Hindsight HTTP |
| `orchestrate/backoff.rs` | 218 | 178 | Crash-restart backoff policy for supervised sessions. | Session restart backoff | None |
| `orchestrate/memory.rs` | 191 | 194 | Session memory status/helper wrapper. | Session memory state | In-memory tracking |
| `orchestrate/session_log.rs` | 162 | 157 | Append-only ring buffer & file log for session PTY output. | Session log | Writes session log files |
| `orchestrate/session_file.rs` | 153 | 182 | Engine session file path tracking. | Session ID file | Reads/writes session file |
| `orchestrate/logging.rs` | 36 | 19 | Thin wrapper delegating to `src/logging.rs`. | Shim | None |
| `orchestrate/mod.rs` | 24 | 0 | Module exports. | Module root | None |
| `orchestrate/lib.rs` | 18 | 0 | Unused leftover crate root from pre-consolidation. | Dead file | None |
| `orchestrate/sessions_api.rs` | 3 | 0 | Backwards-compat shim (`pub use crate::server::sessions::*`). | Shim | None |
| `orchestrate/server.rs` | 1 | 0 | Backwards-compat shim (`pub use crate::core::server::*`). | Shim | None |

## 7. `src/worker/` — Job Daemon (3,025p / 3,428t)

| Module | Prod | Tests | Purpose | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|
| `worker/a2a.rs` | 1,109 | 1,953 | Job-side A2A wiring: `POST /api/v1/a2a/deliver`, job message sink, task backend. | Job A2A delivery | Writes `a2a_message` |
| `worker/opencode_config.rs` | 800 | 590 | Seeds OpenCode plugin/MCP config from `/opt/opencode-deps` into worker home. | OpenCode worker config | Writes OpenCode config files |
| `worker/mcp_servers.rs` | 289 | 250 | Resolves npm MCP servers for worker runs. | MCP server resolution | Reads/writes MCP cache |
| `worker/antigravity_plugin.rs` | 231 | 197 | Installs native Antigravity `PreInvocation` A2A hook plugin. | Antigravity A2A plugin | Writes plugin files |
| `worker/recovery.rs` | 228 | 187 | Continues interrupted `running` jobs (up to 3x via `continuation_count`) on startup; marks others `self-terminated`. | Crash recovery | Reads/writes `jobs` |
| `worker/entry.rs` | 204 | 0 | Standalone `worker` role entrypoint (also reused by `daemon.rs`). | Worker startup | Reads config; starts HTTP + loops |
| `worker/antigravity_home.rs` | 150 | 251 | Worker-side wrapper preparing Antigravity home before job server starts. | Antigravity home init | Calls `core/antigravity_home.rs` |
| `worker/mod.rs` | 13 | 0 | Module exports. | Module root | None |
| `worker/server.rs` | 1 | 0 | Backwards-compat shim (`pub use crate::core::server::*`). | Shim | None |

## 8. `src/sandbox/` — Process Sandboxing (7,163p / 5,607t)

| Module | Prod | Tests | Purpose | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `sandbox/backend_kata.rs` | 1,618 | 1,325 | Kata Containers sandbox backend (OCI spec, mounts, net, exec). | Kata backend | Spawns Kata runtime |
| `sandbox/backend_gvisor.rs` | 1,486 | 1,871 | gVisor (`runsc`) sandbox backend (OCI spec, mounts, net, exec). | gVisor backend | Spawns `runsc` |
| `sandbox/backend_runc.rs` | 145 | 91 | Host/runc sandbox backend fallback. | Host runtime backend | Spawns `runc`/host |
| `sandbox/policy.rs` | 1,122 | 994 | Sandbox policy: read-only root, hidden paths (API/mesh tokens), env allow-list, hard-denies, grant validation. | Sandbox policy | Reads policy JSON |
| `sandbox/relay.rs` | 774 | 280 | `relay-inner` and `relay-connect` secret/socket relay across sandbox boundary. | Sandbox relay | Unix/vsock relay |
| `sandbox/init_shim.rs` | 598 | 437 | PID-1 shim inside sandbox forwarding signals and exiting cleanly. | Sandbox init shim | Signals inner command |
| `sandbox/detect.rs` | 496 | 93 | Detects available sandbox backend (gVisor/Kata/runc) and reports `sandbox.error`. | Sandbox detection | Probes node binaries/devices |
| `sandbox/cli.rs` | 339 | 244 | Subcommand handlers for `sandbox-exec` and `sandbox-probe`. | Sandbox CLI | None |
| `sandbox/seccomp.rs` | 230 | 88 | Compiles `seccompiler` BPF syscall filter for sandboxed runs. | Seccomp filter | Loads BPF filter |
| `sandbox/exec.rs` | 186 | 101 | Common execution wrapper invoked by `sandbox-exec`. | Sandbox exec | Execs target |
| `sandbox/mod.rs` | 132 | 83 | Sandbox module exports and backend dispatch. | Module root | None |
| `sandbox/testhook.rs` | 37 | 0 | `#[cfg(feature = "test-hooks")]` global `SANDBOX_PASSTHROUGH` switch. | Test seam | AtomicBool |

## 9. `src/cli/` & `src/mcp_a2a/` & `docker/`

| Module | Prod | Tests | Purpose | Concept Owned | State Read / Written |
|---|---:|---:|---|---|---|---|
| `cli/kubeadp_cli.rs` | 2,453 | 665 | Worker-plane CLI commands (`start`, `status`, `log`, `tail`, `diff`, `list`, `projects`, `info`, `models`, `quota`, `clean`, `kill`, `retry`, `repair`, `gc`, `wait`, `result`, `review`, `commit`, `files`, `cat`, `discard`, `export`, `auth`, `watch`, `interrupt`, `pause`, `message`, `fork`, `compact`, `revert`, `todo`). | Worker-plane CLI | HTTP to agent/operator server |
| `cli/cluster.rs` | 726 | 257 | Cluster-plane CLI (`get`, `describe`, `list`, `agent`, `cronjob`, `session`, `team`, `template`, `a2a`, `job`, `quota`, `worker`). | Cluster-plane CLI | HTTP/TLS to kubeadp server |
| `cli/auth.rs` | 267 | 46 | CLI login/token handling (`kubeadp-cli auth`). | CLI auth | Reads/writes CLI config |
| `cli/terminal.rs` | 161 | 14 | Interactive WebSocket terminal attach client (`kubeadp-cli session attach`). | CLI terminal attach | WebSocket + raw tty |
| `cli/config.rs` | 119 | 48 | CLI contexts config file (`kubeadp-cli config`). | CLI config | Reads/writes user config file |
| `cli/mod.rs` | 7 | 0 | CLI module root. | Module root | None |
| `mcp_a2a/mod.rs` | 1,284 | 244 | `mcp-a2a` stdio MCP server (`rmcp`) exposing 7 tools: `list_agents`, `send_message`, `reply`, `wait_message`, `peer_files`, `peer_cat`, `peer_fetch`. | A2A MCP tool server | Unix socket to hosting pod |
| `mcp_a2a/context.rs` | 96 | 80 | Context/env loader for `mcp-a2a`. | MCP context | Reads `A2A_*` env vars |
| `docker/kubeadp-agent/Dockerfile` | 282 | 0 | Multi-stage build producing `kubeadp-agent` image (`kubeadp-agent`, `kubeadp-cli`, OpenCode, Claude Code, Antigravity, prebaked `@opencode/plugin`). | Container image | Build only |
| `docker/kubeadp-agent/smoke-test.sh` | 242 | 0 | Post-build image smoke test run by CI. | Image smoke check | None |
| `docker/kubeadp-agent/README.md` | 95 | 0 | Image build/usage docs. | Docs | None |

## 10. Concept Ownership Table (Cross-Cutting Concepts)

Concepts with **more than one owner** are highlighted with `MULTI`.

| Concept | Owners / Places Defined or Decided | Status |
|---|---|---|
| **Job state & terminal classification** | `core/job.rs` (`JobStatus`, `compute_status`, `classify_log_line`), `engine/{antigravity,claude_code,opencode}.rs` (`classify_exit`/`classify_status`), `state/jobs.rs` (persisted `status`), `worker/recovery.rs` (`self-terminated` on restart) | **MULTI** |
| **Start options of a job** | `core/args.rs` (`StartArgs`), `core/commands/start.rs` (validation/defaults), `server/mod.rs` (`StartRequest`), `cli/kubeadp_cli.rs` (CLI flags), `core/job.rs` (`JobMetadata`), `state/jobs.rs` (columns) | **MULTI** (6 places, must stay in sync with Go CRD `Job.Spec`) |
| **Engine capability matrix** | `engine/capability.rs` (`ENDPOINTS`), `engine/antigravity.rs:1565`, `engine/claude_code.rs:1746`, `engine/opencode.rs:1630`, `server/capabilities.rs`, `SPEC.md` §4 (stale: says `compact` is emulated, code says `native`) | **MULTI** |
| **Engine ID normalization & names** | `core/mod.rs:60` (`normalize_engine`, `engine_display_name`), `engine/antigravity.rs:1597`, `engine/claude_code.rs:1780`, `engine/opencode.rs:1661`, `engine/capability.rs:78` | **MULTI** |
| **HTTP route table (`/api/v1/*`)** | `server/mod.rs:98-181` (`router_with_rc`) AND `server/mod.rs:217-309` (`router_with_engines_and_runs`) — exact duplicate route registration! | **MULTI** |
| **A2A message delivery (`POST /api/v1/a2a/deliver`)** | `worker/a2a.rs:1111` AND `orchestrate/a2a.rs:738,831` — three route declarations across two modules | **MULTI** |
| **Session delivery & env (`A2A_SELF_NAME`)** | `core/runner.rs` (jobs) and `orchestrate/session.rs` (sessions) | Single helper, dual call site |
| **Configuration keys & defaults** | `config_file.rs` (TOML->env), `core/config.rs` (`AGENT_RUN_*` / `KUBEADP_*`), `orchestrate/config.rs` (`AGENT_ORCHESTRATE_*`) | **MULTI** |
| **Antigravity home setup** | `core/antigravity_home.rs` (447p) AND `worker/antigravity_home.rs` (150p) | **MULTI** |
| **Hindsight memory (job & session)** | `core/hindsight.rs` (780p), `core/hindsight_queue.rs` (916p), `core/hindsight_session.rs` (454p), `orchestrate/hindsight.rs` (226p), `orchestrate/memory.rs` (191p) | **MULTI** |
| **Provider quota & ledger** | `core/quota/ledger.rs` (274p, SQLite) AND `core/quota/providers/ledger.rs` (163p, snapshot calc) AND `core/quota/policy.rs` (443p) | **MULTI** |
| **Secret masking & redaction** | `src/logging.rs:72-103` (compiled regexes mirroring Go `internal/logging/logging.go`), `core/redact.rs` (225p), `core/proxy.rs` (URL creds) | **MULTI** (also cross-language with Go) |
| **SQLite schema & migrations** | `state/migrations.rs` (18 migrations, authoritative), `core/migrations.rs` (shim), `src/kubeadp-agent/SPEC.md` (stale: lists only 1-12) | Single code owner, stale doc |
| **Per-run credential/token tmpfs dirs** | `core/access_token.rs` (308p) AND `core/run_creds.rs` (837p) | **MULTI** (shared dir/mode/cleanup helpers duplicated) |
| **Sandbox backends** | `sandbox/backend_gvisor.rs` (1,486p), `sandbox/backend_kata.rs` (1,618p), `sandbox/backend_runc.rs` (145p) | **MULTI** (shared OCI/mount/env boilerplate) |
| **Backwards-compat module paths** | `core/migrations.rs`, `core/server.rs`, `orchestrate/server.rs`, `orchestrate/sessions_api.rs`, `worker/server.rs` | **MULTI** (pure re-export shims) |
| **Legacy naming (`agent-run`, `agent-orchestrate`, `jobset`, `peerGroup`)** | 886 lines across `src/kubeadp-agent/src/` (top: `core/config.rs` 171, `config_file.rs` 120, `sandbox/backend_gvisor.rs` 42, `sandbox/policy.rs` 34) | Sprawl |
