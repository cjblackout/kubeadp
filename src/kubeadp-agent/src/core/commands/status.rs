use anyhow::Result;
use chrono::Utc;
use serde_json::json;

use crate::core::activity;
use crate::core::args::JobIdArg;
use crate::core::config::Config;
use crate::core::git::worktree_job_commits;
use crate::core::job::{
    compute_and_persist_status, extract_conversation_id_from_log, job_elapsed_seconds,
    last_attempt_log, not_started_reason, JobMetadata, JobStatus,
};
use crate::core::output::CommandOutput;

/// Why the last attempt ended, for an ending that is neither a success nor a
/// kill: what the agent noted when it did not start the attempt, else the error
/// of the engine.
fn ending_reason(config: &Config, meta: &JobMetadata, status: JobStatus) -> Option<String> {
    if !status.is_terminal() || matches!(status, JobStatus::Done | JobStatus::Killed) {
        return None;
    }
    let bytes = std::fs::read(JobMetadata::log_path(&config.state_root, &meta.job_id)).ok()?;
    let log = String::from_utf8_lossy(&bytes);
    let log = last_attempt_log(&log);
    if let Some(reason) = not_started_reason(log) {
        return Some(reason.to_string());
    }
    crate::engine::EngineRegistry::with_builtin(config)
        .for_job(meta)
        .ok()?
        .extract_error(log)
}

pub fn run(config: &Config, args: &JobIdArg) -> Result<CommandOutput> {
    let mut meta = JobMetadata::resolve(&config.state_root, &args.job_id)?;
    // The runner persists the id together with the final status; a read in
    // between must not hide an id the log already holds (same fallback as retry).
    if meta.conversation_id.is_none() {
        meta.conversation_id = extract_conversation_id_from_log(&JobMetadata::log_path(
            &config.state_root,
            &meta.job_id,
        ));
    }
    let status = compute_and_persist_status(&mut meta, &config.state_root);
    // Re-attach an orphaned worktree (git-sync repo re-init) so the
    // worktree/branch line stays meaningful; silent no-op when healthy.
    crate::core::repos::auto_repair_worktree(config, &meta);

    let now = Utc::now();
    let elapsed = job_elapsed_seconds(&meta, status, now);
    let elapsed_str = elapsed.map_or_else(
        || "n/a".to_string(),
        |secs| format_duration_secs(secs as u64),
    );

    // Job record only: the worktree facts are status-route-only, so the list
    // route (shared job_to_json) stays free of per-job git calls.
    let mut job = crate::core::job::job_to_json(&meta, status, &config.state_root)?;
    if let Some(elapsed) = elapsed {
        job["elapsed_seconds"] = json!(elapsed);
    }
    if let Some(reason) = ending_reason(config, &meta, status) {
        job["reason"] = json!(reason);
    }
    // `git log` executes no worktree program, but it follows the worktree's
    // (job-tamperable) gitdir: run it in the job's sandbox while the job's
    // policy file is still available.
    let policy = crate::core::git::existing_job_policy(&config.state_root, &meta.job_id);
    let commits = worktree_job_commits(
        &meta.worktree_path,
        &meta.base_ref,
        policy.as_deref(),
        &meta.job_id,
        status.is_terminal(),
    );
    if !commits.is_empty() {
        // Newest of base_ref..HEAD is the job's own tip (never the base).
        job["commit"] = json!(commits[0].clone());
        job["commits"] = json!(commits);
    }
    // The operator's message bookkeeping (the per-run queue): what is still
    // waiting for the next turn, and what was already delivered, through
    // which channel (`drain` = consumed into the next turn's prompt,
    // `store` = stored in the engine's conversation by the queue supervisor).
    // The text is not repeated: the operator sent it and the id is enough to
    // correlate.
    let engine_id = meta
        .engine
        .clone()
        .unwrap_or_else(|| "antigravity".to_string());
    let run = crate::engine::run::Run::from_job(&meta, &engine_id, &config.state_root);
    if let Ok(pending) = crate::engine::emulate::queue::pending(&run) {
        if !pending.is_empty() {
            let messages: Vec<serde_json::Value> = pending
                .iter()
                .map(|p| json!({ "message_id": p.message_id, "queued_at": p.queued_at }))
                .collect();
            job["queued_messages"] = json!(messages);
        }
    }
    if let Ok(delivered) = crate::engine::emulate::queue::injected_deliveries(&run, 100) {
        if !delivered.is_empty() {
            let messages: Vec<serde_json::Value> = delivered
                .iter()
                .map(|(channel, at)| json!({ "channel": channel, "at": at }))
                .collect();
            job["delivered_messages"] = json!(messages);
        }
    }

    let mut output = CommandOutput::new(json!({
        "job": job,
        "status": status.as_str(),
    }));
    output.push_out(format!("Job ID:       {}", meta.job_id));
    output.push_out(format!("Project:      {}", meta.project));
    output.push_out(format!("Status:       {}", status));
    output.push_out(format!("Elapsed:      {}", elapsed_str));
    // Informational-only activity signal: a long `antigravity -p` job writes nothing
    // to its log until it exits, so "Elapsed" alone could not distinguish
    // "working" from "stalled". Never touches job state; every missing
    // input (missing log/worktree, no /proc) degrades to a n/a value.
    if status == JobStatus::Running {
        fill_running_activity(&mut output, config, &meta);
    }
    if meta.worktree_path.exists() {
        output.push_out(format!("Worktree:     {}", meta.worktree_path.display()));
    } else {
        output.push_out(format!(
            "Worktree:     {} (directory missing on disk)",
            meta.worktree_path.display()
        ));
    }
    output.push_out(format!("Branch:       {}", meta.branch));
    output.push_out(format!("Base Ref:     {}", meta.base_ref));
    if let Some(pid) = meta.pid {
        output.push_out(format!("PID:          {}", pid));
    }
    if let Some(model) = &meta.model {
        output.push_out(format!("Model:        {}", model));
    }
    if let Some(effort) = &meta.effort {
        output.push_out(format!("Effort:       {}", effort));
    }
    // Max-runtime display + additive JSON keys. Both `*_seconds` keys are
    // ALWAYS present in the status JSON (`null` when none): `max_runtime_
    // seconds` is the limit in whole seconds (null when the job has no limit),
    // `remaining_seconds` is the time left (null when the job is not running
    // or the deadline has already passed). New clients read them; old clients
    // ignore them.
    let max_runtime_seconds = meta.max_runtime.map(|limit| limit.num_seconds());
    let remaining: Option<chrono::Duration> = if status == JobStatus::Running {
        meta.max_runtime.and_then(|limit| {
            crate::core::job::max_runtime_remaining(meta.started_at, Some(limit), now)
        })
    } else {
        None
    };
    let remaining_seconds = remaining.map(|r| r.num_seconds());
    if let Some(limit) = &meta.max_runtime {
        output.push_out(format!(
            "Max runtime:  {}",
            crate::core::job::format_max_runtime(limit)
        ));
        if let Some(rem) = &remaining {
            output.push_out(format!(
                "Remaining:    {}",
                crate::core::job::format_max_runtime(rem)
            ));
        }
    }
    output.data["max_runtime_seconds"] = json!(max_runtime_seconds);
    output.data["remaining_seconds"] = json!(remaining_seconds);
    if let Some(conv_id) = &meta.conversation_id {
        output.push_out(format!("Conversation: {}", conv_id));
    }
    output.push_out(format!("Memory:       {}", memory_display(&meta)));
    if let Some(query) = &meta.hindsight_query {
        output.push_out(format!("Hindsight query:  {}", query));
    }
    if let Some(sbx) = &meta.sandbox_info {
        output.push_out(format!(
            "Sandbox:      backend {} runtime {} policy {}",
            sbx.backend, sbx.runtime, sbx.policy_path
        ));
    }
    output.push_out(format!("Prompt:       {}", meta.prompt));

    Ok(output)
}

