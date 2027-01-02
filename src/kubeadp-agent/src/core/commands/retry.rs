use anyhow::{bail, Context, Result};
use chrono::Utc;
use rusqlite::params;
use serde_json::json;
use std::fs::OpenOptions;
use std::io::Write;

use crate::core::antigravity_conversations;
use crate::core::args::{CompactFlag, HindsightFlag, RetryArgs};
use crate::core::commands::start::check_parallel_limit;
use crate::core::config::Config;
use crate::core::hindsight::{
    append_to_log_file, execute_recall, extract_prompt_text, parse_recall_items,
    parse_recall_response, prepend_recalled_context, resolve_turn_sync_enabled,
    validate_hindsight_query,
};
use crate::core::hindsight_session::HindsightSessionState;
#[cfg(not(feature = "engine"))]
use crate::core::job::extract_conversation_id_from_log;
use crate::core::job::{compute_status, restore_conversation_id, JobMetadata, JobStatus};
use crate::core::output::CommandOutput;
use crate::core::runner::{launch_background_job, PROMPT_ARGV_MAX_BYTES};

/// Continuation prompt passed when resuming a paused job.
pub const PAUSED_RESUME_PROMPT: &str =
    "Continue from where you were paused. Review the current worktree state and complete the task.";

pub fn run(config: &Config, args: &RetryArgs) -> Result<CommandOutput> {
    run_inner(config, args, false)
}

/// The retry arguments for continuing a job after a worker restart.
///
/// A restart continuation is a bare retry (no new prompt) that resumes the
/// stored conversation in the same worktree. It is not a fresh attempt the user
/// asked to compact, and the conversation was fine a moment ago, so it skips
/// the pre-retry compaction. Compacting here made every interrupted job
/// summarise its conversation at the same time - each with its own 600 MB
/// engine server, up to 300 s each - which is what broke them on a restart.
pub fn restart_continuation_args(job_id: &str) -> RetryArgs {
    RetryArgs {
        model: None,
        job_id: job_id.to_string(),
        hindsight: None,
        hindsight_query: None,
        hindsight_turn_sync: None,
        prompt: None,
        credentials: None,
        compact_before_retry: Some(CompactFlag::Off),
    }
}

/// Resumes a job whose continuation or retry was held waiting for per-run
/// credentials once those credentials have been delivered.
pub fn resume_waiting_job(config: &Config, job_id: &str) -> Result<CommandOutput> {
    let args = restart_continuation_args(job_id);
    run(config, &args)
}

/// Resumes a paused job by reusing the retry path (slot check, quota admission,
/// conversation resume, and message-queue drain), while excluding the paused
/// duration from the job's `max_runtime` clock.
pub fn resume_paused_job(
    config: &Config,
    job_id: &str,
    prompt: Option<&str>,
) -> Result<CommandOutput> {
    let continuation = match prompt {
        Some(text) => format!("{PAUSED_RESUME_PROMPT}\n\n{text}"),
        None => PAUSED_RESUME_PROMPT.to_string(),
    };
    let args = RetryArgs {
        model: None,
        job_id: job_id.to_string(),
        hindsight: None,
        hindsight_query: None,
        hindsight_turn_sync: None,
        compact_before_retry: None,
        prompt: Some(continuation),
        credentials: None,
    };
    run_inner(config, &args, true)
}

/// Compacts the conversation of a claimed attempt with the engine's own means,
/// before anything is recalled for it. Every retry goes through here: of a user,
/// of the operator after a stall, after a restart, and the resume of a paused
/// job. An empty conversation is a success; a stop ends the engine's program.
#[cfg(feature = "engine")]
fn compact_conversation(
    config: &Config,
    job_engine: &std::sync::Arc<dyn crate::engine::Engine>,
    meta: &JobMetadata,
    attempt: &crate::core::compacting::RetryCompaction,
) -> Result<()> {
    let engine_id = job_engine.id().to_string();
    let run = crate::engine::run::Run::from_job(meta, &engine_id, &config.state_root);
    let instructions = config.compaction_live().instructions;
    let result = attempt.run(|| -> Result<crate::engine::run::Compaction> {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()?;
        runtime.block_on(async {
            tokio::select! {
                result = job_engine.compact(&run, instructions.as_deref()) => Ok(result?),
                () = async {
                    while !attempt.stopped() {
                        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
                    }
                } => Err(anyhow::anyhow!("the compaction was stopped")),
            }
        })
    });

    match result {
        Ok(crate::engine::run::Compaction::Done {
            tokens_before,
            tokens_after,
        }) => {
            if let Ok(db) = crate::state::StateDb::open(&config.state_root) {
                let _ = db.runs_meta().record_compact(
                    &meta.job_id,
                    crate::engine::run::RunKind::Job,
                    "compacted before retry",
                    "retry",
                    tokens_before.map(|t| t as i64),
                    tokens_after.map(|t| t as i64),
                );
            }
            Ok(())
        }
        Ok(crate::engine::run::Compaction::NothingToCompact) => Ok(()),
        Err(e) => Err(crate::core::error::AgentRunError::invalid(
            "compact_before_retry_failed",
            format!("not started: compacting the conversation failed: {e}"),
        )
        .into()),
    }
}

/// What the checks of a retry decided, for the steps that prepare and start it.
struct RetryPlan {
    start_over: bool,
    fork_fresh: bool,
    resolved_bank: Option<String>,
    hindsight_enabled: bool,
    auto_recall: bool,
    auto_retain: bool,
    hindsight_query: Option<String>,
    log_path: std::path::PathBuf,
}

fn run_inner(config: &Config, args: &RetryArgs, allow_paused: bool) -> Result<CommandOutput> {
    let mut meta = JobMetadata::resolve(&config.state_root, &args.job_id)?;

    // The engine this job runs on: the recorded engine, else the job role
    // default (a `None` row is antigravity by the legacy-row convention). Drives
    // engine-specific conversation recovery, the E4 drain and quota
    // admission below.
    #[cfg(feature = "engine")]
    let job_engine: std::sync::Arc<dyn crate::engine::Engine> = {
        let registry = crate::engine::EngineRegistry::with_builtin(config);
        registry.for_job(&meta).unwrap_or_else(|_| {
            registry
                .engine("antigravity")
                .expect("antigravity is a builtin engine")
        })
    };
    let status = compute_status(&meta, &config.state_root);

    // A follow-up turn: continue the same conversation with a NEW prompt
    // instead of re-running the stored one. `done` jobs become retryable
    // only together with this flag.
    let follow_up = args.prompt.is_some();

    // Per-job Hindsight switch. `off` wins over the stored per-job choice and
    // every server-side default: no recall, no retain, for this retry. `on`
    // re-enables Hindsight using the server's configured recall/retain
    // defaults (same as `start --hindsight on`); an absent flag keeps the
    // stored per-job choice (or the server default for jobs with none stored).
    let (hindsight_enabled, auto_recall, auto_retain) = match args.hindsight {
        Some(HindsightFlag::Off) => (false, false, false),
        Some(HindsightFlag::On) => (
            true,
            config.hindsight_auto_recall,
            config.hindsight_auto_retain,
        ),
        None => (
            meta.hindsight.unwrap_or(config.hindsight_enabled),
            meta.auto_recall.unwrap_or(config.hindsight_auto_recall),
            meta.auto_retain.unwrap_or(config.hindsight_auto_retain),
        ),
    };

    // Re-resolve the bank from the hot-reloaded project-banks map on retry so
    // a changed Project bank takes effect on the new attempt. Never guess the
    // project name or fall back to a global worker default; keep the job's
    // existing operator-supplied bank when the map has no entry.
    let resolved_bank = crate::core::hindsight::lookup_project_bank(&meta.project)
        .or_else(|| meta.hindsight_bank.clone());

    // Explicit recall query: reject it when this retry explicitly disables
    // Hindsight (it would never be used), and validate it (trim, non-empty,
    // bounded length) before the attempt is claimed.
    if args.hindsight == Some(HindsightFlag::Off) && args.hindsight_query.is_some() {
        return Err(crate::core::error::AgentRunError::invalid(
            "hindsight_query_without_recall",
            "--hindsight-query cannot be used with --hindsight off (recall is disabled for this job)",
        )
        .into());
    }
    let hindsight_query = validate_hindsight_query(&args.hindsight_query)?;

    // Handle per-run credentials carried inline with the retry request:
    //   - Some(empty) => job has no credentials left; clear expected marker
    //   - Some(non-empty) => install credentials before launching
    //   - None => refuse if credentials are expected but absent, marking waiting
    if let Some(ref creds) = args.credentials {
        if creds.items.is_empty() {
            crate::core::run_creds::remove_job_creds_and_marks(&config.state_root, &meta.job_id);
        } else {
            crate::core::run_creds::install_job_creds(&config.state_root, &meta.job_id, creds)
                .map_err(|e| {
                    crate::core::error::AgentRunError::invalid(
                        "run_creds_install_failed",
                        format!("cannot write the run's credentials: {e}"),
                    )
                })?;
        }
    } else if crate::core::run_creds::has_job_creds_expected(&config.state_root, &meta.job_id)
        && !crate::core::run_creds::has_job_creds(&meta.job_id)
    {
        crate::core::run_creds::set_job_creds_awaiting(&config.state_root, &meta.job_id);
        return Err(crate::core::error::AgentRunError::invalid(
            "run_creds_missing",
            "waiting for credentials: per-run credentials are expected for this job but have not been delivered yet",
        )
        .into());
    }

    // Only valid for jobs whose status is self-terminated, failed, or killed
    // (or paused when invoked by resume_paused_job).
    let was_paused = status == JobStatus::Paused;
    let pause_elapsed_secs = if was_paused {
        crate::core::job::job_paused_at(&config.state_root, &meta.job_id)
            .map(|ts| (Utc::now().timestamp() - ts).max(0))
    } else {
        None
    };
    match status {
        JobStatus::SelfTerminated
        | JobStatus::Failed
        | JobStatus::Killed
        | JobStatus::Incomplete
        | JobStatus::QuotaExhausted
        | JobStatus::Interrupted
        | JobStatus::Waiting => {}
        JobStatus::Paused if allow_paused => {}
        JobStatus::Paused => {
            return Err(crate::core::error::AgentRunError::invalid(
                "job_paused",
                format!(
                    "Cannot retry job '{}': job is paused. Resume it using 'kubeadp-cli job pause {} --paused false'.",
                    args.job_id,
                    args.job_id
                ),
            )
            .into());
        }
        JobStatus::Running => {
            let pid_str = meta
                .pid
                .map(|p| format!(" (PID {})", p))
                .unwrap_or_default();
            return Err(crate::core::error::AgentRunError::invalid(
                "job_running",
                format!(
                    "Cannot retry job '{}': job is currently running{}. Terminate it first using 'kubeadp-cli job stop {}'.",
                    args.job_id,
                    pid_str,
                    args.job_id
                ),
            )
            .into());
        }
        JobStatus::Done if !follow_up => {
            return Err(crate::core::error::AgentRunError::invalid(
                "retry_already_completed",
                format!(
                    "Cannot retry job '{}': job has already completed successfully. Start a new job instead using 'kubeadp-cli job start', or use --prompt to send a follow-up.",
                    args.job_id
                ),
            )
            .into());
        }
        JobStatus::Done => {
            // A follow-up prompt continues the finished conversation as a new
            // turn instead of re-running the stored prompt.
        }
    }

    if !meta.worktree_path.exists() {
        return Err(crate::core::error::AgentRunError::invalid(
            "retry_worktree_missing",
            format!(
                "Cannot retry job '{}': worktree directory no longer exists at {} (it may have been deleted or cleaned)",
                args.job_id,
                meta.worktree_path.display()
            ),
        )
        .into());
    }

    // A git-sync repo re-init can orphan this worktree: re-attach it before
    // the new antigravity run does any git work in it (no-op when healthy).
    crate::core::repos::auto_repair_worktree(config, &meta);

    // Validate the follow-up prompt before any job state changes: the size
    // bound is the same one `start` enforces (an oversized prompt would make
    // execve fail with E2BIG at spawn time), and an empty prompt must not
    // reach the launcher. Refusing here keeps the job row untouched -- no
    // claim bump, no banner, no launch.
    if let Some(raw) = &args.prompt {
        if raw.trim().is_empty() {
            return Err(crate::core::error::AgentRunError::invalid(
                "prompt_empty",
                "Prompt cannot be empty",
            )
            .into());
        }
        if raw.len() > PROMPT_ARGV_MAX_BYTES {
            bail!(
                "prompt is {} bytes, longer than the {} byte limit for a single turn prompt; provide the prompt via a file (@path) or shorten it",
                raw.len(),
                PROMPT_ARGV_MAX_BYTES
            );
        }
    }

    // Stored with the claim of the attempt; the quota check asks for this model.
    if let Some(model) = args.model.as_deref().map(str::trim) {
        if !model.is_empty() {
            meta.model = Some(model.to_string());
        }
    }

    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
    let mut output = CommandOutput::new(json!({
        "job_id": meta.job_id,
        "pid": serde_json::Value::Null,
    }));

    // A fork job record has no conversation of its own: it is a fresh, idle
    // copy of the source worktree. Its FIRST retry starts a fresh
    // conversation whose first prompt is the compact summary of the source
    // job followed by the new prompt (SPEC 3.6). Only the first retry is
    // fresh (retry_count == 0, no conversation captured yet); after it the
    // fork behaves like any other job (the engine captures a conversation id
    // into its own log and later retries resume it normally).
    let fork_fresh = meta.forked_from.is_some() && meta.conversation_id.is_none();

    // Look for a conversation ID from the previous run if not already
    // recorded. Dispatched through the job's engine: antigravity and opencode
    // parse their run log, claude keeps its row-only convention. A fresh
    // fork deliberately has none and must not be refused for it.
    if !fork_fresh && meta.conversation_id.is_none() {
        #[cfg(feature = "engine")]
        let conv_id = job_engine.conversation_id(&meta);
        #[cfg(not(feature = "engine"))]
        let conv_id = extract_conversation_id_from_log(&log_path);
        if let Some(conv_id) = conv_id {
            output.push_out(format!(
                "Discovered conversation ID '{}' from previous run log.",
                conv_id
            ));
            meta.conversation_id = Some(conv_id);
        }
    }

    // No conversation ID in the row and none in the log: the final JSON line
    // never landed (antigravity was killed mid-run). Before refusing, search antigravity's
    // own conversation store for the conversation this prompt started; a
    // recovered ID is only used when exactly one candidate conversation
    // contains the prompt (never a guess). The store lives under antigravity's home,
    // so this recovery only applies to antigravity jobs.
    #[cfg(feature = "engine")]
    let is_antigravity_job = job_engine.id() == "antigravity";
    #[cfg(not(feature = "engine"))]
    let is_antigravity_job = meta.engine.is_none() || meta.engine.as_deref() == Some("antigravity");
    let mut searched_antigravity_store = false;
    if meta.conversation_id.is_none() && is_antigravity_job {
        // The conversation on disk was started by the ORIGINAL prompt
        // (a follow-up prompt was never sent to antigravity), so the marker always
        // comes from the stored prompt, not from `--prompt`.
        //
        // Jobs whose stored prompt carries this job's reference line
        // (started since per-turn tokens were introduced) recover through
        // that token's bytes -- unique per job by construction, so two jobs
        // whose prompts share their opening bytes can never cross-match.
        // Rows stored before the change carry no line and fall back to the
        // legacy 80-byte prompt prefix (the same conservative
        // single-match/claimed/created-window scan as before).
        if let Some(marker) =
            antigravity_conversations::recovery_marker_for(&meta.resolved_prompt, &meta.job_id)
        {
            if let Some(dir) = antigravity_conversations::effective_conversations_dir(
                config.antigravity_home.as_deref(),
            ) {
                searched_antigravity_store = true;
                let claimed =
                    antigravity_conversations::claimed_conversation_ids(&config.state_root);
                if let Some(conv_id) = antigravity_conversations::find_conversation_id(
                    &dir,
                    &marker,
                    std::time::SystemTime::from(meta.created_at),
                    &claimed,
                ) {
                    output.push_out(format!(
                        "Recovered conversation ID '{}' from antigravity's conversation files.",
                        conv_id
                    ));
                    // Targeted single-column UPDATE (no-op if an ID was
                    // captured concurrently); the in-memory `meta` is carried
                    // through to the launch below either way.
                    if let Err(e) =
                        restore_conversation_id(&config.state_root, &meta.job_id, &conv_id)
                    {
                        output.push_err(format!(
                            "Warning: failed to persist recovered conversation ID '{}': {}",
                            conv_id, e
                        ));
                    }
                    meta.conversation_id = Some(conv_id);
                }
            }
        }
    }

    // When no conversation ID was captured, agent-run cannot automatically resume the session:
    // bare `agy --continue` (without -p) opens an interactive session picker requiring a TTY (which
    // fails in detached background runs), and agent-run does not currently implement headless session
    // resolution without an explicit conversation ID. Refuse cleanly here rather than launching
    // a background process that cannot proceed. Two cases start a fresh conversation instead:
    // the first run of a fork, and a job that ended (or was paused) before its engine started
    // one -- opencode and Claude Code name the conversation in their first output, so without a
    // name nothing was done yet and the task starts from the beginning.
    let start_over = !fork_fresh && meta.conversation_id.is_none() && !is_antigravity_job;
    if start_over {
        output.push_out(
            "The previous run ended before its conversation started; starting it again."
                .to_string(),
        );
    }
    if !fork_fresh && !start_over && meta.conversation_id.is_none() {
        // Only claim the store search actually ran: it is antigravity-specific, and
        // a claude/opencode job was never searched.
        let message = if searched_antigravity_store {
            format!(
                "Cannot retry job '{}': no conversation ID was captured from the previous run \
                  (also searched antigravity's conversation files), and \
                  kubeadp-agent currently requires an explicit conversation ID to resume a session headlessly. \
                  This job cannot be resumed automatically; inspect its log with 'kubeadp-cli job logs {}' and \
                  start a fresh job with 'kubeadp-cli job start' instead.",
                args.job_id,
                args.job_id
            )
        } else {
            format!(
                "Cannot retry job '{}': no conversation ID was captured from the previous run, and \
                  kubeadp-agent currently requires an explicit conversation ID to resume a session headlessly. \
                  This job cannot be resumed automatically; inspect its log with 'kubeadp-cli job logs {}' and \
                  start a fresh job with 'kubeadp-cli job start' instead.",
                args.job_id,
                args.job_id
            )
        };
        return Err(
            crate::core::error::AgentRunError::invalid("retry_no_conversation", message).into(),
        );
    }

    // A compaction can take minutes. The request then only claims the attempt,
    // and a thread compacts, prepares and starts it. Only a job with a
    // conversation has something to compact.
    #[cfg(feature = "engine")]
    let compact_due = !start_over
        && !fork_fresh
        && crate::core::config::decide_compact_before_retry(
            args.compact_before_retry
                .map(crate::core::args::CompactFlag::as_bool),
            meta.compact_before_retry,
            &config.compaction_live(),
        );
    // Without the engine feature there is no live compaction to run.
    #[cfg(not(feature = "engine"))]
    let compact_due = false;

    // Captured before the in-memory bump below: the conditional claim UPDATE
    // (run under the slot lock) must compare against the value this command
    // read from the row. The bump happens here (before the prompt text is
    // built) so both the size check and the reference-line stamp below can use
    // `meta.retry_count` as this attempt's turn number.
    let expected_retry_count = meta.retry_count;
    meta.retry_count += 1;

    let plan = RetryPlan {
        start_over,
        fork_fresh,
        resolved_bank,
        hindsight_enabled,
        auto_recall,
        auto_retain,
        hindsight_query,
        log_path,
    };
    #[cfg(feature = "engine")]
    let job_engine_option = Some(&job_engine);
    #[cfg(not(feature = "engine"))]
    let job_engine_option = None;

    #[cfg(feature = "engine")]
    if compact_due {
        // The state this job had BEFORE this retry claimed it: a refused retry
        // (the compaction could not be confirmed) restores it, so a done job
        // stays done with its result kept instead of being marked failed.
        let prior_status = status;
        let prior_exit_code = meta.exit_code;
        // Kept with the claim: a resume or a restart in the middle of the
        // compaction continues with the prompt of this attempt.
        if let Some(prompt) = &args.prompt {
            meta.retry_prompt = Some(prompt.clone());
        }
        let writer = claim_retry_slot(
            config,
            &mut meta,
            job_engine_option,
            expected_retry_count,
            was_paused,
            pause_elapsed_secs,
            crate::core::job::ConversationWriter::Compact,
        )?;
        let attempt = crate::core::compacting::RetryCompaction::begin(&meta.job_id);
        append_retry_banner(args, &plan.log_path);
        output.push_out(retry_headline(args, &meta, &plan));
        output.push_out(format!(
            "Job '{}' compacts its conversation, then the retry starts.",
            meta.job_id
        ));
        output.data["compacting"] = json!(true);
        let (config, args) = (config.clone(), args.clone());
        std::thread::spawn(move || {
            if let Err(e) = compact_and_launch(&config, &args, &meta, &job_engine, &plan, &attempt)
            {
                if !attempt.stopped() {
                    if is_compaction_refusal(&e) {
                        // The retry was refused because the conversation could not
                        // be compacted: put the job back where it was before the
                        // retry (a done job stays done with its result), and say
                        // the way out.
                        restore_retry_terminal_state(
                            &config,
                            &meta,
                            prior_status,
                            prior_exit_code,
                            &plan.log_path,
                            &e,
                        );
                    } else {
                        mark_retry_failed(&config, &meta, &plan.log_path, &e);
                    }
                }
            }
            // The mark on the conversation goes last: a stop waits for it.
            drop(attempt);
            drop(writer);
        });
        return Ok(output);
    }

    let retry_prompt = build_retry_prompt(
        config,
        args,
        &mut meta,
        job_engine_option,
        &mut output,
        &plan,
    )?;
    let _writer_guard = claim_retry_slot(
        config,
        &mut meta,
        job_engine_option,
        expected_retry_count,
        was_paused,
        pause_elapsed_secs,
        crate::core::job::ConversationWriter::Start,
    )?;
    append_retry_banner(args, &plan.log_path);
    finalize_and_launch(config, args, &mut meta, &mut output, retry_prompt, &plan)?;
    Ok(output)
}

