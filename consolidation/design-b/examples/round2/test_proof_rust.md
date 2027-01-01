# Test Consolidation Proof — Rust Inline (`src/kubeadp-agent/src/engine/emulate.rs`)

- **Before:** `src/kubeadp-agent/src/engine/emulate.rs` lines 1356–2678 — **1,323 lines**, **17** `#[test]` / `#[tokio::test]` functions.
- **After:** Shared `EmulateFixture` (temp state root, git repo init, `UnifiedEngine` setup) + parameterized table loops — **~640–760 lines** (**48%–57%** of today; **−43% to −52%**), **17/17 cases preserved**.

| # | Original Test Function | Line | Where It Goes After | Preserved Assertion |
|---:|---|---:|---|---|
| 1 | `wrapper_is_transparent_until_enabled` | L1499 | `capability_overlay_cases` (row 1) | Capabilities match inner before `enable_all()` |
| 2 | `emulated_interrupt_uses_stop_surface_for_sessions` | L1533 | `interrupt_cases` (session row) | Calls `stop_session(false)` |
| 3 | `emulated_interrupt_for_job_without_native_is_unsupported` | L1548 | `interrupt_cases` (no-config job row) | Returns `EngineError::Unsupported` |
| 4 | `resume_job_drains_queued_messages_into_prompt` | L1563 | `pause_resume_lifecycle` | Queue file drained into continuation prompt |
| 5 | `enable_all_flips_only_emulated_capabilities` | L1590 | `capability_overlay_cases` (row 2) | Native caps stay `Native`; non-native become `Emulated` |
| 6 | `emulated_events_surface_each_todo_once` | L1615 | `todo_projection_from_events` | Each `Todo` event surfaced once |
| 7 | `emulated_fork_registers_a_new_run_with_copied_worktree` | L1650 | `fork_cases` (in-memory row) | New run registered with copied files |
| 8 | `emulated_fork_of_a_job_creates_a_git_worktree_and_job_record` | L1862 | `fork_cases` (git job row) | Worktree + DB row with `forked_from` |
| 9 | `emulated_fork_commit_is_isolated_from_the_source` | L1968 | `fork_cases` (isolation row) | Commit in fork does not move source branch |
| 10 | `emulated_fork_clean_removes_only_the_fork` | L2048 | `fork_cases` (clean row) | Source worktree intact after fork clean |
| 11 | `emulated_fork_of_a_non_git_source_is_an_error` | L2125 | `fork_cases` (non-git error row) | Explicit error, no orphan row |
| 12 | `emulated_fork_without_a_job_row_creates_no_record` | L2215 | `fork_cases` (missing-row error row) | Returns `NotFound`, inserts nothing |
| 13 | `copy_worktree_preserves_symlinks_without_following_cycles` | L2244 | `copy_worktree_symlink_cycles` | Symlinks preserved, cycle does not recurse |
| 14 | `pause_on_finished_job_is_refused` | L2270 | `pause_guard_cases` (finished row) | Returns conflict error on terminal job |
| 15 | `pause_persists_frees_slot_skips_recovery_holds_messages_and_resumes_all_engines` | L2337 | `pause_resume_lifecycle` (3-engine loop) | All 3 engines: pause persists, frees slot, skips recovery, queues & drains |
| 16 | `kill_on_paused_job_marks_killed_and_clears_paused` | L2564 | `pause_guard_cases` (kill row) | Marks `killed` and clears paused flag |
| 17 | `compaction_during_a_starting_retry_is_refused` | L2640 | `pause_guard_cases` (compact-race row) | Refuses compact while retry is starting |

**Where the ~560–680 lines go:** the 6 separate `fork_*` tests repeat ~90–120 lines each of `TempDir` + `git init` + `JobMetadata` construction + `StateDb` bootstrap; extracting one `EmulateFixture::with_git_job()` helper collapses all 6 into concise assertions. **Zero cases dropped.**
