# Dead Code, Unused Files, Shims & Unproven Candidates (`src/kubeadp-agent`, `docker/`)

Base commit: `a220c3d211533eed55eeb2a7e43768ad1ed9b5e9`.
Every proven item lists the exact search performed and its result.

## 1. Proven Dead / Unused Code & Files

### 1.1 `src/kubeadp-agent/src/orchestrate/lib.rs` (18 lines)
- **What:** Leftover crate root from before the 4-crate consolidation into `kubeadp-agent`.
- **Evidence:** `grep -rn 'orchestrate/lib' src/kubeadp-agent/ .github/` returned **0 matches**. Not declared in `Cargo.toml` (only `src/lib.rs` and the two `[[bin]]` targets exist).

### 1.2 No-op statements `let _ = Capability::Emulated;`
- **Locations:**
  - `src/kubeadp-agent/src/engine/antigravity.rs:1591`
  - `src/kubeadp-agent/src/engine/opencode.rs:1655`
- **Evidence:** Direct read confirms both lines exist solely to silence unused-import warnings after removing the old fixture logic.

### 1.3 `#[allow(dead_code)]` / `#[allow(unused_imports)]` annotations (8 total)
Evidence: `grep -rn '#\[allow(.*dead_code\|#\[allow(.*unused' src/kubeadp-agent/src/`:
- `src/kubeadp-agent/src/server/mod.rs:83` — `#[allow(dead_code)]` on `pub fn router(...)` (wrapper delegating straight to `router_with_rc`).
- `src/kubeadp-agent/src/server/mod.rs:2688` — `#[allow(dead_code)]` (see line context; kept inside module).
- `src/kubeadp-agent/src/core/commands/files.rs:527` — `#[allow(dead_code)]` (test helper / unused field).
- `src/kubeadp-agent/src/core/commands/kill.rs:199` — `#[allow(dead_code)]`.
- `src/kubeadp-agent/src/engine/antigravity.rs:2064` — `#[allow(unused_imports)]` (in `#[cfg(test)]`).
- `src/kubeadp-agent/src/engine/claude_code.rs:173` — `#[allow(dead_code)]` (**intentional**: comment says held open on purpose so child stdin isn't closed).
- `src/kubeadp-agent/src/engine/claude_code.rs:3334` — `#[allow(unused_imports)]` (in `#[cfg(test)]`).
- `src/kubeadp-agent/src/engine/claude_code.rs:3652` — `#[allow(unused_imports)]` (in `#[cfg(test)]`).

### 1.4 Pure Backwards-Compatibility Re-export Shims (30 lines across 5 files)
Evidence: direct read of all 5 files + `grep -rn 'core::migrations\|core::server\|orchestrate::server\|orchestrate::sessions_api\|worker::server' src/kubeadp-agent/`:
- `src/kubeadp-agent/src/core/migrations.rs` (4 lines): `pub use crate::state::migrations::*;` — **0 code callers** (only a doc comment in `core/job.rs:396`).
- `src/kubeadp-agent/src/core/server.rs` (3 lines): `pub use crate::server::*;` — used only by `orchestrate/http_server.rs`, `orchestrate/server.rs`, `worker/server.rs`, and doc comments.
- `src/kubeadp-agent/src/orchestrate/server.rs` (1 line): `pub use crate::core::server::*;` — used only by `orchestrate/http_server.rs:29`.
- `src/kubeadp-agent/src/orchestrate/sessions_api.rs` (3 lines): `pub use crate::server::sessions::*;` — used by `engine/claude_code.rs`, `engine/opencode.rs`, `engine/claude_code/session_pty.rs`, `core/a2a/ingress.rs`, `orchestrate/a2a.rs`.
- `src/kubeadp-agent/src/worker/server.rs` (1 line): `pub use crate::core::server::*;` — **0 code callers**.

### 1.5 Stale Documentation Statements (mislead redesign)
- `src/kubeadp-agent/SPEC.md` §2.3 claims highest SQLite migration is `12`; actual `src/state/migrations.rs:597-686` has **18** migrations (13–18 added `continuation_count`, `usage_ledger` unique index, `paused_at`, compaction status columns, `remote_control`, `compact_before_retry`).
- `SPEC.md` §4 claims `compact` is `emulated` for all three engines; actual `engine/antigravity.rs:1573`, `engine/claude_code.rs:1762`, `engine/opencode.rs:1636` all declare `"compact"` as **`native`**.
- `SPEC.md` §8.3 / §4 vs code: `permissions` endpoint is `unsupported` on all 3 engines in `engine_capabilities.json` despite `SPEC.md` / `src/kubeadp-agent/SPEC.md` §3.1 stating no endpoint may answer 501 because of the engine.

## 2. Unproven (Need Deeper Verification / Runtime Check / Build Check)

Because no builds (`cargo build`/`clippy`/`test`) are allowed in this phase, the following items are flagged as unproven rather than claimed dead:

1. **Unused Cargo dependencies / features:** `Cargo.toml` lists `reqwest` (only under `a2a`), `ureq` (unconditional), `a2a-client-lf`, `a2a-server-lf`, `rmcp`, `schemars`, `seccompiler`, `vt100`, `tar`, `serde_ignored`, `dirs`, `humantime`, `percent-encoding`. Needs `cargo machete` or compiler check during phase 1.
2. **Legacy `jobset` / `peerGroup` / `agent-run` references (886 lines):** `grep -rcE 'peer_group|peerGroup|jobset|agent-run|AGENT_RUN|agent-orchestrate' src/kubeadp-agent/src/` returned 886 lines (top: `core/config.rs` 171, `config_file.rs` 120, `sandbox/backend_gvisor.rs` 42, `sandbox/policy.rs` 34, `state/migrations.rs` 28). Many are comments/docs or intentional migration compatibility (e.g. migrations 6 & 12, `AGENT_RUN_*` env aliases). Each env alias needs confirmation against charts/deploy/operator before removal.
3. **`/api/v1/runs/{run_id}/*` endpoints:** `server/mod.rs:276-288` comments say "In E4 the routes resolve no runs in production... contracts are exercised by tests". Need Go operator / CLI / UI grep confirmation before proposing removal (listed in `approval.md`).
4. **Standalone `worker` and `orchestrator` subcommands & `KUBEADP_ROLE` dispatcher:** Controller now always starts `kubeadp-agent run` with `KUBEADP_HOSTS`. Still kept in `bin/kubeadp-agent.rs`, `worker/entry.rs`, `orchestrate/entry.rs`. Verify whether any chart, test harness, or external deployment still invokes `worker`/`orchestrator`/`KUBEADP_ROLE`.
5. **Unreferenced `core/a2a/mem.rs` helper in non-test builds:** Called by `core/a2a/inbox.rs:666` (behind `fake` flag / test store). Could potentially move behind `#[cfg(test)]` or `test-hooks`.
6. **Unused individual functions in large files** (`core/job.rs`, `core/git.rs`, `core/runner.rs`, `server/mod.rs`, `orchestrate/session.rs`): Cannot be exhaustively proved dead without `rustc` dead-code diagnostics across all feature combinations (`default`, `a2a`, `test-hooks`, `cli`, `server`).