/// The part of a retry that follows the answer when its conversation is
/// compacted first: compact, recall and build the prompt, start.
#[cfg(feature = "engine")]
fn compact_and_launch(
    config: &Config,
    args: &RetryArgs,
    claimed: &JobMetadata,
    job_engine: &std::sync::Arc<dyn crate::engine::Engine>,
    plan: &RetryPlan,
    attempt: &crate::core::compacting::RetryCompaction,
) -> Result<()> {
    // Whether this retry explicitly asked for a compaction, either on the retry
    // itself (`--compact on`) or on the job record (`compact_before_retry: true`
    // stored on the row). A compaction that was only turned on by the agent's
    // default `before_retry` (no explicit ask anywhere) is NOT explicit. When
    // it is not explicit, a failed or slow compaction must not stop the retry:
    // the summary is left out and the retry continues without compacting.
    let compact_requested = match args.compact_before_retry {
        Some(crate::core::args::CompactFlag::On) => true,
        _ => claimed.compact_before_retry == Some(true),
    };
    if let Err(e) = compact_conversation(config, job_engine, claimed, attempt) {
        if compact_requested {
            // Asked for explicitly: keep the refusal and stop the retry, so the
            // caller restores the job to its pre-retry state.
            return Err(e);
        }
        // Not asked for explicitly: a failed or slow compaction must not stop
        // the retry. Say in one line that the summary was left out, then fall
        // through and start the retry without compacting.
        let reason = format!("{e:#}").replace(['\r', '\n'], " ");
        crate::core::hindsight::append_to_log_file(
            &plan.log_path,
            &format!(
                "{}the summary was left out (the compaction before the retry failed): {reason}",
                crate::core::job::RECOVERY_LINE_PREFIX
            ),
        );
        tracing::info!(
            component = "retry",
            job = %claimed.job_id,
            "the compaction before the retry failed; the summary was left out and the retry continues without it"
        );
    }
    // The row may have changed in the meantime.
    let mut meta = JobMetadata::load(&config.state_root, &claimed.job_id)?;
    if attempt.stopped()
        || meta.retry_count != claimed.retry_count
        || meta.status != Some(JobStatus::Running)
    {
        return Ok(());
    }
    let mut output = CommandOutput::new(json!({}));
    let prompt = build_retry_prompt(config, args, &mut meta, Some(job_engine), &mut output, plan)?;
    if attempt.finish() {
        finalize_and_launch(config, args, &mut meta, &mut output, prompt, plan)?;
    }
    Ok(())
}

