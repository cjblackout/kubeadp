# Consolidation Design A (Round 2) — ONE RUN

Base commit: `a220c3d21153`.

## 1. Central Idea: ONE RUN

A **Job** and an **AgentSession** are the same concept: **a run of an engine inside a sandbox** with a workspace, credentials, memory, an A2A inbox, a transcript, and a state.
- `RunKind::OneShot` (`Job` CR): one prompt, git worktree, ends on exit, retries bump `retry_count`.
- `RunKind::Interactive` (`AgentSession` CR): PTY terminal, no end, crash-restart with cooldown/backoff, live config apply.
- Outer contracts stay unchanged: both CRDs (`Job`, `AgentSession`) and both REST route groups (`/jobs/*`, `/agentsessions/*`) are thin views over ONE `Run`.
- `CronJob` is **not** a Run — it is a scheduler that emits `Job` CRs.

### Where ONE RUN Holds vs Where It Does Not

| Concern | Holds (Unified) | Does NOT Hold (Genuine `RunKind` Difference) |
|---|---|---|
| **Process spawn & identity** | `configure_run_spawn`, `apply_a2a_self_name`, `ProcessIdentity`, `terminate_run` (TERM -> 20s -> KILL + cmdline/start_time check) | `OneShot` sets `nice 10` & checks `PROMPT_ARGV_MAX_BYTES`; `Interactive` allocates a PTY & runs RC-switch state machine |
| **A2A backend, sink & router** | ONE `RunA2A` struct, ONE `apply_inbox_state`, ONE `POST /api/v1/a2a/deliver` (`examples/round2/rust-a2a-deliver.rs`) | `OneShot`: `JobStatus`, diff/result artifacts, gitdir check, `seen` cache, `last_interrupt` storm limit, `a2a_live_stdin`, wake gate, `run_creds` refusal; `Interactive`: `SessionStatus`+`paused`, per-`(session,sender)` budget, opencode synthetic POST, claude asyncRewake `Held`, PTY paste |
| **Operator reconcile loop** | ONE `RunReconciler` executing 10 shared steps (`examples/round2/go-run-reconcile.go`): deletion, lineage, finalizer, Agent/hosts/suspend, SA+Secret+access, `WorkerReachable`, config+client, artifacts, watch/rate-limit | `JobAdapter`: FIFO capacity queue, start-rate quota, UID-idempotent submit, `actionRequests`, timeout/pause shifting, cleanup, `syncWorkerJob`; `SessionAdapter`: UUIDv5 `SessionID`, ownerRef, live apply + pod-roll check (`repo`/`instructions`), `SessionStart`/`Stop`, share link, `remoteControl` |
| **State DB** | One SQLite DB (`state.sqlite`), migrations 1..18 untouched | `jobs` table vs `session_state`/`applied_sessions` tables stay separate so 2026.12.1 DBs load without risky table merge |

---

## 2. Decided Removals & 2026.12.1 Upgrade Path

Decided since Round 1 (no longer open questions):
- Suspending an Agent with `Queued` jobs stays **allowed**.
- CI-gated dashboard test suite is **`tests/ui`**.
- **Removed** (upgrade requires release **2026.12.1** first):

| Removed Item | How 2026.12.1 Objects Still Load |
|---|---|
| `Agent.spec.orchestrator` & `AgentTemplate.spec.orchestrator` | Upgrade doc requires migrating `spec.orchestrator` → `spec.sessions` on 2026.12.1 before upgrading; keep CRD structural schema compatible during 2026.12.2 install only if needed (or drop with pre-upgrade check refusing objects that still set `spec.orchestrator`). |
| ConfigMap session fallback (`orchestrator.go`, `orchestrator_reconcile.go`) | Every 2026.12.1+ agent image advertises `sessions.apply`; the unified `RunReconciler` always uses `PUT/DELETE /api/v1/sessions/{name}`. Old ConfigMap is left untouched on upgrade and ignored. |
| Standalone `worker` and `orchestrator` subcommands (`KUBEADP_ROLE`) | Controller always launches `kubeadp-agent run` with `KUBEADP_HOSTS=jobs`, `sessions`, or `jobs,sessions`. Pods from 2026.12.1 keep running until rolled by the operator; new pods use `run`. |

---

## 3. Disposition of Every Module > 1,000 Production Lines

Script-counted (`consolidation/rust/lines.txt` & direct `wc -l`): **15 Go**, **20 Rust**, **2 UI** (37 files total).

### 3.1 Go (`api/`, `internal/`) — 15 files

