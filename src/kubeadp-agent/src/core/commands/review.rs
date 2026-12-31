use anyhow::{Context, Result};
use chrono::Utc;
use serde_json::json;

use crate::core::args::ReviewArgs;
use crate::core::commands::start::check_parallel_limit;
use crate::core::config::Config;
use crate::core::job::{generate_run_id, JobMetadata};
use crate::core::output::CommandOutput;
use crate::core::runner::launch_background_job;

/// Hard cap on diff size embedded in the reviewer prompt (characters).
const MAX_DIFF_CHARS: usize = 24_000;

/// Best-effort removal of the review job row that this `review` inserted with
/// `insert_new` before the background launch: if the launch then fails the row
/// must not survive (it would show up in `list` as a stale job with no pid).
/// Must only be called for a row this review just created; failures are
/// reported on stderr and never replace the caller's error.
fn discard_new_job_row(config: &Config, job_id: &str) {
    if let Err(e) = JobMetadata::delete(&config.state_root, job_id) {
        tracing::warn!(
            component = "review",
            job = %job_id,
            error = %e,
            action = "degraded",
            "failed to delete job record of a failed review"
        );
    }
}

pub fn run(config: &Config, args: &ReviewArgs) -> Result<CommandOutput> {
    run_with_idempotency(config, args, None)
}

/// Builds the reviewer prompt embedding the original prompt and diff.
pub(crate) fn build_review_prompt(
    job_id: &str,
    project: &str,
    base_ref: &str,
    original_prompt: &str,
    diff_text: &str,
) -> String {
    let diff_embedded = if diff_text.chars().count() > MAX_DIFF_CHARS {
        let head: String = diff_text.chars().take(MAX_DIFF_CHARS).collect();
        format!(
            "{}\n... (diff truncated at {} of {} characters) ...\n",
            head,
            MAX_DIFF_CHARS,
            diff_text.chars().count()
        )
    } else {
        diff_text.to_string()
    };

    format!(
        "You are reviewing changes produced by kubeadp-agent job '{job_id}' (project '{project}', base branch '{base_ref}').\n\
Original prompt of the producing job:\n>\n{original}\n\n\
Review the diff below. Do not modify any files. Report:\n\
1. Correctness issues or bugs introduced by the diff\n\
2. Security concerns\n\
3. Code quality / maintainability problems worth fixing\n\
4. Whether the changes appear to fulfill the original prompt\n\
Be specific: cite file and line. If the diff is fine, say so.\n\n\
=== DIFF (base: {base_ref}) ===\n{diff}",
        job_id = job_id,
        project = project,
        base_ref = base_ref,
        original = original_prompt.replace('\n', "\n> "),
        diff = diff_embedded,
    )
}