/// Builds the retry prompt for this attempt WITHOUT touching the job row: the
/// user's follow-up (or the stored last-attempt prompt), a fork's source
/// summary, the Hindsight recall (when enabled), the E4 message-queue drain and
/// the per-attempt reference line. It enforces the final argv size limit, so a
/// prompt too large after recall refuses here -- before the row is claimed.
///
/// Shared verbatim by the plain retry path (run in the request) and the
/// compaction path (where it runs on the background thread, after the
/// conversation has been compacted, so a recalled context never precedes a
/// compaction).
fn build_retry_prompt(
    config: &Config,
    args: &RetryArgs,
    meta: &mut JobMetadata,
    job_engine: Option<&std::sync::Arc<dyn crate::engine::Engine>>,
    output: &mut CommandOutput,
    plan: &RetryPlan,
) -> Result<String> {
    let RetryPlan {
        start_over,
        fork_fresh,
        resolved_bank,
        hindsight_enabled,
        auto_recall,
        hindsight_query,
        log_path,
        ..
    } = plan;
    let (start_over, fork_fresh) = (*start_over, *fork_fresh);
    let (hindsight_enabled, auto_recall) = (*hindsight_enabled, *auto_recall);
    let follow_up = args.prompt.is_some();
    // The text the auto-recall below queries: for a follow-up turn that is
    // the NEW prompt, otherwise the text of the LAST attempt. When the last
    // attempt was a `retry --prompt` follow-up that text lives in
    // `retry_prompt` (a plain retry after a failed follow-up must not
    // silently re-send the ORIGINAL prompt); for jobs whose attempts never
    // replaced it, `retry_prompt` is the original resolved prompt anyway.
    // `extract_prompt_text` strips any leading `<recalled-context>` block
    // left by an earlier attempt (so re-recalls do not nest), and the ref
    // line is stripped on top of that so the recall query carries the
    // user's text only.
    // Both stored texts are already `@<file>`-resolved, and the shim
    // resolves the follow-up `@<file>` before it reaches the server, so no
    // second resolution.
    let prompt_text = match &args.prompt {
        Some(follow_up) => extract_prompt_text(follow_up, true),
        None => extract_prompt_text(
            antigravity_conversations::strip_ref_line(
                meta.retry_prompt
                    .as_deref()
                    .unwrap_or(&meta.resolved_prompt),
                &meta.job_id,
            ),
            true,
        ),
    };
    // A fresh conversation has not seen the task yet: a follow-up comes after it.
    let prompt_text = if start_over && follow_up {
        let task = extract_prompt_text(
            antigravity_conversations::strip_ref_line(&meta.resolved_prompt, &meta.job_id),
            true,
        );
        format!("{task}\n\n{prompt_text}")
    } else {
        prompt_text
    };
    let prompt_text = if fork_fresh {
        // The fork's first retry opens a fresh conversation; its first prompt
        // is the compact summary of the source job's worktree (the fork's own
        // worktree is a copy of it) followed by the new prompt (SPEC 3.6). The
        // summary is best-effort: if the source worktree is gone the fork is
        // still retryable with the bare prompt.
        match meta.forked_from.as_ref() {
            Some(src_id) => {
                let summary = crate::core::job::JobMetadata::load(&config.state_root, src_id)
                    .ok()
                    .and_then(|src| {
                        // The source job may have tampered with its worktree:
                        // the read runs in its sandbox, or in the one-command
                        // sandbox after its policy file is gone.
                        let policy =
                            crate::core::git::existing_job_policy(&config.state_root, src_id);
                        crate::engine::emulate::compact::source_fork_summary(
                            &src.worktree_path,
                            policy.as_deref(),
                        )
                    });
                match summary {
                    Some(s) => format!(
                        "[context of the forked source job {src_id} -- compact summary of its worktree]\n\n{s}\n\n{prompt_text}"
                    ),
                    None => prompt_text,
                }
            }
            None => prompt_text,
        }
    } else {
        prompt_text
    };
    let mut retry_prompt: Option<String> = Some(prompt_text.clone());

    if hindsight_enabled && auto_recall {
        if let Some(bank) = &resolved_bank {
            // An explicit `--hindsight-query` for this retry wins; otherwise a
            // query stored on the job (from `start`) is reused; otherwise the
            // follow-up text itself is the query (today's behaviour). The
            // prompt is left untouched in every case.
            let recall_query = hindsight_query
                .as_deref()
                .or(meta.hindsight_query.as_deref())
                .unwrap_or(&prompt_text);
            match execute_recall(
                bank,
                recall_query,
                config.hindsight_tag.as_deref(),
                config.hindsight_url.as_deref(),
                config.hindsight_api_key.as_deref(),
                Some(config),
                meta.proxy.as_deref(),
            ) {
                Ok(json_output) => {
                    let recalled_opt = if resolve_turn_sync_enabled(
                        hindsight_enabled,
                        Some(config.hindsight_auto_recall),
                        Some(auto_recall),
                    ) {
                        let items = parse_recall_items(&json_output);
                        match HindsightSessionState::load(&config.state_root, &meta.job_id, bank) {
                            Ok(mut sess) => {
                                let block = sess.format_new_recall_text(&items);
                                let _ = sess.save(&config.state_root);
                                block
                            }
                            Err(_) => parse_recall_response(&json_output),
                        }
                    } else {
                        parse_recall_response(&json_output)
                    };
                    if let Some(recalled_text) = recalled_opt {
                        let prepended = prepend_recalled_context(&recalled_text, &prompt_text);
                        retry_prompt = Some(prepended);
                        append_to_log_file(
                            log_path,
                            &format!(
                                "[hindsight] Successfully recalled context from bank '{}'.",
                                bank
                            ),
                        );
                    } else {
                        let warn_msg = format!(
                            "Hindsight recall returned no usable memory items from bank '{}'; proceeding with original prompt.",
                            bank
                        );
                        append_to_log_file(log_path, &format!("[hindsight warning] {}", warn_msg));
                        retry_prompt = Some(prompt_text);
                    }
                }
                Err(e) => {
                    let warn_msg = format!(
                        "Hindsight recall failed: {}; proceeding with original prompt.",
                        e
                    );
                    append_to_log_file(log_path, &format!("[hindsight warning] {}", warn_msg));
                    output.push_err(format!("Warning: {}", warn_msg));
                    retry_prompt = Some(prompt_text);
                }
            }
        }
    }

    // Re-enforce the argv size limit on the FINAL prompt: the check in the
    // caller ran on the user's follow-up text only, but auto-recall may have
    // prepended recalled context and the per-turn reference line is appended
    // below. On the compaction path this runs on the background thread after
    // the claim, so a refusal here leaves the job marked failed (never started)
    // rather than a request error.
    if let Some(final_prompt) = retry_prompt.as_deref() {
        let with_ref = antigravity_conversations::normalize_ref_prompt(
            final_prompt,
            &meta.job_id,
            meta.retry_count,
        );
        if with_ref.len() > PROMPT_ARGV_MAX_BYTES {
            bail!(
                "prompt is {} bytes, longer than the {} byte limit for a single turn prompt; provide the prompt via a file (@path) or shorten it",
                with_ref.len(),
                PROMPT_ARGV_MAX_BYTES
            );
        }
    }

    // E4 emulation (S2) -- deliver queued mid-run messages (written via
    // `/api/v1/jobs/{id}/message` or `kubeadp-cli job message <id>`) on the
    // resume turn: the `.engine-message-queue` in the job worktree is drained
    // into THIS attempt's prompt so the continuation carries them, and the file
    // is removed (the queue contract: drained on the next turn). The engine
    // feature guards the emulation layer's on-disk queue helpers. The drain
    // runs BEFORE the reference-line stamp below, so the queued text stays the
    // last user-authored content of the prompt.
    #[cfg(feature = "engine")]
    if let Some(job_engine) = job_engine {
        if let Some(prompt) = retry_prompt.as_mut() {
            let run = crate::engine::run::Run::from_job(meta, &job_engine.id(), &config.state_root);
            match crate::engine::emulate::queue::drain(&run) {
                Ok(queued) if !queued.is_empty() => {
                    let delivered = format!("\n\n{}", queued.join("\n"));
                    *prompt = format!("{prompt}{delivered}");
                }
                Ok(_) => {}
                Err(e) => {
                    tracing::warn!(
                        component = "worker",
                        job = %meta.job_id,
                        error = %e,
                        "could not drain message queue"
                    );
                }
            }
        }
    }

    // Stamp this attempt with its own turn number so every turn the engine
    // sends is uniquely attributable (and a plain retry of an already-tokenized
    // stored prompt refreshes the line instead of stacking it).
    if let Some(text) = &mut retry_prompt {
        *text =
            antigravity_conversations::normalize_ref_prompt(text, &meta.job_id, meta.retry_count);
    }

    Ok(retry_prompt.expect("the retry prompt is always set"))
}

/// Claims the retry slot for this attempt and holds the conversation-writer
/// marker for its duration. Sets the meta to Running with a fresh pid anchor,
/// admits quota, then, under the per-host slot lock: enforces max-parallel,
/// runs the atomic conditional claim (`retry_count` guard), clears the settled
/// memory status, unpauses, and persists the Running row. Returns the writer
/// guard that must live until the attempt's program stops writing the
/// conversation (a compaction of the same job is refused while it is held).
///
/// Shared by the plain retry path (writer `Start`) and the compaction path
/// (writer `Compact`, held across the compaction on the background thread).
fn claim_retry_slot(
    config: &Config,
    meta: &mut JobMetadata,
    job_engine: Option<&std::sync::Arc<dyn crate::engine::Engine>>,
    expected_retry_count: u32,
    was_paused: bool,
    pause_elapsed_secs: Option<i64>,
    writer: crate::core::job::ConversationWriter,
) -> Result<crate::core::job::ConversationWriterGuard> {
    meta.status = Some(JobStatus::Running);
    meta.exit_code = None;
    // Clear the previous attempt's process identity. `launch_background_job`
    // polls the row until a pid appears and returns it; with the old pid still
    // stored it returned immediately (printing the ORIGINAL pid) before the
    // new attempt had published its own, and `kill` right after `retry` could
    // target the dead old pid.
    meta.pid = None;
    meta.pid_start_time = None;
    // A retry starts a FRESH runtime clock, except when resuming a paused job:
    // shift the previous start anchor forward by the paused duration so time
    // spent paused does not count against `max_runtime`.
    let now = Utc::now();
    meta.started_at = if was_paused {
        match (meta.started_at, pause_elapsed_secs) {
            (Some(prev), Some(secs)) => Some((prev + chrono::Duration::seconds(secs)).min(now)),
            (Some(prev), None) => Some(prev),
            (None, _) => Some(now),
        }
    } else {
        Some(now)
    };

    // Hold the per-job conversation-writer marker for the whole retry, so a
    // compaction of this same job cannot rewrite the conversation while this
    // retry's program writes it (and vice versa). Acquired before the row is
    // claimed and mutated, so a retry refused because a compaction is in
    // progress leaves the row untouched. Released on every path (including
    // errors) when the guard drops.
    let writer_guard = match crate::core::job::ConversationWriterGuard::begin(&meta.job_id, writer)
    {
        Ok(guard) => guard,
        Err(existing) => {
            return Err(crate::core::error::AgentRunError::conflict(
                "conversation_writer_busy",
                format!(
                    "job '{}' is already being written by {}; wait for it to finish before retrying",
                    meta.job_id,
                    existing.label()
                ),
            )
            .into());
        }
    };

    // The quota check can ask the provider, which takes up to a minute: it runs
    // before the slot lock, so it never holds up the start of another job.
    check_parallel_limit(config)?;
    let quota_engine: String = match job_engine {
        Some(je) => je.id().to_string(),
        None => meta
            .engine
            .as_deref()
            .or(config.default_engine.as_deref())
            .unwrap_or("antigravity")
            .to_string(),
    };
    let quota_model = meta.model.as_deref().or(config.default_model.as_deref());
    let quota_decision = crate::core::quota::admit(config, &quota_engine, quota_model);
    if !quota_decision.allowed {
        return Err(crate::core::error::AgentRunError::quota_denied(
            quota_decision.reasons.join("; "),
        )
        .into());
    }

    // Enforce the same max-parallel limit `start` applies and reserve the slot
    // atomically with claiming + persisting the `Running` row (with cleared
    // pid/exit_code and fresh `started_at`) so concurrent `start`/`retry`
    // requests cannot oversubscribe `max_parallel`.
    {
        let _slot_guard = crate::core::commands::start::parallel_slot_lock();
        check_parallel_limit(config)?;
        claim_retry_attempt(&config.state_root, &meta.job_id, expected_retry_count)?;
        // Clear the previous run's settled memory status so the new run is
        // tracked as unsettled until its own retain completes.
        crate::core::hindsight_queue::forget_memory_outcome(&config.state_root, &meta.job_id);
        if was_paused {
            crate::core::job::set_job_paused(&config.state_root, &meta.job_id, false)?;
        }
        meta.save(&config.state_root)?;
    }

    Ok(writer_guard)
}

/// Starts the program of a claimed attempt with its final prompt.
fn finalize_and_launch(
    config: &Config,
    args: &RetryArgs,
    meta: &mut JobMetadata,
    output: &mut CommandOutput,
    retry_prompt: String,
    plan: &RetryPlan,
) -> Result<()> {
    meta.hindsight = Some(plan.hindsight_enabled);
    meta.auto_recall = Some(plan.auto_recall);
    meta.auto_retain = Some(plan.auto_retain);
    meta.retry_prompt = Some(retry_prompt);
    meta.hindsight_bank = plan.resolved_bank.clone();
    // An explicit `--hindsight-query` for this retry replaces the stored query
    // (which later retries reuse); without the flag the stored query, if any,
    // is kept unchanged.
    if let Some(query) = &plan.hindsight_query {
        meta.hindsight_query = Some(query.clone());
    }
    meta.save(&config.state_root)?;

    // A fresh fork has no conversation yet (its first retry starts one); every
    // other retry is guaranteed a conversation id by the bail! in the caller.
    output.push_out(retry_headline(args, meta, plan));

    // If an opencode conversation last worked in a folder that is gone (e.g. a
    // clone inside the previous run's private /tmp), rewrite its recorded
    // directory to the job worktree so `opencode run --session` does not fail
    // with `Location not found`.
    if meta.engine.as_deref() == Some("opencode") {
        if let Some(conv_id) = meta.conversation_id.as_deref() {
            if let Err(e) = crate::core::job_data::repair_opencode_session_directory(
                &config.state_root,
                &config.sandbox_home,
                meta,
                conv_id,
            ) {
                tracing::warn!(
                    component = "worker",
                    job_id = %meta.job_id,
                    session_id = conv_id,
                    error = %e,
                    "failed to repair opencode session directory before retry"
                );
            }
        }
    }

    let pid =
        launch_background_job(config, meta).context("Failed to launch background retry process")?;

    output.push_out(format!(
        "Job '{}' retry launched in background (PID {}).",
        args.job_id, pid
    ));
    output.push_out(format!(
        "Run 'kubeadp-cli job get {}' or 'kubeadp-cli job logs {}' to monitor.",
        args.job_id, args.job_id
    ));

    output.data = json!({ "job_id": meta.job_id.clone(), "pid": pid });
    Ok(())
}

/// The first line of the answer: which conversation the retry goes on with.
fn retry_headline(args: &RetryArgs, meta: &JobMetadata, plan: &RetryPlan) -> String {
    match meta.conversation_id.as_ref() {
        Some(conv_id) => format!(
            "Retrying job '{}' in worktree {} using conversation ID '{}'...",
            args.job_id,
            meta.worktree_path.display(),
            conv_id
        ),
        None if plan.start_over => format!(
            "Retrying job '{}' in worktree {} from the beginning...",
            args.job_id,
            meta.worktree_path.display(),
        ),
        None => format!(
            "Retrying forked job '{}' in worktree {} in a fresh conversation (first prompt: source summary + new prompt)...",
            args.job_id,
            meta.worktree_path.display(),
        ),
    }
}

/// Starts the attempt in the log.
fn append_retry_banner(args: &RetryArgs, log_path: &std::path::Path) {
    // Append retry delimiter to log file. The prefix `====================
    // RETRY AT` is part of the status classification contract (`last_attempt_log`
    // in job.rs splits on it): it must stay, and the follow-up annotation is
    // inserted before the closing `====` run instead.
    let retry_banner_suffix = args
        .prompt
        .as_ref()
        .map(|p| format!(" (follow-up prompt, {} bytes)", p.len()))
        .unwrap_or_default();
    if let Ok(mut file) = OpenOptions::new().create(true).append(true).open(log_path) {
        let retry_banner = format!(
            "\n\n==================== RETRY AT {}{} ====================\n\n",
            Utc::now().to_rfc3339(),
            retry_banner_suffix
        );
        let _ = file.write_all(retry_banner.as_bytes());
    }
}

/// Ends a claimed attempt that could not be started, with the reason in its log,
/// from where the status and the result read it.
#[cfg(feature = "engine")]
fn mark_retry_failed(
    config: &Config,
    meta: &JobMetadata,
    log_path: &std::path::Path,
    err: &anyhow::Error,
) {
    let reason = format!("{err:#}").replace(['\r', '\n'], " ");
    let reason = match reason.strip_prefix("not started: ") {
        Some(_) => reason,
        None => format!("not started: {reason}"),
    };
    tracing::warn!(
        component = "retry",
        job = %meta.job_id,
        error = %reason,
        action = "gave-up",
        "the retry was not started"
    );
    crate::core::hindsight::append_to_log_file(
        log_path,
        &format!("{}{reason}", crate::core::job::RECOVERY_LINE_PREFIX),
    );
    if let Err(e) = crate::core::job::save_final_status_unless_killed(
        &config.state_root,
        &meta.job_id,
        JobStatus::Failed,
        Some(1),
        None,
        Some(meta.retry_count),
    ) {
        tracing::error!(
            component = "retry",
            job = %meta.job_id,
            error = %e,
            action = "gave-up",
            "failed to store that the retry was not started"
        );
    }
}

/// Whether an error is the refusal of a compaction before the retry started
/// (the job's claim was made but the conversation could not be compacted).
#[cfg(feature = "engine")]
fn is_compaction_refusal(err: &anyhow::Error) -> bool {
    err.downcast_ref::<crate::core::error::AgentRunError>()
        .map(|a| a.code == "compact_before_retry_failed")
        .unwrap_or(false)
}

