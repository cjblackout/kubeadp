# Duplicates in Rust (`src/kubeadp-agent`) and Cross-Language

Base commit: `a220c3d211533eed55eeb2a7e43768ad1ed9b5e9`.
Exact duplicate blocks were identified with a normalized >=10-line sliding-window scan (excluding `#[cfg(test)]` and comments) plus manual review of structural/semantic duplication.

## Summary of Largest Savings

| # | Duplication | Paths | Est. Lines Saved |
|---|---|---|---:|
| 1 | Duplicate `/api/v1` router definition | `server/mod.rs:98-181` vs `217-309` | ~90 |
| 2 | Engine boilerplate across 3 harnesses | `engine/{antigravity,claude_code,opencode}.rs` | ~1,200–1,800 |
| 3 | Parallel Kata & gVisor sandbox backends | `sandbox/backend_{gvisor,kata}.rs` | ~800–1,200 |
| 4 | Duplicate worker & orchestrator A2A delivery wiring | `worker/a2a.rs` vs `orchestrate/a2a.rs` | ~500–700 |
| 5 | Repeated `sessions.rs` handler/error/lookup boilerplate | `server/sessions.rs` (20 dup windows) | ~250–350 |
| 6 | Repeated `mcp_a2a/mod.rs` tool framing/error handling | `mcp_a2a/mod.rs` (13 dup windows) | ~150–250 |
| 7 | Split `core/access_token.rs` & `core/run_creds.rs` tmpfs helpers | `core/access_token.rs` vs `core/run_creds.rs` | ~100–150 |
| 8 | Repeated SQLite row mapping in `state/jobs.rs` | `state/jobs.rs` (14 dup windows) | ~120–180 |
| 9 | Split Hindsight wrappers (`core` vs `orchestrate`) | `core/hindsight_session.rs` vs `orchestrate/{hindsight,memory}.rs` | ~150–250 |
| 10 | Split Antigravity home prep (`core` vs `worker`) | `core/antigravity_home.rs` vs `worker/antigravity_home.rs` | ~80–120 |

## Detailed Findings

### 1. Duplicate `/api/v1` Router in `server/mod.rs` (43 dup windows, ~90 lines)
- **Paths:** `src/kubeadp-agent/src/server/mod.rs:98-181` (`router_with_rc`) and `src/kubeadp-agent/src/server/mod.rs:217-309` (`router_with_engines_and_runs`).
- **Same:** Both register the exact same ~45 `/jobs/*`, `/projects/*`, `/gc`, `/init`, `/auth/*`, `/info`, `/models`, `/quota/*`, `/capabilities`, and `/runs/*` routes with identical body limits and fallback.
- **Differs:** `router_with_engines_and_runs` also registers the 8 `/jobs/{job_id}/{interrupt,pause,message,compact,fork,revert,todo,permissions}` routes and takes caller-supplied `engines`/`runs`. Difference appears accidental (leftover pre-E3/E4 constructor).
- **Consolidation:** Single `router_with_engines_and_runs`; have `router_with_rc` delegate to it.

### 2. Three-Way Engine Duplication (65 dup windows across pairs, ~1,200–1,800 lines)
- **Paths:**
  - `src/kubeadp-agent/src/engine/antigravity.rs` (1,822p) vs `claude_code.rs` (2,781p): 32 identical >=10-line windows (e.g. `antigravity.rs:542-551` vs `claude_code.rs:2111-2120`).
  - `src/kubeadp-agent/src/engine/claude_code.rs` vs `opencode.rs` (2,287p): 20 identical windows (e.g. `claude_code.rs:694-703` vs `opencode.rs:674-683` — both calling `sessions_api::deliver_message`).
  - `src/kubeadp-agent/src/engine/antigravity.rs` vs `opencode.rs`: 8 identical windows (e.g. `antigravity.rs:177-193` vs `opencode.rs:549-565`).
  - All three together: 5 identical windows (e.g. `antigravity.rs:1423-1433`, `claude_code.rs:1537-1547`, `opencode.rs:1454-1464` — quota ledger snapshot fallback).
  - Also `let _ = Capability::Emulated;` no-op copied in both `antigravity.rs:1591` and `opencode.rs:1655`.