/// Runs a read-only review job over `args.job_id`'s worktree. When
/// `idempotency_key` is given and already bound to a job row, that existing job
/// is returned instead of starting a second review.
pub fn run_with_idempotency(
    config: &Config,
    args: &ReviewArgs,
    idempotency_key: Option<&str>,
) -> Result<CommandOutput> {
    let key = idempotency_key.filter(|k| !k.is_empty());
    if let Some(k) = key {
        if let Some((existing_id, existing_wt)) =
            crate::core::commands::start::find_key_holder(config, k)?
        {
            let log_path = JobMetadata::log_path(&config.state_root, &existing_id);
            let mut output = CommandOutput::new(json!({
                "job_id": existing_id,
                "worktree_path": existing_wt,
                "log_path": log_path.to_string_lossy().to_string(),
                "idempotent_replay": true,
            }));
            output.push_out(format!(
                "Review job '{}' already exists for this idempotency key.",
                existing_id
            ));
            return Ok(output);
        }
    }

    let target = JobMetadata::resolve(&config.state_root, &args.job_id)?;

    if !target.worktree_path.exists() {
        return Err(crate::core::error::AgentRunError::invalid(
            "worktree_not_found",
            format!(
                "Worktree directory for job '{}' does not exist at {} (it may have been deleted or cleaned)",
                args.job_id,
                target.worktree_path.display()
            ),
        )
        .into());
    }

    // A git-sync repo re-init can orphan this worktree: re-attach it before
    // the diff is computed (silent no-op when healthy).
    crate::core::repos::auto_repair_worktree(config, &target);

    // Never compute the diff from a worktree agent-run owns whose .git pointer
    // does not resolve inside the project's repos root / workspace checkout (a
    // tampered/stale pointer could redirect the diff into an
    // attacker-controlled repo). Worktrees of external (--from-worktree) jobs
    // are user-supplied and are not validated against our roots.
    if !target.external_worktree {
        crate::core::git::worktree_gitdir_in_expected_roots(
            &target.worktree_path,
            &crate::core::git::expected_worktree_roots(config, &target.project),
        )?;
    }

    let (diff_text, _fell_back) =
        crate::core::commands::diff::job_diff_text(&target, &config.state_root)
            .context("Failed to compute diff for review")?;
    if diff_text.trim().is_empty() {
        return Err(crate::core::error::AgentRunError::invalid(
            "review_no_diff",
            format!(
                "No diff found in job '{}' worktree to review (worktree is clean against '{}').",
                args.job_id, target.base_ref
            ),
        )
        .into());
    }

    let original_prompt = if !target.prompt.trim().is_empty() {
        target.prompt.clone()
    } else {
        target.resolved_prompt.clone()
    };

    let prompt = build_review_prompt(
        &args.job_id,
        &target.project,
        &target.base_ref,
        &original_prompt,
        &diff_text,
    );

    let review_job_id = generate_run_id();
    let log_path = JobMetadata::log_path(&config.state_root, &review_job_id);

    // The review job runs in PLAN mode over the target job's existing
    // worktree: it owns no worktree or branch of its own (external_worktree),
    // so clean/gc will not remove it.
    let mut meta = JobMetadata {
        job_id: review_job_id.clone(),
        project: target.project.clone(),
        prompt: format!("Review changes for job {}", target.job_id),
        resolved_prompt: prompt,
        model: args
            .reviewer_model
            .clone()
            .or_else(|| config.default_model.clone()),
        effort: config.default_effort.clone(),
        sandbox: false,
        mode: "plan".to_string(),
        add_dirs: vec![],
        print_timeout: None,
        created_at: Utc::now(),
        worktree_path: target.worktree_path.clone(),
        branch: String::new(),
        base_ref: target.base_ref.clone(),
        conversation_id: None,
        retry_count: 0,
        pid: None,
        pid_start_time: None,
        exit_code: None,
        status: None,
        hindsight: Some(false),
        auto_recall: Some(false),
        auto_retain: Some(false),
        retry_prompt: None,
        read_only: true,
        external_worktree: true,
        hindsight_bank: target.hindsight_bank.clone(),
        proxy: target.proxy.clone(),
        max_runtime: None,
        started_at: None,
        hindsight_query: None,
        hindsight_turn_sync: None,
        compact_before_retry: None,
        sandbox_info: None,
        // The review job runs on the same engine as the target job it
        // reviews (an antigravity review of a claude job must drive claude).
        engine: target.engine.clone(),
        finished_at: None,

        forked_from: None,
        continuation_count: 0,
        reason: None,
    };

    // Enforce the same max-parallel limit `start` applies before
    // launching the background reviewer job.
    check_parallel_limit(config)?;

    // Create the review job row with a plain INSERT that hard-fails on an id
    // collision instead of upserting over an existing job (the first row
    // write otherwise happens in the shared launch path
    // (`launch_background_job_with_timeout` -> `save`, an upsert) which is
    // also used by `retry`, so that shared `save` stays untouched and the
    // later save remains a plain upsert).
    meta.insert_new(&config.state_root, key)?;

    let pid = match launch_background_job(config, &mut meta) {
        Ok(pid) => pid,
        Err(e) => {
            // The row this review inserted right before the launch must not
            // survive a failed launch (the review job owns no worktree or
            // branch of its own, so only the row needs removing).
            discard_new_job_row(config, &review_job_id);
            return Err(e);
        }
    };

    let mut output = CommandOutput::new(json!({
        "job_id": review_job_id,
        "pid": pid,
        "worktree_path": target.worktree_path.to_string_lossy().to_string(),
        "log_path": log_path.to_string_lossy().to_string(),
    }));
    output.push_out(format!(
        "Review job '{}' started in background (plan mode).",
        review_job_id
    ));
    output.push_out(format!("  PID:      {}", pid));
    output.push_out(format!("  Worktree: {}", target.worktree_path.display()));
    output.push_out(format!("  Log:      {}", log_path.display()));
    output.push_out(format!(
        "Run 'kubeadp-cli job result {}' once it finishes to read the review.",
        review_job_id
    ));
    Ok(output)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn build_review_prompt_includes_original_prompt_and_diff() {
        let prompt = build_review_prompt(
            "job-123",
            "proj-a",
            "main",
            "add auth check\nsecond line",
            "diff --git a/x b/x\n+hello",
        );
        assert!(prompt.contains("job-123"));
        assert!(prompt.contains("proj-a"));
        assert!(prompt.contains("main"));
        assert!(prompt.contains("add auth check\n> second line"));
        assert!(prompt.contains("Do not modify any files."));
        assert!(prompt.contains("diff --git a/x b/x\n+hello"));
    }

    #[test]
    fn run_with_idempotency_replays_existing_job_row() {
        let dir = std::env::temp_dir().join(format!("kubeadp-review-idem-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();
        let cfg = Config {
            state_root: dir.clone(),
            ..Config::default()
        };
        let meta = JobMetadata {
            job_id: "existing-review-1".to_string(),
            project: "proj".to_string(),
            prompt: "Review changes for job parent".to_string(),
            resolved_prompt: "prompt".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "plan".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: dir.join("wt"),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
            hindsight: Some(false),
            auto_recall: Some(false),
            auto_retain: Some(false),
            retry_prompt: None,
            read_only: true,
            external_worktree: true,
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
        meta.insert_new(&dir, Some("job-uid-42")).unwrap();

        let out = run_with_idempotency(
            &cfg,
            &ReviewArgs {
                job_id: "missing-target".to_string(),
                reviewer_model: None,
            },
            Some("job-uid-42"),
        )
        .expect("idempotent replay must succeed without starting a second review");
        assert_eq!(out.data["job_id"], "existing-review-1");
        assert_eq!(out.data["idempotent_replay"], true);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