/// The retry was refused because the conversation could not be compacted: put
/// the job back into the terminal state it had BEFORE the retry claimed it (a
/// done job stays done with its result and exit code kept), instead of marking
/// it failed. The reason and the way out (`--compact off`) are recorded in the
/// log.
#[cfg(feature = "engine")]
fn restore_retry_terminal_state(
    config: &Config,
    meta: &JobMetadata,
    prior_status: JobStatus,
    prior_exit_code: Option<i32>,
    log_path: &std::path::Path,
    err: &anyhow::Error,
) {
    let reason = format!("{err:#}").replace(['\r', '\n'], " ");
    let message = format!(
        "{reason} The retry was refused and the job was left unchanged (status '{}'). To retry without compacting, run 'kubeadp-cli job retry {} --compact off'.",
        prior_status.as_str(),
        meta.job_id
    );
    tracing::warn!(
        component = "retry",
        job = %meta.job_id,
        error = %message,
        action = "refused-compact",
        "the retry was refused because the conversation could not be compacted"
    );
    crate::core::hindsight::append_to_log_file(
        log_path,
        &format!("{}{message}", crate::core::job::RECOVERY_LINE_PREFIX),
    );
    if let Err(e) = crate::core::job::save_final_status_unless_killed(
        &config.state_root,
        &meta.job_id,
        prior_status,
        prior_exit_code,
        None,
        Some(meta.retry_count),
    ) {
        tracing::error!(
            component = "retry",
            job = %meta.job_id,
            error = %e,
            action = "refused-compact",
            "failed to restore the pre-retry terminal state after the refused compaction"
        );
    }
}

