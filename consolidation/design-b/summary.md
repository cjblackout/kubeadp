# Design B (Round 2) — Summary

## The Idea (Five Sentences)

1. **Thin Edges:** behaviour lives in exactly one layer; every other layer only translates or streams through.
2. Engines become thin `EngineAdapter`s emitting one `EngineEvent` enum; `UnifiedEngine` computes transcript, log, usage, quota, status, todo, result, pause, fork, revert, compact, and auth **once**.
3. The operator REST server streams pass-through agent/job requests via `httputil.ReverseProxy` (no decode/encode), uses one generic `ObjectHandler` for CR CRUD, and generates `kubeadp-cli` + slim controller client from Rust OpenAPI JSON.
4. The console renders list/detail/form chrome from one `KindSpec` per resource while keeping real custom domain widgets (`AgentWorkerTabs`, `QuotaPanel`, `TerminalPanel`).
5. **Honest budget:** expected totals land at **62–65%** of today's production lines (and **55–65%** of tests), not 50% — cutting to half requires dropping real contracts or features listed in `budget.md` §3.

## Area Budget Table (Low / Expected / High)

| Area | Today | Low | Expected | High | % of Today (Exp.) |
|---|---:|---:|---:|---:|---:|
| Go production | 67,264 | 35,400 | **43,200** | 51,600 | 64.2% |
| Go tests | 58,901 | 26,800 | **32,400** | 39,100 | 55.0% |
| Rust production | 101,596 | 51,900 | **65,800** | 80,500 | 64.8% |
| Rust tests | 106,062 | 49,500 | **59,200** | 70,800 | 55.8% |
| Console production | 47,865 | 25,200 | **30,400** | 36,100 | 63.5% |
| Console tests | 16,851 | 8,100 | **10,400** | 12,900 | 61.7% |
| Test harnesses (`tests/`) | 48,638 | 24,800 | **31,500** | 39,200 | 64.8% |
| Docs & website | 13,650 | 6,900 | **8,600** | 10,800 | 63.0% |

## Counted Examples (`consolidation/design-b/examples/round2/`)

- `rust_engines.rs` (**544L** by `wc -l`) + 3 thin adapters (~2.1–2.7kL) vs **9,549p** replaced (**27.7%–34.0%**).
- `go_handlers_proxy.go` (**363L**) + stateful CR/WS/share handlers + slim client (~3.0–3.6kL) vs **8,277L** replaced (**40.3%–48.1%**).
- `ui_agent_kind.tsx` (**191L**) + 5 custom widgets (1,777L) + `ResourceKindView` (~180L) vs **3,462L** replaced (**62.0%**).
- `test_proof_go.md`: `job_actions_test.go` **1,135L → 470–560L** (**23/23 cases kept**).
- `test_proof_rust.md`: `engine/emulate.rs` tests **1,323L → 640–760L** (**17/17 cases kept**).

## Three Greatest Risks & Decisions Needed

- **Risks:** (1) Subtle engine protocol loss in thin adapters; (2) 2026.12.1 objects still carrying `spec.orchestrator` on upgrade (mitigated by `preflight` check); (3) Security regressions in `WorkerProxy` / `Export` CSRF / `sandbox/oci.rs`.
- **Remaining decisions:** `risks.md` §2 (8 items: `deploy/crds/`, `kubeopencode.io` cleanup, `projectContexts` drift, `/runs/*`, `/permissions`, dead UI items, `docs/` vs `website/docs/`, Dependabot/Renovate & `e2e/`).