| Lines | File | Disposition in ONE RUN Design |
|---:|---|---|
| 2,376 | `internal/controller/job_controller.go` | Shared 10-step loop moves to `RunReconciler` (`examples/round2/go-run-reconcile.go`); job-only queue/submit/actions/timeout/cleanup move to `JobAdapter`. |
| 2,272 | `internal/controller/agent_controller.go` | Stays as `AgentReconciler` (Deployment/Service/PVC/Secret/standby/update-pending); drops ConfigMap session rendering & legacy team secret cleanup (decided/2026.12.1). |
| 1,497 | `internal/controller/server_builder.go` | Merges with `pod_builder.go` into ONE `agent_pod.go` (single pod-spec builder for `kubeadp-agent run`). |
| 1,338 | `api/v1alpha1/agent_types.go` | Stays (CRD contract); removes deprecated `spec.orchestrator`. |
| 1,239 | `internal/controller/job_sync.go` | Stays inside `JobAdapter` (mirrors worker job status/events/hindsight & handles lost-job convergence). |
| 1,231 | `internal/kubeadp/fake/worker.go` | Stays test-only; shrunk when paired with generated `internal/kubeadp` client. |
| 1,202 | `internal/server/types/types.go` | Partly replaced by generated `internal/kubeadp` DTOs; outer REST response types stay for API stability. |
| 1,183 | `internal/server/handlers/job_handler.go` | Thin outer view over `Run` REST handler; shares CRUD & name derivation with `agentsession_handler.go`. |
| 1,164 | `internal/controller/pod_builder.go` | Merges with `server_builder.go` into `agent_pod.go`. |
| 1,114 | `internal/server/handlers/roles_handler.go` | Stays (native K8s `Role`/`ClusterRole` CRUD & `available` toggle — unrelated to `Run`). |
| 1,072 | `internal/controller/quota_gate.go` | Stays (provider quota v2 & start-rate pacing — called by `RunReconciler` / `JobAdapter`). |
| 1,069 | `internal/controller/access.go` | Stays (per-run RBAC Role/RoleBinding reconciliation — called by `RunReconciler` step 6). |
| 1,062 | `api/v1alpha1/job_types.go` | Stays (CRD contract for `Job` view of `Run`). |
| 1,057 | `internal/server/server.go` | Merges route registration with `authz.go` into single `[]RouteSpec` table. |
| 1,011 | `internal/kubeadp/jobs.go` | Replaced by **generated** Go client of agent HTTP API (already decided). |

### 3.2 Rust (`src/kubeadp-agent/src/`) — 20 files

| Prod | File | Disposition in ONE RUN Design |
|---:|---|---|
| 3,214 | `orchestrate/session.rs` | PTY/RC-switch/turn-memory stay in `run::interactive_driver`; spawn, identity, `apply_a2a_self_name`, termination, cooldown move to `run::lifecycle`. |
| 2,781 | `engine/claude_code.rs` | Stays as `claude-code` engine adapter; shares common quota/auth/session helpers via `engine/base.rs`. |
| 2,728 | `core/job.rs` | Splits: `JobStatus`/PID/liveness move into `run::state`; log-plane/quota scanning stays in `engine::logs`. |
| 2,692 | `server/mod.rs` | Collapses duplicate `router_with_rc` into ONE `api_v1_router`; handlers stay thin views over `run::*`. |
| 2,640 | `core/git.rs` | Stays (worktrees, diffs, commits, patch materialization, checkpoint refs). |
| 2,453 | `cli/kubeadp_cli.rs` | Stays as remote CLI binary; worker-plane commands dispatch over HTTP via shared table. |
| 2,287 | `engine/opencode.rs` | Stays as `opencode` engine adapter; shares common plumbing via `engine/base.rs`. |
| 2,004 | `core/runner.rs` | Merges into `run::lifecycle` (`examples/round2/rust-run-lifecycle.rs`); monitor loop drives `OneShot` runs. |
| 1,822 | `engine/antigravity.rs` | Stays as `antigravity` engine adapter; shares common plumbing via `engine/base.rs`. |
| 1,800 | `server/sessions.rs` | Stays as thin `/api/v1/sessions/*` view over `run::interactive_driver` + `state::sessions`. |
| 1,733 | `core/reposync.rs` | Stays (`kubeadp-agent repo-sync` sidecar — unrelated to `Run`). |
| 1,728 | `core/config.rs` | Stays as single runtime config loader; drops pre-2026.12.1 `AGENT_RUN_*` duplicates after upgrade window. |
| 1,618 | `sandbox/backend_kata.rs` | Keeps Kata VM/vsock hooks; moves shared OCI spec/mount/env construction to `sandbox/oci.rs`. |
| 1,486 | `sandbox/backend_gvisor.rs` | Keeps `runsc` flags; moves shared OCI spec/mount/env construction to `sandbox/oci.rs`. |
| 1,478 | `core/a2a/inbox.rs` | Stays verbatim (durable SQLite inbox invariants: dedupe, TTL, 60s content nulling). |
| 1,355 | `engine/emulate.rs` | Stays (emulates `interrupt`, `pause`, `fork`, `todo` on CLI-only engines). |
| 1,304 | `core/a2a/policy.rs` | Stays verbatim (deny-wins offline A2A policy evaluation). |
| 1,284 | `mcp_a2a/mod.rs` | Stays (`mcp-a2a` stdio server); 7 tools share one `call_delivery_socket` helper. |
| 1,205 | `orchestrate/entry.rs` | **Deleted** (standalone `orchestrator` subcommand removed per user decision; `daemon.rs` is the sole host). |
| 1,201 | `core/a2a/client.rs` | Stays (outbound A2A relay client to kubeadp server). |
| 1,192 | `core/commands/gc.rs` | Stays (age/retention reclamation of finished runs, worktrees, logs, Antigravity DBs). |
| 1,146 | `core/commands/start.rs` | Merges into `run::lifecycle::start_job` + focused worktree/context/hindsight pipeline. |
| 1,122 | `sandbox/policy.rs` | Stays verbatim (security boundary: RO root, hidden tokens, env allow-list, hard-denies). |
| 1,109 | `worker/a2a.rs` | **Replaced** by `run::a2a` (`examples/round2/rust-a2a-deliver.rs`). |
| 1,099 | `core/commands/retry.rs` | Merges into `run::lifecycle::retry_job` + pause-queue drain & compact-before-retry. |
| 1,048 | `engine/opencode/serve.rs` | Stays (manages headless `opencode serve` HTTP/SSE bridge). |