- **Same:** Session delivery wrapping, quota ledger fallback, capability table building, env/auth status plumbing, command launch error wrapping.
- **Differs:** Actual CLI argv, stream format parsing, native vs emulated session transport. Those differences are intended.
- **Consolidation:** Shared helpers on `engine/mod.rs` (or default `Engine` trait methods) for quota snapshot lookup, session message delivery, and launch error mapping.

### 3. Parallel Sandbox Backends: gVisor vs Kata (~800–1,200 lines)
- **Paths:** `src/kubeadp-agent/src/sandbox/backend_gvisor.rs` (1,486p / 1,871t) and `src/kubeadp-agent/src/sandbox/backend_kata.rs` (1,618p / 1,325t).
- **Same:** Both construct OCI `config.json` specs, bind-mount workspaces/tmpfs/hidden paths, apply env allow-lists, wire `init_shim`/`relay`, and manage lifecycle/cleanup.
- **Differs:** Runtime binary (`runsc` vs Kata runtime), VM/kernel flags, networking/vsock setup. Those differences are intended.
- **Consolidation:** Shared OCI spec builder in `sandbox/oci.rs` with small backend-specific hooks.

### 4. Duplicate A2A Delivery Server & Wiring (`worker/a2a.rs` vs `orchestrate/a2a.rs`, ~500–700 lines)
- **Paths:** `src/kubeadp-agent/src/worker/a2a.rs` (1,109p / 1,953t) and `src/kubeadp-agent/src/orchestrate/a2a.rs` (857p / 1,332t).
- **Same:** Both define `POST /api/v1/a2a/deliver` (`worker/a2a.rs:1111`, `orchestrate/a2a.rs:738` and `:831`!), validate auth/ingress, enqueue into `core::a2a::inbox`, and report delivery outcomes.
- **Differs:** Target lookup (job row vs session state) and injection trigger. Intended.
- **Consolidation:** One shared `a2a_deliver_router` parameterized by a small `DeliverTarget` resolver.

### 5. `server/sessions.rs` Repeated Handler Boilerplate (20 dup windows, ~250–350 lines)
- **Paths:** `src/kubeadp-agent/src/server/sessions.rs` (1,800p), e.g. lines `411-421` vs `724-734`.
- **Same:** Session lookup, error-to-HTTP-status conversion, `spawn_blocking` wrappers, JSON envelope construction.
- **Consolidation:** Extract small handler helper functions.

### 6. `state/jobs.rs` Repeated SQLite Column Lists & Row Mapping (14 dup windows, ~120–180 lines)
- **Paths:** `src/kubeadp-agent/src/state/jobs.rs` (610p), e.g. lines `24-33` vs `133-142`; also `core/antigravity_conversations.rs:374-383` vs `state/jobs.rs:598-607`.
- **Same:** Identical column lists and `row.get(...)` sequences repeated across queries.
- **Consolidation:** Single `const JOB_COLUMNS` and `fn row_to_job(row) -> Result<JobMetadata>`.

### 7. `mcp_a2a/mod.rs` Repeated Tool Boilerplate (13 dup windows, ~150–250 lines)
- **Paths:** `src/kubeadp-agent/src/mcp_a2a/mod.rs` (1,284p), e.g. lines `363-372` vs `424-433`.
- **Same:** Delivery-socket HTTP call setup, error formatting, JSON tool result encoding across 7 MCP tools.
- **Consolidation:** Single `call_delivery_socket` helper.

### 8. `core/commands/` Cross-File Duplication (~150–250 lines)
- `core/commands/projects.rs:68-83` vs `core/workspace_layout.rs:149-160` (8 dup windows): project directory resolution and legacy symlink handling.
- `core/commands/commit.rs:35-48` vs `core/commands/discard.rs:235-246` (5 dup windows): worktree/job validation before git mutation.
- `core/commands/diff.rs:96-105` vs `core/commands/export.rs:263-272` (5 dup windows): git diff argument building and truncation.
- `core/commands/log.rs:12-21` vs `server/mod.rs:1910-1919` (2 dup windows): byte-offset log slice reading.

