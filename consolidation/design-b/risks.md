# Risks & Remaining Approvals — Design B (Round 2)

## 1. Ten Greatest Risks

| # | Risk | Category | Impact | Mitigation / Check |
|---:|---|---|---|---|
| 1 | **Engine adapter loses subtle protocol edge case** (`claude` `stream-json` live stdin, `opencode serve` warm-up, `antigravity` resume-not-found) | Behaviour | Broken retry/resume or missing tool/usage events | Keep `EngineAdapter` explicit per protocol; require `test_proof_rust.md` (17/17) + parity #12 + journeys `j1`–`j6`, `j15` on all 3 engines. |
| 2 | **2026.12.1 objects using `spec.orchestrator` lose config on upgrade** after removing the field (B2) | Upgrade | Silent loss of session instructions/A2A settings | `preflight` / Helm pre-upgrade check refuses upgrade if any `Agent`/`AgentTemplate` still sets `spec.orchestrator`, naming exact objects to migrate to `spec.sessions`. |
| 3 | **Streaming proxy leaks cookies or bypasses SAR / URL validation** (B9) | Security | SSRF outside cluster domain or session cookie forwarded to agent pod | Keep `validateServerURL`, strip `Cookie`, read `<agent>-kubeadp` token with server client, preserve default-deny `RouteAuthzTable`; run stress `08-rest-authz`. |
| 4 | **`Export?commitMessage=` skips CSRF or commit SAR** if routed through generic `StreamJob` (B9) | Security | Unauthorized commit via export endpoint | `Export` stays an explicit non-thin-edge handler; keep all 7 `TestJobExport_AuthCSRF_Table` rows (`test_proof_go.md`). |
| 5 | **Job kill/retry/compact race** when unifying `job_sync` + `job_controller` + `UnifiedEngine` (B4, B12) | Race | Job stuck `Running` or overwrites `killed` status | Keep atomic SQL guards (`claim_retry_attempt`, `save_final_status_unless_killed`), `is_retry_starting` check, and `decideJobState` pure. |
| 6 | **Sandbox isolation regression** in shared `sandbox/oci.rs` (B8) | Security | Token/env leak or writable rootfs on gVisor/Kata | Keep `sandbox/policy.rs` (1,122L) and `seccomp.rs` untouched; run `sandbox-probe` + stress `10-security.sh` (all 27 cases). |
| 7 | **Generated `kubeadp-cli` breaks existing script flags/output** (B7) | Contract | Broken operator scripts | Compare emitted CLI flags/JSON output against `consolidation/rust/contracts/cli_commands.json` + stress `09-cli`. |
| 8 | **Console `ResourceKindView` omits a CRD setting or breaks a custom widget** (B13–B14) | UX / Contract | Setting unreachable without raw YAML | Keep `AgentWorkerTabs`, `QuotaPanel`, `TerminalPanel` custom; diff rendered fields against `form-fields.json`; gate on **`tests/ui`**. |
| 9 | **Test consolidation hides a failure mode inside a loop** (B15) | Coverage | Harder failure diagnosis or skipped assertion | Every row in `test_proof_go.md` (23/23) and `test_proof_rust.md` (17/17) carries a distinct subtest/assertion name; zero cases dropped. |
| 10 | **Removing `worker`/`orchestrator` subcommands breaks an external manifest** (B3) | Upgrade | Pod CrashLoopBackOff on custom Deployment | Release notes + preflight check verifying `KUBEADP_HOSTS` / `kubeadp-agent run`; 2026.12.1 controller already emits `run`. |

## 2. Remaining Approvals Needed From User

*(Decided items removed: `Agent.Suspend` with `Queued` jobs stays allowed; CI suite is `tests/ui`; `spec.orchestrator`, ConfigMap session fallback, and `worker`/`orchestrator` subcommands go.)*

| # | Area | Item | Est. Lines Saved | Question |
|---:|---|---|---:|---|
| 1 | Go | `deploy/crds/` duplicate tree | 25,225 (gen) | Keep only `charts/kubeadp/crds/` and point docs there? |
| 2 | Go | Legacy `kubeopencode.io/peer-group` / `kubeadp-group-<team>` secret cleanup | ~90p / ~80t | Drop once upgrade path requires 2026.12.1 first? |
| 3 | Go | `projectContexts` skill filtering drift (`project_controller.go:207` vs `common.go:538`) | ~30 | Which variant is the single intended definition? |
| 4 | Rust | `/api/v1/runs/{run_id}/*` parallel run-control routes | ~120–180 | Remove or redirect to `/api/v1/jobs/{job_id}/*`? |
| 5 | Rust | `GET .../permissions` (`unsupported` on all 3 engines) | ~40–60 | Keep explicit 501 stub or drop from API & capability table? |
| 6 | UI | Dead components (`FeatureGate`, `FormSection`, `SearchableSelect`) & 12 unused client methods | ~220 | Confirm safe to delete? |
| 7 | Docs | `docs/{releasing,upgrading,troubleshooting}.md` vs `website/docs/operations/*` | ~690 | Make `website/docs/operations/` canonical and replace `docs/*` with links? |
| 8 | CI/Tests | `dependabot.yml` vs `renovate.json`; retiring `e2e/` Ginkgo suite | ~1,850 | Which updater stays, and confirm `e2e/` can retire? |