*(All 26 Rust files > 1,000 prod lines listed using brace-balanced counting; note `worker/a2a.rs` and `core/commands/{start,retry}.rs` were previously under-counted by naive `#[cfg(test)]` grep.)*

### 3.3 Console (`ui/src/`) — 2 files

| Lines | File | Disposition in ONE RUN Design |
|---:|---|---|
| 2,976 | `ui/src/api/client.ts` | Splits list query builder + generic CRUD resource factory; deletes 12 unused methods. |
| 1,208 | `ui/src/pages/AgentDetailPage.tsx` | Keeps tab shell; delegates sessions/jobs/logs/quota/worker panels to existing focused components. |

---

## 4. Measured Behaviour-Mapping Tables (Round 2 Examples)

### 4.1 Example 1: `examples/round2/rust-a2a-deliver.rs` (COMPLETE replacement)

| Replaced File | Line Range | Prod Lines (script) | New File | New Lines (`wc -l`) | Ratio |
|---|---|---:|---|---:|---:|
| `src/kubeadp-agent/src/worker/a2a.rs` | 1..1109 | 1,109 | `examples/round2/rust-a2a-deliver.rs` | **674** | **0.343 (-65.7%)** |
| `src/kubeadp-agent/src/orchestrate/a2a.rs` | 1..857 | 857 | *(same file)* | — | — |
| **Total** | — | **1,966** | — | **674** | **0.343** |

