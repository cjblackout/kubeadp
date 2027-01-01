# Consolidation Design A (Round 2) — One-Page Summary

## The Idea (5 Sentences)

A **Job** and an **AgentSession** are **ONE RUN**: an engine running inside a sandbox with a workspace, credentials, memory, an A2A inbox, a transcript, and a state (`OneShot` has one prompt and an end; `Interactive` has a terminal and no end).
Where the two truly share mechanics, they collapse into one module: `RunA2A` replaces `worker/a2a.rs` + `orchestrate/a2a.rs` + `AgentRuns` (measured: **1,966 → 674 lines, -65.7%**), `run::lifecycle` replaces `kill.rs` + shared spawn/identity/cooldown, and `RunReconciler` runs the 10 shared steps of `Job` and `AgentSession` in the operator.
Where they genuinely differ stays explicit inside small `RunKind` branches / `RunAdapter` hooks — nothing is hidden, dropped, or weakened.
Budgets are **not** forced to half: only measured modules use a measured ratio, and everything else carries an honest **Low / Expected / High** range.
Decided removals (`spec.orchestrator`, ConfigMap session fallback, standalone `worker`/`orchestrator` subcommands) drop immediately with 2026.12.1 required first; CI stays on `tests/ui`, and suspending an Agent with queued jobs stays allowed.

## Area Budget Table (Low / Expected / High)

| Area | Today | 50% Target | Low | Expected | High | Certainty |
|---|---:|---:|---:|---:|---:|---|
| **Go (prod)** | 67,264 | 33,632 | 35,000 | **41,200** | 48,000 | `RunReconciler` skeleton measured; rest **not known** |
| **Go (tests)** | 58,901 | 29,450 | 26,500 | **31,500** | 38,000 | `job_state_test.go` ratio (0.45–0.59) |
| **Rust (prod)** | 101,596 | 50,798 | 49,500 | **63,000** | 76,500 | `RunA2A` (0.343) & `kill` (0.288) measured; rest **not known** |
| **Rust (tests)** | 106,062 | 53,031 | 39,000 | **49,000** | 62,000 | `worker/a2a::tests` ratio (0.33–0.44) + `run-tests.sh` |
| **Console (prod)** | 47,865 | 23,932 | 21,000 | **28,500** | 36,000 | **Not known** (no full round-2 UI sketch) |
| **Console (tests)** | 16,851 | 8,425 | 7,500 | **10,000** | 12,500 | **Not known** |
| **Test harnesses** | 48,638 | 24,319 | 20,000 | **29,000** | 38,000 | **Not known** |
| **Docs & website** | 13,650 | 6,825 | 6,500 | **8,200** | 10,500 | **Not known** |

*(Generated duplicate `deploy/crds/` — 25,225 lines — is tracked separately.)*

## Three Greatest Risks

1. **Unmeasured scope in `start`/`retry`/`runner`/`session` and UI** — real line totals stay uncertain until `WP-13` and full UI forms are prototyped.
2. **2026.12.1 upgrade break** — removing `spec.orchestrator`, ConfigMap fallback, and `worker`/`orchestrator` subcommands requires strict pre-upgrade checks and real 2026.12.1 DB/manifest fixtures.
3. **Subtle concurrency/safety regressions in unified `RunA2A`, `terminate_run`, or `RunReconciler`** — guarded by keeping every `retry_count` check, PID identity verification, sandbox policy, and finalizer-before-status rule verbatim.

## Decisions Needed to Go Lower Than Expected

- Route `kubeadp-cli` exclusively through kubeadp server (drops direct worker-plane CLI duplication in Rust).
- Retire `e2e/` + unify bash `tests/stress/` onto the Python journey runner.
- Confirm removal of `deploy/crds/`, duplicate `docs/{releasing,upgrading,troubleshooting}.md`, and legacy `kubeopencode.io/peer-group` cleanup.
- Resolve `projectContexts` skill filtering drift (`project_controller.go` vs `common.go`).
- Decide whether rarely used `Advanced`/`podSpec` console subtrees may use a plain schema/YAML editor.