/// The `Memory:` status line, matching what `start` printed for the job:
/// `off` when Hindsight was disabled for it, otherwise the recall/retain
/// modes and bank actually used (a job stored before this display exists
/// reports `off`, never a fabricated "on").
fn memory_display(meta: &JobMetadata) -> String {
    match meta.hindsight {
        Some(true) => format!(
            "recall {}, retain {}, bank {}",
            if meta.auto_recall.unwrap_or(false) {
                "on"
            } else {
                "off"
            },
            if meta.auto_retain.unwrap_or(false) {
                "on"
            } else {
                "off"
            },
            meta.hindsight_bank.as_deref().unwrap_or("none")
        ),
        _ => "off".to_string(),
    }
}

/// Running-job-only extras for [`run`]: optional JSON fields (new clients
/// read them, old clients ignore them) + human lines. Purely informational
/// -- no job state is read-modified-written anywhere on this path.
fn fill_running_activity(output: &mut CommandOutput, config: &Config, meta: &JobMetadata) {
    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
    // Anchor for "idle since" when neither the log nor the worktree has any
    // mtime yet: the job's own creation time, as a `SystemTime`.
    let fallback = std::time::SystemTime::UNIX_EPOCH
        .checked_add(std::time::Duration::from_secs(
            meta.created_at.timestamp().max(0) as u64,
        ))
        .unwrap_or(std::time::UNIX_EPOCH);
    let threshold = std::time::Duration::from_secs(config.stall_minutes * 60);

    let act = activity::collect_activity_with_home(
        &log_path,
        &meta.worktree_path,
        meta.pid,
        fallback,
        Some(&crate::core::run_home::job_home(
            &config.state_root,
            &meta.job_id,
        )),
    );
    let stall = activity::assess_stall(
        act.last_activity,
        fallback,
        act.child_count,
        std::time::SystemTime::now(),
        threshold,
    );
    let last_rfc = act.last_activity.and_then(activity::system_time_to_rfc3339);

    let source = act.last_activity_source.unwrap_or("unknown");
    // The worktree scan runs under a traversal budget (see activity.rs); when
    // it is cut short the newest mtime is only an approximation, so say so in
    // the source hint. The untruncated format is byte-identical to before.
    let source_hint = if act.worktree_newest_approx {
        format!("{} (approx.)", source)
    } else {
        source.to_string()
    };
    output.push_out(format!(
        "Last activity:  {} ({})",
        last_rfc.clone().unwrap_or_else(|| "unknown".to_string()),
        source_hint
    ));
    match act.child_count {
        Some(n) if n > 0 => {
            output.push_out(format!("Children:       {n} live"));
            if let Some(cmd) = &act.newest_child_cmdline {
                output.push_out(format!("  newest child: {cmd}"));
            }
        }
        // Only reachable for Some(0): the guarded arm above covers n > 0.
        Some(_) => {
            output.push_out("Children:       0 live".to_string());
        }
        None => {
            output.push_out("Children:       n/a (/proc unavailable)".to_string());
        }
    }
    if stall.possibly_stalled {
        output.push_out(format!(
            "Idle for:       {} (possibly stalled; threshold {} min)",
            format_duration_secs(stall.idle_secs),
            config.stall_minutes
        ));
    } else {
        output.push_out(format!(
            "Idle for:       {}",
            format_duration_secs(stall.idle_secs)
        ));
    }

    // Optional, additive JSON fields (backward compatible: existing clients
    // keep the old shape, these keys simply did not exist before).
    output.data["last_activity_time"] = json!(last_rfc);
    output.data["last_activity_source"] = json!(act.last_activity_source);
    output.data["worktree_entries_scanned"] = json!(act.worktree_entries_scanned);
    output.data["worktree_hit_budget"] = json!(act.worktree_hit_budget);
    output.data["worktree_newest_approx"] = json!(act.worktree_newest_approx);
    output.data["child_process_count"] = json!(act.child_count);
    output.data["newest_child_cmdline"] = json!(act.newest_child_cmdline);
    output.data["idle_secs"] = json!(stall.idle_secs);
    output.data["idle_for"] = json!(format_duration_secs(stall.idle_secs));
    output.data["possibly_stalled"] = json!(stall.possibly_stalled);
    output.data["stall_threshold_minutes"] = json!(config.stall_minutes);
}

