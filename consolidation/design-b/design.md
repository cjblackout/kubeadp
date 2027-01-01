# Design B (Round 2) — Thin Edges

Base commit: `a220c3d21153`.
Core rule: **behaviour lives in exactly one layer; every other layer is a thin edge that only translates or passes through.**

## 1. Where Thin Edges Holds vs. Where It Does Not

| Boundary | Thin Edge? | What Passes Through | Where It Does NOT Hold (Must Stay Explicit) |
|---|---|---|---|
| **Engine adapters** (`rust_engines.rs`) | **Yes** | `EngineAdapter` builds `LaunchPlan` and parses raw lines into one `EngineEvent` enum. `UnifiedEngine` computes transcript, log, usage, quota, status, todo, result, pause/fork/revert/compact/auth once. | Real CLI/transport protocols (`claude` `stream-json` live stdin, `opencode serve` HTTP/SSE, `antigravity` conversation SQLite DB) and remote-control observers stay per engine. |
| **Operator REST proxy** (`go_handlers_proxy.go`) | **Yes (reads/inspections/auth)** | After SAR authz + Agent URL validation + server-identity Secret lookup, `WorkerProxy` streams HTTP/SSE/tar verbatim via `httputil.ReverseProxy` — zero decode/encode. | `JobActions` append `ActionRequest` to etcd; `QuotaV2` reads `Agent.status.quota`; `Export?commitMessage=` needs commit SAR + CSRF + controller wait; WS terminals & share links; `Agent/Job/Session` CRUD validation. |
| **`kubeadp-cli`** | **Yes (HTTP surface)** | Generated from the operator OpenAPI route table (no hand-written per-route request/response code). | Interactive TTY raw-mode WebSocket attach (`terminal.rs`) and local kubeconfig/login token storage (`auth.rs`, `config.rs`). |
| **Console** (`ui_agent_kind.tsx`) | **Yes (list/detail/form chrome)** | One `KindSpec` per resource drives `ResourceListPage`, `ResourceDetailPage`, `SchemaForm` (backed by `/api/v1/schemas/{kind}`). | Custom domain widgets: `AgentWorkerTabs` (765L), `QuotaPanel` (646L), `TerminalPanel` (249L), `LogScreen` (520L), `AgentMessagingPage` rule/audit UI. |
| **A2A mesh control plane** | **Partial** | Daemon `a2a_deliver_router` is a thin authenticated enqueue into `a2a_message`. | Policy evaluation (deny-wins), audit recording, and per-engine hook/tool/idle-turn injection are core domain logic. |

## 2. Decided Changes Applied (No Longer Open Questions)

| Decision | How Design B Handles It (2026.12.1 Upgrade Path) |
|---|---|
| **Suspending an Agent with `Queued` jobs stays allowed** | `WorkerProxy.SetAgentSuspend` checks only `Running`, `Pending`, and `""` (`examples/round2/go_handlers_proxy.go`). |
| **CI test suite is `tests/ui`** | `tests/ui` stays the gated Playwright suite in CI; `tests/system/ui` folds into it without losing specs. |
| **Remove `spec.orchestrator`** | Dropped from Go structs and `charts/kubeadp/crds`. Upgrade requires 2026.12.1 first: **pre-upgrade check** in `preflight` (and Helm pre-upgrade hook) rejects/reports any `Agent`/`AgentTemplate` still carrying `spec.orchestrator` before the CRD drops it, so no 2026.12.1 object silently loses data. |
| **Remove ConfigMap session fallback** | Deletes `orchestrator.go` / `orchestrator_reconcile.go` ConfigMap rendering; all supported 2026.12.1+ agent images advertise `sessions.apply`. `AgentSessionReconciler` uses only `PUT/DELETE /api/v1/sessions/{name}`. |
| **Remove `worker` and `orchestrator` subcommands** | Deleted from `src/bin/kubeadp-agent.rs`, `worker/entry.rs`, and `orchestrate/entry.rs`. Only `kubeadp-agent run` with `KUBEADP_HOSTS` remains (2026.12.1 controller already emits `run` + `KUBEADP_HOSTS`). |

## 3. Fate of Every Present Module Over 1,000 Production Lines

Script-counted (`api/`, `cmd/`, `internal/`, `src/kubeadp-agent/src/`, `ui/src/` excluding generated/tests).

### 3.1 Rust (20 modules > 1,000 prod lines)

