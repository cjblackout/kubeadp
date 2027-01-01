# Consolidation Design A (Round 2) — Work Packages

Each package is independently revertable, keeps new/changed lines **<= ~1,500** (excluding pure moves/deletions), leaves all CI gates green, and never mixes production code with its test rewrite in the same commit.

## Ordered Work Packages

| WP | Scope (Paths) | New Module(s) | Deleted / Replaced | Proof (Contracts & Tests) | +New / -Del | Risk | Deps | Parallel |
|---|---|---|---|---|---:|---|---|---|
| **WP-01** | Dead shims & decided removals (`orchestrate/lib.rs`, `core/migrations.rs`, `worker/server.rs`, `orchestrate/entry.rs` & `worker` subcommand, 3 dead UI components, 12 unused `client.ts` methods) | None | Standalone `worker`/`orchestrator` subcommands (decided), shims, dead UI | `go-gates`, `cargo-gates`, `tests/ui`, `39-agent-hosts` | +60 / -1,900 | Low | None | WP-02, WP-03 |
| **WP-02** | Decided Go removals (`api/v1alpha1/` `spec.orchestrator`, `internal/controller/orchestrator*.go` ConfigMap fallback, `agent_controller.go` legacy secret cleanup) | None | `spec.orchestrator` alias, ConfigMap session fallback (decided, 2026.12.1 required first) | `crds.json`, `helm template`, `39-agent-hosts`, `J7-01..09` | +40 / -1,150 | Med | None | WP-01, WP-03 |
| **WP-03** | Single CRD tree & ops docs dedup (`deploy/crds/`, `docs/{releasing,upgrading,troubleshooting}.md`, `website/docs/operations/*`) | Link stubs in `docs/` | `deploy/crds/` (after approval), dup ops guides | `crds_diff.txt`, `docs.yml`, `check-examples.py` | +220 / -26,100 | Low | Approval (CRD dir, docs) | WP-01, WP-02 |
| **WP-04** | Rust `run::a2a` (**measured**: `examples/round2/rust-a2a-deliver.rs`) replacing `worker/a2a.rs` + `orchestrate/a2a.rs` | `src/run/a2a.rs` | `worker/a2a.rs`, `orchestrate/a2a.rs`, `AgentRuns` glue | All 31 `worker/a2a` tests + `orchestrate/a2a` tests, `33-a2a-sessions` | +674 / -1,966 | Med | WP-01 | WP-05, WP-07 |
| **WP-05** | Rust `run::lifecycle` termination & shared spawn (**measured slice**: `kill.rs` + shared spawn/identity/prompt/cooldown) | `src/run/lifecycle.rs` | `core/commands/kill.rs`, dup helpers in `runner.rs`/`session.rs` | `kill` tests, `J2-06/08/09`, `J5-07` | +370 / -750 | Med | WP-01 | WP-04, WP-07 |
| **WP-06** | Rust `server/mod.rs` single router + OpenAPI emitter → **generated Go client** (`internal/kubeadp/`) | `api_v1_router`, generated `internal/kubeadp` | Duplicate `router_with_rc`, hand-written `internal/kubeadp/*.go` | `http_routes.json`, `12-parity`, `go-gates`, `cargo-gates` | +650 / -3,600 | Med | WP-04 | WP-08 |
| **WP-07** | Go `RunReconciler` shared skeleton (**measured**: `examples/round2/go-run-reconcile.go`) + `JobAdapter` / `SessionAdapter` | `controller/run_reconciler.go`, `job_adapter.go`, `session_adapter.go` | Shared skeleton in `job_controller.go`, `agentsession_{controller,apply}.go` | `conditions.json`, `events.txt`, `J1..J8`, `39-agent-hosts` | +302 (+adapters) / -1,450 net est. | High | WP-02 | WP-04, WP-05 |
| **WP-08** | Go `agent_pod.go` (`pod_builder` + `server_builder`) & `run_delivery.go` (`access_token` + `run_creds`) | `controller/agent_pod.go`, `controller/run_delivery.go` | Parallel pod/delivery helpers | `k8s_objects.txt`, `10-security`, `40-run-creds` | +700 / -1,300 | Med | WP-02 | WP-06 |
| **WP-09** | Go `[]RouteSpec` (`server.go` + `authz.go`) + shared `a2a_auth.go` + proxy/CRUD helpers | `server/routes.go`, `handlers/a2a_auth.go` | Dual route/authz lists, 4x A2A auth copies, 2x `recordAudit` | `routes.json`, `08-rest-authz`, `22-audit`, `29-a2a-messages` | +550 / -1,600 | Med | WP-06 | WP-10 |
| **WP-10** | Rust `sandbox/oci.rs` shared OCI builder (`backend_gvisor.rs` + `backend_kata.rs`) | `sandbox/oci.rs` | Duplicate OCI JSON/mount/env builders (**policy/seccomp/relay untouched**) | `sandbox` tests, `10-security` (runc/gVisor/Kata) | +480 / -1,100 | High | WP-05 | WP-09 |
| **WP-11** | Rust `run::a2a::tests` & Go `job_state_test.go` table rewrites (separate test-only commits!) | `TestEnv` + table helpers | Repeated setup boilerplate (0 dropped cases) | Coverage >= phase 0; all 31 Rust + 10 Go cases pass | +1,200 / -2,000 | Low | WP-04, WP-07 | WP-12 |
| **WP-12** | Console list/form consolidation (`ui/src/pages/`, `ui/src/forms/`, `ui/src/api/client.ts`) | `<ResourceListPage>`, `<ResourceFormRoute>`, `buildListQuery()` | 8 bespoke list pages, 14 thin Create/Edit wrappers, dup query builders | `console-routes.json`, `form-fields.json`, Vitest, CI `tests/ui` | +800 / -3,400 | Low | WP-01 | WP-11 |
| **WP-13** | Remaining `run::lifecycle` migration (`start.rs`, `retry.rs`, `runner.rs`, `orchestrate/session.rs` decomposition) + `engine/base.rs` | `run/{start,retry,monitor,session_driver}.rs`, `engine/base.rs` | Monolithic `runner.rs`/`session.rs` | `12-parity`, `18-engine-native`, `33-a2a-sessions`, `J1..J7` | *(size not known until prototyped)* | High | WP-05, WP-10 | None |
| **WP-14** | Test suite consolidation (retire duplicate `run-tests.sh` monoliths; keep CI `tests/ui`; decide `tests/stress` vs `tests/system` + `e2e/`) | Unified fixtures & table cases | Duplicate mocks & generated `.sh` loops | Full stress + journey + `tests/ui` round (0 skips) | *(size not known until decided)* | Med | WP-11, Approval | None |

## Execution Order

1. **Wave 1 (decided removals & low risk):** `WP-01`, `WP-02`, `WP-03`.
2. **Wave 2 (measured ONE RUN core):** `WP-04` (`run::a2a`), `WP-05` (`run::lifecycle` kill/spawn), `WP-07` (`RunReconciler`).
3. **Wave 3 (contracts & pod/route unification):** `WP-06` (generated Go client), `WP-08`, `WP-09`, `WP-10`.
4. **Wave 4 (tests, UI & remaining unknown scope):** `WP-11`, `WP-12`, `WP-13`, `WP-14` → final full green round.