### 9. `engine/emulate.rs` vs `engine/emulate/queue.rs` (7 dup windows, ~60–100 lines)
- **Paths:** `src/kubeadp-agent/src/engine/emulate/queue.rs:203-218` vs `src/kubeadp-agent/src/engine/emulate.rs:1332-1342`.
- **Same:** Paused-job message queue inspection/enqueue logic.

### 10. `core/access_token.rs` vs `core/run_creds.rs` (3 dup windows, ~100–150 lines)
- **Paths:** `src/kubeadp-agent/src/core/access_token.rs:265-274` vs `src/kubeadp-agent/src/core/run_creds.rs:780-789`.
- **Same:** Private tmpfs directory creation (`0700`/`0600`), atomic write, and safe cleanup.
- **Consolidation:** Shared tmpfs secret-dir helper.

### 11. `core/runner.rs` vs `engine/claude_code/stream_json.rs` (2 dup windows, ~30–50 lines)
- **Paths:** `src/kubeadp-agent/src/core/runner.rs:658-667` vs `src/kubeadp-agent/src/engine/claude_code/stream_json.rs:137-146`.
- **Same:** Output line / stream-json handling snippet.

### 12. Within-File Duplication Hotspots
- `src/kubeadp-agent/src/core/git.rs`: 3 dup windows (`2071-2084` vs `2632-2645`).
- `src/kubeadp-agent/src/core/quota/ledger.rs`: 3 dup windows (`158-167` vs `232-241`).
- `src/kubeadp-agent/src/orchestrate/session.rs`: 3 dup windows (`332-341` vs `360-369`).
- `src/kubeadp-agent/src/core/runner.rs`: 2 dup windows (`1826-1835` vs `1915-1924`).
- `src/kubeadp-agent/src/core/a2a/receive.rs`: 2 dup windows (`408-417` vs `777-789`).
- `src/kubeadp-agent/src/engine/claude_code.rs`: 2 dup windows (`1164-1173` vs `1190-1199`).
- `src/kubeadp-agent/src/orchestrate/pty.rs`: 2 dup windows (`421-430` vs `439-448`).
- `src/kubeadp-agent/src/orchestrate/workspaces.rs`: 2 dup windows (`279-288` vs `344-353`).

## Cross-Language Duplication (Rust ↔ Go)

| Concept | Rust Location | Go Location | Notes |
|---|---|---|---|
| **Secret masking regexes** | `src/kubeadp-agent/src/logging.rs:72-103` | `internal/logging/logging.go` (referenced directly in comment) | 11 compiled regexes manually kept identical. Could be generated from one shared spec file. |
| **Cause normalization regexes** | `src/kubeadp-agent/src/logging.rs:106-116` | `internal/logging/rate.go` (referenced directly in comment) | Timestamp/UID/hex/digits normalization mirrored manually. |
| **Start options / job JSON schema** | `src/kubeadp-agent/src/core/args.rs`, `server/mod.rs` (`StartRequest`) | `api/v1alpha1/job_types.go`, `internal/controller/job_direct_submit.go` | Must stay aligned; no shared schema source. |
| **Engine IDs & display names** | `src/kubeadp-agent/src/core/mod.rs:60-78` | `api/v1alpha1/`, `ui/src/assets/engines/paths.ts` | Three languages define `antigravity`, `claude-code`, `opencode`. |
| **Structured log field names** | `src/kubeadp-agent/src/logging.rs:6-14` | `internal/logging/` | Field names mirrored manually. |
| **Agent HTTP route contract** | `src/kubeadp-agent/src/server/mod.rs`, `server/sessions.rs` | `internal/server/`, `internal/controller/` | Client/server contract mirrored manually. |