/// Atomically claims the next retry attempt on the job row.
///
/// Two concurrent `retry` invocations both pass the terminal-status gate from
/// the same stale read of the row; left unchecked, each would bump
/// retry_count in memory and launch a monitor thread, so two antigravity processes
/// run on the same worktree (the last full-row save wins). The single-row
/// conditional UPDATE -- guarded on the retry_count the caller read -- makes
/// at most one claim succeed: a competing claim bumps retry_count, so the
/// loser matches no row and aborts before launching.
///
/// The claim deliberately does NOT inspect the row's status column: a job
/// orphaned by a server restart keeps `status = 'running'` in its row even
/// though its process is dead, and `retry` has already decided (via
/// `compute_status`) that the job is retryable, so a status guard would
/// wrongly refuse exactly that row. The retry_count guard alone already
/// makes the claim atomic.
fn claim_retry_attempt(
    state_root: &std::path::Path,
    job_id: &str,
    expected_retry_count: u32,
) -> Result<()> {
    let conn = crate::core::job::open_state_db(state_root)?;
    let updated = conn
        .execute(
            "UPDATE jobs SET retry_count = retry_count + 1, status = ?2 \
              WHERE job_id = ?1 AND retry_count = ?3",
            params![
                job_id,
                JobStatus::Running.as_str().to_string(),
                expected_retry_count
            ],
        )
        .with_context(|| {
            format!(
                "Failed to claim retry attempt for job '{}' in {}",
                job_id,
                crate::core::job::state_db_path(state_root).display()
            )
        })?;
    if updated == 0 {
        let what = match JobMetadata::load(state_root, job_id) {
            Ok(c) if c.retry_count != expected_retry_count => format!(
                "another retry already claimed a newer attempt (retry_count {} -> {})",
                expected_retry_count, c.retry_count
            ),
            Ok(_) => "the row was modified concurrently in a way this command cannot attribute to a newer claim (its retry_count is unchanged)".to_string(),
            Err(e) => format!("unknown: {e}"),
        };
        return Err(crate::core::error::AgentRunError::invalid(
            "retry_duplicate_attempt",
            format!(
                "Cannot retry job '{}': {} since this command started; not launching a duplicate attempt",
                job_id, what
            ),
        )
        .into());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use std::os::unix::fs::PermissionsExt;
    use tempfile::tempdir;

    /// Starts a mock Hindsight API and returns it plus a config pointer. The
    /// recall endpoint answers with a single "recalled fact" memory.
    fn recall_mock(bank: &str, results: &str) -> (HindsightMock, String) {
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            &format!("/v1/default/banks/{bank}/memories/recall"),
            MockResponse::with(200, results),
        );
        (mock, url)
    }

    /// Returns the text of the most recent recall query the mock received.
    fn recorded_recall_query(mock: &HindsightMock) -> String {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        loop {
            if let Some(q) = mock
                .recorded()
                .iter()
                .rev()
                .find(|r| r.path.ends_with("/memories/recall"))
                .and_then(|r| serde_json::from_str::<serde_json::Value>(&r.body).ok())
                .and_then(|v| v["query"].as_str().map(|s| s.to_string()))
            {
                return q;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "hindsight never recorded the recall query"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
    }

    fn save_job(
        state_root: &std::path::Path,
        job_id: &str,
        pid: Option<u32>,
        exit_code: Option<i32>,
        conversation_id: Option<&str>,
        worktree: &std::path::Path,
    ) {
        save_job_with_prompt(
            state_root,
            job_id,
            pid,
            exit_code,
            conversation_id,
            worktree,
            "p",
        );
    }

    /// Like `save_job`, but with an explicit prompt/resolved_prompt: the
    /// recovery test needs a prompt long enough to be a meaningful blob
    /// marker (a 1-byte marker would match too broadly).
    fn save_job_with_prompt(
        state_root: &std::path::Path,
        job_id: &str,
        pid: Option<u32>,
        exit_code: Option<i32>,
        conversation_id: Option<&str>,
        worktree: &std::path::Path,
        prompt: &str,
    ) {
        crate::core::job::ensure_state_store(state_root).unwrap();
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: prompt.to_string(),
            resolved_prompt: prompt.to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: worktree.to_path_buf(),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: conversation_id.map(str::to_string),
            retry_count: 0,
            pid,
            pid_start_time: None,
            exit_code,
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
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();
    }

    /// Saves a finished, idle FORK job record: no conversation of its
    /// own, `forked_from` set, exit 0, status done. A fresh fork must classify
    /// as Done (so it takes no parallel slot and a bare retry is refused like
    /// any other done job) until it is retried with a prompt.
    fn save_fork_job(
        state_root: &std::path::Path,
        job_id: &str,
        source_id: &str,
        worktree: &std::path::Path,
    ) {
        crate::core::job::ensure_state_store(state_root).unwrap();
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: "build it".to_string(),
            resolved_prompt: "build it".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: worktree.to_path_buf(),
            branch: format!("job/{job_id}"),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: Some(false),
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
            forked_from: Some(source_id.to_string()),
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();
    }

    #[test]
    fn test_fork_retry_without_prompt_refused_like_done_job() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("forkwt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            max_parallel: 4,
            ..Default::default()
        };
        // A fresh fork job record: finished, idle, no conversation of its own.
        save_fork_job(&config.state_root, "ffork", "fsrc", &worktree);

        // A retry without a prompt is refused exactly like any other done job.
        let err = run(
            &config,
            &RetryArgs {
                job_id: "ffork".to_string(),
                ..Default::default()
            },
        )
        .unwrap_err();
        assert!(
            err.to_string().contains("already completed successfully"),
            "a fresh fork retried without a prompt must be refused like a done job, got: {}",
            err
        );
        // The refused retry must leave the fork row untouched.
        let after = JobMetadata::load(&config.state_root, "ffork").unwrap();
        assert_eq!(after.retry_count, 0);
        assert_eq!(after.status, Some(JobStatus::Done));
    }

    #[test]
    fn test_fork_retry_with_prompt_starts_fresh_conversation() {
        // A fresh fork has no conversation of its own. A retry WITH a prompt
        // must start a fresh conversation whose first prompt is the compact
        // summary of the source worktree followed by the new prompt (SPEC 3.6).
        // The summary reads the SOURCE job's worktree in the source job's
        // sandbox: point the launcher at the built agent binary and hold the
        // guard for the whole body (process-global launcher variable).
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let temp = tempdir().unwrap();
        let forkwt = temp.path().join("forkwt");
        // The source worktree the fork was copied from: a plain directory, not
        // a git repo (the fork copy skips .git), so its summary is the
        // no-history / clean form.
        let srcwt = temp.path().join("srcwt");
        std::fs::create_dir_all(&forkwt).unwrap();
        std::fs::create_dir_all(&srcwt).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            max_parallel: 4,
            ..Default::default()
        };
        // The source job, so the fork's first retry can build its summary.
        save_job(
            &config.state_root,
            "fsrc",
            None,
            Some(0),
            Some("11111111-1111-1111-1111-111111111111"),
            &srcwt,
        );
        // The source summary refuses to run without the source job's policy
        // file (the fork would then retry with the bare prompt): give the
        // fixture the policy a real finished job would still have.
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &config.state_root,
            "fsrc",
            &srcwt,
            None,
        );
        // The fresh FORK record (no conversation of its own).
        save_fork_job(&config.state_root, "ffork2", "fsrc", &forkwt);
        fake_antigravity(&config.antigravity_path, &forkwt, "forked turn");

        const PROMPT: &str = "now continue the build";
        let output = run(&config, &retry_args("ffork2", Some(PROMPT)))
            .expect("a fork retried with a prompt must launch a fresh conversation");
        assert!(
            output.data["pid"].is_u64(),
            "the launch must report the antigravity pid, got: {}",
            output.data
        );

        let after = JobMetadata::load(&config.state_root, "ffork2").unwrap();
        assert_eq!(after.retry_count, 1, "retry_count must be incremented");
        assert!(
            after.conversation_id.is_none(),
            "the fork must start a FRESH conversation, not resume one"
        );
        let rp = after
            .retry_prompt
            .as_deref()
            .expect("the fork retry must store its first prompt");
        assert!(
            rp.contains(
                "[context of the forked source job fsrc -- compact summary of its worktree]"
            ),
            "the first prompt must lead with the source summary context header: {rp}"
        );
        assert!(
            rp.contains("history: (no commits yet)"),
            "the source summary must be embedded: {rp}"
        );
        assert!(
            rp.contains("worktree: clean"),
            "the source summary must be embedded: {rp}"
        );
        assert!(
            rp.contains(PROMPT),
            "the new prompt must follow the summary: {rp}"
        );
        assert!(
            rp.contains("[agent-run ref ffork2#1]"),
            "the attempt reference line must be stamped: {rp}"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_before_the_conversation_started_starts_over() {
        // opencode names its session in its first output. A job paused or
        // ended before that did nothing yet: the retry runs its task again,
        // with a follow-up prompt behind it.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            opencode_path: temp.path().join("fake-opencode"),
            sandbox_home: temp.path().join("sbx-home"),
            max_parallel: 4,
            ..Default::default()
        };
        fake_antigravity(&config.opencode_path, &worktree, "started over");
        save_job_with_prompt(
            &config.state_root,
            "jearly",
            None,
            Some(143),
            None,
            &worktree,
            "Build the parser",
        );
        let mut meta = JobMetadata::load(&config.state_root, "jearly").unwrap();
        meta.engine = Some("opencode".to_string());
        meta.save(&config.state_root).unwrap();

        let args = RetryArgs {
            model: Some("other/model".to_string()),
            ..retry_args("jearly", Some("and be quick"))
        };
        run(&config, &args).expect("a job without a conversation starts over");

        let after = JobMetadata::load(&config.state_root, "jearly").unwrap();
        assert_eq!(after.retry_count, 1);
        assert_eq!(after.model.as_deref(), Some("other/model"));
        let prompt = after.retry_prompt.expect("the prompt is stored");
        assert!(prompt.contains("Build the parser"), "{prompt}");
        assert!(prompt.contains("and be quick"), "{prompt}");
    }

    #[test]
    fn test_retry_refuses_at_parallel_limit() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            max_parallel: 1,
            ..Default::default()
        };

        // One running job (live PID of this test process) already fills the limit.
        save_job(
            &config.state_root,
            "runjob1",
            Some(std::process::id()),
            None,
            None,
            &worktree,
        );
        // A failed job eligible for retry (terminal + conversation ID).
        save_job(
            &config.state_root,
            "retryjob",
            None,
            Some(1),
            Some("conv-123"),
            &worktree,
        );

        let err = run(
            &config,
            &RetryArgs {
                job_id: "retryjob".to_string(),
                ..Default::default()
            },
        )
        .unwrap_err();
        assert!(
            err.to_string().contains("max-parallel"),
            "retry at the parallel limit must be refused, got: {}",
            err
        );
    }

    #[test]
    fn test_retry_refused_at_parallel_limit_leaves_log_unchanged() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            max_parallel: 1,
            ..Default::default()
        };

        // One running job (live PID of this test process) already fills the limit.
        save_job(
            &config.state_root,
            "runjob1",
            Some(std::process::id()),
            None,
            None,
            &worktree,
        );
        // A failed job eligible for retry (terminal + conversation ID).
        save_job(
            &config.state_root,
            "retryjob",
            None,
            Some(1),
            Some("conv-123"),
            &worktree,
        );

        // Seed the retried job's log with the previous attempt's output so the
        // byte-identical check below is meaningful.
        let log_path = JobMetadata::log_path(&config.state_root, "retryjob");
        std::fs::write(&log_path, "previous attempt output\n").unwrap();
        let log_before = std::fs::read(&log_path).unwrap();

        let err = run(
            &config,
            &RetryArgs {
                job_id: "retryjob".to_string(),
                ..Default::default()
            },
        )
        .unwrap_err();
        assert!(
            err.to_string().contains("max-parallel"),
            "retry at the parallel limit must be refused, got: {}",
            err
        );

        // A refused retry must not append the retry banner: the log stays
        // byte-identical, so `last_attempt_log` in job.rs keeps classifying
        // the real previous attempt instead of an empty "latest attempt".
        let log_after = std::fs::read(&log_path).unwrap();
        assert_eq!(
            log_after, log_before,
            "a retry refused by the parallel limit must leave the log untouched"
        );
        assert!(
            !String::from_utf8(log_after).unwrap().contains("RETRY AT"),
            "a refused retry must not leave a banner in the log"
        );
    }

    #[test]
    fn test_retry_claim_refuses_second_claim_at_same_retry_count() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            max_parallel: 4,
            ..Default::default()
        };
        // A failed job (terminal + conversation ID): eligible for retry.
        save_job(
            &config.state_root,
            "jr1",
            None,
            Some(1),
            Some("conv-1"),
            &worktree,
        );

        // First claim (from retry_count 0) succeeds: the row moves to
        // attempt 1 and is marked running.
        claim_retry_attempt(&config.state_root, "jr1", 0).unwrap();
        let claimed = JobMetadata::load(&config.state_root, "jr1").unwrap();
        assert_eq!(claimed.retry_count, 1);
        assert_eq!(claimed.status, Some(JobStatus::Running));

        // A second, overlapping claim still reading the stale retry_count
        // must be refused, not double-launch an attempt.
        let err = claim_retry_attempt(&config.state_root, "jr1", 0).unwrap_err();
        assert!(
            err.to_string().contains("another retry already claimed"),
            "the duplicate claim must be refused, got: {}",
            err
        );
        let after = JobMetadata::load(&config.state_root, "jr1").unwrap();
        assert_eq!(
            after.retry_count, 1,
            "a refused claim must not bump retry_count again"
        );

        // Once the attempt lands in a terminal state, the next retry claims
        // cleanly at the new retry_count.
        let mut terminal = after;
        terminal.status = Some(JobStatus::Failed);
        terminal.exit_code = Some(1);
        terminal.save(&config.state_root).unwrap();
        claim_retry_attempt(&config.state_root, "jr1", 1).unwrap();
    }

    #[test]
    fn test_retry_claim_ignores_stale_running_status() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            max_parallel: 4,
            ..Default::default()
        };
        // A failed job (terminal + conversation ID): eligible for retry.
        save_job(
            &config.state_root,
            "jr2",
            None,
            Some(1),
            Some("conv-2"),
            &worktree,
        );
        // Simulate an orphan: the process is dead but the row still carries
        // status 'running' (e.g. the server restarted before the monitor
        // finalized the attempt).
        let mut orphaned = JobMetadata::load(&config.state_root, "jr2").unwrap();
        orphaned.status = Some(JobStatus::Running);
        orphaned.save(&config.state_root).unwrap();

        // The claim must succeed at the row's current retry_count despite the
        // stale 'running' status -- the retry_count guard is what makes it
        // atomic, not the status column.
        claim_retry_attempt(&config.state_root, "jr2", 0).unwrap();
        let claimed = JobMetadata::load(&config.state_root, "jr2").unwrap();
        assert_eq!(claimed.retry_count, 1);
        assert_eq!(claimed.status, Some(JobStatus::Running));

        // A second, overlapping claim at the same expected retry_count must
        // fail exactly once.
        let err = claim_retry_attempt(&config.state_root, "jr2", 0).unwrap_err();
        assert!(
            err.to_string().contains("another retry already claimed"),
            "the duplicate claim must be refused, got: {}",
            err
        );
        let after = JobMetadata::load(&config.state_root, "jr2").unwrap();
        assert_eq!(
            after.retry_count, 1,
            "a refused claim must not bump retry_count again"
        );
    }

    // -- `retry --prompt` (follow-up turn) -----------------------------------

    fn retry_args(job_id: &str, prompt: Option<&str>) -> RetryArgs {
        RetryArgs {
            job_id: job_id.to_string(),
            prompt: prompt.map(str::to_string),
            ..Default::default()
        }
    }

    /// Writes an executable fake `antigravity` whose recorded argv lands in
    /// `worktree/argv.txt` and whose recorded stdin (the framed prompt line,
    /// one element per line plus the first stdin line) lands in
    /// `worktree/stdin.txt` (the runner sets the child's cwd to the worktree)
    /// and which then emits a structured SUCCESS line for its turn.
    fn fake_antigravity(bin: &std::path::Path, worktree: &std::path::Path, response: &str) {
        std::fs::write(
            bin,
            format!(
                "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; head -n 1 > {stdin} 2>/dev/null; cat >/dev/null 2>&1; echo '{{\"status\":\"SUCCESS\",\"response\":\"{response}\"}}'\n}}\n",
                argv = worktree.join("argv.txt").display(),
                stdin = worktree.join("stdin.txt").display(),
                response = response,
            ),
        )
        .unwrap();
        std::fs::set_permissions(bin, std::fs::Permissions::from_mode(0o755)).unwrap();
    }

    /// Decodes the framed first stdin line the fake antigravity recorded into
    /// `worktree/stdin.txt` and returns its user message content. The runner
    /// sends the turn prompt as a `{"event":"user","message":{"content":..}}`
    /// line (one physical line; embedded newlines are JSON-escaped), so the
    /// content is compared after decoding, never as a raw substring.
    fn framed_first_stdin_content(worktree: &std::path::Path) -> String {
        let stdin_path = worktree.join("stdin.txt");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        let raw = loop {
            if let Ok(content) = std::fs::read_to_string(&stdin_path) {
                if content.contains('\n') {
                    break content;
                }
            }
            if std::time::Instant::now() >= deadline {
                break std::fs::read_to_string(&stdin_path)
                    .expect("the fake antigravity must record its stdin");
            }
            std::thread::sleep(std::time::Duration::from_millis(10));
        };
        let v: serde_json::Value =
            serde_json::from_str(raw.trim_end()).expect("the framed first stdin line must be JSON");
        assert_eq!(
            v["event"].as_str(),
            Some("user"),
            "the framed line must be a user event: {raw}"
        );
        v["message"]["content"]
            .as_str()
            .expect("the framed line must carry a text message.content: {raw}")
            .to_string()
    }

    /// Saves a job whose row classifies as `done` (exit 0 + structured
    /// SUCCESS line in the log) and returns its config.
    fn save_done_job(
        temp: &tempfile::TempDir,
        job_id: &str,
        worktree: &std::path::Path,
    ) -> (Config, std::path::PathBuf) {
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        save_job(
            temp.path().join("state").as_path(),
            job_id,
            None,
            Some(0),
            Some("550e8400-e29b-41d4-a716-446655440000"),
            worktree,
        );
        let log_path = JobMetadata::log_path(&config.state_root, job_id);
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        std::fs::write(
            &log_path,
            "{\"status\":\"SUCCESS\",\"response\":\"done ok\"}\n",
        )
        .unwrap();
        (config, log_path)
    }

    #[test]
    fn test_retry_during_compaction_is_refused_with_conflict() {
        // A compaction of an ended job rewrites the conversation via its own
        // serve process. A retry of the same job that arrives while that
        // compaction holds the per-job marker must be refused -- only one
        // program may write a conversation at a time -- and the refused retry
        // must leave the job row untouched.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            max_parallel: 4,
            ..Default::default()
        };
        // A failed (terminal) job with a conversation id: retryable.
        save_job(
            &config.state_root,
            "jcomp",
            None,
            Some(1),
            Some("conv-comp"),
            &worktree,
        );

        // The compaction holds the marker for the job's whole compaction.
        crate::core::job::begin_conversation_write(
            "jcomp",
            crate::core::job::ConversationWriter::Compact,
        )
        .unwrap();

        let err = run(&config, &retry_args("jcomp", None)).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("already being written by a compaction"),
            "a retry during a compaction must be refused with a conflict naming the holder, got: {msg}"
        );

        // The refused retry must not have claimed or mutated the row.
        let after = JobMetadata::load(&config.state_root, "jcomp").unwrap();
        assert_eq!(after.retry_count, 0, "no attempt may be claimed");
        assert!(
            after.pid.is_none() && after.status.is_none(),
            "the row must stay untouched after a refused retry"
        );

        crate::core::job::end_conversation_write("jcomp");
    }

    #[test]
    fn test_retry_done_without_prompt_refused_with_followup_hint() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let (config, _) = save_done_job(&temp, "jdone", &worktree);

        let err = run(&config, &retry_args("jdone", None)).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("has already completed successfully"),
            "the original refusal must stay, got: {msg}"
        );
        assert!(
            msg.contains("use --prompt to send a follow-up"),
            "the refusal must point at --prompt, got: {msg}"
        );
        // Nothing was claimed: the row must be untouched.
        let after = JobMetadata::load(&config.state_root, "jdone").unwrap();
        assert_eq!(after.retry_count, 0);
        assert_eq!(after.status, None);
        assert_eq!(compute_status(&after, &config.state_root), JobStatus::Done);
    }

    #[test]
    fn test_retry_killed_remains_refused_even_with_prompt() {
        // A killed job never carries a conversation id (the cancelled turn's
        // JSON line was cut off), so a follow-up cannot resume it either.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        // antigravity_home points at a dir without a conversation store: recovery
        // must find nothing and stay a no-op, and the test must not depend
        // on whatever lives in the real process home.
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_home: Some(temp.path().join("no-antigravity-home")),
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jkilled",
            None,
            Some(143),
            None,
            &worktree,
        );
        let mut killed = JobMetadata::load(&config.state_root, "jkilled").unwrap();
        killed.status = Some(JobStatus::Killed);
        killed.save(&config.state_root).unwrap();

        let err = run(&config, &retry_args("jkilled", Some("carry on"))).unwrap_err();
        assert!(
            err.to_string().contains("no conversation ID"),
            "killed jobs stay refused (missing conversation id), got: {err}"
        );
        let after = JobMetadata::load(&config.state_root, "jkilled").unwrap();
        assert_eq!(after.retry_count, 0);
        assert_eq!(after.status, Some(JobStatus::Killed));
    }

    #[test]
    fn test_retry_recovers_conversation_id_from_antigravity_files() {
        // Simulates the abrupt-kill rollout case: the row carries no
        // conversation id, the log is empty (antigravity never wrote its final JSON
        // line), but antigravity persisted the conversation to disk. The retry must
        // recover the ID from antigravity's conversation files and proceed.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let home = temp.path().join("antigravity-home");
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            antigravity_home: Some(home.clone()),
            max_parallel: 4,
            ..Default::default()
        };
        // A failed job (exit 1) with no conversation id and an empty log.
        // The prompt doubles as the blob marker for recovery.
        let prompt = "lost-conversation recovery probe prompt text";
        save_job_with_prompt(
            &config.state_root,
            "jlost",
            None,
            Some(1),
            None,
            &worktree,
            prompt,
        );
        let log_path = JobMetadata::log_path(&config.state_root, "jlost");
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        std::fs::write(&log_path, "").unwrap();

        // antigravity's conversation store: the job's conversation (its steps payload
        // holds the prompt, framed like antigravity's protobuf blobs) plus a
        // distractor conversation from a different job.
        let conv_dir = home
            .join(".gemini")
            .join("antigravity-cli")
            .join("conversations");
        std::fs::create_dir_all(&conv_dir).unwrap();
        let recovered = "e5f6a7b8-1234-5678-9abc-def012345678";
        let other = "deadbeef-1234-5678-9abc-def012345678";
        let recovered_db =
            rusqlite::Connection::open(conv_dir.join(format!("{recovered}.db"))).unwrap();
        recovered_db
            .execute_batch("CREATE TABLE steps (idx INTEGER, step_payload BLOB);")
            .unwrap();
        // The payload frames the prompt like antigravity's protobuf blobs.
        recovered_db
            .execute(
                "INSERT INTO steps (idx, step_payload) VALUES (1, ?1)",
                rusqlite::params![format!("protobuf framing: {prompt} continues here")],
            )
            .unwrap();
        let other_db = rusqlite::Connection::open(conv_dir.join(format!("{other}.db"))).unwrap();
        other_db
            .execute_batch("CREATE TABLE steps (idx INTEGER, step_payload BLOB);")
            .unwrap();
        other_db
            .execute(
                "INSERT INTO steps (idx, step_payload) VALUES (1, ?1)",
                rusqlite::params!["an unrelated other conversation payload"],
            )
            .unwrap();

        fake_antigravity(&config.antigravity_path, &worktree, "recovered-turn");
        let out = run(&config, &retry_args("jlost", None))
            .expect("retry must succeed via the recovered conversation id");
        assert!(
            out.stdout_lines
                .iter()
                .any(|l| l.contains("Recovered conversation ID")),
            "the recovery must be reported, got: {:?}",
            out.stdout_lines
        );

        // The ID is persisted on the row and the claim was applied.
        let after = JobMetadata::load(&config.state_root, "jlost").unwrap();
        assert_eq!(
            after.conversation_id.as_deref(),
            Some(recovered),
            "the recovered id must be stored on the row"
        );
        assert_eq!(
            after.retry_count, 1,
            "the retry proceeds normally (claim applied)"
        );

        // And antigravity itself must be launched with the recovered id.
        let argv = worktree.join("argv.txt");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        let text = loop {
            match std::fs::read_to_string(&argv) {
                Ok(text) if text.lines().any(|l| l == "--conversation") => break text,
                Ok(_) => {}
                Err(_) => {}
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the fake antigravity never recorded its argv"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        };
        assert!(
            text.lines().any(|l| l == recovered),
            "antigravity must receive --conversation <recovered id>, argv: {text}"
        );
    }

    #[test]
    fn test_retry_running_refused_even_with_prompt() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            ..Default::default()
        };
        // A live PID (of this test process) with no exit code classifies as Running.
        save_job(
            &config.state_root,
            "jrun",
            Some(std::process::id()),
            None,
            None,
            &worktree,
        );

        let err = run(&config, &retry_args("jrun", Some("carry on"))).unwrap_err();
        assert!(
            err.to_string().contains("job is currently running"),
            "running jobs stay refused even with --prompt, got: {err}"
        );
        let after = JobMetadata::load(&config.state_root, "jrun").unwrap();
        assert_eq!(after.retry_count, 0);
    }

    #[test]
    fn test_retry_followup_refuses_empty_and_oversized_prompt() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            ..Default::default()
        };
        // A failed job with a conversation ID: every other gate would pass.
        save_job(
            &config.state_root,
            "jfailed",
            None,
            Some(1),
            Some("conv-f"),
            &worktree,
        );

        let err = run(&config, &retry_args("jfailed", Some("   "))).unwrap_err();
        assert_eq!(err.to_string(), "Prompt cannot be empty");

        let huge = "x".repeat(PROMPT_ARGV_MAX_BYTES + 1);
        let err = run(&config, &retry_args("jfailed", Some(huge.as_str()))).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("longer than the 100000 byte limit"),
            "the same size bound as start must apply, got: {msg}"
        );

        // Both refusals happen before anything is claimed: row untouched.
        let after = JobMetadata::load(&config.state_root, "jfailed").unwrap();
        assert_eq!(
            after.retry_count, 0,
            "a refused follow-up must not bump retry_count"
        );
        assert_eq!(
            after.status, None,
            "a refused follow-up must not mark the job running"
        );
        assert!(
            !JobMetadata::log_path(&config.state_root, "jfailed").exists(),
            "no banner may be written for a refused retry"
        );
    }

    #[test]
    fn test_retry_followup_on_done_job_launches_new_turn() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let (config, log_path) = save_done_job(&temp, "jdone2", &worktree);
        fake_antigravity(&config.antigravity_path, &worktree, "follow-up ok");

        const CONV: &str = "550e8400-e29b-41d4-a716-446655440000";
        const PROMPT: &str = "now fix the flake";
        let output = run(&config, &retry_args("jdone2", Some(PROMPT)))
            .expect("a follow-up on a done job must launch");
        assert!(
            output.data["pid"].is_u64(),
            "the launch must report the antigravity pid, got: {}",
            output.data
        );

        // The row carries the NEW prompt in retry_prompt only (`status`
        // shows the incremented retry count); the original prompt is
        // unchanged. The stored follow-up prompt is stamped with this
        // attempt's reference line (turn = retry_count = 1).
        let after = JobMetadata::load(&config.state_root, "jdone2").unwrap();
        assert_eq!(after.retry_count, 1, "retry_count must be incremented");
        assert_eq!(
            after.retry_prompt.as_deref(),
            Some(format!("{PROMPT}\n\n[agent-run ref jdone2#1]").as_str()),
        );
        assert_eq!(after.prompt, "p", "the original prompt must stay unchanged");
        assert_eq!(
            after.resolved_prompt, "p",
            "the original resolved prompt must stay unchanged"
        );
        assert_eq!(after.conversation_id.as_deref(), Some(CONV));

        // Wait for the fake antigravity's turn to land in the log.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(15);
        let log_content;
        loop {
            if let Ok(s) = std::fs::read_to_string(&log_path) {
                if s.contains("follow-up ok") {
                    log_content = s;
                    break;
                }
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the new turn's SUCCESS line never appeared in the log"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        }

        // The banner keeps the exact classifier prefix, with the follow-up
        // annotation (raw prompt byte size) before the closing ==== run.
        let banner = log_content
            .lines()
            .find(|l| l.contains("==================== RETRY AT"))
            .expect("the retry banner line is missing");
        assert!(
            banner.starts_with("==================== RETRY AT"),
            "the banner prefix must stay exact for last_attempt_log: {banner}"
        );
        assert!(
            banner.contains(&format!(" (follow-up prompt, {} bytes)", PROMPT.len())),
            "the banner must annotate the follow-up size: {banner}"
        );
        assert!(
            banner.ends_with("===================="),
            "the annotation must precede the closing ==== run: {banner}"
        );

        // `result` shows the response of the LAST turn: the new SUCCESS line
        // wins over the original "done ok" one.
        assert!(
            log_content.contains("done ok"),
            "the original attempt's log must be preserved"
        );
        assert_eq!(
            crate::core::job::extract_final_response(&log_content).as_deref(),
            Some("follow-up ok"),
            "result must show the last turn's response"
        );

        // Once the fake antigravity is reaped the job classifies from the new attempt.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(15);
        loop {
            if compute_status(&after, &config.state_root) == JobStatus::Done {
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the follow-up turn never classified done"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        }

        // The fake antigravity received the conversation id and the NEW prompt text.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let argv = loop {
            if let Ok(s) = std::fs::read_to_string(worktree.join("argv.txt")) {
                break s;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the fake antigravity never recorded its argv"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        };
        let lines: Vec<&str> = argv.lines().collect();
        assert!(lines.contains(&"--conversation"), "argv: {argv}");
        assert!(lines.contains(&CONV), "argv: {argv}");
        // The follow-up prompt must NOT appear on the command line (no -p, and
        // no argv element carrying the prompt text): it travels as the framed
        // first stdin line.
        assert!(
            !lines.contains(&"-p"),
            "prompt must not be an argv element: {argv}"
        );
        assert!(
            !argv.contains(&format!("{PROMPT}\n\n[agent-run ref jdone2#1]")),
            "the stamped prompt must not be an argv element: {argv}"
        );
        let content = framed_first_stdin_content(&worktree);
        assert_eq!(
            content,
            format!("{PROMPT}\n\n[agent-run ref jdone2#1]"),
            "the follow-up prompt (stamped for turn 1) must arrive as the framed first stdin line"
        );
    }

    #[test]
    fn test_retry_without_prompt_keeps_stored_prompt_and_plain_banner() {
        // Regression guard: without --prompt the existing behavior (re-run
        // the stored prompt, plain banner) must be unchanged.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        // A failed job with a conversation ID.
        save_job(
            &config.state_root,
            "jfail",
            None,
            Some(1),
            Some("conv-a"),
            &worktree,
        );
        let log_path = JobMetadata::log_path(&config.state_root, "jfail");
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        fake_antigravity(&config.antigravity_path, &worktree, "retried");

        run(&config, &retry_args("jfail", None))
            .expect("a plain retry of a failed job must launch");

        let after = JobMetadata::load(&config.state_root, "jfail").unwrap();
        assert_eq!(after.retry_count, 1);
        // The stored prompt is reused and re-stamped for this attempt (turn 1).
        assert_eq!(
            after.retry_prompt.as_deref(),
            Some("p\n\n[agent-run ref jfail#1]"),
            "the stored prompt must be reused (with this attempt's ref line)"
        );

        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let log_content;
        loop {
            if let Ok(s) = std::fs::read_to_string(&log_path) {
                if s.contains("retried") {
                    log_content = s;
                    break;
                }
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the re-run's SUCCESS line never appeared in the log"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
        let banner = log_content
            .lines()
            .find(|l| l.contains("==================== RETRY AT"))
            .expect("the retry banner line is missing");
        assert!(
            banner.starts_with("==================== RETRY AT"),
            "got: {banner}"
        );
        assert!(
            !banner.contains("follow-up"),
            "a plain retry banner must carry no follow-up annotation: {banner}"
        );

        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let argv = loop {
            if let Ok(s) = std::fs::read_to_string(worktree.join("argv.txt")) {
                break s;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the fake antigravity never recorded its argv"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        };
        let lines: Vec<&str> = argv.lines().collect();
        // The stored prompt (re-stamped for this attempt, turn 1) must NOT
        // appear on the command line: it travels as the framed first stdin line.
        assert!(
            !lines.contains(&"-p"),
            "prompt must not be an argv element: {argv}"
        );
        assert!(
            !argv.contains("p\n\n[agent-run ref jfail#1]"),
            "argv: {argv}"
        );
        let content = framed_first_stdin_content(&worktree);
        assert_eq!(
            content, "p\n\n[agent-run ref jfail#1]",
            "the stored prompt (stamped for turn 1) must arrive as the framed first stdin line"
        );
    }

    #[test]
    fn test_retry_without_prompt_after_failed_followup_reuses_retry_prompt() {
        // Regression guard: a row whose last attempt was a `retry --prompt`
        // follow-up stores that text in `retry_prompt`; a subsequent PLAIN
        // retry must launch the retry prompt, not silently re-send the
        // original prompt.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        // A failed job with a conversation ID whose row still carries the
        // FAILED follow-up prompt from a previous `retry --prompt`.
        save_job(
            &config.state_root,
            "jfu",
            None,
            Some(1),
            Some("conv-fu"),
            &worktree,
        );
        let mut row = JobMetadata::load(&config.state_root, "jfu").unwrap();
        row.retry_prompt = Some("the failed follow-up".to_string());
        row.save(&config.state_root).unwrap();
        fake_antigravity(&config.antigravity_path, &worktree, "retried follow-up");

        run(&config, &retry_args("jfu", None))
            .expect("a plain retry after a failed follow-up must launch");

        let after = JobMetadata::load(&config.state_root, "jfu").unwrap();
        // The (legacy-shaped, never tokenized) stored retry prompt is launched
        // as-is, stamped with this attempt's reference line (turn 1).
        assert_eq!(
            after.retry_prompt.as_deref(),
            Some("the failed follow-up\n\n[agent-run ref jfu#1]"),
            "the launched (stored) prompt must be the retry prompt, not the original"
        );
        assert_eq!(after.retry_count, 1);

        // The fake antigravity must actually receive the retry prompt via -p.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let argv = loop {
            if let Ok(s) = std::fs::read_to_string(worktree.join("argv.txt")) {
                break s;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the fake antigravity never recorded its argv"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        };
        let lines: Vec<&str> = argv.lines().collect();
        // The (legacy-shaped, never tokenized) stored retry prompt must NOT
        // appear on the command line: it travels as the framed first stdin line,
        // stamped for this attempt (turn 1).
        assert!(
            !lines.contains(&"-p"),
            "prompt must not be an argv element: {argv}"
        );
        assert!(
            !argv.contains("the failed follow-up\n\n[agent-run ref jfu#1]"),
            "argv: {argv}"
        );
        let content = framed_first_stdin_content(&worktree);
        assert_eq!(
            content, "the failed follow-up\n\n[agent-run ref jfu#1]",
            "the retry prompt (stamped for turn 1) must arrive as the framed first stdin line"
        );
    }

    #[test]
    fn test_retry_followup_recall_operates_on_new_text() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_auto_recall: true,
            ..Default::default()
        };
        // A failed job with a conversation ID; the stored prompt is "p".
        save_job(
            &config.state_root,
            "jrecall",
            None,
            Some(1),
            Some("conv-r"),
            &worktree,
        );
        let mut jrec = JobMetadata::load(&config.state_root, "jrecall").unwrap();
        jrec.hindsight_bank = Some("bank-h".to_string());
        jrec.save(&config.state_root).unwrap();
        let log_path = JobMetadata::log_path(&config.state_root, "jrecall");
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        fake_antigravity(&config.antigravity_path, &worktree, "recalled turn");

        // Mock Hindsight API: records the recall query and answers with one
        // recalled memory.
        let (mock, url) = recall_mock("bank-h", r#"{"results":[{"text":"recalled fact"}]}"#);
        let config = Config {
            hindsight_url: Some(url),
            ..config
        };

        const PROMPT: &str = "second question";
        let mut args = retry_args("jrecall", Some(PROMPT));
        args.hindsight = Some(HindsightFlag::On);
        run(&config, &args).expect("the follow-up with recall must launch");

        // The recall query was built from the NEW prompt, not the stored one.
        let query = recorded_recall_query(&mock);
        assert_eq!(
            query, PROMPT,
            "recall must operate on the new prompt text, got: {query:?}"
        );

        // The stored retry prompt is the recalled context prepended to the
        // NEW prompt (recalled-context wrapper from prepend_recalled_context),
        // stamped with this attempt's reference line (turn 1).
        let after = JobMetadata::load(&config.state_root, "jrecall").unwrap();
        let expected = prepend_recalled_context("recalled fact", PROMPT);
        let stamped = antigravity_conversations::normalize_ref_prompt(&expected, "jrecall", 1);
        assert_eq!(after.retry_prompt.as_deref(), Some(stamped.as_str()));
    }

    #[test]
    fn test_retry_oversized_prompt_after_recall_refused_before_claim() {
        // Regression guard: the size check on the user's follow-up text runs
        // BEFORE auto-recall; when the recalled context pushes the FINAL
        // prompt over the argv limit, the retry must be refused before the
        // row is claimed, not after (a post-claim bail would leave the row
        // marked running with no process behind).
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            ..Default::default()
        };
        // A failed job with a conversation ID: every other gate would pass.
        save_job(
            &config.state_root,
            "jbig",
            None,
            Some(1),
            Some("conv-big"),
            &worktree,
        );
        // Pin the bank on the stored job so `run()` resolves to bank-big. The
        // passing recall tests do the same: a stored project would otherwise
        // take precedence over the config bank, and the recall would go to the
        // wrong (unmocked) bank.
        let mut job = JobMetadata::load(&config.state_root, "jbig").unwrap();
        job.hindsight_bank = Some("bank-big".to_string());
        job.save(&config.state_root).unwrap();
        let log_path = JobMetadata::log_path(&config.state_root, "jbig");
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }

        // Mock Hindsight API: answers with ONE recalled memory large enough to
        // push the prepended final prompt over the limit (the user prompt
        // itself is well under it). Registered on bank-big, the bank this job
        // resolves to (project is empty here), so the recall reaches it.
        let recall_body = format!(r#"{{"results":[{{"text":"{}"}}]}}"#, "z".repeat(2_000));
        let (_mock, url) = crate::core::hindsight_mock::HindsightMock::start();
        _mock.add_rule(
            "POST",
            "/v1/default/banks/bank-big/memories/recall",
            crate::core::hindsight_mock::MockResponse::with(200, &recall_body),
        );
        let config = Config {
            hindsight_url: Some(url),
            ..config
        };

        let prompt = "y".repeat(99_000);
        let mut args = retry_args("jbig", Some(&prompt));
        args.hindsight = Some(HindsightFlag::On);
        args.hindsight_query = Some("recall-me".to_string());
        let err = run(&config, &args).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("longer than the 100000 byte limit"),
            "the FINAL prompt (with recalled context) must be size-checked, got: {msg}"
        );

        // The refusal happens before the claim: the row is untouched.
        let after = JobMetadata::load(&config.state_root, "jbig").unwrap();
        assert_eq!(
            after.retry_count, 0,
            "a post-recall oversize refusal must not bump retry_count"
        );
        assert_eq!(
            after.status, None,
            "a post-recall oversize refusal must not mark the job running"
        );
        assert!(
            after.retry_prompt.is_none(),
            "a post-recall oversize refusal must not store the oversized prompt"
        );
        assert_eq!(after.exit_code, Some(1), "the row must be unchanged");
    }

    #[test]
    fn test_retry_hindsight_off_wins_over_stored_and_server_defaults() {
        // Regression guard for the precedence bug: a per-job `off` must win
        // over the stored per-job choice AND the server defaults (e.g. a
        // server started with AGENT_RUN_HINDSIGHT_AUTO_RECALL=true implies
        // hindsight on; `retry --hindsight off` must still run it without
        // any Hindsight activity).
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let (config, _) = save_done_job(&temp, "joff", &worktree);

        // The stored job opted into recall/retain ...
        let mut joff = JobMetadata::load(&config.state_root, "joff").unwrap();
        joff.hindsight = Some(true);
        joff.auto_recall = Some(true);
        joff.auto_retain = Some(true);
        joff.hindsight_bank = Some("bank-off".to_string());
        joff.save(&config.state_root).unwrap();

        // ... and so does the server.
        let config = Config {
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            hindsight_auto_retain: true,
            ..config
        };
        fake_antigravity(&config.antigravity_path, &worktree, "follow-up ok");

        let mut args = retry_args("joff", Some("again"));
        args.hindsight = Some(HindsightFlag::Off);
        run(&config, &args).expect("the follow-up with --hindsight off must launch");

        let after = JobMetadata::load(&config.state_root, "joff").unwrap();
        assert_eq!(after.hindsight, Some(false), "off must force enabled=false");
        assert_eq!(
            after.auto_recall,
            Some(false),
            "off must force auto_recall=false"
        );
        assert_eq!(
            after.auto_retain,
            Some(false),
            "off must force auto_retain=false"
        );
        // The follow-up prompt is sent verbatim: no recalled context.
        assert!(
            after.retry_prompt.as_deref().unwrap().starts_with("again"),
            "no recalled-context wrapper may be prepended, got: {:?}",
            after.retry_prompt
        );
    }

    /// Sets up a failed job with a conversation ID, a bank, and a mock
    /// hindsight recall endpoint; returns the config and the mock.
    fn recall_fixture(
        temp: &tempfile::TempDir,
        job_id: &str,
        bank: &str,
        stored_query: Option<&str>,
    ) -> (Config, HindsightMock) {
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_auto_recall: true,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            job_id,
            None,
            Some(1),
            Some("conv-r"),
            &worktree,
        );
        let mut jrec = JobMetadata::load(&config.state_root, job_id).unwrap();
        jrec.hindsight_bank = Some(bank.to_string());
        if let Some(q) = stored_query {
            jrec.hindsight_query = Some(q.to_string());
        }
        jrec.save(&config.state_root).unwrap();
        let log_path = JobMetadata::log_path(&config.state_root, job_id);
        if let Some(parent) = log_path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        fake_antigravity(&config.antigravity_path, &worktree, "recalled turn");

        let (mock, url) = recall_mock(bank, r#"{"results":[{"text":"recalled fact"}]}"#);
        let config = Config {
            hindsight_url: Some(url),
            ..config
        };
        (config, mock)
    }

    #[test]
    fn test_retry_recall_uses_stored_hindsight_query() {
        // A query stored on the job (from `start --hindsight-query`) is reused
        // for the retry's recall instead of the follow-up text; the prompt
        // itself is still the follow-up text (recalled context is prepended to
        // it, exactly as before).
        let temp = tempdir().unwrap();
        let (config, mock) = recall_fixture(&temp, "jstored", "bank-h", Some("stored query"));

        const PROMPT: &str = "second question";
        let mut args = retry_args("jstored", Some(PROMPT));
        args.hindsight = Some(HindsightFlag::On);
        run(&config, &args).expect("the follow-up with recall must launch");

        let query = recorded_recall_query(&mock);
        assert_eq!(
            query, "stored query",
            "the stored query (not the follow-up text) must be the recall query, got: {query:?}"
        );

        let after = JobMetadata::load(&config.state_root, "jstored").unwrap();
        // The stored query is kept when the flag is not repeated.
        assert_eq!(after.hindsight_query.as_deref(), Some("stored query"));
        // The retry prompt is the recalled context prepended to the follow-up.
        let expected = prepend_recalled_context("recalled fact", PROMPT);
        let stamped = antigravity_conversations::normalize_ref_prompt(&expected, "jstored", 1);
        assert_eq!(after.retry_prompt.as_deref(), Some(stamped.as_str()));
    }

    #[test]
    fn test_retry_hindsight_query_flag_overrides_stored_and_is_persisted() {
        let temp = tempdir().unwrap();
        let (config, mock) = recall_fixture(&temp, "jrepl", "bank-h", Some("old query"));

        const PROMPT: &str = "third question";
        let mut args = retry_args("jrepl", Some(PROMPT));
        args.hindsight = Some(HindsightFlag::On);
        args.hindsight_query = Some("  new query ".to_string());
        run(&config, &args).expect("the follow-up with an explicit query must launch");

        let query = recorded_recall_query(&mock);
        assert!(
            query.ends_with("new query"),
            "the explicit (trimmed) query must win over the stored one, got: {query:?}"
        );

        let after = JobMetadata::load(&config.state_root, "jrepl").unwrap();
        assert_eq!(
            after.hindsight_query.as_deref(),
            Some("new query"),
            "the explicit query must replace the stored one"
        );
    }

    #[test]
    fn test_retry_hindsight_query_validation_refuses_before_claim() {
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let (config, _) = save_done_job(&temp, "jfail2", &worktree);
        // A done job is not retryable without a follow-up; give it one so the
        // query validation (which runs before the status gates' follow-up
        // check matters) is what produces each error.
        let mut args_off = retry_args("jfail2", Some("again"));
        args_off.hindsight = Some(HindsightFlag::Off);
        args_off.hindsight_query = Some("q".to_string());
        let err_off = run(&config, &args_off).unwrap_err();
        assert_eq!(
            err_off.to_string(),
            "--hindsight-query cannot be used with --hindsight off (recall is disabled for this job)"
        );

        let mut args_empty = retry_args("jfail2", Some("again"));
        args_empty.hindsight_query = Some("   ".to_string());
        let err_empty = run(&config, &args_empty).unwrap_err();
        assert_eq!(
            err_empty.to_string(),
            "--hindsight-query cannot be empty after trimming"
        );

        let mut args_long = retry_args("jfail2", Some("again"));
        args_long.hindsight_query = Some("x".repeat(2001));
        let err_long = run(&config, &args_long).unwrap_err();
        assert_eq!(
            err_long.to_string(),
            "--hindsight-query is 2001 characters, longer than the 2000 character limit"
        );

        // Every refusal happens before the claim: the row is untouched.
        let after = JobMetadata::load(&config.state_root, "jfail2").unwrap();
        assert_eq!(
            after.retry_count, 0,
            "a refused retry must not bump retry_count"
        );
        assert_eq!(
            after.status, None,
            "a refused retry must not mark the job running"
        );
        assert_eq!(after.exit_code, Some(0), "the row must be unchanged");
    }

    /// Writes an executable fake `antigravity` whose first `/compact` turn is
    /// answered as a plain text prompt (a clean end with no checkpoint, exit 0)
    /// and whose later `/compact` turns confirm the compaction (checkpoint
    /// DONE). Counts `/compact` turns in `worktree/counter.txt`. A real retry
    /// turn appends `start` to the marker. Emits `init` first on every launch.
    /// This models the too-early delivery bug: with the fix, the compaction is
    /// retried after a plain-text answer instead of being refused.
    fn fake_antigravity_answers_once_then_confirms(
        bin: &std::path::Path,
        worktree: &std::path::Path,
    ) -> std::path::PathBuf {
        let marker = worktree.join("marker.txt");
        let counter = worktree.join("counter.txt");
        std::fs::write(
            bin,
            format!(
                "#!/bin/sh\n{{\nprintf '%s\\n' '{{\"event\":\"init\",\"init\":{{}}}}'\nline=$(head -n 1)\ncase \"$line\" in\n  *\"/compact\"*)\n    n=1\n    [ -f {counter} ] && n=$(cat {counter})\n    n=$((n + 1))\n    echo $n > {counter}\n    if [ $n -eq 1 ]; then\n      printf '%s\\n' '{{\"event\":\"result\",\"result\":{{\"status\":\"SUCCESS\",\"response\":\"I cannot run /compact myself\"}}}}'\n    else\n      printf '%s\\n' '{{\"event\":\"step_update\",\"step_update\":{{\"step_type\":\"checkpoint\",\"state\":\"DONE\"}}}}'\n      printf '%s\\n' '{{\"event\":\"result\",\"result\":{{\"status\":\"SUCCESS\",\"response\":\"\"}}}}'\n    fi\n    exit 0\n    ;;\n  *)\n    printf 'start\\n' >> {marker}\n    printf '%s\\n' '{{\"status\":\"SUCCESS\",\"response\":\"turn ok\"}}'\n    exit 0\n    ;;\nesac\n}}\n",
                marker = marker.display(),
                counter = counter.display(),
            ),
        )
        .unwrap();
        std::fs::set_permissions(bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        counter
    }

    /// Writes an executable fake `antigravity` that appends a label to
    /// `worktree/marker.txt` for every launch, in order: `compact` when the
    /// first framed stdin line asks for `/compact`, else `start`. It emits the
    /// `init` stream event first (the compacting driver only delivers the
    /// `/compact` line after the engine signals it is ready). On `/compact`
    /// it emits the antigravity stream-json compaction confirmation (a
    /// checkpoint step in state DONE) and exits 0; on any other prompt it
    /// reports a normal SUCCESS turn. The compaction driver and the retry
    /// launcher both start the child with the worktree as cwd.
    fn fake_antigravity_tracking(
        bin: &std::path::Path,
        worktree: &std::path::Path,
    ) -> std::path::PathBuf {
        let marker = worktree.join("marker.txt");
        std::fs::write(
            bin,
            format!(
                "#!/bin/sh\n{{\nprintf '%s\\n' '{{\"event\":\"init\",\"init\":{{}}}}'\nline=$(head -n 1)\ncase \"$line\" in\n  *\"/compact\"*)\n    printf 'compact\\n' >> {marker}\n    printf '%s\\n' '{{\"event\":\"step_update\",\"step_update\":{{\"step_type\":\"checkpoint\",\"state\":\"DONE\"}}}}'\n    printf '%s\\n' '{{\"event\":\"result\",\"result\":{{\"status\":\"SUCCESS\",\"response\":\"\"}}}}'\n    exit 0\n    ;;\n  *)\n    printf 'start\\n' >> {marker}\n    printf '%s\\n' '{{\"status\":\"SUCCESS\",\"response\":\"turn ok\"}}'\n    exit 0\n    ;;\nesac\n}}\n",
                marker = marker.display(),
            ),
        )
        .unwrap();
        std::fs::set_permissions(bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        marker
    }

    /// Writes an executable fake `antigravity` whose `/compact` turn is
    /// REFUSED: it emits `init`, then a checkpoint step whose state is not
    /// DONE (so the engine reports "the engine did not confirm the compaction")
    /// and exits 0. A real retry turn would append `start` to the marker.
    fn fake_antigravity_compact_refused(
        bin: &std::path::Path,
        worktree: &std::path::Path,
    ) -> std::path::PathBuf {
        let marker = worktree.join("marker.txt");
        std::fs::write(
            bin,
            format!(
                "#!/bin/sh\n{{\nprintf '%s\\n' '{{\"event\":\"init\",\"init\":{{}}}}'\nline=$(head -n 1)\ncase \"$line\" in\n  *\"/compact\"*)\n    printf 'compact\\n' >> {marker}\n    printf '%s\\n' '{{\"event\":\"step_update\",\"step_update\":{{\"step_type\":\"checkpoint\",\"state\":\"FAILED\"}}}}'\n    printf '%s\\n' '{{\"event\":\"result\",\"result\":{{\"status\":\"SUCCESS\",\"response\":\"\"}}}}'\n    exit 0\n    ;;\n  *)\n    printf 'start\\n' >> {marker}\n    printf '%s\\n' '{{\"status\":\"SUCCESS\",\"response\":\"turn ok\"}}'\n    exit 0\n    ;;\nesac\n}}\n",
                marker = marker.display(),
            ),
        )
        .unwrap();
        std::fs::set_permissions(bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        marker
    }

    /// Reads `marker.txt` (one label per line) once; empty/absent -> empty.
    fn read_marker_once(path: &std::path::Path) -> Vec<String> {
        std::fs::read_to_string(path)
            .map(|content| {
                content
                    .lines()
                    .filter(|l| !l.trim().is_empty())
                    .map(str::to_string)
                    .collect()
            })
            .unwrap_or_default()
    }

    /// Polls `marker.txt` until it contains a line equal to `want` (or a
    /// deadline passes) and returns the lines in order. The real (asynchronous)
    /// start turn is written by the job monitor thread after `run` has
    /// returned, so tests wait for that label rather than reading once.
    fn read_marker_until(path: &std::path::Path, want: &str) -> Vec<String> {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        loop {
            let lines = read_marker_once(path);
            if lines.iter().any(|l| l == want) {
                return lines;
            }
            if std::time::Instant::now() >= deadline {
                return lines;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
    }

    /// Polls until the job row's status becomes `Failed` (the background retry
    /// thread marked it so) or a deadline passes, and returns the loaded row.
    fn wait_for_job_failed(state_root: &std::path::Path, job_id: &str) -> JobMetadata {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        loop {
            let meta = JobMetadata::load(state_root, job_id).unwrap();
            if meta.status == Some(JobStatus::Failed) {
                return meta;
            }
            if std::time::Instant::now() >= deadline {
                return meta;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
    }

    /// Polls until the job row's stored status becomes `want` or a deadline
    /// passes, and returns the loaded row.
    fn wait_for_status(state_root: &std::path::Path, job_id: &str, want: JobStatus) -> JobMetadata {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(6);
        loop {
            let meta = JobMetadata::load(state_root, job_id).unwrap();
            if meta.status == Some(want) {
                return meta;
            }
            if std::time::Instant::now() >= deadline {
                return meta;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_compacts_the_conversation_before_it_starts() {
        // Part B: before a retry starts, the conversation is compacted first.
        // With the built-in default (before_retry on), retrying a job that
        // already has a conversation must drive a /compact turn before the
        // real turn starts.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jord",
            None,
            Some(1),
            Some("conv-ord"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jord").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        let marker = fake_antigravity_tracking(&config.antigravity_path, &worktree);

        let out = run(&config, &retry_args("jord", None))
            .expect("a retry with default before_retry must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "the request must answer compacting:true at once, got: {}",
            out.data
        );

        // The compaction now runs on a background thread; the request has
        // already returned. Poll until the real start is recorded, then check
        // the compaction still preceded it.
        let lines = read_marker_until(&marker, "start");
        let compact_at = lines.iter().position(|l| l == "compact");
        let start_at = lines.iter().position(|l| l == "start");
        assert!(
            compact_at.is_some() && start_at.is_some(),
            "both the compaction and the real start must run, got: {lines:?}"
        );
        assert!(
            compact_at.unwrap() < start_at.unwrap(),
            "the compaction must precede the real start, got: {lines:?}"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_compact_failure_does_not_start_the_job() {
        // A compaction that the engine cannot confirm ends the attempt: the
        // job does not start, nothing is recalled, and the status has the reason.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-bad"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jfailc",
            None,
            Some(1),
            Some("conv-failc"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jfailc").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        let marker = fake_antigravity_compact_refused(&config.antigravity_path, &worktree);

        // An explicitly-requested compaction (`--compact on`) that the engine
        // cannot confirm ends the attempt: the refusal is kept and the job is
        // put back where it was. The request answers immediately with
        // compacting:true; the compaction runs on a background thread.
        let mut args = retry_args("jfailc", None);
        args.compact_before_retry = Some(crate::core::args::CompactFlag::On);
        let out = run(&config, &args).expect("a compaction-due retry must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "a compaction-due retry must answer compacting:true, got: {}",
            out.data
        );

        // The background compaction fails, so the job is marked failed and the
        // real turn never starts.
        let after = wait_for_job_failed(&config.state_root, "jfailc");
        assert_eq!(after.status, Some(JobStatus::Failed));
        assert_eq!(after.exit_code, Some(1));
        let log = std::fs::read_to_string(JobMetadata::log_path(&config.state_root, "jfailc"))
            .unwrap_or_default();
        assert!(
            log.contains("not started: compacting the conversation"),
            "the failed compaction must be recorded in the job log, got: {log}"
        );

        let shown = crate::core::commands::status::run(
            &config,
            &crate::core::args::JobIdArg {
                job_id: "jfailc".to_string(),
            },
        )
        .unwrap();
        let reason = shown.data["job"]["reason"].as_str().unwrap_or_default();
        assert!(
            reason.starts_with("not started: compacting the conversation failed: "),
            "the status must name the reason, got: {reason}"
        );
        assert!(
            log.contains("--compact off"),
            "the log must name the way out (--compact off), got: {log}"
        );

        std::thread::sleep(std::time::Duration::from_millis(200));
        let lines = read_marker_once(&marker);
        assert!(
            lines.iter().all(|l| l != "start"),
            "a failed compaction must never start the real turn, got: {lines:?}"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_proceeds_when_default_compaction_fails() {
        // A compaction that was only turned on by the agent's default
        // before_retry (not asked for explicitly) must not stop the retry: the
        // summary is left out, one log line says so, and the retry proceeds
        // without compacting.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-bad"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jproceed",
            None,
            Some(1),
            Some("conv-proceed"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jproceed").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        let marker = fake_antigravity_compact_refused(&config.antigravity_path, &worktree);

        // No explicit `--compact on`: the compaction is due only by default.
        let out = run(&config, &retry_args("jproceed", None))
            .expect("a compaction-due retry must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "the retry must answer compacting:true before the background fail, got: {}",
            out.data
        );

        // The background compaction fails, but because it was not asked for
        // explicitly the retry must NOT be stopped: the job starts and the log
        // records in one line that the summary was left out.
        let lines = read_marker_until(&marker, "start");
        assert!(
            lines.contains(&"start".to_string()),
            "a default (not explicit) compaction failure must not stop the retry, got: {lines:?}"
        );
        let log = std::fs::read_to_string(JobMetadata::log_path(&config.state_root, "jproceed"))
            .unwrap_or_default();
        assert!(
            log.contains("the summary was left out"),
            "the log must say in one line that the summary was left out, got: {log}"
        );
        assert!(
            !log.contains("left unchanged"),
            "a default compaction failure must not refuse the retry, got: {log}"
        );
        assert!(
            !log.contains("--compact off"),
            "a default compaction failure must not demand --compact off, got: {log}"
        );

        let after = JobMetadata::load(&config.state_root, "jproceed").unwrap();
        assert_eq!(
            after.retry_count, 1,
            "the retry must have proceeded past the failed default compaction"
        );
        assert_ne!(
            after.status,
            Some(JobStatus::Failed),
            "the job must not be failed by a default (not explicit) compaction failure"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_proceeds_when_default_compaction_fails_claude() {
        // Same as above but the engine is claude-code: its compaction fails
        // fast (the fake child exits non-zero) and, because compaction was not
        // asked for explicitly, the retry proceeds with the summary left out.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let claude_bin = temp.path().join("fake-claude");
        std::fs::write(&claude_bin, "#!/bin/sh\nexit 1\n").unwrap();
        std::fs::set_permissions(&claude_bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            claude_code_path: claude_bin.clone(),
            antigravity_path: temp.path().join("fake-antigravity"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jcproc",
            None,
            Some(1),
            Some("conv-cproc"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jcproc").unwrap();
        meta.engine = Some("claude-code".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();

        let out = run(&config, &retry_args("jcproc", None))
            .expect("a compaction-due retry must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "the retry must answer compacting:true, got: {}",
            out.data
        );

        // The claude compaction fails (exit 1) but was not explicit, so the
        // retry is not refused: it proceeds and the log says the summary was
        // left out.
        std::thread::sleep(std::time::Duration::from_secs(1));
        let log = std::fs::read_to_string(JobMetadata::log_path(&config.state_root, "jcproc"))
            .unwrap_or_default();
        assert!(
            log.contains("the summary was left out"),
            "the log must say in one line that the summary was left out, got: {log}"
        );
        assert!(
            !log.contains("left unchanged"),
            "a default compaction failure must not refuse the retry, got: {log}"
        );
        let after = JobMetadata::load(&config.state_root, "jcproc").unwrap();
        assert_eq!(
            after.retry_count, 1,
            "the retry must have proceeded past the failed default compaction"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_retry_with_compact_off_skips_the_compaction() {
        // An explicit compact:off on the retry overrides the default and skips
        // the compaction; the real turn starts without it.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-antigravity"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "joff",
            None,
            Some(1),
            Some("conv-off"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "joff").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        let marker = fake_antigravity_tracking(&config.antigravity_path, &worktree);

        let mut args = retry_args("joff", None);
        args.compact_before_retry = Some(crate::core::args::CompactFlag::Off);
        run(&config, &args).expect("a retry with compact:off must start without compacting");

        let lines = read_marker_until(&marker, "start");
        assert!(
            lines.contains(&"start".to_string()),
            "the real turn must start, got: {lines:?}"
        );
        assert!(
            !lines.contains(&"compact".to_string()),
            "compact:off must skip the compaction, got: {lines:?}"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_compact_refusal_leaves_a_done_job_done() {
        // A refused compaction must not damage the job: the retry is refused and
        // the job goes back to the terminal state it had BEFORE the retry, so a
        // done job stays done with its result and exit code kept.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-bad"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jdonec",
            None,
            Some(0),
            Some("conv-donec"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jdonec").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        // Make the fixture genuinely a done job: a structured SUCCESS in its log.
        std::fs::write(
            JobMetadata::log_path(&config.state_root, "jdonec"),
            "{\"status\":\"SUCCESS\",\"response\":\"the answer is 42\"}\n",
        )
        .unwrap();
        let marker = fake_antigravity_compact_refused(&config.antigravity_path, &worktree);

        // An explicitly-requested follow-up retry of a done job is
        // compaction-due and answers at once.
        let mut args = retry_args("jdonec", Some("please continue"));
        args.compact_before_retry = Some(crate::core::args::CompactFlag::On);
        let out = run(&config, &args).expect("a compaction-due follow-up must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "a compaction-due follow-up must answer compacting:true, got: {}",
            out.data
        );

        // The compaction is refused, so the retry is refused and the job is put
        // back where it was: still done.
        let after = wait_for_status(&config.state_root, "jdonec", JobStatus::Done);
        assert_eq!(
            after.status,
            Some(JobStatus::Done),
            "the done job must stay done after a refused compaction"
        );
        assert_eq!(
            after.exit_code,
            Some(0),
            "the done job's exit code must be kept after a refused compaction"
        );
        let log = std::fs::read_to_string(JobMetadata::log_path(&config.state_root, "jdonec"))
            .unwrap_or_default();
        assert!(
            log.contains("not started: compacting the conversation failed"),
            "the log must record the compaction refusal, got: {log}"
        );
        assert!(
            log.contains("left unchanged"),
            "the log must say the job was left unchanged, got: {log}"
        );
        assert!(
            log.contains("--compact off"),
            "the log must name the way out (--compact off), got: {log}"
        );

        std::thread::sleep(std::time::Duration::from_millis(200));
        let lines = read_marker_once(&marker);
        assert!(
            lines.iter().all(|l| l != "start"),
            "a refused compaction must never start the real turn, got: {lines:?}"
        );
    }

    #[test]
    #[cfg(feature = "engine")]
    fn test_compact_clean_answer_is_retried_then_confirmed() {
        // A `/compact` answered as a plain text prompt (a clean end with no
        // checkpoint) is its own case and is retried rather than refused: the
        // engine gets another chance to load its commands, and the compaction
        // then succeeds and the retry starts. The useless text answer is not
        // counted as a job result.
        let temp = tempdir().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            workspace_root: temp.path().join("ws"),
            antigravity_path: temp.path().join("fake-retry-compact"),
            max_parallel: 4,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            "jclean",
            None,
            Some(1),
            Some("conv-clean"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, "jclean").unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None; // opt back in: the shared fixture turns beforeRetry off
        meta.save(&config.state_root).unwrap();
        let counter =
            fake_antigravity_answers_once_then_confirms(&config.antigravity_path, &worktree);

        let out = run(&config, &retry_args("jclean", None))
            .expect("a compaction-due retry must answer immediately");
        assert_eq!(
            out.data["compacting"],
            serde_json::json!(true),
            "a compaction-due retry must answer compacting:true, got: {}",
            out.data
        );

        // The compaction is retried after the plain-text answer and the real
        // turn finally starts.
        let lines = read_marker_until(&worktree.join("marker.txt"), "start");
        assert!(
            lines.contains(&"start".to_string()),
            "the real turn must start after the retried compaction, got: {lines:?}"
        );
        let attempts = std::fs::read_to_string(&counter).unwrap_or_default();
        assert_eq!(
            attempts.trim(),
            "2",
            "the compaction must have been retried exactly once after the plain-text answer, got: {attempts:?}"
        );
    }

    /// A job with a conversation and an engine whose compaction takes long.
    #[cfg(feature = "engine")]
    fn slow_compaction_job(
        temp: &std::path::Path,
        job_id: &str,
        max_parallel: u32,
    ) -> (Config, std::path::PathBuf) {
        let worktree = temp.join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let config = Config {
            state_root: temp.join("state"),
            repos_root: temp.join("ws").join(".agent-repos"),
            workspace_root: temp.join("ws"),
            antigravity_path: temp.join("fake-slow"),
            max_parallel,
            ..Default::default()
        };
        save_job(
            &config.state_root,
            job_id,
            None,
            Some(1),
            Some("conv-slow"),
            &worktree,
        );
        let mut meta = JobMetadata::load(&config.state_root, job_id).unwrap();
        meta.engine = Some("antigravity".to_string());
        meta.compact_before_retry = None;
        meta.save(&config.state_root).unwrap();
        let marker = worktree.join("marker.txt");
        std::fs::write(
            &config.antigravity_path,
            format!(
                "#!/bin/sh\nprintf '%s\\n' '{{\"event\":\"init\",\"init\":{{}}}}'\ncase \"$(head -n 1)\" in\n*/compact*) echo compact >> {0}; sleep 30 ;;\n*) echo start >> {0} ;;\nesac\n",
                marker.display()
            ),
        )
        .unwrap();
        std::fs::set_permissions(
            &config.antigravity_path,
            std::fs::Permissions::from_mode(0o755),
        )
        .unwrap();
        (config, marker)
    }

    #[test]
    #[cfg(feature = "engine")]
    fn a_job_that_compacts_is_running_and_a_kill_ends_it() {
        let temp = tempdir().unwrap();
        let (config, marker) = slow_compaction_job(temp.path(), "jslowk", 4);

        let asked = std::time::Instant::now();
        run(&config, &retry_args("jslowk", None)).unwrap();
        assert!(
            asked.elapsed() < std::time::Duration::from_secs(3),
            "the answer must not wait for the compaction"
        );
        assert_eq!(read_marker_until(&marker, "compact"), ["compact"]);

        let meta = JobMetadata::load(&config.state_root, "jslowk").unwrap();
        let status = compute_status(&meta, &config.state_root);
        assert_eq!(status, JobStatus::Running);
        let job = crate::core::job::job_to_json(&meta, status, &config.state_root).unwrap();
        assert_eq!(job["live"]["compacting"], true);
        assert_eq!(job["live"]["pid_alive"], true);
        assert_eq!(job["live"]["busy_child"], true);
        let again = run(&config, &retry_args("jslowk", None)).unwrap_err();
        assert!(again.to_string().contains("currently running"), "{again}");

        let killed = crate::core::commands::kill::run_exact(&config, "jslowk").unwrap();
        assert_eq!(killed.data["terminated"], true);
        assert!(!crate::core::job::is_conversation_written("jslowk"));
        let meta = JobMetadata::load(&config.state_root, "jslowk").unwrap();
        assert_eq!(meta.status, Some(JobStatus::Killed));
        std::thread::sleep(std::time::Duration::from_millis(300));
        assert_eq!(read_marker_once(&marker), ["compact"]);
    }

    #[test]
    #[cfg(feature = "engine")]
    fn two_retries_of_one_job_at_the_same_time_start_exactly_one_compaction() {
        let temp = tempdir().unwrap();
        let (config, marker) = slow_compaction_job(temp.path(), "jslowt", 4);

        let first = config.clone();
        let second = config.clone();
        let h1 = std::thread::spawn(move || run(&first, &retry_args("jslowt", None)));
        let h2 = std::thread::spawn(move || run(&second, &retry_args("jslowt", None)));
        let results: Vec<_> = [h1, h2].into_iter().map(|h| h.join().unwrap()).collect();

        let oks = results.iter().filter(|r| r.is_ok()).count();
        assert_eq!(oks, 1, "exactly one concurrent retry may claim the attempt");
        assert_eq!(results.iter().filter(|r| r.is_err()).count(), 1);
        let won = results.iter().find_map(|r| r.as_ref().ok()).unwrap();
        assert_eq!(won.data["compacting"], true);
        for lost in results.iter().filter_map(|r| r.as_ref().err()) {
            let msg = lost.to_string();
            assert!(
                msg.contains("currently running")
                    || msg.contains("already being written by a compaction")
                    || msg.contains("claimed a newer attempt"),
                "{msg}"
            );
        }

        // The claimed attempt started exactly one compaction program; the
        // refused retry started nothing.
        assert_eq!(read_marker_until(&marker, "compact"), ["compact"]);
        std::thread::sleep(std::time::Duration::from_millis(300));
        assert_eq!(read_marker_once(&marker), ["compact"]);
        let meta = JobMetadata::load(&config.state_root, "jslowt").unwrap();
        assert_eq!(meta.retry_count, 1);
        let status = compute_status(&meta, &config.state_root);
        assert_eq!(status, JobStatus::Running);
        assert!(crate::core::compacting::is_compacting("jslowt"));

        let killed = crate::core::commands::kill::run_exact(&config, "jslowt").unwrap();
        assert_eq!(killed.data["terminated"], true);
        assert!(!crate::core::job::is_conversation_written("jslowt"));
        let meta = JobMetadata::load(&config.state_root, "jslowt").unwrap();
        assert_eq!(meta.status, Some(JobStatus::Killed));
        std::thread::sleep(std::time::Duration::from_millis(300));
        assert_eq!(read_marker_once(&marker), ["compact"]);
    }

    #[test]
    #[cfg(feature = "engine")]
    fn a_retry_that_finds_no_free_place_does_not_compact() {
        let temp = tempdir().unwrap();
        let (config, marker) = slow_compaction_job(temp.path(), "jslowf", 0);

        let err = run(&config, &retry_args("jslowf", None)).unwrap_err();
        assert!(err.to_string().contains("max-parallel"), "{err}");
        let meta = JobMetadata::load(&config.state_root, "jslowf").unwrap();
        assert_eq!(meta.retry_count, 0);
        assert!(!crate::core::compacting::is_compacting("jslowf"));
        assert!(read_marker_once(&marker).is_empty());
    }
}
