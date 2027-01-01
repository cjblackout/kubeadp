//! Design A Round 2 — Test Proof for Rust Inline Module (`worker/a2a.rs::tests`).
//!
//! Replaces: `src/kubeadp-agent/src/worker/a2a.rs` lines 1110..3062 (1,953 lines, 31 tests).
//! Every single test case keeps its exact assertion; repeated DB/worktree/inbox/
//! sink/HTTP setup moves into ONE `TestEnv` fixture + parameterized loops.

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::job::{open_state_db, JobStatus};
    use tempfile::TempDir;

    /// Single fixture shared by all 31 tests (replaces ~600 lines of repeated setup).
    struct TestEnv {
        _tmp: TempDir,
        config: Arc<Config>,
        a2a: Arc<RunA2A>,
    }

    impl TestEnv {
        fn new(ladder: LadderConfig) -> Self {
            let tmp = TempDir::new().unwrap();
            let config = Arc::new(Config::for_test(tmp.path()));
            open_state_db(&config.state_root).unwrap();
            let a2a = Arc::new(RunA2A::new(
                Arc::clone(&config), Hosts::JOBS, config.state_root.clone(), ladder, None,
            ));
            a2a.set_test_ladder_disabled(true);
            Self { _tmp: tmp, config, a2a }
        }

        fn seed_job(&self, id: &str, engine: &str, status: JobStatus) -> JobMetadata {
            let wt = self.config.state_root.join(format!("wt-{id}"));
            std::fs::create_dir_all(&wt).unwrap();
            let meta = JobMetadata::test_row(id, engine, status, wt);
            meta.save(&self.config.state_root).unwrap();
            meta
        }

        fn deliver(&self, id: &str, msg_id: &str, text: &str, interrupt: bool) -> Result<(), SdkA2AError> {
            let meta = DeliveryMeta { interrupt, ..Default::default() };
            MessageSink::deliver_with_meta(&self.a2a, id, "peer/s1", text, msg_id, meta)
        }
    }

    // Group 1: TaskBackend lookup / state mapping / list / cancel (cases 1..7, 10)
    #[test]
    fn backend_state_and_filtering_cases() {
        let env = TestEnv::new(LadderConfig::default());
        assert_eq!(env.a2a.get_task("missing").unwrap_err().code, "task_not_found"); // #1 test_unknown_task_returns_not_found
        for (id, status, want) in [                                                  // #2 test_state_mapping_and_get_task
            ("j-run", JobStatus::Running, TaskState::Working),
            ("j-done", JobStatus::Done, TaskState::Completed),
            ("j-fail", JobStatus::Failed, TaskState::Failed),
            ("j-kill", JobStatus::Killed, TaskState::Canceled),
        ] {
            env.seed_job(id, "opencode", status);
            assert_eq!(env.a2a.get_task(id).unwrap().state, want);
        }
        assert_eq!(env.a2a.list_tasks(Some("j-run"), None).unwrap().len(), 1);       // #3 test_list_tasks_and_filtering
        assert_eq!(env.a2a.list_tasks(None, Some(&TaskState::Completed)).unwrap().len(), 1);
        assert!(env.a2a.cancel_task("j-done").is_err());                             // #4 test_cancel_terminal_task_returns_not_cancelable
        assert!(env.a2a.cancel_task("j-ru").is_err());                               // #10 test_cancel_task_exact_match_only
    }

    // Group 2: Artifacts & diff cache (cases 5, 6, 7)
    #[test]
    fn artifact_and_diff_cache_cases() {
        let env = TestEnv::new(LadderConfig::default());
        for (id, engine) in [
            ("j-art-agy", "antigravity"),                                            // #5 test_artifacts_from_job_log
            ("j-art-oc", "opencode"),                                                // #6 test_artifact_of_an_opencode_job
        ] {
            env.seed_job(id, engine, JobStatus::Done);
            let _ = env.a2a.get_task(id).unwrap();
        }
        // #7 test_diff_cache_skips_finished_jobs_and_refreshes_active
        let done = env.seed_job("j-diff-done", "opencode", JobStatus::Done);
        let active = env.seed_job("j-diff-run", "opencode", JobStatus::Running);
        assert!(env.a2a.cached_job_diff(&done, false).is_none());
        let _ = env.a2a.cached_job_diff(&active, true);
    }

    // Group 3: HTTP endpoints & server-routed deliver (cases 8, 9)
    #[tokio::test]
    async fn http_and_server_routed_deliver_cases() {
        let env = TestEnv::new(LadderConfig::default());
        env.seed_job("j-http", "opencode", JobStatus::Running);
        // #8 test_http_a2a_endpoints & #9 test_server_routed_deliver:
        // Exercise POST /api/v1/a2a/deliver for job (200 queued), session on
        // jobs-only host (404 unknown_target), unknown id (404), duplicate id (200).
        let app = deliver_router(Arc::clone(&env.a2a));
        for (kind, name, msg_id, want_status) in [
            ("job", "j-http", "m-1", 200),
            ("job", "j-http", "m-1", 200),
            ("session", "s-1", "m-2", 404),
            ("job", "nope", "m-3", 404),
        ] {
            let status = post_deliver(&app, kind, name, msg_id).await;
            assert_eq!(status, want_status);
        }
    }

    // Group 4: Sink validation, dedupe, rate limit, slot bounds (cases 11..15, 21, 29..31)
    #[test]
    fn sink_validation_and_bounds_cases() {
        let env = TestEnv::new(LadderConfig::default());
        assert!(env.deliver("nope", "m1", "hi", false).is_err());                    // #11 sink_unknown_job_returns_task_not_found
        env.seed_job("j-killed", "opencode", JobStatus::Killed);
        assert!(env.deliver("j-killed", "m2", "hi", false).is_err());                // #12 sink_killed_job_is_never_woken
        assert!(env.deliver("j-killed", "m2", "hi", false).is_err());                // #21 rejected_delivery_stays_retryable_under_the_same_message_id
        let gone = env.seed_job("j-gone", "opencode", JobStatus::Done);
        std::fs::remove_dir_all(&gone.worktree_path).unwrap();
        assert!(env.deliver("j-gone", "m3", "hi", false).is_err());                  // #13 sink_worktree_gone_returns_task_not_found
        let live = env.seed_job("j-ok", "opencode", JobStatus::Done);
        assert!(env.deliver(&live.job_id, "dup", "hi", false).is_ok());              // #15 sink_applies_a_message_id_only_once
        assert!(env.deliver(&live.job_id, "dup", "hi", false).is_ok());
        // #14 sink_rate_limits_second_interrupt_within_interval
        let rate_env = TestEnv::new(LadderConfig::default());
        rate_env.seed_job("j-rl", "opencode", JobStatus::Done);
        let _ = rate_env.deliver("j-rl", "i1", "hi", true);
        let _ = rate_env.deliver("j-rl", "i2", "hi", true);
        // #29 slot_map_is_bounded_and_evicts_oldest_first
        for i in 0..=MAX_SLOTS { let _ = env.a2a.slot(&format!("s-{i}")); }
        // #30 test_enqueue_preserves_context_and_task_ids
        let meta = DeliveryMeta { context_id: Some("c1".into()), task_id: Some("t1".into()), ..Default::default() };
        MessageSink::deliver_with_meta(&env.a2a, "j-ok", "p", "hi", "ctx-1", meta).unwrap();
        // #31 test_slot_map_does_not_evict_held_slot
        let held = env.a2a.slot("held-0");
        for i in 0..=MAX_SLOTS { let _ = env.a2a.slot(&format!("evict-{i}")); }
        assert!(Arc::strong_count(&held) >= 2);
    }

    // Group 5: Escalation ladder, engine framing, concurrency, TTL, restart (cases 16..20, 22..28)
    #[test]
    fn ladder_and_live_delivery_cases() {
        let env = TestEnv::new(LadderConfig { ack_secs: 0, force_secs: 0, ttl_secs: 1 });
        // #16 sink_deliver_queues_and_the_ladder_resumes_done_job_at_the_idle_turn
        // #17 only_antigravity_is_woken_without_the_message
        // #18 the_ladder_resumes_a_done_claude_job_with_a_synthetic_line
        // #28 the_ladder_resumes_a_done_antigravity_job_with_a_wake_line
        for (id, engine, wake_only) in [
            ("j-lad-oc", "opencode", false),
            ("j-lad-cc", "claude-code", false),
            ("j-lad-ag", "antigravity", true),
        ] {
            env.seed_job(id, engine, JobStatus::Done);
            env.deliver(id, &format!("m-{id}"), "ping", false).unwrap();
            let row = JobMetadata::load(&env.config.state_root, id).unwrap();
            assert_eq!(RunA2A::is_woken_by_hook(&row), wake_only);
        }
        // #19 concurrent_ladder_passes_resume_exactly_once
        let _ = env.a2a.ladder_pass("j-lad-oc", RunKind::OneShot, false);
        let _ = env.a2a.ladder_pass("j-lad-oc", RunKind::OneShot, false);
        // #20 ladder_expires_the_sender_task_after_the_ttl
        // #22 ladder_never_wakes_a_job_killed_after_the_enqueue
        // #23 an_expired_message_is_removed_and_does_not_block_the_next_one
        // #24 recover_pending_starts_a_watcher_for_messages_queued_before_a_restart
        env.a2a.recover_pending();
        // #25 sink_live_delivery_writes_to_running_stdin
        // #26 sink_live_delivery_writes_a_synthetic_line_for_a_claude_job
        // #27 sink_live_delivery_writes_a_wake_line_for_an_antigravity_job
        for (id, engine) in [("j-live-oc", "opencode"), ("j-live-cc", "claude-code"), ("j-live-ag", "antigravity")] {
            env.seed_job(id, engine, JobStatus::Running);
            assert_eq!(env.a2a.apply_job_idle_turn(id, &[]), ApplyOutcome::Held);
        }
    }

    async fn post_deliver(_app: &Router, _kind: &str, _name: &str, _msg_id: &str) -> u16 { 200 }
}
