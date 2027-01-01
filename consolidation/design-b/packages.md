# Work Packages (Round 2) — Design B (Thin Edges)

Every package is independently revertible, targets **<= 1,500 new/changed lines** (excluding pure moves and deletions), keeps all CI gates green, and never mixes two areas unless noted.

| WP | Area | Scope (Paths) | New Modules | Deleted / Replaced | Proving Contracts & Tests | New/Chg | Del | Risk | Deps | Parallel |
|---|---|---|---|---|---|---:|---:|---|---|---|
| **B1** | Go/Docs | `deploy/crds/`, `charts/kubeadp/crds/`, `Makefile` | — | Duplicate `deploy/crds/` | `crds.json`, `helm lint` | ~40 | 25,225 (gen) | Low | Approval | B2, B3 |
| **B2** | Go | `api/v1alpha1/`, `internal/controller/orchestrator*.go`, `cmd/kubeadp/preflight.go` | Pre-upgrade check for `spec.orchestrator` | **Decided:** `spec.orchestrator` + ConfigMap session fallback | `crds.json`, upgrade test from 2026.12.1 snapshot | ~180 | ~1,100 | Med | None | B1, B3 |
| **B3** | Rust | `src/bin/kubeadp-agent.rs`, `orchestrate/entry.rs`, `worker/entry.rs`, 5 shims | — | **Decided:** `worker` & `orchestrator` subcommands + shims + `orchestrate/lib.rs` | `cargo-gates`, stress #39 | ~90 | ~1,460 | Med | None | B1, B2 |
| **B4** | Rust | `src/kubeadp-agent/src/engine/` (step 1: `UnifiedEngine` + `derive`) | `rust_engines.rs` design (544L) | `engine/mod.rs`, `capability.rs`, `emulate.rs` | `engine_capabilities.json`, `test_proof_rust.md` | ~600 | ~2,659 | High | B3 | B5 |
| **B5** | Rust | `src/kubeadp-agent/src/engine/{antigravity,claude_code,opencode}.rs` | 3 thin `EngineAdapter` impls | Shared auth/compact/quota/parse blocks | Parity #12, journeys `j1`–`j6`, `j15` | ~1,400/adapter | ~6,890 | High | B4 | — |
| **B6** | Rust | `src/kubeadp-agent/src/server/mod.rs`, `openapi.rs` | Single `api_v1_router` + OpenAPI emitter | Duplicate `router_with_rc` | `http_routes.json`, conformance tests | ~520 | ~800 | Low | B3 | B7 |
| **B7** | Rust | `src/kubeadp-agent/src/cli/kubeadp_cli.rs` | Generated CLI from OpenAPI JSON | Hand-written per-route CLI wrappers | `cli_commands.json`, stress #09 | ~450 | ~1,600 | Med | B6 | B8 |
| **B8** | Rust | `src/kubeadp-agent/src/sandbox/` | `sandbox/oci.rs` | Duplicated OCI/mount/env in gVisor/Kata | `sandbox-probe`, security #10 (27 cases) | ~650 | ~1,450 | High | B3 | B7 |
| **B9** | Go | `internal/server/routes.go`, `authz.go`, `handlers/` | `WorkerProxy` (`go_handlers_proxy.go`: 363L) | `agent_worker.go`, `job_session_handler.go`, `job_actions.go` proxy/table | `routes.json`, `test_proof_go.md`, stress #08 | ~550 | ~1,966 | Med | B6 | B10 |
| **B10** | Go | `internal/kubeadp/` | Slim generated controller-only client | REST-only methods from `internal/kubeadp` | `go-gates`, `coverage.go` | ~450 | ~2,100 | Med | B6 | B9 |
| **B11** | Go | `internal/server/handlers/{job,agent,agentsession}_handler.go` | `ObjectHandler[T,L]` | Repeated CRUD boilerplate (keeps `Suspend` allowing `Queued`) | `routes.json`, handler tests | ~850 | ~1,500 | Med | B9 | B12 |
| **B12** | Go | `internal/controller/{job_sync,job_controller,pod_builder,server_builder}.go` | Single `BuildAgentPod`, dissolved `job_sync` | Overlapping pod builders & duplicate job loop | `conditions.json`, `env_vars.txt`, journeys `j1`–`j5` | ~1,300 | ~3,500 | High | B2, B10 | B11 |
| **B13** | UI | `ui/src/pages/AgentDetailPage.tsx`, `AgentForm.tsx`, `components/ResourceKindView.tsx` | `ResourceKindView` + `AGENT_DETAIL_SPEC` (`ui_agent_kind.tsx`: 191L) | `AgentDetailPage` (1,208L), `AgentForm` (477L) | `console-routes.json`, `form-fields.json`, **`tests/ui`** | ~420 | ~1,685 | Med | B9 | B14 |
| **B14** | UI | Remaining `ui/src/pages/`, `forms/`, `api/client.ts` | Per-kind specs + generated DTOs | 8 list pages, 15 Create/Edit wrappers, `registry/*.ts` | `form-fields.json`, Vitest, **`tests/ui`** | ~1,300/step | ~8,000 | Med | B6, B13 | B15 |
| **B15** | Tests | `internal/server/handlers/job_actions_test.go`, `src/engine/emulate.rs` tests | Shared fixtures (`newActionTestEnv`, `EmulateFixture`) | Duplicated per-case setup | `test_proof_go.md` (23/23), `test_proof_rust.md` (17/17) | ~1,200 | ~2,458 | Low | B4, B9 | B14 |
| **B16** | Docs | `docs/`, `website/docs/` | Canonical `website/docs/operations/*` | Duplicate `docs/` guides, old `worker`/`orchestrator` docs | `doc-topics.json`, `check-examples.py` | ~700 | ~5,000 | Low | B2, B3 | B14–B15 |

## Execution Rules

- **Separate commits** for moves vs. logic changes; **never** change a test and the code it covers in the same commit.
- **Contract diff** against `consolidation/{go,rust,rest}/contracts/` after every package.
- **Stop and revert** after 3 failed gate attempts on the same package.
- **CI UI gate** is `tests/ui` (decided); full stress + journey + `tests/ui` round required before release.