| Old Behaviour | New Place in `rust-a2a-deliver.rs` |
|---|---|
| `JobTaskBackend::new` / `SupervisorTaskBackend::new` / `AgentRuns` glue | `RunA2A::new` + `RunKind` (`OneShot`/`Interactive`) |
| `cycle_job_diff` (30s TTL cache, `external_worktree`, `worktree_gitdir_in_expected_roots` check) | `RunA2A::cached_job_diff` |
| `task_state_for_job` & session inbox overlay (`Submitted` / expiry `Failed`) | `RunA2A::apply_inbox_state` |
| `job_to_task` (log result artifact, failed error msg, diff artifact) | `RunA2A::job_to_task` |
| `session_to_a2a_task` & `map_session_status` (paused -> `Canceled`) | `RunA2A::session_to_task` & `pub fn map_session_status` |
| `get_task` / `list_tasks` (filter by context/state, deterministic sort) / `cancel_task` (exact ID for jobs, terminal guard, `set_paused` for sessions) | `impl TaskBackend for RunA2A` |
| `JobSlot` (`gate`, `last_interrupt`), `MAX_SLOTS` (16384), FIFO eviction skipping held `Arc` | `RunSlot` + `RunA2A::slot` |
| `SEEN_CACHE_CAP` (4096), `seen_key` (`job\0msg`), `is_seen`/`mark_seen` after store | `RunA2A::{seen_key, is_seen, mark_seen}` |
| `check_interrupt_rate_limit` (`a2a_interrupt_min_secs` storm limit) | `RunA2A::check_interrupt_rate_limit` |
| `is_claude`, `is_woken_by_hook`, wake gate cooldown/budget, `WAKE_LINE` | `RunA2A::{is_claude, is_woken_by_hook, resume_job_for}` |
| `resume_with` (stop running attempt via `terminate_process_to`, `mark_synthetic_resume`, `has_job_creds_expected` refusal, `retry::run`) | `RunA2A::resume_job_with` |
| `apply_idle_turn` (job live stdin pipe vs resume; session opencode synthetic POST / claude asyncRewake `Held` / PTY paste) | `RunA2A::{apply_job_idle_turn, apply_session_idle_turn}` |
| `deliver_one_synthetic` + `sanitize_synthetic_id` | `apply_session_idle_turn` + `sanitize_synthetic_id` |
| `escalate_interrupt` (gate, rate limit, atomic `claim_for_resume`, mark `Interrupt` or release claim) | `RunA2A::escalate_job_interrupt` |
| `recover_pending` / `recover_pending_where` (`sweep_retention`, `runs_with_uninjected`) | `RunA2A::recover_pending` |
| `test_ladder_disabled` seam (`#[cfg(test)]`) | `RunA2A::set_test_ladder_disabled` |
| `deliver_with_meta` (job killed/worktree checks + session budget limiter + `interrupt_pending`) | `impl MessageSink for Arc<RunA2A>` |
| `JobLadder` / `SessionLadder` (`AgentSink` trait) | `RunLadder` (`impl AgentSink`) |
| `orchestrator_parts` card model builder | `RunA2A::card_model` |
| `worker::deliver` + `orchestrate::session_deliver` + `AgentRuns::deliver` (200 `queued`, 404 `unknown_target`, 503 `target_unreachable`) | ONE `pub async fn deliver` + ONE `deliver_router` |

### 4.2 Example 2: `examples/round2/rust-run-lifecycle.rs` (PARTIAL: `kill.rs` complete; `start`/`retry`/`runner`/`session` delegate pipelines)

| Replaced File | Line Range | Prod Lines (script) | Status in Round 2 Sketch |
|---|---|---:|---|
| `src/kubeadp-agent/src/core/commands/kill.rs` | 1..555 | 555 | **Complete** inside `rust-run-lifecycle.rs` (`ProcessIdentity`, `cmdline_matches_expected_targets`, `is_pid_plausible_run_process`, `send_signal`, `terminate_run`, `kill_job`, `kill_job_exact`, `kill_with_meta`) |
| `src/kubeadp-agent/src/core/runner.rs` | 1..2004 | 2,004 | **Partial**: `PROMPT_ARGV_MAX_BYTES`, `JOB_NICE_PRIORITY`, `LAUNCH_STATE_*`, `apply_a2a_self_name`, `configure_run_spawn`, `resolve_prompt` present; monitor loop & sandbox command builder stay external |
| `src/kubeadp-agent/src/core/commands/start.rs` | 1..1146 | 1,146 | **Partial**: delegates to `execute_start_pipeline` (not counted as saved!) |
| `src/kubeadp-agent/src/core/commands/retry.rs` | 1..1099 | 1,099 | **Partial**: `PAUSED_RESUME_PROMPT`, `resume_waiting_job`, `resume_paused_job` present; delegates to `execute_retry_pipeline` (not counted as saved!) |
| `src/kubeadp-agent/src/orchestrate/session.rs` | 1..3214 | 3,214 | **Partial**: `handle_failed_cooldown` & `run_session_loop` skeleton present; delegates to `session_driver::run_one_iteration` (not counted as saved!) |
| **Sketch file size** | — | — | **370 lines** (`wc -l`) |

### 4.3 Example 3: `examples/round2/go-run-reconcile.go` (PARTIAL: shared skeleton complete; `JobAdapter`/`SessionAdapter` external)

| Replaced File | Line Range | Prod Lines (script) | Status in Round 2 Sketch |
|---|---|---:|---|
| `internal/controller/job_controller.go` | 1..2376 | 2,376 | Shared loop (steps 1–10 + `SetupWithManager`) inside `RunReconciler` (**302 lines**); Job-specific `JobAdapter` remains external (est. ~1,150 lines) |
| `internal/controller/agentsession_controller.go` | 1..487 | 487 | Shared loop inside `RunReconciler`; Session-specific `SessionAdapter` remains external |
| `internal/controller/agentsession_apply.go` | 1..521 | 521 | Live-apply & pod-roll checks remain inside `SessionAdapter` (est. ~480 lines combined with controller) |
| **Total (shared + external adapters)** | — | **3,384** | **302 measured + ~1,630 external = ~1,932 est. (0.571, -42.9%)** |
