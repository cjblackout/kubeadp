//! Interrupted-job recovery at worker startup.
//!
//! When the worker pod restarts (a rollout or a crash), the antigravity
//! processes it was supervising die with it. A job whose row is still
//! non-terminal but whose process is gone at the next boot was *interrupted by
//! the restart* -- it was running, and it ended only because the worker went
//! down. This module resumes exactly those jobs so their work survives a
//! restart:
//!
//! - **Same conversation, same worktree**: each continuation is a bare retry
//!   (no new prompt), which resumes the stored conversation in the same
//!   worktree.
//! - **Automatic continuations are bounded**: at most
//!   [`MAX_RESTART_CONTINUATIONS`] per job, recorded in
//!   `JobMetadata.continuation_count`.
//! - **Only restart-interrupted jobs are continued**: a job whose stored
//!   status is already terminal -- one that was killed, failed, done, or
//!   stopped -- is never touched.
//! - **A job that cannot be continued ends with a clear reason**: the reason
//!   is appended to the job's log and its terminal status is persisted before
//!   the launcher is reached.
//!
//! [`MAX_RESTART_CONTINUATIONS`]: crate::core::job::MAX_RESTART_CONTINUATIONS

use crate::core::commands;
use crate::core::config::Config;
use crate::core::hindsight::append_to_log_file;
use crate::core::job::{
    compute_status, is_active_start, is_restart_interrupt, list_jobs, JobMetadata, JobStatus,
    RECOVERY_LINE_PREFIX,
};

/// Re-discovers and resumes jobs that were interrupted by a worker restart.
///
/// Must run on worker startup BEFORE the standard startup scan persists
/// terminal statuses (the worker loads its config with
/// [`Config::load_skipping_startup_scan`] so the "interrupted by restart"
/// signal -- a non-terminal stored row with a dead process -- is still
/// visible here).
///
/// Returns the number of jobs that were automatically continued.
pub fn continue_interrupted_jobs(config: &Config) -> usize {
    let jobs = match list_jobs(&config.state_root, None) {
        Ok(jobs) => jobs,
        Err(e) => {
            tracing::error!(
                component = "recovery",
                error = %e,
                action = "gave-up",
                "failed to list jobs during recovery"
            );
            return 0;
        }
    };

    let mut continued = 0;
    for meta in &jobs {
        // Only a stored non-terminal row needs attention here: a row whose
        // stored status is already terminal was handled already and must never
        // be auto-continued.
        if meta.status.is_some_and(|s| s.is_terminal()) {
            continue;
        }
        // Compute the live status. `compute_status` already decides whether the
        // recorded pid is genuinely this job's live process (pid + start-time
        // match); anything it classifies as Running is not interrupted.
        let computed = compute_status(meta, &config.state_root);
        // The job is still genuinely running or explicitly paused: nothing to do.
        if computed == JobStatus::Paused {
            continue;
        }
        // A job that is already waiting for its per-run credentials to be
        // (re-)delivered after a restart stays waiting: the operator re-delivers
        // them once the worker is back, and the bound is enforced by the status
        // endpoint. Counting it again here would eat a restart-continuation
        // budget and risk persisting a terminal status for a job that is still
        // alive in the operator's view.
        if computed == JobStatus::Waiting {
            continue;
        }
        // Without a process a row counts as running for a while, because its
        // program may be about to start. After a restart nothing is about to:
        // the start, or the compaction before it, ended with the old worker.
        let never_started =
            computed == JobStatus::Running && meta.pid.is_none() && !is_active_start(&meta.job_id);
        if computed == JobStatus::Running && !never_started {
            continue;
        }
        let computed = if never_started {
            JobStatus::SelfTerminated
        } else {
            computed
        };
        // The process is gone but the stored row is non-terminal. The daemon
        // loaded its config with `load_skipping_startup_scan`, so it must do
        // the scan's job itself: persist the computed terminal status for any
        // terminal job it does not continue.
        if !is_restart_interrupt(computed) {
            // Done / Killed / QuotaExhausted: not a restart interruption. Leave
            // terminal status persisted (the scan equivalent) and never touch
            // it again.
            persist_terminal(config, meta);
            continue;
        }
        // Bounded auto-continuation.
        if meta.continuation_count >= crate::core::job::MAX_RESTART_CONTINUATIONS {
            let reason = format!(
                "job interrupted by a worker restart could not be continued automatically: reached the maximum of {} automatic restarts",
                crate::core::job::MAX_RESTART_CONTINUATIONS
            );
            finish_uncontinuable(config, meta, &reason);
            continue;
        }
        // The worktree must exist to continue in the same worktree.
        if !meta.worktree_path.exists() {
            let reason = format!(
                "job interrupted by a worker restart could not be continued automatically: worktree {} no longer exists",
                meta.worktree_path.display()
            );
            finish_uncontinuable(config, meta, &reason);
            continue;
        }

        // Counted before the retry: the retry loads the row and saves it as a
        // whole, so a later increment could be lost and the bound with it.
        if let Err(e) = increment_continuation(&config.state_root, &meta.job_id) {
            finish_uncontinuable(
                config,
                meta,
                &format!("job interrupted by a worker restart could not be continued automatically: {e:#}"),
            );
            continue;
        }
        if never_started {
            // Ends the time in which the row counts as running.
            let _ = crate::core::job::save_final_status_unless_killed(
                &config.state_root,
                &meta.job_id,
                computed,
                None,
                meta.conversation_id.as_deref(),
                Some(meta.retry_count),
            );
        }
        // Continue the same conversation in the same worktree with a bare
        // retry (no follow-up prompt).
        // A restart continuation is a bare retry that resumes the stored
        // conversation without a new prompt. It must not compact: the job was
        // not asked to, and its conversation was fine a moment ago.
        let args = commands::retry::restart_continuation_args(&meta.job_id);
        match commands::retry::run(config, &args) {
            Ok(_) => {
                tracing::info!(
                    component = "recovery",
                    job = %meta.job_id,
                    restart = meta.continuation_count + 1,
                    max_restarts = crate::core::job::MAX_RESTART_CONTINUATIONS,
                    "continued job after restart"
                );
                continued += 1;
            }
            Err(e) => {
                if crate::core::run_creds::is_job_creds_awaiting(&config.state_root, &meta.job_id) {
                    tracing::info!(
                        component = "recovery",
                        job = %meta.job_id,
                        "job waiting for per-run credentials before continuation"
                    );
                    continue;
                }
                let reason = format!(
                    "job interrupted by a worker restart could not be continued automatically: {e}"
                );
                finish_uncontinuable(config, meta, &reason);
            }
        }
    }
    continued
}