| Present Module | Prod Lines | Fate in Design B (Thin Edges) |
|---|---:|---|
| `src/engine/claude_code.rs` | 2,781 | Shrinks to thin `ClaudeAdapter` (~800–1,050p): `stream-json` live stdin, MCP config, RC state-file observer. Auth/compact/quota/derivation move to `UnifiedEngine`. |
| `src/core/job.rs` | 2,728 | Split cleanly: data structs + `JobStatus` stay in `core/job.rs` (~500p); log/status/usage/error classification moves to `engine::derive` (computed once from `EngineEvent`); SQL row mapping stays in `state/jobs.rs`. |
| `src/server/mod.rs` | 2,692 | One `api_v1_router` replaces duplicate `router_with_rc`; emits OpenAPI spec for Go client + `kubeadp-cli`; repetitive handler wrappers collapse into one `cmd_handler` macro/helper. |
| `src/cli/kubeadp_cli.rs` | 2,453 | **Replaced by route-table-generated CLI** from OpenAPI JSON; only `auth`, `config`, and `terminal` stay hand-written. |
| `src/engine/opencode.rs` | 2,287 | Shrinks to thin `OpenCodeAdapter` (~750–950p): `serve` HTTP/SSE bridge, models cache, device-code login server. Auth/compact/quota/derivation move to `UnifiedEngine`. |
| `src/engine/antigravity.rs` | 1,822 | Shrinks to thin `AntigravityAdapter` (~550–700p): CLI argv, conversation ID recovery, witness instructions, RC terminal observer. Auth/compact/quota/derivation move to `UnifiedEngine`. |
| `src/server/sessions.rs` | 1,800 | Stays as session API owner, reduced by moving duplicated lookup/`spawn_blocking`/JSON error mapping into one request wrapper. |
| `src/core/reposync.rs` | 1,733 | **Stays** (standalone git sync daemon required by pod architecture); shares git-exec helper with `core/git.rs`. |
| `src/core/config.rs` | 1,728 | **Stays** as single runtime config owner after dropping removed `AGENT_RUN_*` / `worker`-only keys; TOML mapping merges from `config_file.rs`. |
| `src/sandbox/backend_kata.rs` | 1,618 | Shrinks to Kata-specific VM/vsock/kernel hook; OCI `config.json`, mounts, env allow-list, relay wiring move to `sandbox/oci.rs`. |
| `src/sandbox/backend_gvisor.rs` | 1,486 | Shrinks to `runsc`-specific flags/hook; shared OCI builder moves to `sandbox/oci.rs`. |
| `src/engine/emulate.rs` | 1,355 | **Replaced** by `UnifiedEngine` in `examples/round2/rust_engines.rs` (544L total incl. `mod.rs` + `capability.rs`). |
| `src/mcp_a2a/mod.rs` | 1,284 | **Stays** (stdio MCP server required for sandboxed runs); collapses 7 tool handlers onto one `call_delivery_socket` call. |
| `src/orchestrate/entry.rs` | 1,205 | **Deleted** (standalone `orchestrator` subcommand removed per user decision); `daemon.rs` owns `run`. |
| `src/core/a2a/client.rs` | 1,201 | **Stays** as single outbound A2A relay HTTP client to operator server. |
| `src/core/commands/gc.rs` | 1,192 | **Stays** (job/worktree/log/Antigravity retention GC); uses `JobStore` and `SecretDir::sweep_kind`. |
| `src/sandbox/policy.rs` | 1,122 | **Stays** verbatim in security semantics (read-only root, hidden tokens, env allow-list, hard-denies); cannot be weakened. |
| `src/core/commands/retry.rs` | 1,099 | **Stays** (retry/resume + compact-before-retry); calls `derive::*` instead of engine-specific parsing. |
| `src/core/a2a/policy.rs` | 1,086 | **Stays** (offline deny-wins A2A policy bundle evaluation). |
| `src/engine/opencode/serve.rs` | 1,032 | **Stays** as OpenCode's real headless HTTP/SSE transport backend (protocol cannot be generalized). |

### 3.2 Go (15 modules > 1,000 prod lines)

| Present Module | Prod Lines | Fate in Design B (Thin Edges) |
|---|---:|---|
| `internal/controller/job_controller.go` | 2,376 | **Stays** as single `JobReconciler` owner; delegates state transitions to `job_state.go` and artifact delivery to `ReconcileRunArtifact`. |
| `internal/controller/agent_controller.go` | 2,272 | **Stays** as single `AgentReconciler` owner; drops `spec.orchestrator` fallback and ConfigMap session sync (decided). |
| `internal/controller/server_builder.go` | 1,497 | Merged with `pod_builder.go` into one `BuildAgentPod` builder (no overlapping container/env/CA paths). |
| `api/v1alpha1/agent_types.go` | 1,338 | **Stays** (authoritative CRD schema); drops deprecated `Spec.Orchestrator`. |
| `internal/controller/job_sync.go` | 1,239 | **Dissolved** into `job_controller.go` + `decideJobState` using `status.worker` snapshot (no second state machine). |
| `internal/kubeadp/fake/worker.go` | 1,231 | Test-only fake; shrinks to match slimmed controller-only `internal/kubeadp` client. |
| `internal/server/types/types.go` | 1,202 | Shrinks drastically because pass-through worker endpoints no longer decode/encode DTOs; remaining K8s CR responses embed CRD specs. |
| `internal/server/handlers/job_handler.go` | 1,183 | Splits: reads/inspections move to `WorkerProxy` (`go_handlers_proxy.go`); CRUD moves to `ObjectHandler[T,L]`; Create/Access/Stop/Logs stay explicit. |
| `internal/controller/pod_builder.go` | 1,164 | Merged into `BuildAgentPod` with `server_builder.go`. |
| `internal/server/handlers/roles_handler.go` | 1,114 | **Stays** (native K8s `Role`/`ClusterRole` RBAC management + `available` toggle — not a pass-through). |
| `internal/controller/quota_gate.go` | 1,072 | **Stays** (start-rate + provider quota v2 admission gate — core operator policy). |
| `internal/controller/access.go` | 1,069 | **Stays** (per-run `Role`/`RoleBinding` reconciliation — core security boundary). |
| `api/v1alpha1/job_types.go` | 1,062 | **Stays** (authoritative CRD schema & action vocabulary). |
| `internal/server/server.go` | 1,057 | Replaced by single `[]RouteSpec` table binding route + SAR rule + `WorkerProxy`/`ObjectHandler` in one pass. |
| `internal/kubeadp/jobs.go` | 1,011 | **Mostly deleted** for REST pass-through; remaining controller-only calls generated from Rust OpenAPI JSON. |

