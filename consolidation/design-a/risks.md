# Consolidation Design A (Round 2) — Risks & Remaining Approvals

## 1. Ten Greatest Risks

| # | Risk | Category | Impact | How It Is Checked |
|---|---|---|---|---|
| **1** | **Unmeasured remainder in `start`/`retry`/`runner`/`session` and UI** — actual line counts may exceed estimates when full pipelines are written | Budget / Scope | Consolidation stalls mid-release | Measure `WP-04` (`run::a2a`) and `WP-05` (`kill`) first; gate `WP-13`/`WP-14` on real `wc -l` prototypes |
| **2** | **2026.12.1 upgrade break after removing `spec.orchestrator`, ConfigMap fallback & `worker`/`orchestrator` subcommands** | Upgrade | Old manifests or unrolled pods fail | Pre-upgrade doc + check refusing `spec.orchestrator`; test upgrading a real 2026.12.1 snapshot (`state.sqlite` migrations 1..18 untouched) |
| **3** | **Race in unified `RunA2A` (`worker/a2a` + `orchestrate/a2a`)** — mixing `OneShot` (`seen` cache + `last_interrupt` + wake gate) and `Interactive` (budget + `interrupt_pending`) paths | Race | Double-resume, lost wake, or wrong engine channel | Run all 31 mapped `worker/a2a` tests incl. `concurrent_ladder_passes_resume_exactly_once`, plus `33-a2a-sessions` |
| **4** | **PID reuse / wrong-generation kill in `terminate_run`** — dropping any of the 4 `retry_count` checks or `ProcessIdentity` start-time verification | Safety | Kills an unrelated process or a newer retry attempt | Keep every check verbatim (`examples/round2/rust-run-lifecycle.rs`); run `kill` tests + `J2-06/09` |
| **5** | **Generated Go client drift vs Rust daemon** — missing `Agent-Run-Log-Offset` header, `429 Retry-After`, or `501 unsupported` code | API contract | Silent breakage in log tailing or quota refresh | Regenerate in CI and diff against `http_routes.json`; run `12-parity` + `J1/J2/J9` |
| **6** | **Sandbox isolation regression in shared `sandbox/oci.rs`** — accidental env leak (`KUBEADP_API_TOKEN`, `KUBEADP_GIT_*`) or missing seccomp rule | Security | Credential exposure or container escape | Keep `sandbox/{policy,seccomp,relay}.rs` verbatim; run `10-security` across `runc`, `gVisor`, `Kata` |
| **7** | **Default-deny RBAC gap in `[]RouteSpec`** — route marked `MeshOnly` wrongly or mismatched `Verb`/`Subresource` | Security | Unauthorized access or broken legitimate caller | Test every registered chi route against `consolidation/go/contracts/routes.json` and run `08-rest-authz` |
| **8** | **Subtle `RunReconciler` ordering bug** — moving finalizer add *after* status mutation (causes `r.Update` to wipe status) or bypassing `WorkerReachable` gate | Race / Correctness | Lost status updates or request storms on unreachable agent | Keep step ordering documented in `go-run-reconcile.go` (steps 1–10); run `J5-04`/`J5-07`/`39-agent-hosts` |
| **9** | **Test-case drop when rewriting `worker/a2a::tests` (31 tests) or `job_state_test.go` (10 tests)** | Quality | Regressions slip into 2026.12.2 | Require 1-to-1 case-mapping table (`budget.md` §4) in every test PR; coverage >= phase 0 |
| **10** | **A2A mesh auth/audit regression while consolidating `a2a_auth.go`** — weakened `TokenReview` extras check or dropped audit row | Security | Cross-team spoofing or missing audit trail | Keep deny-wins policy verbatim; run `22-audit`, `29-a2a-messages`, `30-a2a-read` |

---

## 2. Remaining Approvals Needed (Decided Items Removed)

*Already decided (not asked again):* suspending an Agent with `Queued` jobs stays **allowed**; CI runs **`tests/ui`**; `spec.orchestrator`, ConfigMap session fallback, and standalone `worker`/`orchestrator` subcommands **go** (upgrade requires 2026.12.1 first).

| # | Area | Item | Est. Lines | Question for User |
|---|---|---|---|---|
| **1** | Go / CRD | `deploy/crds/` exact duplicate of `charts/kubeadp/crds/` | 25,225 (gen) | Keep only `charts/kubeadp/crds/`? |
| **2** | Go | `projectContexts` skill filtering drift (`project_controller.go:207` vs `common.go:538`) | ~30 | Keep `ContextTypeSkill` (server behavior) or skip (controller behavior)? |
| **3** | Go | Legacy `kubeopencode.io/peer-group` / `kubeadp-group-<team>` secret cleanup (`agent_controller.go:2090-2175`) | ~170 | Drop now that upgrades require 2026.12.1 first? |
| **4** | Go | Deprecated `GET /api/v1/a2a/v1/policy`, `context_types.go:127`, `agent_types.go:107`, `a2a_audit_handler.go` `PeerGroup` | ~95 | Remove or keep through 2026.12.2? |
| **5** | Rust | `/api/v1/runs/{run_id}/*` parallel routes & `GET .../permissions` (501 on all 3 engines) | ~160–240 | Remove/redirect `/runs/*`? Keep or drop `permissions` stub? |
| **6** | Rust | Legacy `AGENT_RUN_*` / `AGENT_ORCHESTRATE_*` env prefixes & `"agy"`/`"claude"` engine aliases | ~165–315 | Safe to remove now that upgrades require 2026.12.1 first? |
| **7** | Rust | Direct worker-plane commands in `kubeadp-cli` (`cli/kubeadp_cli.rs`, 2,453p) | ~500–1,000 | Route all through kubeadp server to reach Rust 50% budget? |
| **8** | Console | `/service-accounts` & `/a2a` redirects; 3 dead components + 12 unused `client.ts` methods | ~220 | Safe to delete dead items? Keep redirects for bookmarks? |
| **9** | Tests | `tests/stress/` vs `tests/system/` + Go `e2e/` (1,801L) + 132 PNG baselines in `tests/ui/` | ~5,000–10,000 | Retire `e2e/` and unify cluster tests onto Python? Keep PNG baselines? |
| **10** | Docs / CI | Replace `docs/{releasing,upgrading,troubleshooting}.md` with links to `website/docs/operations/`; Dependabot vs Renovate | ~950 | Make `website/docs/` canonical? Which dependency updater stays? |