/// Persists the computed terminal status of a job that the daemon is not
/// continuing (clean success, explicit kill, or quota exhaustion), the
/// equivalent of the normal startup scan's write-through.
fn persist_terminal(config: &Config, meta: &JobMetadata) {
    let status = compute_status(meta, &config.state_root);
    if status.is_terminal() {
        let _ = crate::core::job::save_final_status_unless_killed(
            &config.state_root,
            &meta.job_id,
            status,
            meta.exit_code,
            meta.conversation_id.as_deref(),
            Some(meta.retry_count),
        );
    }
}

/// Records the reason a job could not be continued and leaves it in a clear
/// terminal state.
fn finish_uncontinuable(config: &Config, meta: &JobMetadata, reason: &str) {
    let log = JobMetadata::log_path(&config.state_root, &meta.job_id);
    append_to_log_file(&log, &format!("{RECOVERY_LINE_PREFIX}{reason}"));
    tracing::warn!(
        component = "recovery",
        job = %meta.job_id,
        error = %reason,
        action = "gave-up",
        "job interrupted during recovery"
    );
    // One ending for every interruption, whatever the log happens to hold.
    let _ = crate::core::job::save_final_status_unless_killed(
        &config.state_root,
        &meta.job_id,
        JobStatus::Failed,
        meta.exit_code,
        meta.conversation_id.as_deref(),
        Some(meta.retry_count),
    );
}