### 3.3 Console / UI (4 modules > 1,000 prod lines)

| Present Module | Prod Lines | Fate in Design B (Thin Edges) |
|---|---:|---|
| `ui/src/api/client.ts` | 2,976 | Worker/job inspection DTOs generated from OpenAPI JSON; single `buildListQuery()` + `request()` replaces repeated fetch wrappers. |
| `ui/src/mocks/data.ts` | 1,472 | Test mock fixture; stays compact alongside `tests/ui` CI suite (cannot drop fixture coverage). |
| `ui/src/mocks/handlers.ts` | 1,408 | Shrinks via generated route handlers mirroring `RouteSpec` + `WorkerProxy`. |
| `ui/src/pages/AgentDetailPage.tsx` | 1,208 | **Replaced** by `AGENT_DETAIL_SPEC` in `examples/round2/ui_agent_kind.tsx` (191L incl. form sections) + shared `ResourceKindView`. |

## 4. Measured Behaviour Mapping for the Three Round-2 Proofs

All three examples live in `consolidation/design-b/examples/round2/` and were counted with `wc -l`:

| Proof | Replaced Files (Script-Counted) | New File (`wc -l`) | Remaining Specific Code | Total New | Measured Ratio |
|---|---|---:|---|---:|---:|
| **Rust engines** | `mod.rs` (970) + `capability.rs` (334) + `emulate.rs` (1,355) + `antigravity.rs` (1,822) + `claude_code.rs` (2,781) + `opencode.rs` (2,287) = **9,549p** | `rust_engines.rs` (**544L**) | 3 thin `EngineAdapter` impls (~2,100–2,700p) | **2,644–3,244p** | **27.7%–34.0%** |
| **Go handlers + `internal/kubeadp`** | 10 job/session/agent handlers (**5,488L**) + `internal/kubeadp` non-fake (**2,789L**) = **8,277L** | `go_handlers_proxy.go` (**363L**) | Stateful CR/WS/share handlers + slim controller client (~2,970–3,620L) | **3,333–3,983L** | **40.3%–48.1%** |
| **UI Agent detail + form** | `AgentDetailPage.tsx` (1,208) + `AgentForm.tsx` (477) + 5 exclusive widgets (1,777) = **3,462L** | `ui_agent_kind.tsx` (**191L**) | 5 custom widgets (**1,777L**) + shared `ResourceKindView` (~180L, 1-time) | **2,148L** | **62.0%** |

### Behaviour Completeness Check (Zero Dropped Behaviours)

- **Rust (`rust_engines.rs`):** `EngineEvent` derivation (`log_entries`, `usage`, `todos`, `conversation_id`, `final_result`, `final_error`, `classify_exit`), `CapabilityTable` (`ENDPOINTS`, `EMULATED_KEYS`, `inject_channels`, `with_emulated`), `EngineRunRegistry`, `UnifiedEngine` (`interrupt`, `pause`/`resume` + queue drain + finished-job guard, `fork` w/ symlink-cycle-safe git copy, `revert`, `compact` w/ starting-retry guard, `auth_set_credentials`/`auth_delete_credentials`/`auth_status`, `refresh_quota` ledger fallback, `todo_for`), `EngineRegistry` (`build`, `resolve` w/ `normalize_engine`, `capabilities`). **0 behaviours dropped.**
- **Go (`go_handlers_proxy.go`):** All 26 pass-through agent/job routes (`WorkerProxyRoutes`) with URL domain validation, server-identity Secret lookup, bearer forwarding, SSE immediate flush, 20s query timeout; all 14 `JobActionTable` mutations with required-field check & optional controller-result wait; `QuotaV2` (cached status); `Export` (`tar`/`patch` validation, CSRF, commit SAR, pending-commit dedupe, controller wait); `SetAgentSuspend` (decided: allows `Queued` jobs). WS terminals, share links, and CR CRUD remain explicit. **0 behaviours dropped.**
- **UI (`ui_agent_kind.tsx`):** All 6 `AGENT_FORM_SECTIONS` (identity, runtime/engine, storage, worker/limits, sessions/messaging, pod/credentials), all 4 header actions (suspend/resume, update now, edit, delete w/ confirm), all 9 tabs (overview, jobs, sessions, worker, quota, terminal, logs, access, yaml) + all 5 exclusive domain widgets kept intact. **0 behaviours dropped.**
