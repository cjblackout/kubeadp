# Consolidation Design A (Round 2) — Measured Budget & Ranges

Base commit: `a220c3d21153`.
Rule: **only a module of the same kind may use a measured ratio.** Everything else is explicitly marked **not known** with a Low / Expected / High range. Numbers are **not** adjusted to hit half.

---

## 1. Measured Ratios From Round 2 Examples

| Example | Replaced (script-counted) | New (`wc -l`) | Measured Ratio | Kind It Applies To |
|---|---:|---:|---:|---|
| `examples/round2/rust-a2a-deliver.rs` | 1,966 (`worker/a2a.rs` 1,109 + `orchestrate/a2a.rs` 857) | **674** | **0.343 (-65.7%)** | Complete replacement: dual-path Rust modules merging Job + Session behavior |
| `examples/round2/rust-run-lifecycle.rs` (`kill.rs` portion only) | 555 (`kill.rs`) | ~160 (measured slice of 370) | **0.288 (-71.2%)** | Process termination / signal helpers |
| `examples/round2/go-run-reconcile.go` (shared skeleton + est. adapters) | 3,384 (`job_controller` + `agentsession_*`) | 302 skeleton + ~1,630 adapters (est.) | **0.571 est. (skeleton only: 0.089)** | Operator Job/AgentSession reconcilers *(adapters not yet written in full)* |
| `examples/round2/rust-a2a-tests.rs` | 1,953 (`worker/a2a.rs::tests`, 31 tests) | 170 skeleton (**650–850** w/ full asserts) | **0.33–0.44 est.** | Inline Rust test modules with repeated DB/sink setup |
| `examples/round2/go-job-state-tests.go` | 1,055 (`job_state_test.go`, 10 tests) | 143 skeleton (**480–620** w/ full rows) | **0.45–0.59 est.** | Go table-driven unit tests |

---

## 2. Area Totals (Low / Expected / High — NOT Forced to Half)

| Area | Today | 50% Target | Low | Expected | High | Basis / Certainty |
|---|---:|---:|---:|---:|---:|---|
| **Go (prod)** | 67,264 | 33,632 | 35,000 | **41,200** | 48,000 | Expected **+7,568 above 50%**. Only `run-reconcile` skeleton measured; `internal/kubeadp` generation (decided) cuts ~3k hand-written lines; `agent_controller`, `pod_builder`, `server_builder`, `handlers`, `a2a`, `quota_gate`, `access` are **not known** until prototyped. |
| **Go (tests)** | 58,901 | 29,450 | 26,500 | **31,500** | 38,000 | Applying `job_state_test.go` ratio (0.45–0.59) to table-driven tests + shared fixtures. Expected **+2,050 above 50%**. |
| **Rust (prod)** | 101,596 | 50,798 | 49,500 | **63,000** | 76,500 | Expected **+12,202 above 50%**. `worker/a2a`+`orchestrate/a2a` (0.343) and `kill.rs` (0.288) measured; `orchestrate/entry.rs` (1,205) **deleted** (decided). `start`, `retry`, `runner`, `session`, `engines`, `sandbox`, `git`, `reposync`, `cli`, `server` are **not known** in full. |
| **Rust (tests)** | 106,062 | 53,031 | 39,000 | **49,000** | 62,000 | Applying `worker/a2a::tests` ratio (0.33–0.44) + retiring duplicate `run-tests.sh` monoliths (11.9kL) gives expected **below 50%**. |
| **Console (prod)** | 47,865 | 23,932 | 21,000 | **28,500** | 36,000 | **Not known** (no full round-2 UI sketch). Round 1 sketches covered only thin list/form wrappers. |
| **Console (tests)** | 16,851 | 8,425 | 7,500 | **10,000** | 12,500 | **Not known** (no round-2 UI test proof). |
| **Test harnesses** (`tests/`) | 48,638 | 24,319 | 20,000 | **29,000** | 38,000 | **Not known** (merging `tests/stress` + `tests/system` while keeping CI `tests/ui` untouched is decided in direction, not yet prototyped). |
| **Docs & website text** | 13,650 | 6,825 | 6,500 | **8,200** | 10,500 | **Not known** (dedup of `docs/` vs `website/docs/operations/` + shorter landing page only partially measured in phase 0). |