/// Increments the automatic-continuation counter (the "record continuation
/// count in the job record" contract) for a job that was just continued.
fn increment_continuation(state_root: &std::path::Path, job_id: &str) -> anyhow::Result<()> {
    let conn = crate::core::job::open_state_db(state_root)?;
    conn.execute(
        "UPDATE jobs SET continuation_count = continuation_count + 1 WHERE job_id = ?1",
        rusqlite::params![job_id],
    )?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::Utc;
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;
    use tempfile::tempdir;

    fn make_config(tmp: &tempfile::TempDir, bin: &str) -> Config {
        let ws = tmp.path().join("ws");
        fs::create_dir_all(&ws).unwrap();
        Config {
            state_root: tmp.path().join("state"),
            repos_root: ws.join(".agent-repos"),
            workspace_root: ws,
            antigravity_path: PathBuf::from(bin),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: PathBuf::from("opencode"),
            ..Default::default()
        }
    }

    /// A fake "antigravity" that writes a SUCCESS structured line and exits.
    fn fake_antigravity(bin: &std::path::Path, response: &str) {
        let script = format!(
            "#!/bin/sh\necho '{{\"status\":\"SUCCESS\",\"response\":\"{response}\",\"conversation_id\":\"conv-recovery-1\"}}'\nexit 0\n"
        );
        fs::write(bin, script).unwrap();
        fs::set_permissions(bin, fs::Permissions::from_mode(0o755)).unwrap();
    }

    /// Saves a job row that looks like it was interrupted by a restart: stored
    /// status non-terminal, a dead pid (or none), so compute_status classifies
    /// it terminal.
    fn interrupted_job(
        state_root: &std::path::Path,
        job_id: &str,
        conversation_id: Option<&str>,
        worktree: &std::path::Path,
    ) -> JobMetadata {
        crate::core::job::ensure_state_store(state_root).unwrap();
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now() - chrono::Duration::minutes(10),
            worktree_path: worktree.to_path_buf(),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: conversation_id.map(str::to_string),
            retry_count: 0,
            pid: Some(u32::MAX),
            pid_start_time: None,
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: Some(Utc::now() - chrono::Duration::minutes(10)),
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();
        meta
    }

    #[test]
    fn continues_interrupted_job_with_conversation() {
        let tmp = tempdir().unwrap();
        let bin = tmp.path().join("fake-antigravity");
        fake_antigravity(&bin, "recovered");
        let config = make_config(&tmp, bin.to_str().unwrap());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        interrupted_job(&config.state_root, "jcont", Some("conv-1"), &wt);

        let n = continue_interrupted_jobs(&config);
        assert_eq!(n, 1, "the interrupted job must be continued");

        // The recovery-specific contract: the continuation is recorded in the
        // job record, and the same stored conversation is resumed (the fake
        // antigravity receives it back and reckons it, so the persisted value
        // reflects the resumed conversation). The bare retry is exercised end
        // to end by the retry suite; here we assert the recovery effects that
        // are stable regardless of whether the fake finishes immediately.
        let after = JobMetadata::load(&config.state_root, "jcont").unwrap();
        assert_eq!(
            after.continuation_count, 1,
            "the continuation must be recorded in the job record"
        );
        assert_eq!(after.retry_count, 1, "a bare retry bumps retry_count");
        assert!(
            after.conversation_id.is_some(),
            "the resumed job must carry a conversation id"
        );
    }

    #[test]
    fn restart_continues_a_job_awaiting_credentials_without_ending_it() {
        let tmp = tempdir().unwrap();
        let bin = tmp.path().join("fake-antigravity");
        fake_antigravity(&bin, "recovered");
        let config = make_config(&tmp, bin.to_str().unwrap());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let _meta = interrupted_job(&config.state_root, "jcred", Some("conv-cred"), &wt);
        // The job expects its own per-run credentials: the expectation lives in
        // the state root and survives the restart, while the credentials
        // themselves live in the per-pod tmpfs and do not.
        crate::core::run_creds::set_job_creds_expected_for_test(&config.state_root, "jcred");

        continue_interrupted_jobs(&config);

        // The job must not be ended self-terminated: it waits for the
        // credentials the operator will re-deliver (the wait is bounded, see
        // run_creds::CREDS_AWAITING_TIMEOUT).
        assert!(
            crate::core::run_creds::is_job_creds_awaiting(&config.state_root, "jcred"),
            "a restarted job with expected-but-missing credentials must wait for them"
        );
        let after = JobMetadata::load(&config.state_root, "jcred").unwrap();
        assert_eq!(
            compute_status(&after, &config.state_root),
            JobStatus::Waiting,
            "the job must report waiting, not self-terminated"
        );
        assert_eq!(
            after.continuation_count, 1,
            "the wait consumes one restart of the bounded budget"
        );

        // The operator re-delivers the credentials; the job resumes in the same
        // conversation and worktree and completes.
        crate::core::run_creds::install_job_creds(
            &config.state_root,
            "jcred",
            &crate::core::run_creds::RunCredsPayload::default(),
        )
        .unwrap();
        assert!(
            !crate::core::run_creds::is_job_creds_awaiting(&config.state_root, "jcred"),
            "delivering the credentials clears the wait"
        );
        commands::retry::resume_waiting_job(&config, "jcred").unwrap();
        let resumed = JobMetadata::load(&config.state_root, "jcred").unwrap();
        assert!(
            matches!(resumed.status, Some(JobStatus::Done | JobStatus::Running)),
            "the job must resume after the credentials arrive: {:?}",
            resumed.status
        );
        // The fake engine reckons back its own conversation id, so the resumed
        // job carries a conversation (not the original one): this is what shows
        // the bare retry continued the job, not that it was left waiting or
        // ended.
        assert!(
            resumed.conversation_id.is_some(),
            "the job resumes with a conversation"
        );
    }

    #[test]
    fn continues_a_job_whose_program_was_about_to_start() {
        let tmp = tempdir().unwrap();
        let bin = tmp.path().join("fake-antigravity");
        fake_antigravity(&bin, "recovered");
        let config = make_config(&tmp, bin.to_str().unwrap());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        // The worker ended while it compacted the conversation for a retry.
        let mut job = interrupted_job(&config.state_root, "jabout", Some("conv-1"), &wt);
        job.pid = None;
        job.pid_start_time = None;
        job.exit_code = None;
        job.status = Some(JobStatus::Running);
        job.started_at = Some(Utc::now());
        job.save(&config.state_root).unwrap();
        assert_eq!(compute_status(&job, &config.state_root), JobStatus::Running);

        assert_eq!(continue_interrupted_jobs(&config), 1);
        let after = JobMetadata::load(&config.state_root, "jabout").unwrap();
        assert_eq!((after.continuation_count, after.retry_count), (1, 1));
    }

    #[test]
    fn does_not_continue_terminal_jobs() {
        let tmp = tempdir().unwrap();
        let bin = tmp.path().join("fake-antigravity");
        fake_antigravity(&bin, "nope");
        let config = make_config(&tmp, bin.to_str().unwrap());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();

        // A job whose stored status is already KILLED must never be touched.
        let mut killed = interrupted_job(&config.state_root, "jkilled", Some("c-k"), &wt);
        killed.status = Some(JobStatus::Killed);
        killed.save(&config.state_root).unwrap();

        let n = continue_interrupted_jobs(&config);
        assert_eq!(n, 0, "a killed job must not be auto-continued");

        let after = JobMetadata::load(&config.state_root, "jkilled").unwrap();
        assert_eq!(after.continuation_count, 0);
        assert_eq!(after.retry_count, 0);
    }

    #[test]
    fn caps_continuations_at_max() {
        let tmp = tempdir().unwrap();
        let bin = tmp.path().join("fake-antigravity");
        fake_antigravity(&bin, "cap");
        let config = make_config(&tmp, bin.to_str().unwrap());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let mut job = interrupted_job(&config.state_root, "jcap", Some("c-cap"), &wt);
        job.continuation_count = crate::core::job::MAX_RESTART_CONTINUATIONS;
        job.save(&config.state_root).unwrap();

        let n = continue_interrupted_jobs(&config);
        assert_eq!(n, 0, "a job at the max must not be auto-continued");

        // The job is left terminal with the reason.
        let after = JobMetadata::load(&config.state_root, "jcap").unwrap();
        assert!(after.status.is_some_and(|s| s.is_terminal()));
        let log = fs::read_to_string(JobMetadata::log_path(&config.state_root, "jcap")).unwrap();
        assert!(
            log.contains("maximum of"),
            "a clear reason must be recorded in the log: {log}"
        );
    }

    // A restart continuation must not compact: the job was not asked to, and
    // its conversation was fine a moment ago. Even with the job's own
    // compaction setting and the agent default on, the continuation's explicit
    // off wins, so no pre-retry compaction runs.
    #[test]
    fn restart_continuation_does_not_compact() {
        use crate::core::args::CompactFlag;
        use crate::core::config::{decide_compact_before_retry, CompactionConfig};

        let args = crate::core::commands::retry::restart_continuation_args("jcompact");
        assert_eq!(
            args.compact_before_retry,
            Some(CompactFlag::Off),
            "a continuation after a restart must skip the pre-retry compaction"
        );
        assert!(args.prompt.is_none(), "a continuation is a bare retry");

        let compact = decide_compact_before_retry(
            args.compact_before_retry.map(CompactFlag::as_bool),
            Some(true),
            &CompactionConfig::default(),
        );
        assert!(!compact, "the continuation must not trigger a compaction");
    }
}