pub fn format_duration_secs(secs: u64) -> String {
    if secs < 60 {
        format!("{}s", secs)
    } else if secs < 3600 {
        let mins = secs / 60;
        let rem_secs = secs % 60;
        format!("{}m {}s", mins, rem_secs)
    } else {
        let hours = secs / 3600;
        let rem = secs % 3600;
        let mins = rem / 60;
        let rem_secs = rem % 60;
        format!("{}h {}m {}s", hours, mins, rem_secs)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    fn save_job(state_root: &std::path::Path, job_id: &str) {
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
            created_at: chrono::Utc::now(),
            worktree_path: std::path::PathBuf::from("/nonexistent"),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();
    }

    #[test]
    fn test_status_resolves_unique_job_id_prefix() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "abc12345");

        // The full ID works...
        assert!(run(
            &config,
            &JobIdArg {
                job_id: "abc12345".to_string()
            }
        )
        .is_ok());
        // ...and so does a unique prefix of it.
        let res = run(
            &config,
            &JobIdArg {
                job_id: "abc1".to_string(),
            },
        );
        assert!(
            res.is_ok(),
            "status with a unique ID prefix should resolve: {:?}",
            res.err()
        );
    }

    #[test]
    fn status_says_why_an_attempt_ended() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "why1");
        let mut meta = JobMetadata::load(&config.state_root, "why1").unwrap();
        meta.status = Some(JobStatus::Failed);
        meta.save(&config.state_root).unwrap();
        let log = JobMetadata::log_path(&config.state_root, "why1");
        std::fs::create_dir_all(log.parent().unwrap()).unwrap();
        let reason = |text: &str| {
            std::fs::write(&log, text).unwrap();
            let args = JobIdArg {
                job_id: "why1".to_string(),
            };
            run(&config, &args).unwrap().data["job"]["reason"].clone()
        };

        assert_eq!(
            reason("[recovery] interrupted by a restart\n"),
            "interrupted by a restart"
        );
        assert!(reason("nothing to say\n").is_null());
        let retried = "[recovery] old\n==================== RETRY AT 2026-01-01T00:00:00Z ====================\n";
        assert!(reason(retried).is_null());
    }

    #[test]
    fn test_status_rejects_ambiguous_job_id_prefix() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "abc1x1");
        save_job(&config.state_root, "abc1y2");

        let err = run(
            &config,
            &JobIdArg {
                job_id: "abc1".to_string(),
            },
        )
        .unwrap_err();
        assert!(err.to_string().contains("ambiguous"), "got: {}", err);
    }

    #[test]
    fn test_status_memory_line_reports_enabled_job() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "memon1");
        let mut meta = JobMetadata::load(&config.state_root, "memon1").unwrap();
        meta.hindsight = Some(true);
        meta.auto_recall = Some(true);
        meta.auto_retain = Some(true);
        meta.hindsight_bank = Some("project-a".to_string());
        meta.save(&config.state_root).unwrap();

        let out = run(
            &config,
            &JobIdArg {
                job_id: "memon1".to_string(),
            },
        )
        .expect("status should succeed");
        assert!(
            out.stdout_lines
                .contains(&"Memory:       recall on, retain on, bank project-a".to_string()),
            "got: {:?}",
            out.stdout_lines
        );
    }

    #[test]
    fn test_status_memory_line_off_for_disabled_or_unrecorded_jobs() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };

        // A job started with --hindsight off ...
        save_job(&config.state_root, "memoff");
        let mut meta = JobMetadata::load(&config.state_root, "memoff").unwrap();
        meta.hindsight = Some(false);
        meta.auto_recall = Some(false);
        meta.auto_retain = Some(false);
        meta.save(&config.state_root).unwrap();
        let out = run(
            &config,
            &JobIdArg {
                job_id: "memoff".to_string(),
            },
        )
        .expect("status should succeed");
        assert!(
            out.stdout_lines.contains(&"Memory:       off".to_string()),
            "got: {:?}",
            out.stdout_lines
        );

        // ... and a job that never recorded its memory choice: off, never a
        // fabricated "on".
        save_job(&config.state_root, "memuns");
        let out = run(
            &config,
            &JobIdArg {
                job_id: "memuns".to_string(),
            },
        )
        .expect("status should succeed");
        assert!(
            out.stdout_lines.contains(&"Memory:       off".to_string()),
            "got: {:?}",
            out.stdout_lines
        );
    }

    #[test]
    fn test_status_hindsight_query_line_only_when_stored() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };

        // A job with a stored explicit recall query: one extra line, right
        // after the Memory: line.
        save_job(&config.state_root, "hinq1");
        let mut meta = JobMetadata::load(&config.state_root, "hinq1").unwrap();
        meta.hindsight = Some(true);
        meta.hindsight_query = Some("my recall query".to_string());
        meta.save(&config.state_root).unwrap();
        let out = run(
            &config,
            &JobIdArg {
                job_id: "hinq1".to_string(),
            },
        )
        .expect("status should succeed");
        let lines = &out.stdout_lines;
        let memory_idx = lines
            .iter()
            .position(|l| l.starts_with("Memory:"))
            .expect("Memory line present");
        let query_idx = lines
            .iter()
            .position(|l| l == "Hindsight query:  my recall query");
        assert!(
            query_idx.is_some(),
            "Hindsight query line present: {lines:?}"
        );
        let query_idx = query_idx.unwrap();
        assert!(
            query_idx > memory_idx,
            "query line must come after the Memory line: {:?}",
            lines
        );
        assert_eq!(query_idx, memory_idx + 1);

        // A job without a stored query: no such line at all.
        save_job(&config.state_root, "hinq2");
        let out = run(
            &config,
            &JobIdArg {
                job_id: "hinq2".to_string(),
            },
        )
        .expect("status should succeed");
        assert!(
            !out.stdout_lines
                .iter()
                .any(|l| l.starts_with("Hindsight query")),
            "no Hindsight query line for a job without one: {:?}",
            out.stdout_lines
        );
    }

    #[test]
    fn test_status_sandbox_line_and_json_object() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };

        // Without persisted sandbox info: no Sandbox line and no job.sandbox_info JSON key.
        save_job(&config.state_root, "sbx00");
        let out = run(
            &config,
            &JobIdArg {
                job_id: "sbx00".to_string(),
            },
        )
        .expect("status should succeed");
        assert!(
            !out.stdout_lines.iter().any(|l| l.starts_with("Sandbox:")),
            "no Sandbox line without sandbox info: {:?}",
            out.stdout_lines
        );
        assert!(out.data["job"].get("sandbox_info").is_none());

        // With persisted sandbox info (a launched job): the line + the JSON object.
        save_job(&config.state_root, "sbx01");
        let mut meta = JobMetadata::load(&config.state_root, "sbx01").unwrap();
        meta.sandbox_info = Some(crate::sandbox::SandboxInfo {
            backend: "gvisor".to_string(),
            runtime: "gvisor".to_string(),
            policy_path: "/state/sbx01.policy.json".to_string(),
        });
        meta.save(&config.state_root).unwrap();
        let out = run(
            &config,
            &JobIdArg {
                job_id: "sbx01".to_string(),
            },
        )
        .expect("status should succeed");
        let sandbox_line = out
            .stdout_lines
            .iter()
            .find(|l| l.starts_with("Sandbox:"))
            .expect("Sandbox line present");
        assert!(
            sandbox_line.contains("backend gvisor runtime gvisor policy /state/sbx01.policy.json"),
            "Sandbox line content: {sandbox_line}"
        );
        assert_eq!(
            out.data["job"]["sandbox_info"],
            json!({
                "backend": "gvisor",
                "runtime": "gvisor",
                "policy_path": "/state/sbx01.policy.json",
            })
        );
    }

    fn git(args: &[&str], dir: &std::path::Path) {
        let out = std::process::Command::new("git")
            .current_dir(dir)
            .args(args)
            .output()
            .unwrap();
        assert!(
            out.status.success(),
            "git {args:?}: {}",
            String::from_utf8_lossy(&out.stderr)
        );
    }

    fn commit_in(dir: &std::path::Path, file: &str, msg: &str) -> String {
        std::fs::write(dir.join(file), "x").unwrap();
        git(&["add", file], dir);
        git(&["commit", "-q", "-m", msg], dir);
        String::from_utf8(
            std::process::Command::new("git")
                .current_dir(dir)
                .args(["rev-parse", "HEAD"])
                .output()
                .unwrap()
                .stdout,
        )
        .unwrap()
        .trim()
        .to_string()
    }

    #[test]
    fn test_status_reports_stable_elapsed_and_job_commits() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "sts1");

        // A finished job (no stored status -> compute_status derives it from the
        // finished record) on a worktree whose base has one commit the job made.
        let wt = temp.path().join("wt");
        std::fs::create_dir_all(&wt).unwrap();
        git(&["init", "-q", "-b", "main"], &wt);
        git(&["config", "user.name", "t"], &wt);
        git(&["config", "user.email", "t@e.com"], &wt);
        std::fs::write(wt.join("base.txt"), "b").unwrap();
        git(&["add", "base.txt"], &wt);
        git(&["commit", "-q", "-m", "base"], &wt);
        git(&["checkout", "-q", "-b", "job/t"], &wt);
        let tip = commit_in(&wt, "job.txt", "job work");

        let mut meta = JobMetadata::load(&config.state_root, "sts1").unwrap();
        let start = chrono::Utc::now() - chrono::Duration::seconds(100);
        meta.worktree_path = wt.clone();
        meta.base_ref = "main".to_string();
        meta.started_at = Some(start);
        meta.save(&config.state_root).unwrap();
        // Transition to a finished job through the real terminal path: this is
        // what stamps `finished_at` on the record (save() intentionally does
        // not touch it), so the elapsed can be measured from it.
        crate::core::job::save_final_status_unless_killed(
            &config.state_root,
            "sts1",
            crate::core::job::JobStatus::Done,
            Some(0),
            None,
            Some(0),
        )
        .unwrap();

        // finished_at is now stamped on the record; the finished job's elapsed
        // is derived from it (started_at was backdated), so it is a fixed
        // number that must not move between polls.
        let reloaded = JobMetadata::load(&config.state_root, "sts1").unwrap();
        let finished = reloaded
            .finished_at
            .expect("terminal path must stamp finished_at");
        let start = reloaded.started_at.expect("started_at is set");
        let expected = (finished - start).num_seconds().max(0);

        // The worktree facts and the stable elapsed appear on the status route.
        let out = run(
            &config,
            &JobIdArg {
                job_id: "sts1".to_string(),
            },
        )
        .unwrap();
        assert_eq!(
            out.data["job"]["commit"],
            json!(tip),
            "commit is the job's newest commit: {}",
            out.data["job"]
        );
        assert_eq!(
            out.data["job"]["commits"],
            json!([tip]),
            "commits is the job's added commit(s): {}",
            out.data["job"]
        );
        assert_eq!(
            out.data["job"]["elapsed_seconds"],
            json!(expected),
            "finished job elapsed is finished_at - started_at: {}",
            out.data["job"]
        );
        let line = format!("Elapsed:      {}", format_duration_secs(expected as u64));
        assert!(
            out.stdout_lines.contains(&line),
            "the text shows the same time: {:?}",
            out.stdout_lines
        );

        // Polling again later must not change the finished job's elapsed.
        std::thread::sleep(std::time::Duration::from_millis(20));
        let again = run(
            &config,
            &JobIdArg {
                job_id: "sts1".to_string(),
            },
        )
        .unwrap();
        assert_eq!(
            again.data["job"]["elapsed_seconds"],
            json!(expected),
            "elapsed_seconds must not grow after the job finished"
        );
    }

    #[test]
    fn test_status_omits_commit_when_job_made_no_commits() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "sts2");

        // Worktree whose branch has NOT advanced past base: HEAD == base, so the
        // job made no commit of its own.
        let wt = temp.path().join("wt2");
        std::fs::create_dir_all(&wt).unwrap();
        git(&["init", "-q", "-b", "main"], &wt);
        git(&["config", "user.name", "t"], &wt);
        git(&["config", "user.email", "t@e.com"], &wt);
        std::fs::write(wt.join("base.txt"), "b").unwrap();
        git(&["add", "base.txt"], &wt);
        git(&["commit", "-q", "-m", "base"], &wt);
        git(&["checkout", "-q", "-b", "job/t"], &wt);

        let mut meta = JobMetadata::load(&config.state_root, "sts2").unwrap();
        meta.worktree_path = wt.clone();
        meta.base_ref = "main".to_string();
        meta.save(&config.state_root).unwrap();

        // A job with no commits of its own (branch == base) must report no
        // `commit`/`commits`: the base commit is never reported as the job's
        // own. This holds regardless of the computed status.
        let out = run(
            &config,
            &JobIdArg {
                job_id: "sts2".to_string(),
            },
        )
        .unwrap();
        assert!(
            out.data["job"].get("commit").is_none(),
            "no commit when the job made none: {}",
            out.data["job"]
        );
        assert!(
            out.data["job"].get("commits").is_none(),
            "no commits when the job made none: {}",
            out.data["job"]
        );
    }

    /// The status of a STARTING job (HEAD == base, no commits yet) must
    /// answer without waiting for a program: the sandboxed git call is the
    /// only spawn on this route. The call may start in the background; a
    /// fake launcher that only answers after 30 s must not make the route
    /// wait.
    #[test]
    fn test_status_of_a_starting_job_answers_without_a_program() {
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("repos"),
            ..Default::default()
        };
        save_job(&config.state_root, "fast1");

        // The job's private repository and a fresh worktree: HEAD == base.
        let repo = crate::core::repos::private_repo_path(&config, "p");
        std::fs::create_dir_all(&repo).unwrap();
        git(&["init", "-q", "-b", "main"], &repo);
        git(&["config", "user.name", "t"], &repo);
        git(&["config", "user.email", "t@e.com"], &repo);
        commit_in(&repo, "seed.txt", "base commit");
        let wt = temp.path().join("ws").join("starting");
        let base = crate::core::git::create_worktree(&repo, &wt, "job/starting", "main").unwrap();

        let mut meta = JobMetadata::load(&config.state_root, "fast1").unwrap();
        meta.worktree_path = wt.clone();
        meta.base_ref = base;
        meta.branch = "job/starting".to_string();
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(chrono::Utc::now());
        meta.save(&config.state_root).unwrap();
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "fast1",
            &wt,
            Some(&repo),
        );

        // A launcher that only answers after 30 s: a status that waited on
        // the sandboxed git call would be stuck long before then.
        let marker = temp.path().join("spawned");
        let launcher = temp.path().join("sleepy-launcher.sh");
        std::fs::write(
            &launcher,
            format!("#!/bin/sh\ntouch {}\nsleep 30\n", marker.display()),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&launcher, std::fs::Permissions::from_mode(0o755)).unwrap();
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", &launcher);

        let started = std::time::Instant::now();
        let out = run(
            &config,
            &JobIdArg {
                job_id: "fast1".to_string(),
            },
        )
        .unwrap();
        let elapsed = started.elapsed();
        assert!(
            elapsed < std::time::Duration::from_secs(1),
            "the status of a starting job waited on a program: {elapsed:?}"
        );
        assert_eq!(out.data["status"], "running");
        assert!(
            out.data["job"].get("commit").is_none(),
            "a starting job has no commits: {}",
            out.data["job"]
        );

        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    /// A RUNNING job whose HEAD moved past the base: the status must answer
    /// at once with the last known commits (none yet) and pick up the real
    /// list once the sandboxed git call finishes in the background -- it
    /// never waits on it.
    #[test]
    fn test_status_of_a_running_job_never_waits_for_the_git_call() {
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("repos"),
            ..Default::default()
        };
        save_job(&config.state_root, "fast2");

        let repo = crate::core::repos::private_repo_path(&config, "p");
        std::fs::create_dir_all(&repo).unwrap();
        git(&["init", "-q", "-b", "main"], &repo);
        git(&["config", "user.name", "t"], &repo);
        git(&["config", "user.email", "t@e.com"], &repo);
        commit_in(&repo, "seed.txt", "base commit");
        let wt = temp.path().join("ws").join("running");
        let base = crate::core::git::create_worktree(&repo, &wt, "job/running", "main").unwrap();
        commit_in(&wt, "out.txt", "job commit");

        let mut meta = JobMetadata::load(&config.state_root, "fast2").unwrap();
        meta.worktree_path = wt.clone();
        meta.base_ref = base;
        meta.branch = "job/running".to_string();
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(chrono::Utc::now());
        meta.save(&config.state_root).unwrap();
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "fast2",
            &wt,
            Some(&repo),
        );

        // A launcher that only answers once released: while unreleased it
        // would hang any status call that waits on it.
        let fake = "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef";
        let marker = temp.path().join("spawned");
        let release = temp.path().join("release");
        let launcher = temp.path().join("gated-launcher.sh");
        std::fs::write(
            &launcher,
            format!(
                "#!/bin/sh\nwhile [ ! -f {} ]; do sleep 0.1; done\ntouch {}\necho {}\n",
                release.display(),
                marker.display(),
                fake
            ),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&launcher, std::fs::Permissions::from_mode(0o755)).unwrap();
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", &launcher);
        // Released up front: a status call that waited on the sandboxed git
        // would get the fake answer immediately and fail the assertion below
        // instead of hanging.
        std::fs::write(&release, "go").unwrap();

        let started = std::time::Instant::now();
        let first = run(
            &config,
            &JobIdArg {
                job_id: "fast2".to_string(),
            },
        )
        .unwrap();
        let elapsed = started.elapsed();
        assert!(
            elapsed < std::time::Duration::from_secs(1),
            "the status of a running job waited on the git call: {elapsed:?}"
        );
        assert!(
            first.data["job"].get("commit").is_none(),
            "the first answer is the last known commits, not a waited-on call: {}",
            first.data["job"]
        );

        // The sandboxed call happens in the background; its answer flows in
        // on a later poll.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(15);
        loop {
            let out = run(
                &config,
                &JobIdArg {
                    job_id: "fast2".to_string(),
                },
            )
            .unwrap();
            if out.data["job"].get("commit").and_then(|v| v.as_str()) == Some(fake)
                && marker.exists()
            {
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the background git call never answered: {}",
                out.data["job"]
            );
            std::thread::sleep(std::time::Duration::from_millis(200));
        }

        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    /// A SETTLED job still goes through the sandboxed git call (a
    /// job-tamperable gitdir is exactly why the sandbox exists) -- and the
    /// route waits on it, since nothing changes anymore and the answer is
    /// then served from the per-job cache.
    #[test]
    fn test_status_of_a_settled_job_keeps_the_sandboxed_git_call() {
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("repos"),
            ..Default::default()
        };
        save_job(&config.state_root, "settled1");

        let repo = crate::core::repos::private_repo_path(&config, "p");
        std::fs::create_dir_all(&repo).unwrap();
        git(&["init", "-q", "-b", "main"], &repo);
        git(&["config", "user.name", "t"], &repo);
        git(&["config", "user.email", "t@e.com"], &repo);
        commit_in(&repo, "seed.txt", "base commit");
        let wt = temp.path().join("ws").join("settled");
        let base = crate::core::git::create_worktree(&repo, &wt, "job/settled", "main").unwrap();
        commit_in(&wt, "out.txt", "job commit");

        let mut meta = JobMetadata::load(&config.state_root, "settled1").unwrap();
        meta.worktree_path = wt.clone();
        meta.base_ref = base;
        meta.branch = "job/settled".to_string();
        meta.save(&config.state_root).unwrap();
        crate::core::job::save_final_status_unless_killed(
            &config.state_root,
            "settled1",
            JobStatus::Done,
            Some(0),
            None,
            Some(0),
        )
        .unwrap();
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "settled1",
            &wt,
            Some(&repo),
        );

        // A fast fake launcher: the sandboxed call still happens.
        let fake = "cafebabecafebabecafebabecafebabecafebabe";
        let marker = temp.path().join("spawned");
        let launcher = temp.path().join("fake-launcher.sh");
        std::fs::write(
            &launcher,
            format!("#!/bin/sh\ntouch {}\necho {}\n", marker.display(), fake),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&launcher, std::fs::Permissions::from_mode(0o755)).unwrap();
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", &launcher);

        let out = run(
            &config,
            &JobIdArg {
                job_id: "settled1".to_string(),
            },
        )
        .unwrap();
        assert_eq!(
            out.data["job"].get("commit").and_then(|v| v.as_str()),
            Some(fake),
            "a settled job answers with the sandboxed git call's commits"
        );
        assert!(
            marker.exists(),
            "a settled job must still go through the sandboxed git call"
        );

        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    /// The per-job commit cache must never hold its lock while a program
    /// runs: one slow sandboxed git call for job A must not delay the
    /// status of any other job.
    #[test]
    fn test_status_of_a_settled_job_does_not_block_other_jobs() {
        // The test body touches the process-global KUBEADP_SANDBOX_LAUNCHER
        // variable (and removes it); serialize against the other launcher
        // tests for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();

        let temp = tempdir().unwrap();
        let state = temp.path().join("state");
        std::fs::create_dir_all(&state).unwrap();
        let config = crate::core::config::Config {
            state_root: state,
            repos_root: temp.path().join("repos"),
            ..Default::default()
        };

        // Job A: settled, with a commit, whose sandboxed git call is slow.
        let repo = crate::core::repos::private_repo_path(&config, "p");
        std::fs::create_dir_all(&repo).unwrap();
        git(&["init", "-q", "-b", "main"], &repo);
        git(&["config", "user.name", "t"], &repo);
        git(&["config", "user.email", "t@e.com"], &repo);
        commit_in(&repo, "seed.txt", "base commit");

        let wt_a = temp.path().join("ws").join("settled-slow");
        let base_a =
            crate::core::git::create_worktree(&repo, &wt_a, "job/settled-slow", "main").unwrap();
        save_job(&config.state_root, "lock-a");
        let mut meta = crate::core::job::JobMetadata::load(&config.state_root, "lock-a").unwrap();
        meta.worktree_path = wt_a.clone();
        meta.base_ref = base_a.clone();
        meta.branch = "job/settled-slow".to_string();
        meta.save(&config.state_root).unwrap();
        commit_in(&wt_a, "out.txt", "job commit");
        crate::core::job::save_final_status_unless_killed(
            &config.state_root,
            "lock-a",
            JobStatus::Done,
            Some(0),
            None,
            Some(0),
        )
        .unwrap();
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "lock-a",
            &wt_a,
            Some(&repo),
        );

        // Job B: running, its own worktree, answered for the first time.
        save_job(&config.state_root, "lock-b");
        let wt_b = temp.path().join("ws").join("running-other");
        let base_b =
            crate::core::git::create_worktree(&repo, &wt_b, "job/running-other", "main").unwrap();
        let mut meta = crate::core::job::JobMetadata::load(&config.state_root, "lock-b").unwrap();
        meta.worktree_path = wt_b.clone();
        meta.base_ref = base_b.clone();
        meta.branch = "job/running-other".to_string();
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(chrono::Utc::now());
        meta.save(&config.state_root).unwrap();
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "lock-b",
            &wt_b,
            Some(&repo),
        );

        // The launcher is slow: job A's direct call holds it for five
        // seconds.
        let marker_a = temp.path().join("spawned-a");
        let launcher = temp.path().join("slow-launcher.sh");
        std::fs::write(
            &launcher,
            format!(
                "#!/bin/sh\nsleep 5\ntouch {}\necho 1234567890abcdef1234567890abcdef12345678\n",
                marker_a.display()
            ),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&launcher, std::fs::Permissions::from_mode(0o755)).unwrap();
        std::env::set_var("KUBEADP_SANDBOX_LAUNCHER", &launcher);

        // Job A's status runs its (slow) call on another thread.
        let (tx, rx) = std::sync::mpsc::channel();
        {
            let config = config.clone();
            std::thread::spawn(move || {
                let out = run(
                    &config,
                    &JobIdArg {
                        job_id: "lock-a".into(),
                    },
                );
                let _ = tx.send(out);
            });
        }
        // Let job A's call reach the slow launcher before measuring job B.
        std::thread::sleep(std::time::Duration::from_millis(250));

        // Job B's status must answer within a second while job A's call is
        // still running.
        let started = std::time::Instant::now();
        let out_b = run(
            &config,
            &JobIdArg {
                job_id: "lock-b".into(),
            },
        )
        .unwrap();
        assert!(
            started.elapsed() < std::time::Duration::from_secs(1),
            "job B's status waited {} while job A's git call was running",
            started.elapsed().as_millis()
        );
        assert!(
            out_b.data["job"].get("commit").is_none(),
            "job B's first answer is the last known commits: none yet"
        );

        let out_a = rx.recv().unwrap().unwrap();
        assert!(
            out_a.data["job"].get("commit").and_then(|v| v.as_str())
                == Some("1234567890abcdef1234567890abcdef12345678"),
            "job A's settled status carries the sandboxed git call's answer"
        );
        assert!(marker_a.exists(), "job A ran the slow sandboxed git call");

        std::env::remove_var("KUBEADP_SANDBOX_LAUNCHER");
    }

    #[test]
    fn test_status_reports_per_job_hindsight_memory_contract() {
        let temp = tempdir().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        save_job(&config.state_root, "memjob1");
        // No bank, queue, or saved status: field is omitted.
        let out = run(
            &config,
            &JobIdArg {
                job_id: "memjob1".to_string(),
            },
        )
        .unwrap();
        assert!(out.data["job"].get("hindsight_memory").is_none());

        // Enqueue a waiting retain item for this job; status emits hindsight_memory.
        let mut queue =
            crate::core::hindsight_queue::HindsightRetainQueue::load(&config.state_root).unwrap();
        queue
            .enqueue_document_with_tags("memjob1", "bank-alpha", vec!["job".into()], "res", "ctx")
            .unwrap();

        let out = run(
            &config,
            &JobIdArg {
                job_id: "memjob1".to_string(),
            },
        )
        .unwrap();
        let mem = &out.data["job"]["hindsight_memory"];
        assert_eq!(mem["bank"], json!("bank-alpha"));
        assert_eq!(mem["waiting"], json!(1));
        assert_eq!(mem["state"], json!("waiting"));
        assert!(mem["last_success_at"].is_null());
        assert!(mem["last_error"].is_null());

        // Job with hindsight enabled and auto_retain enabled reports pending before retain runs.
        save_job(&config.state_root, "memjob2");
        let mut meta2 = JobMetadata::load(&config.state_root, "memjob2").unwrap();
        meta2.hindsight = Some(true);
        meta2.auto_retain = Some(true);
        meta2.hindsight_bank = Some("bank-beta".to_string());
        meta2.save(&config.state_root).unwrap();
        let out2 = run(
            &config,
            &JobIdArg {
                job_id: "memjob2".to_string(),
            },
        )
        .unwrap();
        assert_eq!(
            out2.data["job"]["hindsight_memory"]["state"],
            json!("pending")
        );
        assert_eq!(
            out2.data["job"]["hindsight_memory"]["bank"],
            json!("bank-beta")
        );
    }
}