*(Note: deleting `deploy/crds/` removes 25,225 duplicate generated lines separately.)*

---

## 3. Why Expected Totals Exceed Half & What Could Reach Half

| Area | Excess (Expected vs 50%) | Contracts / Features Driving Size | What the User Could Give Up to Reach Half |
|---|---:|---|---|
| **Go (prod)** | +7,568 | Two CRDs + kubebuilder markers (`api/v1alpha1`), explicit `quota_gate.go` + `access.go` + `a2a/policy.go`, native K8s `roles_handler.go`, full `Job` actions/inspections proxy, dual `Agent` + `AgentTemplate` merging | Collapse `AgentTemplate` into plain YAML overlays; drop native K8s `Role`/`ClusterRole` UI/REST editor (`roles_handler.go`, 1,114L); drop non-essential `Job` inspection routes |
| **Rust (prod)** | +12,202 | Three real engines (`opencode`, `claude-code`, `antigravity`) + `emulate.rs`, three sandbox backends (`runc`, `gVisor`, `Kata`) + `policy.rs` + `seccomp.rs`, durable `a2a/inbox.rs` + `a2a/policy.rs`, `reposync.rs`, `hindsight*`, full `kubeadp-cli` worker-plane commands | Route `kubeadp-cli` exclusively through kubeadp server (drops direct worker-plane CLI duplication); drop Kata or gVisor if only one isolation runtime is needed; move `repo-sync` out to a standard git-sync image |
| **Console (prod)** | +4,568 | Requirement that **every setting on every Kubernetes CRD** stays editable with custom UX (`AgentDetailPage`, `VolumesSection`, `SecuritySection`, `AgentMessagingPage`, `LogScreen`) | Render rarely-used `Advanced`/`podSpec` subtrees via a plain YAML/schema editor instead of custom React components |
| **Test harnesses** | +4,681 | Keeping `tests/ui/` (CI) + `tests/stress/` (bash) + `tests/system/` (Python) in parallel during transition | Commit to ONE cluster harness (Python) and retire bash `tests/stress/` + Go `e2e/` in the same release |

---

## 4. Test Proofs: Complete Case Lists (Before & After)

### 4.1 Rust Inline Module: `src/kubeadp-agent/src/worker/a2a.rs::tests` (1,953 lines → 170 skeleton / ~650–850 full)

All **31 tests** mapped 1-to-1 in `examples/round2/rust-a2a-tests.rs`:

| # | Old Test Name | New Group |
|---:|---|---|
| 1 | `test_unknown_task_returns_not_found` | `backend_state_and_filtering_cases` |
| 2 | `test_state_mapping_and_get_task` | `backend_state_and_filtering_cases` |
| 3 | `test_list_tasks_and_filtering` | `backend_state_and_filtering_cases` |
| 4 | `test_cancel_terminal_task_returns_not_cancelable` | `backend_state_and_filtering_cases` |
| 5 | `test_artifacts_from_job_log` | `artifact_and_diff_cache_cases` |
| 6 | `test_artifact_of_an_opencode_job` | `artifact_and_diff_cache_cases` |
| 7 | `test_diff_cache_skips_finished_jobs_and_refreshes_active` | `artifact_and_diff_cache_cases` |
| 8 | `test_http_a2a_endpoints` | `http_and_server_routed_deliver_cases` |
| 9 | `test_server_routed_deliver` | `http_and_server_routed_deliver_cases` |
| 10 | `test_cancel_task_exact_match_only` | `backend_state_and_filtering_cases` |
| 11 | `sink_unknown_job_returns_task_not_found` | `sink_validation_and_bounds_cases` |
| 12 | `sink_killed_job_is_never_woken` | `sink_validation_and_bounds_cases` |
| 13 | `sink_worktree_gone_returns_task_not_found` | `sink_validation_and_bounds_cases` |
| 14 | `sink_rate_limits_second_interrupt_within_interval` | `sink_validation_and_bounds_cases` |
| 15 | `sink_applies_a_message_id_only_once` | `sink_validation_and_bounds_cases` |
| 16 | `sink_deliver_queues_and_the_ladder_resumes_done_job_at_the_idle_turn` | `ladder_and_live_delivery_cases` |
| 17 | `only_antigravity_is_woken_without_the_message` | `ladder_and_live_delivery_cases` |
| 18 | `the_ladder_resumes_a_done_claude_job_with_a_synthetic_line` | `ladder_and_live_delivery_cases` |
| 19 | `concurrent_ladder_passes_resume_exactly_once` | `ladder_and_live_delivery_cases` |
| 20 | `ladder_expires_the_sender_task_after_the_ttl` | `ladder_and_live_delivery_cases` |
| 21 | `rejected_delivery_stays_retryable_under_the_same_message_id` | `sink_validation_and_bounds_cases` |
| 22 | `ladder_never_wakes_a_job_killed_after_the_enqueue` | `ladder_and_live_delivery_cases` |
| 23 | `an_expired_message_is_removed_and_does_not_block_the_next_one` | `ladder_and_live_delivery_cases` |
| 24 | `recover_pending_starts_a_watcher_for_messages_queued_before_a_restart` | `ladder_and_live_delivery_cases` |
| 25 | `sink_live_delivery_writes_to_running_stdin` | `ladder_and_live_delivery_cases` |
| 26 | `sink_live_delivery_writes_a_synthetic_line_for_a_claude_job` | `ladder_and_live_delivery_cases` |
| 27 | `sink_live_delivery_writes_a_wake_line_for_an_antigravity_job` | `ladder_and_live_delivery_cases` |
| 28 | `the_ladder_resumes_a_done_antigravity_job_with_a_wake_line` | `ladder_and_live_delivery_cases` |
| 29 | `slot_map_is_bounded_and_evicts_oldest_first` | `sink_validation_and_bounds_cases` |
| 30 | `test_enqueue_preserves_context_and_task_ids` | `sink_validation_and_bounds_cases` |
| 31 | `test_slot_map_does_not_evict_held_slot` | `sink_validation_and_bounds_cases` |

### 4.2 Go Test File: `internal/controller/job_state_test.go` (1,055 lines → 143 skeleton / ~480–620 full)

All **10 test functions** mapped 1-to-1 in `examples/round2/go-job-state-tests.go`:

| # | Old Test Function | New Test Function |
|---:|---|---|
| 1 | `TestDecideJobState_Table` | `TestDecideJobState_Table` |
| 2 | `TestDecideJobState_AlwaysPersistent` | `TestDecideJobState_AlwaysPersistent` |
| 3 | `TestDecideJobState_StallPolicy` | `TestDecideJobState_StallCases` |
| 4 | `TestDecideJobState_StallPolicy_BackoffSequence` | `TestDecideJobState_StallCases` |
| 5 | `TestDecideJobState_Property` | `TestDecideJobState_Property` |
| 6 | `TestDecideJobStateStallThreshold` | `TestDecideJobState_StallCases` |
| 7 | `TestDecideJobStatePaused` | `TestDecideJobState_PausedCases` |
| 8 | `TestConsumesSlotForResumeOnPausedJob` | `TestDecideJobState_PausedCases` |
| 9 | `TestIsJobTimedOutSkipsPausedJob` | `TestDecideJobState_PausedCases` |
| 10 | `TestTrackPausedTimeKeepsPauseOutOfTimeout` | `TestDecideJobState_PausedCases` |
