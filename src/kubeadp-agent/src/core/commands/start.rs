use anyhow::{Context, Result};
use chrono::Utc;
use serde_json::{json, Value};
#[cfg(test)]
use std::process::Command;

use crate::core::args::{HindsightFlag, StartArgs};
use crate::core::config::Config;
use crate::core::contexts::JobContexts;
use crate::core::git::{
    carry_over_worktree_changes, create_worktree, delete_branch,
    prune_stale_worktree_registrations, remove_worktree, validate_external_worktree_with_repos,
    validate_project_repo,
};
use crate::core::hindsight::{
    append_to_log_file, execute_recall, extract_prompt_text, parse_recall_response,
    prepend_recalled_context, resolve_bank, validate_hindsight_query,
};
use crate::core::job::{
    compute_status, generate_run_id, job_branch, list_jobs, JobMetadata, JobStatus,
};
use crate::core::output::CommandOutput;
use crate::core::runner::{launch_background_job, resolve_prompt};

/// Determines the base ref for a new worktree branch.
///
/// When `--ref` is not provided (or empty), defaults to "HEAD" so it reliably resolves
/// regardless of whether the checkout is a normal clone, a git-sync shallow clone,
/// or a detached HEAD checkout.
pub fn resolve_base_ref(git_ref: Option<&str>) -> String {
    match git_ref {
        Some(r) if !r.trim().is_empty() => r.trim().to_string(),
        _ => "HEAD".to_string(),
    }
}

/// Process-wide mutex serializing `max_parallel` slot checks with the SQLite
/// insert/update that marks a job `Running`, preventing concurrent `start` /
/// `retry` requests from oversubscribing `max_parallel` (TOCTOU).
static PARALLEL_SLOT_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

/// Acquires the process-wide parallel slot reservation lock (recovering from
/// poison so a panic in one request cannot wedge subsequent job launches).
pub fn parallel_slot_lock() -> std::sync::MutexGuard<'static, ()> {
    PARALLEL_SLOT_LOCK.lock().unwrap_or_else(|e| e.into_inner())
}

/// Rejects a new job when the number of currently running jobs already
/// reaches `config.max_parallel`.
pub fn check_parallel_limit(config: &Config) -> Result<()> {
    let running: Vec<String> = list_jobs(&config.state_root, None)?
        .iter()
        .filter(|j| compute_status(j, &config.state_root) == JobStatus::Running)
        .map(|j| j.job_id.clone())
        .collect();
    if (running.len() as u32) >= config.max_parallel {
        return Err(crate::core::error::AgentRunError::invalid(
            "parallel_limit",
            format!(
                "Cannot start new job: {} job(s) are already running, which reaches the max-parallel limit of {}. Running jobs: {}. Wait for jobs to finish ('kubeadp-cli job wait <id>'), or raise the limit (--max-parallel / AGENT_RUN_MAX_PARALLEL / max_parallel in config.toml).",
                running.len(),
                config.max_parallel,
                running.join(", ")
            ),
        )
        .into());
    }
    Ok(())
}

/// Returns the branch name checked out in `worktree_path`, or an empty string
/// for a detached HEAD. The worktree may be a finished run's worktree (a
/// place a run can write), so the read runs through `one_command_git` (the
/// one-command sandbox there), never plain worker-privilege git.
fn current_branch_name(worktree_path: &std::path::Path) -> String {
    let Ok(mut c) = crate::core::git::one_command_git(worktree_path) else {
        return String::new();
    };
    crate::core::reaper::output_tracked(&mut {
        c.args(["rev-parse", "--abbrev-ref", "HEAD"]);
        c
    })
    .ok()
    .filter(|o| o.status.success())
    .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
    .filter(|b| !b.is_empty() && b != "HEAD")
    .unwrap_or_default()
}

/// Resolves the worktree's current HEAD to a concrete commit SHA, for jobs
/// started with `--from-worktree`.
///
/// The external worktree's existing commits are relative to the commit the
/// worktree sits on; storing the literal "HEAD" would make `diff`/`review`
/// later resolve HEAD to whatever the worktree's HEAD is at that time,
/// hiding all committed work. Returns "HEAD" as a fallback when the worktree
/// cannot be queried (the previous behavior). The worktree may be a finished
/// run's worktree (a place a run can write), so the read runs through
/// `one_command_git` (the one-command sandbox there).
pub fn resolve_external_base_ref(worktree_path: &std::path::Path) -> String {
    let Ok(mut c) = crate::core::git::one_command_git(worktree_path) else {
        return "HEAD".to_string();
    };
    crate::core::reaper::output_tracked(&mut {
        c.args(["rev-parse", "HEAD"]);
        c
    })
    .ok()
    .filter(|o| o.status.success())
    .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
    .filter(|sha| !sha.is_empty())
    .unwrap_or_else(|| "HEAD".to_string())
}

/// Best-effort teardown of a worktree (and its branch) created by a `start`
/// that failed after `create_worktree` but before the job row was saved.
///
/// Without this the worktree directory and the `job/<job-id>` branch
/// leak: no job record exists, so `list`/`clean`/`gc` cannot find or remove
/// them. Must only be called for a worktree this start created -- never for
/// an externally supplied `--from-worktree` path the job does not own.
/// Errors are reported on stderr; this never fails the caller.
pub fn cleanup_failed_start_worktree(
    repo_dir: &std::path::Path,
    worktree_path: &std::path::Path,
    branch_name: &str,
) {
    // `--force`: the worktree is the one this failed start created (no run
    // ever executed in it) and the dirty check is skipped, so a plain
    // removal is safe.
    if let Err(e) = remove_worktree(repo_dir, worktree_path) {
        tracing::warn!(
            component = "worker",
            worktree = %worktree_path.display(),
            error = %e,
            "failed to remove worktree of a failed start"
        );
    }
    // Drop stale worktree registrations before the branch delete: if the
    // worktree directory was already gone when `remove_worktree` ran, git
    // still lists it and `git branch -D` refuses with "checked out at ...".
    prune_stale_worktree_registrations(repo_dir);
    if let Err(e) = delete_branch(repo_dir, branch_name) {
        tracing::warn!(
            component = "worker",
            branch = %branch_name,
            error = %e,
            "failed to delete branch of a failed start"
        );
    }
}

/// Best-effort removal of the job row that this `start` inserted with
/// `insert_new` before the background launch.
///
/// If the launch then fails (e.g. the oversized-prompt check in
/// `launch_background_job_with_timeout`), the row must not survive: it would
/// otherwise show up in `list` as a stale `self-terminated` job with no pid --
/// exactly the row this helper removes. Must only be called for a row this
/// start just created; failures are reported on stderr and never replaced as
/// the caller's error.
fn discard_new_job_row(config: &Config, job_id: &str) {
    if let Err(e) = JobMetadata::delete(&config.state_root, job_id) {
        tracing::warn!(
            component = "worker",
            job = %job_id,
            error = %e,
            "failed to delete job record of a failed start"
        );
    }
}

/// The worktree a `start` resolves to, before and after it is created.
///
/// The path and branch are deterministic from the job id, so they can be
/// computed (and claimed in the job row) BEFORE the slow `create_worktree` /
/// clone runs; the row's `worktree_path` is then stamped once the directory
/// really exists. `git_repo` is the repository the worktree is created from,
/// carried through so every error path can tear it down consistently.
struct Worktree {
    worktree_path: std::path::PathBuf,
    branch_name: String,
    base_ref: String,
    git_repo: std::path::PathBuf,
}

/// RAII guard for everything a claimed start created: the job row, the
/// worktree directory and the `job/<job-id>` branch (the latter two only
/// for a worktree this start created -- an externally supplied
/// `--from-worktree` path is never ours to remove), and the in-progress mark
/// `compute_status` uses to keep the row `Running` during the slow clone.
///
/// `claim_start` returns one on a successful claim; `Drop` tears everything
/// down when the guard is dropped by an early return or a panic, so no error
/// path can leave the key, the slot or the mark held forever. The guard is
/// disarmed (`complete`) once the launch is confirmed and the row has a pid:
/// from there the row is a normal running job and must not be removed.
pub(crate) struct StartGuard {
    config: Config,
    job_id: String,
    git_repo: std::path::PathBuf,
    worktree_path: std::path::PathBuf,
    branch_name: String,
    is_external_worktree: bool,
    complete: bool,
}

impl StartGuard {
    fn disarm(&mut self) {
        self.complete = true;
        crate::core::job::unregister_active_start(&self.job_id);
    }

    fn teardown(&self) {
        if self.complete {
            return;
        }
        if !self.is_external_worktree {
            cleanup_failed_start_worktree(&self.git_repo, &self.worktree_path, &self.branch_name);
        }
        discard_new_job_row(&self.config, &self.job_id);
        crate::core::access_token::remove_job(&self.config.state_root, &self.job_id);
        crate::core::run_creds::remove_job_creds_and_marks(&self.config.state_root, &self.job_id);
        crate::core::job::unregister_active_start(&self.job_id);
    }
}

impl Drop for StartGuard {
    fn drop(&mut self) {
        self.teardown();
    }
}

/// The result of `claim_start` for the caller (`run`).
#[allow(clippy::enum_variant_names)]
pub(crate) enum ClaimOutcome {
    /// The idempotency key's job already has a recorded pid (it launched) or a
    /// final state (it ran to a terminal outcome): return this output to the
    /// caller so a retried request is idempotent.
    Idempotent(CommandOutput),
    /// The slot and row (with key) were claimed: the caller now creates the
    /// worktree and launches. The `StartGuard` rolls the claim back unless the
    /// launch is confirmed.
    Claimed(Box<StartGuard>),
}

/// The job id and worktree path of the row that holds `key`, if any. Only a
/// clean "no rows" means the key is free; every other failure is an error.
pub(crate) fn find_key_holder(config: &Config, key: &str) -> Result<Option<(String, String)>> {
    let conn = crate::core::job::open_state_db(&config.state_root)?;
    match conn.query_row(
        "SELECT job_id, worktree_path FROM jobs WHERE idempotency_key = ?1",
        rusqlite::params![key],
        |row| Ok((row.get::<_, String>(0)?, row.get::<_, String>(1)?)),
    ) {
        Ok(row) => Ok(Some(row)),
        Err(rusqlite::Error::QueryReturnedNoRows) => Ok(None),
        Err(e) => Err(e).context("Failed to look up the idempotency key in the state store"),
    }
}

/// What the row holding the idempotency key means for a new start with that
/// key, classified from the stored job record and `compute_status`. One set
/// of rules for both call sites: the early check in `run` (before any slow
/// work) and `claim_start` (under the slot lock, where the stale-claim
/// cleanup happens).
pub(crate) enum KeyHolderState {
    /// The held job has a recorded pid, or it ran to a real final state: a
    /// request with this key is answered idempotent with this output.
    Idempotent(CommandOutput),
    /// No pid, no exit code, and no terminal state yet: the first start is
    /// still preparing, so a `409 start_in_progress` conflict is returned.
    InProgress { job_id: String },
    /// The row holding the key could not be read: refuse with a `409
    /// start_in_progress` conflict and let the caller retry, rather than risk
    /// starting a duplicate.
    Unreadable { job_id: String },
    /// A stale claim -- no pid, no exit code, stored status still `running`,
    /// and `compute_status` has ended it (a crashed or failed start that never
    /// ran to completion). The orphaned worktree, branch and row are removed
    /// by `claim_start` (under the slot lock) and the key is re-claimed with
    /// the new start's job id.
    Stale {
        job_id: String,
        worktree_path: String,
        project: String,
        branch: String,
    },
}

/// Classifies the row holding `key`, if any. A clean "no rows" means the key
/// is free; a key lookup that fails for any other reason (database locked,
/// state store unreadable) is propagated as an error, because starting a
/// second job over an unreadable state would reproduce the duplicate the
/// claim exists to prevent.
pub(crate) fn inspect_key_holder(config: &Config, key: &str) -> Result<Option<KeyHolderState>> {
    let Some((existing_id, existing_wt)) = find_key_holder(config, key)? else {
        return Ok(None);
    };
    let existing_meta = match JobMetadata::load(&config.state_root, &existing_id) {
        Ok(meta) => meta,
        // The row holding the key could not be read; rather than risk
        // starting a duplicate, refuse and let the caller retry (at which
        // point the row is either gone or readable).
        Err(_) => {
            return Ok(Some(KeyHolderState::Unreadable {
                job_id: existing_id,
            }))
        }
    };
    let computed = compute_status(&existing_meta, &config.state_root);
    let has_pid = existing_meta.pid.is_some();
    let is_terminal = computed.is_terminal();
    if !has_pid && !is_terminal {
        // No pid was ever recorded and no final state was reached: the first
        // request is still preparing (or a crashed start left a fresh row
        // behind). The operator treats a 409 as "still working" and retries;
        // it must not be told the start "already happened", because if the
        // first start now fails its row is rolled back and the retried Job
        // would be bound to a job that does not exist.
        return Ok(Some(KeyHolderState::InProgress {
            job_id: existing_id,
        }));
    }
    if has_pid || (is_terminal && !is_phantom(&existing_meta, &computed)) {
        // A live job (a pid was recorded) or one that ran to a real final
        // state: report the existing job id so the retried request is
        // idempotent.
        let mut output = CommandOutput::new(Value::Null);
        output.push_out(format!(
            "Job '{}' already started (idempotent).",
            existing_id
        ));
        output.data = json!({
            "job_id": existing_id,
            "pid": existing_meta.pid,
            "worktree_path": existing_wt,
            "log_path": JobMetadata::log_path(&config.state_root, &existing_id)
                .to_string_lossy()
                .to_string(),
        });
        return Ok(Some(KeyHolderState::Idempotent(output)));
    }
    Ok(Some(KeyHolderState::Stale {
        job_id: existing_id,
        worktree_path: existing_wt,
        project: existing_meta.project,
        branch: existing_meta.branch,
    }))
}

/// Atomically claims a start slot and writes the job row (with its
/// idempotency key when one was supplied) BEFORE any slow work (worktree
/// creation / clone) begins.
///
/// The key is looked up FIRST -- before the parallel limit is checked -- so a
/// retry of a request whose first answer was lost while the worker is at its
/// limit finds its own already-running job instead of being refused by the
/// limit its own job occupies. The limit is enforced only when a new row is
/// actually needed. The slot is reserved under the process-wide
/// `PARALLEL_SLOT_LOCK` so concurrent `start` / `retry` requests in this
/// process cannot both pass `check_parallel_limit` and both insert. The row
/// and its key are written in one INSERT, so a keyed start can never leave a
/// key without a row or a row without its key.
///
/// For a keyed start that already has a row, the row is classified with
/// [`inspect_key_holder`] (the same classification `run` applies early,
/// before any slow work):
/// * an `Idempotent` row (a recorded pid, or a real final state) is reported
///   as idempotent with its existing job id, so a retried request never
///   starts a second job;
/// * an `InProgress` or `Unreadable` row is answered with a `409
///   start_in_progress` conflict at once, so a second request with the same
///   key while the first is still preparing creates no worktree and no row;
///   the operator retries 409 until the first start either launched
///   (idempotent from then on) or failed and released the key (claimable from
///   then on);
/// * a `Stale` row (no pid, no exit code, stored status still `running`, and
///   `compute_status` has ended it -- a crashed or failed start that never
///   ran to completion) has its orphaned worktree and branch removed, its row
///   deleted, and the key is re-claimed with this start's job id, so a later
///   retry can start instead of failing forever on the unique-key violation.
pub(crate) fn claim_start(
    config: &Config,
    job_id: &str,
    key: Option<&str>,
    git_repo: &std::path::Path,
    provisional: &JobMetadata,
) -> Result<ClaimOutcome> {
    let _slot_guard = parallel_slot_lock();
    if let Some(key) = key {
        match inspect_key_holder(config, key)? {
            Some(KeyHolderState::Idempotent(output)) => {
                return Ok(ClaimOutcome::Idempotent(output));
            }
            Some(KeyHolderState::InProgress { job_id })
            | Some(KeyHolderState::Unreadable { job_id }) => {
                // The row holding the key is still fresh (or unreadable):
                // refuse and let the caller retry, rather than risk starting
                // a duplicate.
                return Err(crate::core::error::AgentRunError::conflict(
                    "start_in_progress",
                    format!(
                        "A start with this idempotency key is already in progress. Job: {job_id}"
                    ),
                )
                .into());
            }
            Some(KeyHolderState::Stale {
                job_id: existing_id,
                worktree_path: existing_wt,
                project,
                branch,
            }) => {
                // A phantom: no process was ever recorded and
                // `compute_status` has ended the row (it was claimed but the
                // start never completed, and the process that claimed it is
                // gone). Free the key and take the claim over so a retry can
                // start.
                let git_repo = crate::core::repos::project_git_repo(config, &project);
                cleanup_failed_start_worktree(
                    &git_repo,
                    std::path::Path::new(&existing_wt),
                    &branch,
                );
                JobMetadata::delete(&config.state_root, &existing_id).context(format!(
                    "Failed to remove the stale claim of idempotency key '{key}' (job {existing_id})"
                ))?;
            }
            None => {}
        }
    }
    check_parallel_limit(config)?;
    // Claim: register the in-progress mark, then write the row (and key) in
    // one INSERT. The mark is what keeps `compute_status` treating the
    // just-claimed, not-yet-launched row as `Running` during the slow clone
    // instead of ending it as a phantom; the `StartGuard` clears it (and the
    // row) if the start does not reach a confirmed launch.
    crate::core::job::register_active_start(job_id);
    let insert = provisional.insert_new(&config.state_root, key);
    if let Err(e) = insert {
        crate::core::job::unregister_active_start(job_id);
        return Err(e);
    }
    Ok(ClaimOutcome::Claimed(Box::new(StartGuard {
        config: config.clone(),
        job_id: job_id.to_string(),
        git_repo: git_repo.to_path_buf(),
        worktree_path: provisional.worktree_path.clone(),
        branch_name: provisional.branch.clone(),
        is_external_worktree: provisional.external_worktree,
        complete: false,
    })))
}

/// A claim is a phantom (take it over, do not answer idempotent) when the row
/// has no pid, no exit code, a stored status still `running`, and
/// `compute_status` has ended it as a terminal state: a start that claimed its
/// row but never ran and whose process is gone. A row that stored a terminal
/// status reached a real final state on its own (it is not a phantom) and
/// stays idempotent.
fn is_phantom(meta: &JobMetadata, computed: &JobStatus) -> bool {
    meta.pid.is_none()
        && meta.exit_code.is_none()
        && meta.status == Some(JobStatus::Running)
        && computed.is_terminal()
}

/// Where a `--from-worktree` start resolves to: either an externally supplied
/// worktree this start adopts as-is, or a fork from an existing job's worktree.
enum FromWorktreeSource {
    AdoptExternal(std::path::PathBuf),
    BranchFromJob {
        source_path: std::path::PathBuf,
        source_job_id: String,
    },
}

/// Creates the worktree for a claimed start: the private repository (cloned
/// or fetched when missing -- the slow part), the worktree at its
/// deterministic path, the carried-over changes of a fork and the `--from-patch`
/// application. Returns the concrete commit SHA the worktree was created
/// from, or `None` for an externally supplied worktree this start does not
/// create. The `StartGuard` of the caller tears the worktree, row and mark
/// down when any step here returns an error.
#[allow(clippy::too_many_arguments)]
fn prepare_worktree(
    config: &Config,
    project: &str,
    project_dir: &std::path::Path,
    worktree: &Worktree,
    from_worktree_source: &Option<FromWorktreeSource>,
    from_patch: &Option<std::path::PathBuf>,
    contexts: &JobContexts,
    caller_cwd: &std::path::Path,
    output: &mut CommandOutput,
) -> Result<Option<String>> {
    // An externally supplied worktree is adopted as-is: this start owns
    // neither it nor its branch, so nothing is created here.
    if matches!(
        from_worktree_source,
        Some(FromWorktreeSource::AdoptExternal(_))
    ) {
        if !contexts.is_empty() {
            return Err(crate::core::error::AgentRunError::invalid(
                "conflicting_options",
                "Contexts need a worktree of their own; they cannot be written to an existing one",
            )
            .into());
        }
        return Ok(None);
    }
    if let Some(parent) = worktree.worktree_path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("Failed to create directory {}", parent.display()))?;
    }
    // Fork from an existing job's worktree (`BranchFromJob`) uses the private
    // repo at its HEAD; a fresh worktree uses the requested base ref.
    let base_for_repo = match from_worktree_source {
        Some(FromWorktreeSource::BranchFromJob { .. }) => "HEAD".to_string(),
        _ => worktree.base_ref.clone(),
    };
    let (git_repo, base) =
        crate::core::repos::ensure_repo_and_base(config, project, project_dir, &base_for_repo)?;
    let base = match from_worktree_source {
        Some(FromWorktreeSource::BranchFromJob { .. }) => worktree.base_ref.clone(),
        _ => base,
    };
    // The worktree branch is created from this ref; the resolved, concrete
    // commit SHA (not the literal ref name -- "HEAD" or a bare branch name
    // would compare against the worktree's own HEAD forever) is what the row
    // stores so `diff`/`review` compare against the right commit.
    let mut resolved_base = create_worktree(
        &git_repo,
        &worktree.worktree_path,
        &worktree.branch_name,
        &base,
    )?;
    if !matches!(
        from_worktree_source,
        Some(FromWorktreeSource::BranchFromJob { .. })
    ) {
        crate::core::contexts::populate_submodules_from_checkout(
            &worktree.worktree_path,
            project_dir,
        )?;
    }
    // A fork carries over the source job's uncommitted and untracked changes
    // to the fresh worktree.
    if let Some(FromWorktreeSource::BranchFromJob {
        source_path,
        source_job_id,
    }) = from_worktree_source
    {
        // The source is another job's worktree: the read runs in its sandbox,
        // or in the one-command sandbox after its policy file is gone.
        let source_policy =
            crate::core::git::existing_job_policy(&config.state_root, source_job_id);
        carry_over_worktree_changes(
            source_path,
            &worktree.worktree_path,
            source_policy.as_deref(),
        )?;
        output.push_out(format!(
            "Carried over uncommitted and untracked changes from job '{source_job_id}'."
        ));
    }
    if !contexts.is_empty() {
        let scratch = config
            .state_root
            .join("contexts")
            .join(worktree.branch_name.replace('/', "-"));
        resolved_base = crate::core::contexts::write(&worktree.worktree_path, contexts, &scratch)?;
    }
    // --from-patch: apply the patch on top of the fresh worktree; abort (the
    // guard tears the worktree down) if it does not apply.
    if let Some(patch) = from_patch {
        let patch_path = if patch.is_absolute() {
            patch.clone()
        } else {
            caller_cwd.join(patch)
        };
        if !patch_path.exists() {
            return Err(crate::core::error::AgentRunError::invalid(
                "patch_file_not_found",
                format!("Patch file not found: {}", patch_path.display()),
            )
            .into());
        }
        let apply_out = crate::core::reaper::output_tracked(&mut {
            // The fresh worktree: no run has started in it yet (patch apply
            // happens before launch), so the creation exception applies.
            let mut c = crate::core::git::fresh_worktree_git(&worktree.worktree_path)?;
            c.args([
                "apply",
                "--whitespace=nowarn",
                &patch_path.to_string_lossy(),
            ]);
            c
        })
        .context("Failed to execute 'git apply'")?;
        if !apply_out.status.success() {
            let err = String::from_utf8_lossy(&apply_out.stderr);
            return Err(crate::core::error::AgentRunError::invalid(
                "patch_apply_failed",
                format!(
                    "Failed to apply patch {} to the fresh worktree:\n{}\nWorktree removed.",
                    patch_path.display(),
                    err.trim()
                ),
            )
            .into());
        }
        output.push_out(format!(
            "Applied patch {} to worktree.",
            patch_path.display()
        ));
    }
    Ok(Some(resolved_base))
}

pub fn run(config: &Config, args: &StartArgs) -> Result<CommandOutput> {
    // An idempotency key is checked early (step 2a, before any slow work): a
    // repeated request is answered at once as idempotent (the job was
    // launched, or reached a real final state) or as a `409
    // start_in_progress` conflict (the first start is still preparing), so
    // it never pays for a second full preparation. The key itself is claimed
    // atomically in step 9a (before the slow worktree creation / clone) by
    // `claim_start`, which classifies the key again under the slot lock: the
    // row and its key are written in one INSERT, and a second request with
    // the same key never creates a second worktree or row. See those
    // functions.

    // 1. Resolve bank upfront:
    // Internal bank passed by the operator HTTP API, or lookup in the
    // hot-reloaded project-banks file on disk. Never guesses the project name
    // and never falls back to a global worker default.
    let resolved_bank = resolve_bank(args.hindsight_bank.as_deref(), &args.project)?;

    // Per-job Hindsight switch. `off` wins over every server-side default:
    // no recall, no retain, for this job -- even when the server env/config
    // enables AUTO_RECALL or AUTO_RETAIN. `on` enables Hindsight using the
    // server's configured recall/retain defaults; an absent flag uses the
    // server's configured defaults as-is.
    let (hindsight_enabled, auto_recall, auto_retain) = match args.hindsight {
        Some(HindsightFlag::Off) => (false, false, false),
        Some(HindsightFlag::On) => (
            true,
            config.hindsight_auto_recall,
            config.hindsight_auto_retain,
        ),
        None => (
            config.hindsight_enabled,
            config.hindsight_auto_recall,
            config.hindsight_auto_retain,
        ),
    };

    // Explicit recall query: reject it when this job explicitly disables
    // Hindsight (it would never be used), and validate it (trim, non-empty,
    // bounded length) before any worktree or job row is created.
    if args.hindsight == Some(HindsightFlag::Off) && args.hindsight_query.is_some() {
        return Err(crate::core::error::AgentRunError::invalid(
            "hindsight_query_without_recall",
            "--hindsight-query cannot be used with --hindsight off (recall is disabled for this job)",
        )
        .into());
    }
    let hindsight_query = validate_hindsight_query(&args.hindsight_query)?;

    // 2. Validate <project> directory and git repo
    let project_dir = validate_project_repo(&config.workspace_root, &args.project)?;

    // 2a. Check the idempotency key BEFORE any slow work (worktree, memory
    // recall): the key may be the caller's own, held by a request whose
    // answer was lost. A job that was already launched, or that reached a
    // real final state, is answered at once as idempotent with its existing
    // job id; a start that is still preparing is answered at once with a
    // `409 start_in_progress` conflict. Either way the repeated request does
    // not pay for a second full preparation. `claim_start` classifies the key
    // again under the slot lock (races) and takes over a stale claim there.
    // The parallel limit is enforced only when the key has no row: a retry of
    // an already-running job must not be refused by the limit its own job
    // occupies.
    let key = args.idempotency_key.as_deref().filter(|k| !k.is_empty());
    let key_holder = match key {
        Some(key) => inspect_key_holder(config, key)?,
        None => None,
    };
    if let Some(holder) = &key_holder {
        match holder {
            KeyHolderState::Idempotent(output) => return Ok(output.clone()),
            KeyHolderState::InProgress { job_id } | KeyHolderState::Unreadable { job_id } => {
                return Err(crate::core::error::AgentRunError::conflict(
                    "start_in_progress",
                    format!(
                        "A start with this idempotency key is already in progress. Job: {job_id}"
                    ),
                )
                .into());
            }
            KeyHolderState::Stale { .. } => {}
        }
    }
    if key_holder.is_none() {
        check_parallel_limit(config)?;
    }

    let quota_engine = args
        .engine
        .as_deref()
        .or(config.default_engine.as_deref())
        .unwrap_or("antigravity");
    let quota_model = args.model.as_deref().or(config.default_model.as_deref());
    let quota_decision = crate::core::quota::admit(config, quota_engine, quota_model);
    if !quota_decision.allowed {
        return Err(crate::core::error::AgentRunError::quota_denied(
            quota_decision.reasons.join("; "),
        )
        .into());
    }

    let mut output = CommandOutput::new(Value::Null);
    if quota_decision.would_deny {
        for reason in &quota_decision.reasons {
            output.push_err(format!("Warning: quota policy: {reason}"));
        }
    }

    let from_worktree_source = if let Some(wt) = &args.from_worktree {
        if args.from_patch.is_some() {
            return Err(crate::core::error::AgentRunError::invalid(
                "conflicting_options",
                "--from-worktree and --from-patch cannot be used together",
            )
            .into());
        }
        if args
            .git_ref
            .as_deref()
            .is_some_and(|r| !r.trim().is_empty())
        {
            return Err(crate::core::error::AgentRunError::invalid(
                "conflicting_options",
                "--from-worktree and --ref cannot be used together",
            )
            .into());
        }
        let raw_wt = wt.to_string_lossy();
        let trimmed = raw_wt.trim();
        if trimmed.is_empty() {
            return Err(crate::core::error::AgentRunError::invalid(
                "invalid_from_worktree",
                "--from-worktree cannot be empty",
            )
            .into());
        }
        let private_repo = crate::core::repos::private_repo_path(config, &args.project);
        let private_repo_opt = private_repo.exists().then_some(private_repo.as_path());

        if !wt.is_absolute() && !wt.exists() {
            // Try resolving as an existing worker job ID.
            match JobMetadata::load(&config.state_root, trimmed) {
                Ok(src_job) => {
                    let resolved = validate_external_worktree_with_repos(
                        &project_dir,
                        private_repo_opt,
                        &src_job.worktree_path,
                    )?;
                    Some(FromWorktreeSource::BranchFromJob {
                        source_path: resolved,
                        source_job_id: src_job.job_id,
                    })
                }
                Err(_) => {
                    return Err(crate::core::error::AgentRunError::not_found(
                        "worktree_not_found",
                        format!(
                            "External worktree path or job ID does not exist: {}",
                            wt.display()
                        ),
                    )
                    .into());
                }
            }
        } else {
            let resolved =
                validate_external_worktree_with_repos(&project_dir, private_repo_opt, wt)?;
            let existing = list_jobs(&config.state_root, None)?.into_iter().find(|j| {
                j.worktree_path
                    .canonicalize()
                    .map(|p| p == resolved)
                    .unwrap_or(false)
            });
            if let Some(job) = existing {
                Some(FromWorktreeSource::BranchFromJob {
                    source_path: resolved,
                    source_job_id: job.job_id,
                })
            } else {
                // Adoptable only while no run is live in the place: a live
                // job's worktree or a live session's workdir is refused (its
                // uncommitted state is read through the BranchFromJob flow
                // instead, in the run's sandbox). A finished run's worktree
                // is adopted: the worker-side git that reads it afterwards
                // runs in the one-command sandbox.
                crate::core::git::assert_worktree_adoptable(&resolved)?;
                Some(FromWorktreeSource::AdoptExternal(resolved))
            }
        }
    } else {
        None
    };

    // 2c. --plan forces plan mode (antigravity plan mode is the enforcement mechanism).
    let mode = if args.plan {
        "plan".to_string()
    } else {
        "accept-edits".to_string()
    };

    // 3. Resolve prompt
    let caller_cwd = std::env::current_dir().context("Failed to get current working directory")?;
    let resolved_prompt = resolve_prompt(&args.prompt, &caller_cwd)?;
    if resolved_prompt.trim().is_empty() {
        return Err(crate::core::error::AgentRunError::invalid(
            "prompt_empty",
            "Prompt cannot be empty",
        )
        .into());
    }

    // 4. Base ref for worktree: defaults to "HEAD" so it works on normal clones,
    // git-sync shallow clones, detached HEAD checkouts, etc.
    let base_ref = resolve_base_ref(args.git_ref.as_deref());

    // 5. Generate a collision-free job ID and log path
    let job_id = generate_run_id();
    let log_path = JobMetadata::log_path(&config.state_root, &job_id);

    // 6. Worktree location: either adopt an externally supplied one
    //    (--from-worktree) or create a fresh one at
    //    <workspace_root>/<jobs_dir_name>/<project>/<job-id> (deliberately
    //    OUTSIDE the project checkout: on the server the project directory is
    //    a git-sync-managed path that can be deleted on sync).
    //
    //    Only the LOCATION is resolved here (the path, branch and base ref are
    //    deterministic from the job id). The claim (step 6a) writes the job
    //    row BEFORE the slow worktree creation / clone, so a second request
    //    with the same idempotency key never creates a second worktree. The
    //    worktree itself is created in step 6b, after the claim.
    let is_external_worktree = matches!(
        from_worktree_source,
        Some(FromWorktreeSource::AdoptExternal(_))
    );
    let worktree = match from_worktree_source.as_ref() {
        Some(FromWorktreeSource::AdoptExternal(wt)) => {
            // External worktree: agent-run owns neither it nor its branch.
            let branch = current_branch_name(wt);
            output.push_out(format!(
                "Using existing worktree at {} (branch: '{}').",
                wt.display(),
                if branch.is_empty() {
                    "(detached HEAD)"
                } else {
                    &branch
                }
            ));
            // A concrete base for later `diff`/`review`: the worktree's current
            // HEAD as a SHA, since the literal "HEAD" would re-resolve to the
            // worktree's own (moving) HEAD and hide committed work.
            let resolved_base = resolve_external_base_ref(wt);
            Worktree {
                worktree_path: wt.clone(),
                branch_name: branch,
                base_ref: resolved_base,
                git_repo: crate::core::repos::project_git_repo(config, &args.project),
            }
        }
        Some(FromWorktreeSource::BranchFromJob {
            source_path,
            source_job_id,
        }) => {
            let worktree_path =
                crate::core::workspace_layout::job_worktree(config, &args.project, &job_id);
            let branch_name = job_branch(&job_id);
            // The worktree is created from the source job's worktree HEAD (a
            // concrete SHA); the base stored on the row is that SHA so later
            // `diff`/`review` compare against the source's concrete commit.
            let source_sha = resolve_external_base_ref(source_path);
            output.push_out(format!(
                "Branching git worktree at {} on branch '{}' from job '{}' ({}, commit {})...",
                worktree_path.display(),
                branch_name,
                source_job_id,
                source_path.display(),
                source_sha
            ));
            Worktree {
                worktree_path,
                branch_name,
                base_ref: source_sha,
                git_repo: crate::core::repos::private_repo_path(config, &args.project),
            }
        }
        None => {
            // Created under the workspace root (NOT inside the project checkout):
            // /workspace/<project> is a git-sync-managed symlink on the server and
            // is deleted/recreated on every upstream sync, which would take every
            // job worktree stored inside it (and its uncommitted work) with it.
            let worktree_path =
                crate::core::workspace_layout::job_worktree(config, &args.project, &job_id);
            let branch_name = job_branch(&job_id);
            output.push_out(format!(
                "Creating git worktree at {} on branch '{}' (from '{}')...",
                worktree_path.display(),
                branch_name,
                base_ref
            ));
            Worktree {
                worktree_path,
                branch_name,
                base_ref: base_ref.clone(),
                git_repo: crate::core::repos::private_repo_path(config, &args.project),
            }
        }
    };
    let worktree_path = worktree.worktree_path.clone();
    let branch_name = worktree.branch_name.clone();

    // 7. Resolve model and effort (CLI flag overrides config default)
    let model = args.model.clone().or_else(|| config.default_model.clone());
    let effort = args
        .effort
        .clone()
        .or_else(|| config.default_effort.clone());

    // 7b. Resolve the max-runtime limit: an explicit `--max-runtime` wins
    // over the server-wide `AGENT_RUN_MAX_RUNTIME`/config.toml default; when
    // neither is set the job is UNBOUNDED (the default state -- no limit).
    // The effective value is persisted on the job row so enforcement survives
    // a server restart and a per-job value always beats a later-changed
    // server default.
    let max_runtime: Option<chrono::Duration> = match &args.max_runtime {
        Some(raw) if !raw.trim().is_empty() => {
            let parsed = crate::core::commands::gc::parse_duration_string(raw.trim()).map_err(
                |e| {
                    anyhow::Error::from(crate::core::error::AgentRunError::invalid(
                        "invalid_max_runtime",
                        format!(
                            "Invalid --max-runtime value '{}': expected a duration like '30m', '2h', or '14d' (same syntax as wait --timeout): {}",
                            raw, e
                        ),
                    ))
                },
            )?;
            // A zero (or negative) limit would kill the job the instant it
            // starts and has no useful meaning, so reject it explicitly (the
            // shared duration parser still allows `0` for `gc --older-than 0`
            // and waits, where zero is meaningful).
            if parsed.num_nanoseconds().is_some_and(|n| n <= 0) {
                return Err(crate::core::error::AgentRunError::invalid(
                    "invalid_max_runtime",
                    format!(
                        "Invalid --max-runtime value '{}': the limit must be greater than zero",
                        raw
                    ),
                )
                .into());
            }
            Some(parsed)
        }
        _ => config.max_runtime,
    };

    // 8. Auto-recall from Hindsight if enabled
    let mut antigravity_prompt = resolved_prompt.clone();

    if hindsight_enabled && auto_recall {
        if let Some(bank) = &resolved_bank {
            // `resolved_prompt` is already `@<file>`-resolved by
            // `resolve_prompt`; pass it through without a second resolution.
            let prompt_text = extract_prompt_text(&resolved_prompt, true);
            // An explicit `--hindsight-query` replaces the full prompt as the
            // recall query; the prompt itself is left untouched.
            let recall_query = hindsight_query.as_deref().unwrap_or(&prompt_text);
            match execute_recall(
                bank,
                recall_query,
                config.hindsight_tag.as_deref(),
                config.hindsight_url.as_deref(),
                config.hindsight_api_key.as_deref(),
                Some(config),
                args.proxy.as_deref(),
            ) {
                Ok(json_output) => {
                    if let Some(recalled_text) = parse_recall_response(&json_output) {
                        antigravity_prompt = prepend_recalled_context(&recalled_text, &prompt_text);
                        append_to_log_file(
                            &log_path,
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
                        append_to_log_file(&log_path, &format!("[hindsight warning] {}", warn_msg));
                    }
                }
                Err(e) => {
                    let warn_msg = format!(
                        "Hindsight recall failed: {}; proceeding with original prompt.",
                        e
                    );
                    append_to_log_file(&log_path, &format!("[hindsight warning] {}", warn_msg));
                    output.push_err(format!("Warning: {}", warn_msg));
                }
            }
        }
    }
    if hindsight_enabled && resolved_bank.is_none() {
        append_to_log_file(
            &log_path,
            &format!(
                "[hindsight] Skipping memory: no memory bank is known for project '{}'.",
                args.project
            ),
        );
    }

    // 8a. Re-enforce the argv size limit on the FINAL prompt: it is measured
    // AFTER auto-recall, which may have prepended recalled context on top of
    // the (already validated) raw user prompt, and AFTER the per-turn
    // reference line is appended (see 8b). This runs BEFORE the claim
    // (step 9a) writes the row and before the worktree is created
    // (step 6b), so refusing here leaves no row, worktree or branch behind.
    let final_prompt = crate::core::antigravity_conversations::normalize_ref_prompt(
        &antigravity_prompt,
        &job_id,
        0,
    );
    if final_prompt.len() > crate::core::runner::PROMPT_ARGV_MAX_BYTES {
        let message = format!(
            "prompt is {} bytes, longer than the {} byte limit for a single turn prompt; provide the prompt via a file (@path) or shorten it",
            final_prompt.len(),
            crate::core::runner::PROMPT_ARGV_MAX_BYTES
        );
        return Err(crate::core::error::AgentRunError::invalid("prompt_too_long", message).into());
    }

    // 8b. Stamp the prompt with this job's turn-0 reference line
    // (`[agent-run ref <job_id>#0]`) before it is stored and sent: the line
    // lands in antigravity's conversation db (antigravity stores the prompt it receives) and
    // is what the engine uses to recover this job's conversation id --
    // unique per job by construction, where an 80-byte prompt prefix is not.
    // The raw user prompt (`prompt`) is stored separately and is what
    // `status`/`list` show; the line only rides along for antigravity.
    antigravity_prompt = final_prompt;

    // 9. Assemble JobMetadata
    let bank_display = resolved_bank.as_deref().unwrap_or("none").to_string();
    let mut meta = JobMetadata {
        job_id: job_id.clone(),
        project: args.project.clone(),
        prompt: args.prompt.clone(),
        resolved_prompt: antigravity_prompt,
        model,
        effort,
        sandbox: args.sandbox,
        mode,
        add_dirs: args.add_dirs.clone(),
        print_timeout: args.print_timeout.clone(),
        created_at: Utc::now(),
        worktree_path: worktree_path.clone(),
        branch: branch_name.clone(),
        // The concrete base the worktree was (or will be) created from: a
        // concrete commit SHA for a fork (`BranchFromJob`) or the requested ref
        // otherwise -- carried on the `worktree` so `diff`/`review` compare
        // against the right commit.
        base_ref: worktree.base_ref.clone(),
        conversation_id: None,
        retry_count: 0,
        pid: None,
        pid_start_time: None,
        exit_code: None,
        status: Some(JobStatus::Running),
        hindsight: Some(hindsight_enabled),
        auto_recall: Some(auto_recall),
        auto_retain: Some(auto_retain),
        hindsight_turn_sync: args.hindsight_turn_sync,
        compact_before_retry: args.compact_before_retry,
        retry_prompt: None,
        read_only: args.plan,
        external_worktree: is_external_worktree,
        hindsight_bank: resolved_bank,
        proxy: args.proxy.clone(),
        max_runtime,
        started_at: Some(Utc::now()),
        hindsight_query,
        sandbox_info: None,
        // The engine this job runs on, resolved before the row is created
        // (request > config > role default). Stored so status/retry/kill
        // re-derive the right driver after a restart (E5).
        engine: args.engine.clone(),
        finished_at: None,

        forked_from: None,
        continuation_count: 0,
        reason: None,
    };

    // 9a. Claim the `max_parallel` slot and write the `Running` row atomically
    //     -- BEFORE the slow worktree creation / clone. This is what makes a
    //     keyed start idempotent: a second request with the same key that
    //     arrives while the first is still cloning returns the existing job id
    //     (it never creates a second worktree or row), a job that already ran
    //     is returned unchanged, and a claim a crashed/failed worker left
    //     behind is taken over so a later retry can start. The row and its key
    //     are written in one INSERT.
    let mut guard = match claim_start(config, &job_id, key, &worktree.git_repo, &meta)? {
        ClaimOutcome::Idempotent(output) => return Ok(output),
        ClaimOutcome::Claimed(guard) => guard,
    };

    // 9b. Kubernetes access credentials (`spec.access`): the token files must
    //     exist before anything launches, so the sandbox can grant their
    //     directory. They come after the claim: the sweep drops the files of
    //     jobs without a row. A failure fails the start -- the run would only
    //     fail later, inside its tools.
    if let Some(access) = args.access.as_ref() {
        crate::core::access_token::install_job(&config.state_root, &job_id, access).map_err(
            |e| {
                crate::core::error::AgentRunError::invalid(
                    "access_token_install_failed",
                    format!("cannot write the run's access credentials: {e}"),
                )
            },
        )?;
    }
    if let Some(creds) = args.credentials.as_ref() {
        crate::core::run_creds::install_job_creds(&config.state_root, &job_id, creds).map_err(
            |e| {
                crate::core::error::AgentRunError::invalid(
                    "run_creds_install_failed",
                    format!("cannot write the run's credentials: {e}"),
                )
            },
        )?;
    }

    // 6b. Now that the row is claimed, create the worktree (the slow part:
    //     `ensure_private_repo` may clone/fetch the private repository). On any
    //     failure the guard tears down the row, worktree and branch and
    //     releases the in-progress mark (also on a panic), so the key and the
    //     parallel slot are both freed.
    let resolved_base = prepare_worktree(
        config,
        &args.project,
        &project_dir,
        &worktree,
        &from_worktree_source,
        &args.from_patch,
        &args.contexts,
        &caller_cwd,
        &mut output,
    )?;
    if let Some(base) = resolved_base {
        // The worktree was created from this concrete commit; store it on the
        // row so `diff`/`review` compare against the right commit.
        meta.base_ref = base;
    }
    // 10. Launch detached in background. The row is re-saved by the launcher
    // with the resolved base ref before it spawns; when the launch fails the
    // guard (still armed) tears down the row, worktree and branch on return,
    // so a failed launch never leaves a phantom row holding the key and the
    // parallel slot. Once it returns the launch is confirmed (the row now has
    // a pid): disarm the guard so the row is a normal running job that must
    // not be removed.
    // Hold the per-job conversation-writer marker for the launching window so a
    // compaction of this same job cannot rewrite the conversation while this
    // start's program writes it (and vice versa). Released once the launch is
    // confirmed (the job is Running) or on error.
    let _writer_guard = match crate::core::job::ConversationWriterGuard::begin(
        &job_id,
        crate::core::job::ConversationWriter::Start,
    ) {
        Ok(guard) => guard,
        Err(existing) => {
            return Err(crate::core::error::AgentRunError::conflict(
                "conversation_writer_busy",
                format!(
                    "job '{}' is already being written by {}; wait for it to finish before starting",
                    job_id,
                    existing.label()
                ),
            )
            .into());
        }
    };
    let launch = launch_background_job(config, &mut meta);
    let pid = launch?;
    guard.disarm();
    output.push_out(format!(
        "Memory: {}",
        if hindsight_enabled {
            format!(
                "recall {}, retain {}, bank {}",
                if auto_recall { "on" } else { "off" },
                if auto_retain { "on" } else { "off" },
                bank_display.as_str()
            )
        } else {
            "off".to_string()
        }
    ));
    output.push_out(format!("Job '{}' started in background.", job_id));
    output.push_out(format!("  PID:      {}", pid));
    if let Some(limit) = &meta.max_runtime {
        output.push_out(format!(
            "  Max runtime: {}",
            crate::core::job::format_max_runtime(limit)
        ));
    }
    output.push_out(format!("  Worktree: {}", worktree_path.display()));
    output.push_out(format!(
        "  Log:      {}",
        JobMetadata::log_path(&config.state_root, &job_id).display()
    ));
    output.push_out(format!(
        "Run 'kubeadp-cli job get {}' or 'kubeadp-cli job logs {}' to monitor.",
        job_id, job_id
    ));

    output.data = json!({
        "job_id": job_id,
        "pid": pid,
        "worktree_path": worktree_path.to_string_lossy().to_string(),
        "log_path": log_path.to_string_lossy().to_string(),
    });
    Ok(output)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_resolve_base_ref_default_is_head() {
        assert_eq!(resolve_base_ref(None), "HEAD");
        assert_eq!(resolve_base_ref(Some("")), "HEAD");
        assert_eq!(resolve_base_ref(Some("   ")), "HEAD");
    }

    #[test]
    fn test_resolve_base_ref_explicit_ref_overrides_default() {
        assert_eq!(resolve_base_ref(Some("main")), "main");
        assert_eq!(resolve_base_ref(Some("feature/foo")), "feature/foo");
        assert_eq!(resolve_base_ref(Some("v1.0.0")), "v1.0.0");
        assert_eq!(resolve_base_ref(Some("abc1234")), "abc1234");
    }

    #[test]
    fn test_start_rejects_empty_and_whitespace_prompt() {
        use std::fs;
        use std::process::Command;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        fs::create_dir_all(&project_dir).unwrap();

        // Initialize git repo
        Command::new("git")
            .current_dir(&project_dir)
            .args(["init"])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(&project_dir)
            .args(["config", "user.name", "Test"])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(&project_dir)
            .args(["config", "user.email", "test@test.com"])
            .status()
            .unwrap();
        fs::write(project_dir.join("init.txt"), "hello").unwrap();
        Command::new("git")
            .current_dir(&project_dir)
            .args(["add", "."])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(&project_dir)
            .args(["commit", "-m", "init"])
            .status()
            .unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };

        // 1. Literal empty string prompt
        let args_empty = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "".to_string(),
            ..Default::default()
        };
        let err1 = run(&config, &args_empty).unwrap_err();
        assert_eq!(err1.to_string(), "Prompt cannot be empty");

        // 2. Whitespace-only string prompt
        let args_whitespace = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "   \t\n  ".to_string(),
            ..Default::default()
        };
        let err2 = run(&config, &args_whitespace).unwrap_err();
        assert_eq!(err2.to_string(), "Prompt cannot be empty");

        // 3. File-based prompt where file has only whitespace
        let empty_prompt_file = temp_dir.path().join("empty_prompt.txt");
        fs::write(&empty_prompt_file, "   \n\n\t  ").unwrap();
        let args_file = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: format!("@{}", empty_prompt_file.display()),
            ..Default::default()
        };
        let err3 = run(&config, &args_file).unwrap_err();
        assert_eq!(err3.to_string(), "Prompt cannot be empty");

        // Crucial safety check: ensure no jobs directory or worktree was created
        let jobs_root = config.workspace_root.join(".agent-jobs");
        assert!(
            !jobs_root.exists(),
            "No worktree or jobs directory should be created for empty prompts"
        );
    }

    #[test]
    fn test_check_parallel_limit_rejects_at_capacity() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let state_dir = temp_dir.path().join("state");
        let config = Config {
            state_root: state_dir.clone(),
            repos_root: temp_dir.path().join("ws").join(".agent-repos"),
            workspace_root: temp_dir.path().join("ws"),
            max_parallel: 2,
            ..Default::default()
        };

        // No jobs yet: allowed.
        check_parallel_limit(&config).unwrap();

        // Two running jobs (live PID of the test process).
        let now = chrono::Utc::now();
        for (i, id) in ["pjob1", "pjob2"].iter().enumerate() {
            let meta = JobMetadata {
                job_id: id.to_string(),
                project: "p".to_string(),
                prompt: "p".to_string(),
                resolved_prompt: "p".to_string(),
                model: None,
                effort: None,
                sandbox: false,
                mode: "accept-edits".to_string(),
                add_dirs: vec![],
                print_timeout: None,
                created_at: now,
                worktree_path: std::path::PathBuf::from(format!("/fake/{}", id)),
                branch: String::new(),
                base_ref: "main".to_string(),
                conversation_id: None,
                retry_count: i as u32,
                pid: Some(std::process::id()),
                pid_start_time: None,
                exit_code: None,
                status: None,
                hindsight: None,
                auto_recall: None,
                auto_retain: None,
                hindsight_bank: None,
                retry_prompt: None,
                read_only: false,
                external_worktree: false,
                proxy: None,
                max_runtime: None,
                started_at: None,
                hindsight_query: None,
                hindsight_turn_sync: None,
                compact_before_retry: None,
                sandbox_info: None,
                finished_at: None,
                engine: None,

                forked_from: None,
                continuation_count: 0,
                reason: None,
            };
            meta.save(&state_dir).unwrap();
        }

        // At capacity: rejected, and the error names the running jobs.
        let err = check_parallel_limit(&config).unwrap_err();
        let msg = err.to_string();
        assert!(msg.contains("max-parallel"), "Error was: {}", msg);
        assert!(
            msg.contains("pjob1") && msg.contains("pjob2"),
            "Error was: {}",
            msg
        );

        // Terminating a job frees capacity (pid gone + exit code => terminal).
        let mut done = JobMetadata::load(&state_dir, "pjob1").unwrap();
        done.pid = None;
        done.exit_code = Some(0);
        done.save(&state_dir).unwrap();
        check_parallel_limit(&config).unwrap();
    }

    #[test]
    fn test_parallel_slot_lock_serializes_concurrent_reservations() {
        let dir = tempfile::tempdir().unwrap();
        let state_dir = dir.path().join("state");
        std::fs::create_dir_all(&state_dir).unwrap();

        let config = Config {
            state_root: state_dir.clone(),
            max_parallel: 1,
            ..Config::default()
        };

        let barrier = std::sync::Arc::new(std::sync::Barrier::new(4));
        let handles: Vec<_> = (0..4)
            .map(|i| {
                let cfg = config.clone();
                let b = std::sync::Arc::clone(&barrier);
                std::thread::spawn(move || {
                    b.wait();
                    let _guard = parallel_slot_lock();
                    check_parallel_limit(&cfg)?;
                    let meta = JobMetadata {
                        job_id: format!("race-job-{i}"),
                        project: "project-a".to_string(),
                        prompt: "p".to_string(),
                        resolved_prompt: "p".to_string(),
                        model: None,
                        effort: None,
                        sandbox: false,
                        mode: "default".to_string(),
                        add_dirs: vec![],
                        print_timeout: None,
                        created_at: Utc::now(),
                        worktree_path: std::path::PathBuf::from("/tmp/wt"),
                        branch: format!("job/race-job-{i}"),
                        base_ref: "HEAD".to_string(),
                        conversation_id: None,
                        retry_count: 0,
                        pid: None,
                        pid_start_time: None,
                        exit_code: None,
                        status: Some(JobStatus::Running),
                        hindsight: None,
                        auto_recall: None,
                        auto_retain: None,
                        hindsight_bank: None,
                        retry_prompt: None,
                        read_only: false,
                        external_worktree: false,
                        proxy: None,
                        max_runtime: None,
                        started_at: Some(Utc::now()),
                        hindsight_query: None,
                        hindsight_turn_sync: None,
                        compact_before_retry: None,
                        finished_at: None,
                        sandbox_info: None,
                        engine: None,

                        forked_from: None,
                        continuation_count: 0,
                        reason: None,
                    };
                    meta.insert_new(&cfg.state_root, None)?;
                    Ok::<(), anyhow::Error>(())
                })
            })
            .collect();

        let successes = handles
            .into_iter()
            .map(|h| h.join().unwrap())
            .filter(|r| r.is_ok())
            .count();
        assert_eq!(
            successes, 1,
            "exactly one concurrent reservation must succeed when max_parallel=1"
        );
    }

    /// Initializes an empty git repo with one initial commit (same convention as
    /// `test_start_rejects_empty_and_whitespace_prompt`).
    fn init_fixture_repo(project_dir: &std::path::Path) {
        std::fs::create_dir_all(project_dir).unwrap();
        Command::new("git")
            .current_dir(project_dir)
            .args(["init"])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(project_dir)
            .args(["config", "user.name", "Test"])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(project_dir)
            .args(["config", "user.email", "test@test.com"])
            .status()
            .unwrap();
        std::fs::write(project_dir.join("init.txt"), "hello").unwrap();
        Command::new("git")
            .current_dir(project_dir)
            .args(["add", "."])
            .status()
            .unwrap();
        Command::new("git")
            .current_dir(project_dir)
            .args(["commit", "-m", "init"])
            .status()
            .unwrap();
    }

    /// Asserts no `job/*` branch exists in the repo (the leak check).
    fn assert_no_agent_run_branches(project_dir: &std::path::Path) {
        let out = Command::new("git")
            .args([
                "-C",
                &project_dir.to_string_lossy(),
                "branch",
                "--list",
                "job/*",
            ])
            .output()
            .unwrap();
        let branches = String::from_utf8_lossy(&out.stdout).trim().to_string();
        assert!(
            branches.is_empty(),
            "expected no leaked job/* branches, found: {}",
            branches
        );
    }

    #[test]
    fn test_start_from_patch_not_found_cleans_up_worktree_and_branch() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            from_patch: Some(std::path::PathBuf::from("/nonexistent/missing.patch")),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        assert!(
            err.to_string().contains("Patch file not found"),
            "got: {}",
            err
        );

        // The worktree is gone, no job record was created, and -- crucially --
        // the `job/<job-id>` branch created before the patch step is not leaked.
        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
        assert!(
            list_jobs(&config.state_root, None).unwrap().is_empty(),
            "no job record should be created for a failed start"
        );
    }

    #[test]
    fn test_start_from_patch_apply_failure_cleans_up_worktree_and_branch() {
        use std::fs;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // A patch that exists on disk but modifies a file absent from the repo:
        // passes the existence check, so `git apply` itself is what fails.
        let patch_path = temp_dir.path().join("bad.patch");
        fs::write(
            &patch_path,
            "diff --git a/never-created.txt b/never-created.txt\n--- a/never-created.txt\n+++ b/never-created.txt\n@@ -1 +1,2 @@\n original-line\n+added-line\n",
        )
        .unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            from_patch: Some(patch_path),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        assert!(
            err.to_string().contains("Failed to apply patch"),
            "got: {}",
            err
        );

        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
        assert!(
            list_jobs(&config.state_root, None).unwrap().is_empty(),
            "no job record should be created for a failed start"
        );
    }

    #[test]
    fn test_start_creates_worktree_outside_project_directory() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Fake `antigravity`: exists so executable-path validation passes and the
        // job monitor has something to spawn; it exits immediately.
        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            ..Default::default()
        };

        run(&config, &args).expect("start should succeed");

        let jobs = list_jobs(&config.state_root, None).unwrap();
        assert_eq!(jobs.len(), 1, "exactly one job record should exist");
        let job = jobs[0].clone();

        // The worktree lives at <workspace_root>/<jobs_dir_name>/<project>/<job-id> --
        // outside the project directory (which, on the server, is a
        // git-sync-managed path that gets deleted on every upstream sync).
        let expected = config
            .workspace_root
            .join(&config.jobs_dir_name)
            .join("test-repo")
            .join(&job.job_id);
        assert_eq!(job.worktree_path, expected);
        assert!(!job.worktree_path.starts_with(&project_dir));
        assert!(job.worktree_path.is_dir());

        // Tidy up (worktree, branch, record) so the test leaves no state behind.
        // The worktree/branch live in the project's private repo now.
        let git_repo = crate::core::repos::project_git_repo(&config, "test-repo");
        let _ = remove_worktree(&git_repo, &job.worktree_path);
        let _ = delete_branch(&git_repo, &job.branch);
        let _ = JobMetadata::delete(&config.state_root, &job.job_id);
    }

    #[test]
    fn test_start_hindsight_off_wins_over_server_enabled_defaults() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        // The server has Hindsight fully enabled (as AGENT_RUN_HINDSIGHT
        // AUTO_RECALL=true would imply, including the enabled flag itself):
        // a per-job `off` must still win over all of it.
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            hindsight_auto_retain: true,
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight: Some(HindsightFlag::Off),
            ..Default::default()
        };

        let output = run(&config, &args).expect("start should succeed");
        assert!(
            output.stdout_lines.contains(&"Memory: off".to_string()),
            "the Memory line must report off, got: {:?}",
            output.stdout_lines
        );

        let jobs = list_jobs(&config.state_root, None).unwrap();
        assert_eq!(jobs.len(), 1, "exactly one job record should exist");
        assert_eq!(
            jobs[0].hindsight,
            Some(false),
            "off must force enabled=false"
        );
        assert_eq!(
            jobs[0].auto_recall,
            Some(false),
            "off must force auto_recall=false even when the server enables it"
        );
        assert_eq!(
            jobs[0].auto_retain,
            Some(false),
            "off must force auto_retain=false even when the server enables it"
        );

        // The worktree/branch live in the project's private repo now.
        let git_repo = crate::core::repos::project_git_repo(&config, "test-repo");
        let _ = remove_worktree(&git_repo, &jobs[0].worktree_path);
        let _ = delete_branch(&git_repo, &jobs[0].branch);
        let _ = JobMetadata::delete(&config.state_root, &jobs[0].job_id);
    }

    #[test]
    fn test_start_hindsight_on_uses_server_recall_retain_defaults() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        // The server enables recall by default but not retain; `on` picks up
        // exactly those defaults.
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight: Some(HindsightFlag::On),
            ..Default::default()
        };

        let output = run(&config, &args).expect("start should succeed");
        assert!(
            output
                .stdout_lines
                .contains(&"Memory: recall on, retain off, bank none".to_string()),
            "the Memory line must reflect the server defaults, got: {:?}",
            output.stdout_lines
        );

        let jobs = list_jobs(&config.state_root, None).unwrap();
        assert_eq!(jobs[0].hindsight, Some(true));
        assert_eq!(jobs[0].auto_recall, Some(true));
        assert_eq!(jobs[0].auto_retain, Some(false));

        // The worktree/branch live in the project's private repo now.
        let git_repo = crate::core::repos::project_git_repo(&config, "test-repo");
        let _ = remove_worktree(&git_repo, &jobs[0].worktree_path);
        let _ = delete_branch(&git_repo, &jobs[0].branch);
        let _ = JobMetadata::delete(&config.state_root, &jobs[0].job_id);
    }

    #[test]
    fn test_cleanup_failed_start_worktree_removes_worktree_and_branch() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Simulate a worktree that `start` created but whose job row was
        // never saved (the leak scenario).
        let worktree_path = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("leakjob1");
        create_worktree(&project_dir, &worktree_path, "job/leakjob1", "HEAD").unwrap();
        assert!(
            worktree_path.is_dir(),
            "fixture worktree must exist before cleanup"
        );

        cleanup_failed_start_worktree(&project_dir, &worktree_path, "job/leakjob1");

        assert!(
            !worktree_path.exists(),
            "worktree directory of a failed start must be removed"
        );
        assert_no_agent_run_branches(&project_dir);

        // Idempotent: a second call on the already-gone worktree must not panic.
        cleanup_failed_start_worktree(&project_dir, &worktree_path, "job/leakjob1");
    }

    #[test]
    fn test_cleanup_failed_start_worktree_frees_branch_with_stale_registration() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // The worktree directory was deleted out-of-band between `start`
        // failing and the cleanup running: git keeps the stale registration,
        // and the helper must still free the branch.
        let worktree_path = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("leakjob2");
        create_worktree(&project_dir, &worktree_path, "job/leakjob2", "HEAD").unwrap();
        std::fs::remove_dir_all(&worktree_path).unwrap();
        let listing = Command::new("git")
            .args(["-C", &project_dir.to_string_lossy(), "worktree", "list"])
            .output()
            .unwrap();
        assert!(
            String::from_utf8_lossy(&listing.stdout).contains("job/leakjob2"),
            "fixture must leave a stale worktree registration"
        );

        cleanup_failed_start_worktree(&project_dir, &worktree_path, "job/leakjob2");

        assert!(
            !worktree_path.exists(),
            "worktree directory must be gone after cleanup"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_insert_new_failure_cleans_up_worktree_and_branch() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Non-executable fake antigravity: a launch that gets this far would time out
        // confirming a PID (used for the end-to-end half of this test).
        let antigravity = temp_dir.path().join("fake-antigravity");
        std::fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&antigravity, std::fs::Permissions::from_mode(0o644)).unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        // Force `insert_new` to fail: pre-seed the exact row it would
        // insert, so the plain INSERT hard-fails on the id (the id generated
        // inside `run` is unpredictable, so the failure is triggered
        // directly against `insert_new`, the same call `claim_start` makes).
        crate::core::job::ensure_state_store(&config.state_root).unwrap();
        {
            let conn = crate::core::job::open_state_db(&config.state_root).unwrap();
            conn.execute_batch(
                "INSERT INTO jobs (
                    job_id, project, prompt, resolved_prompt, model, effort, sandbox, mode,
                    add_dirs, print_timeout, created_at, worktree_path, branch, base_ref,
                    conversation_id, retry_count, pid, exit_code, status, hindsight,
                    auto_recall, auto_retain, retry_prompt, read_only, external_worktree,
                    pid_start_time
                ) VALUES (
                    'clashjob1', 'test-repo', 'p', 'p', NULL, NULL, 0, 'accept-edits',
                    '[]', NULL, 0, '/tmp/clash', 'job/clashjob1', 'main',
                    NULL, 0, NULL, NULL, NULL, NULL, NULL, NULL, NULL, 0, 0, NULL
                )",
            )
            .unwrap();
            drop(conn);
        }

        let meta = JobMetadata {
            job_id: "clashjob1".to_string(),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            resolved_prompt: "do something".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: workspace_root
                .join(".agent-jobs")
                .join("test-repo")
                .join("clashjob1"),
            branch: "job/clashjob1".to_string(),
            base_ref: "HEAD".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
            hindsight: Some(false),
            auto_recall: Some(false),
            auto_retain: Some(false),
            hindsight_bank: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            proxy: None,
            max_runtime: None,
            finished_at: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };

        // The claim INSERT must fail with an id-collision error rather than
        // overwriting the existing row: this is the write `claim_start`
        // performs for every start.
        let err = meta.insert_new(&config.state_root, None).unwrap_err();
        let err_chain = format!("{:?}", err);
        assert!(
            err_chain.contains("job id 'clashjob1' already exists"),
            "the insert must fail with an id-collision error: {}",
            err_chain
        );

        // End-to-end: hold a write lock on the state database so `run` fails
        // at the claim (the job row write, BEFORE the worktree is created).
        // No row, worktree or branch may be left behind. `open_state_db`
        // sets a 5s busy timeout, so this blocks ~5s.
        let locker = crate::core::job::open_state_db(&config.state_root).unwrap();
        locker.execute_batch("BEGIN IMMEDIATE;").unwrap();

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            ..Default::default()
        };
        let err2 = run(&config, &args).unwrap_err();
        let err_chain = format!("{:?}", err2);
        assert!(
            err_chain.contains("database is locked")
                && err_chain.contains("Failed to insert job metadata"),
            "start must fail at the job-row write, got: {}",
            err_chain
        );

        // Worktree and branch must be gone exactly like the other failed-
        // start cleanup tests assert.
        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
        drop(locker);
    }

    #[test]
    fn test_start_launch_failure_cleans_up_worktree_and_branch() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Non-executable fake antigravity: the launcher refuses the binary up front
        // (every job now goes through the `sandbox-exec` wrapper, which always
        // spawns, so an unrunnable antigravity would otherwise confirm the wrapper's
        // PID and be reported as a started job). The launch still bails after
        // the worktree and the job row have been created -- the leak scenario
        // this test guards against.
        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o644)).unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        assert!(err.to_string().contains("not executable"), "got: {}", err);

        // The worktree and the job/* branch must be torn down on the
        // error path, exactly like the --from-patch failure tests assert.
        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_oversized_prompt_failure_removes_new_job_row() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Executable fake antigravity: nothing spawns, so the oversized-prompt check
        // in `launch_background_job_with_timeout` is what must refuse the job
        // -- AFTER `insert_new` has written the row.
        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "x".repeat(crate::core::runner::PROMPT_ARGV_MAX_BYTES + 1),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        assert!(
            err.to_string()
                .contains("longer than the 100000 byte limit"),
            "the oversized-prompt check must be the reason the launch failed: {}",
            err
        );

        // The row inserted by `insert_new` right before the launch must be
        // gone again: no job record at all (not even a stale self-terminated
        // one carrying the huge prompt).
        assert!(
            list_jobs(&config.state_root, None).unwrap().is_empty(),
            "no job record may remain after a launch failure"
        );

        // And the worktree directory plus the job/* branch must be gone,
        // exactly like the other failed-start cleanup tests assert.
        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_oversized_prompt_after_recall_refused_before_row_insert() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Executable fake antigravity: if the launch is ever reached it exits 0, so
        // the refusal must come from the post-recall size check BEFORE the
        // job row is inserted.
        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        // Mock hindsight: answers with ONE recalled memory that, prepended to a
        // user prompt just under the limit, pushes the FINAL prompt (recalled
        // context + raw prompt) over the argv limit. The project name resolves
        // the bank here ('test-repo'), matching the recalled banner.
        let recall_body = format!(r#"{{"results":[{{"text":"{}"}}]}}"#, "z".repeat(2_000));
        let (_mock, url) = crate::core::hindsight_mock::HindsightMock::start();
        _mock.add_rule(
            "POST",
            "/v1/default/banks/test-repo/memories/recall",
            crate::core::hindsight_mock::MockResponse::with(200, &recall_body),
        );

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_url: Some(url),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "y".repeat(99_000),
            hindsight: Some(HindsightFlag::On),
            hindsight_bank: Some("test-repo".to_string()),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        assert!(
            err.to_string()
                .contains("longer than the 100000 byte limit"),
            "the FINAL prompt (with recalled context) must be size-checked: {}",
            err
        );
        // The refusal must happen BEFORE the row insert: no job record at
        // all, and no leaked worktree or branch.
        assert!(
            list_jobs(&config.state_root, None).unwrap().is_empty(),
            "no job record may remain after a post-recall oversize refusal"
        );
        let jobs_project_dir = config.workspace_root.join(".agent-jobs").join("test-repo");
        assert!(
            !jobs_project_dir.exists()
                || std::fs::read_dir(&jobs_project_dir).unwrap().count() == 0,
            "worktree directory should be cleaned up"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_hindsight_query_used_for_recall_not_prompt() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        // Mock hindsight: answers the recall with one memory; we later read
        // the query off the recorded request.
        let (_mock, url) = crate::core::hindsight_mock::HindsightMock::start();
        _mock.add_rule(
            "POST",
            "/v1/default/banks/bank-q/memories/recall",
            crate::core::hindsight_mock::MockResponse::with(
                200,
                r#"{"results":[{"text":"recalled fact"}]}"#,
            ),
        );

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_url: Some(url),
            hindsight_auto_recall: true,
            ..Default::default()
        };

        let prompt = "a long prompt that must not be the recall query";
        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: prompt.to_string(),
            hindsight: Some(HindsightFlag::On),
            hindsight_bank: Some("bank-q".to_string()),
            hindsight_query: Some("  short query  ".to_string()),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            ..Default::default()
        };

        run(&config, &args).expect("start should succeed");

        // The mock records the recall request; poll for it and read the query.
        let mut query = String::new();
        for _ in 0..200 {
            let reqs = _mock.recorded();
            if let Some(r) = reqs
                .iter()
                .rev()
                .find(|r| r.path.ends_with("/memories/recall"))
            {
                if let Ok(v) = serde_json::from_str::<serde_json::Value>(&r.body) {
                    if let Some(q) = v["query"].as_str() {
                        if q.contains("short query") {
                            query = q.to_string();
                            break;
                        }
                    }
                }
            }
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
        assert!(
            query.ends_with("short query"),
            "the trimmed explicit query (not the prompt) must be the recall query, got: {query:?}"
        );
        assert!(
            !query.contains("long prompt"),
            "the prompt must not appear in the recall query: {query:?}"
        );

        let jobs = list_jobs(&config.state_root, None).unwrap();
        assert_eq!(jobs.len(), 1);
        assert_eq!(
            jobs[0].prompt, prompt,
            "the stored prompt must be unchanged"
        );
        assert_eq!(
            jobs[0].hindsight_query,
            Some("short query".to_string()),
            "the trimmed query must be persisted on the job"
        );
        assert!(
            jobs[0].resolved_prompt.starts_with("<recalled-context>"),
            "recalled context must still be prepended: {:?}",
            jobs[0].resolved_prompt
        );
        assert!(
            jobs[0].resolved_prompt.contains(prompt),
            "the prompt text must still be part of the final prompt"
        );

        // The worktree/branch live in the project's private repo now.
        let git_repo = crate::core::repos::project_git_repo(&config, "test-repo");
        let _ = remove_worktree(&git_repo, &jobs[0].worktree_path);
        let _ = delete_branch(&git_repo, &jobs[0].branch);
        let _ = JobMetadata::delete(&config.state_root, &jobs[0].job_id);
    }

    #[test]
    fn test_start_hindsight_query_validation_refused_before_any_state() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };

        // 1. Whitespace-only query: typed empty error.
        let args_empty = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight_query: Some("   ".to_string()),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            ..Default::default()
        };
        let err1 = run(&config, &args_empty).unwrap_err();
        assert_eq!(
            err1.to_string(),
            "--hindsight-query cannot be empty after trimming"
        );

        // 2. Over-long query: typed too-long error stating the limit.
        let args_long = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight_query: Some("x".repeat(2001)),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            ..Default::default()
        };
        let err2 = run(&config, &args_long).unwrap_err();
        assert_eq!(
            err2.to_string(),
            "--hindsight-query is 2001 characters, longer than the 2000 character limit"
        );

        // 3. `--hindsight off` + query: typed conflict error.
        let args_off = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight: Some(HindsightFlag::Off),
            hindsight_query: Some("q".to_string()),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            ..Default::default()
        };
        let err3 = run(&config, &args_off).unwrap_err();
        assert_eq!(
            err3.to_string(),
            "--hindsight-query cannot be used with --hindsight off (recall is disabled for this job)"
        );

        // The refusals must happen before any worktree or job row exists.
        assert!(list_jobs(&config.state_root, None).unwrap().is_empty());
        let jobs_root = config.workspace_root.join(".agent-jobs");
        assert!(
            !jobs_root.exists(),
            "no jobs directory may be created for an invalid explicit query"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_hindsight_query_accepted_but_unused_when_recall_disabled() {
        use std::fs;
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let antigravity = temp_dir.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        // Hindsight is disabled server-wide and the job does not enable it:
        // the flag is accepted and persisted, but never used for a recall.
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            hindsight_enabled: false,
            hindsight_auto_recall: true,
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight_query: Some("q".to_string()),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            ..Default::default()
        };

        let output = run(&config, &args).expect("start should succeed");
        assert!(
            output.stdout_lines.contains(&"Memory: off".to_string()),
            "got: {:?}",
            output.stdout_lines
        );

        let jobs = list_jobs(&config.state_root, None).unwrap();
        assert_eq!(jobs[0].hindsight, Some(false));
        assert_eq!(
            jobs[0].hindsight_query,
            Some("q".to_string()),
            "the query is accepted and stored even when recall is off"
        );
        // No recall ran at all, so no recall-query capture file may exist.
        assert!(!config.state_root.join("recall-query.txt").exists());

        // The worktree/branch live in the project's private repo now.
        let git_repo = crate::core::repos::project_git_repo(&config, "test-repo");
        let _ = remove_worktree(&git_repo, &jobs[0].worktree_path);
        let _ = delete_branch(&git_repo, &jobs[0].branch);
        let _ = JobMetadata::delete(&config.state_root, &jobs[0].job_id);
    }

    #[test]
    fn test_resolve_external_base_ref_resolves_to_concrete_sha() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let project_dir = temp_dir.path().join("test-repo");
        init_fixture_repo(&project_dir);

        let wt = temp_dir.path().join("external_wt");
        create_worktree(&project_dir, &wt, "external/branch", "HEAD").unwrap();

        let head_sha = Command::new("git")
            .args(["-C", &wt.to_string_lossy(), "rev-parse", "HEAD"])
            .output()
            .unwrap()
            .stdout;
        let head_sha = String::from_utf8_lossy(&head_sha).trim().to_string();

        let resolved = resolve_external_base_ref(&wt);
        assert_eq!(resolved, head_sha);
        assert_ne!(resolved, "HEAD");
        assert_eq!(resolved.len(), 40);
        assert!(
            resolved.chars().all(|c| c.is_ascii_hexdigit()),
            "expected a commit SHA, got: {}",
            resolved
        );

        // A path that is not a git checkout falls back to "HEAD"
        // (the previous behavior), rather than fabricating a SHA.
        assert_eq!(
            resolve_external_base_ref(&temp_dir.path().join("not-a-repo")),
            "HEAD"
        );
    }

    #[test]
    fn test_start_rejects_invalid_explicit_hindsight_bank() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };

        let args = StartArgs {
            idempotency_key: None,
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            hindsight: Some(HindsightFlag::On),
            hindsight_bank: Some("bad/name".to_string()),
            ..Default::default()
        };

        let err = run(&config, &args).unwrap_err();
        let typed = err
            .downcast_ref::<crate::core::error::AgentRunError>()
            .expect("invalid hindsight bank must be typed AgentRunError");
        assert_eq!(typed.kind, crate::core::error::ErrorKind::Invalid);
        assert_eq!(typed.code, "invalid_hindsight_bank");
        let msg = err.to_string();
        assert!(
            msg.contains("Invalid hindsight bank"),
            "error should describe invalid bank: {msg}"
        );
        assert!(
            msg.contains("bad/name"),
            "error should quote the offending value: {msg}"
        );

        // Bank resolution happens before any state is created, so nothing may
        // have leaked: no job row, no worktree registration, no branch.
        assert!(
            list_jobs(&config.state_root, None).unwrap().is_empty(),
            "no job record should be created for a rejected bank"
        );
        assert_no_agent_run_branches(&project_dir);
    }

    #[test]
    fn test_start_from_worktree_unknown_job_id_is_404() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.join(".agent-repos"),
            workspace_root,
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };
        let args = StartArgs {
            project: "test-repo".to_string(),
            prompt: "continue work".to_string(),
            from_worktree: Some(std::path::PathBuf::from("deadbeef")),
            ..Default::default()
        };
        let err = run(&config, &args).unwrap_err();
        let typed = err
            .downcast_ref::<crate::core::error::AgentRunError>()
            .expect("unknown job ID must be typed AgentRunError");
        assert_eq!(typed.kind, crate::core::error::ErrorKind::NotFound);
        assert_eq!(typed.code, "worktree_not_found");
    }

    #[test]
    fn test_start_invalid_max_runtime_is_400() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.join(".agent-repos"),
            workspace_root,
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };
        for bad in ["not-a-duration", "0s"] {
            let args = StartArgs {
                project: "test-repo".to_string(),
                prompt: "do something".to_string(),
                max_runtime: Some(bad.to_string()),
                ..Default::default()
            };
            let err = run(&config, &args).unwrap_err();
            let typed = err
                .downcast_ref::<crate::core::error::AgentRunError>()
                .expect("invalid max_runtime must be typed AgentRunError");
            assert_eq!(typed.kind, crate::core::error::ErrorKind::Invalid);
            assert_eq!(typed.code, "invalid_max_runtime");
        }
    }

    #[test]
    fn test_start_conflicting_from_worktree_and_git_ref_is_400() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let config = Config {
            repos_root: workspace_root.join(".agent-repos"),
            workspace_root,
            state_root: temp_dir.path().join("state"),
            ..Default::default()
        };
        let args = StartArgs {
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            from_worktree: Some(std::path::PathBuf::from("abc123")),
            git_ref: Some("main".to_string()),
            ..Default::default()
        };
        let err = run(&config, &args).unwrap_err();
        let typed = err
            .downcast_ref::<crate::core::error::AgentRunError>()
            .expect("conflicting options must be typed AgentRunError");
        assert_eq!(typed.kind, crate::core::error::ErrorKind::Invalid);
        assert_eq!(typed.code, "conflicting_options");
    }

    #[test]
    fn test_start_from_worktree_job_id_and_path_carry_over_changes() {
        use tempfile::tempdir;

        // The fork read path runs git in the source job's worktree (a place
        // a run can write) with the source job's policy: point the launcher
        // at the built agent binary. The test body touches the
        // process-global KUBEADP_SANDBOX_LAUNCHER variable, so hold the
        // guard for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let repos_root = workspace_root.join(".agent-repos");
        let state_root = temp_dir.path().join("state");
        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mut perms = std::fs::metadata(&fake_bin).unwrap().permissions();
            perms.set_mode(0o755);
            std::fs::set_permissions(&fake_bin, perms).unwrap();
        }

        let config = Config {
            repos_root: repos_root.clone(),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            ..Default::default()
        };

        // Start a source job (creates worktree under private bare repo).
        let private_repo =
            crate::core::repos::ensure_private_repo(&config, "test-repo", &project_dir, "HEAD")
                .unwrap();
        let src_wt = workspace_root
            .join(&config.jobs_dir_name)
            .join("test-repo")
            .join("src12345");
        let src_base = create_worktree(&private_repo, &src_wt, "job/src12345", "HEAD").unwrap();
        std::fs::write(src_wt.join("dirty.txt"), "carried over\n").unwrap();

        let src_meta = JobMetadata {
            job_id: "src12345".to_string(),
            project: "test-repo".to_string(),
            prompt: "source".to_string(),
            resolved_prompt: "source".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: src_wt.clone(),
            branch: "job/src12345".to_string(),
            base_ref: src_base,
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: Some(false),
            auto_recall: Some(false),
            auto_retain: Some(false),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: Some(Utc::now()),
            hindsight_query: None,
            sandbox_info: None,
            engine: Some("antigravity".to_string()),
            finished_at: Some(Utc::now()),
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        src_meta.insert_new(&state_root, None).unwrap();
        // The fork read path refuses when the source job's sandbox policy
        // file is gone: give the fixture the policy a real finished job
        // would still have.
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &state_root,
            "src12345",
            &src_wt,
            Some(&private_repo),
        );

        // 1. Start by job ID.
        let by_id = run(
            &config,
            &StartArgs {
                project: "test-repo".to_string(),
                prompt: "follow-up by id".to_string(),
                from_worktree: Some(std::path::PathBuf::from("src12345")),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .unwrap();
        let wt_id = std::path::PathBuf::from(by_id.data["worktree_path"].as_str().unwrap());
        assert_ne!(wt_id, src_wt);
        assert_eq!(
            std::fs::read_to_string(wt_id.join("dirty.txt")).unwrap(),
            "carried over\n"
        );

        // 2. Start by full worktree path (pointing at private-repo job worktree).
        let by_path = run(
            &config,
            &StartArgs {
                project: "test-repo".to_string(),
                prompt: "follow-up by path".to_string(),
                from_worktree: Some(src_wt.clone()),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .unwrap();
        let wt_path = std::path::PathBuf::from(by_path.data["worktree_path"].as_str().unwrap());
        assert_ne!(wt_path, src_wt);
        assert_eq!(
            std::fs::read_to_string(wt_path.join("dirty.txt")).unwrap(),
            "carried over\n"
        );
    }

    /// Seeds a job row (optionally with an idempotency key) that looks like a
    /// start which claimed its row but never ran: no pid, no exit code, stored
    /// status `running`, and an age (`start_min_ago`, minutes) that decides
    /// whether `compute_status` still treats it as a fresh in-progress row or
    /// has ended it as a failed phantom.
    fn seed_claimed_row(
        state_root: &std::path::Path,
        job_id: &str,
        project: &str,
        key: Option<&str>,
        worktree_path: &std::path::Path,
        branch: &str,
        start_min_ago: i64,
    ) {
        let started = Utc::now() - chrono::Duration::minutes(start_min_ago);
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: project.to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: started,
            worktree_path: worktree_path.to_path_buf(),
            branch: branch.to_string(),
            base_ref: "HEAD".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: Some(false),
            auto_recall: Some(false),
            auto_retain: Some(false),
            hindsight_bank: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            proxy: None,
            max_runtime: None,
            started_at: Some(started),
            hindsight_query: None,
            sandbox_info: None,
            engine: Some("antigravity".to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        if let Some(key) = key {
            meta.insert_new(state_root, Some(key)).unwrap();
        } else {
            meta.insert_new(state_root, None).unwrap();
        }
    }

    /// A record left behind by a start that died before it had a process: it is
    /// reported as ended, `kill` says so, and `clean` removes it without force.
    #[test]
    fn test_record_without_a_process_can_be_cleaned() {
        let temp_dir = tempfile::tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        init_fixture_repo(&workspace_root.join("test-repo"));
        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();
        let worktree = workspace_root.join(".agent-jobs/test-repo/dead1234");
        seed_claimed_row(
            &state_root,
            "dead1234",
            "test-repo",
            None,
            &worktree,
            "job/dead1234",
            10,
        );

        let meta = JobMetadata::load(&state_root, "dead1234").unwrap();
        let status = compute_status(&meta, &state_root);
        assert!(status.is_terminal(), "got {status}");

        let killed = crate::core::commands::kill::run_exact(&config, "dead1234").unwrap();
        assert_eq!(killed.data["terminated"], false);

        crate::core::commands::clean::run(
            &config,
            &crate::core::args::CleanArgs {
                job_id: "dead1234".to_string(),
                force: false,
                purge_log: false,
            },
        )
        .expect("a record without a process must be removable without force");
        assert!(JobMetadata::load(&state_root, "dead1234").is_err());
    }

    /// A keyed start whose row was just claimed (fresh, < 2 min old, no pid)
    /// is "still working": a second request with the same key is answered
    /// `409 start_in_progress` at once (it creates no second row or worktree),
    /// and once the first start has recorded its pid the same key is answered
    /// idempotently with the existing job id.
    #[test]
    fn test_start_keyed_second_request_while_first_in_progress_is_conflict() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        // A freshly claimed row: the first start is still preparing.
        let wt = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("first1234");
        seed_claimed_row(
            &state_root,
            "first1234",
            "test-repo",
            Some("key-abc"),
            &wt,
            "job/first1234",
            0,
        );

        let args = StartArgs {
            idempotency_key: Some("key-abc".to_string()),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            engine: Some("antigravity".to_string()),
            ..Default::default()
        };

        // While the first start is still preparing: 409, not idempotent.
        let err = run(&config, &args)
            .expect_err("a retry of an in-progress keyed start must be a conflict");
        let code = err
            .chain()
            .find_map(|e| e.downcast_ref::<crate::core::error::AgentRunError>())
            .map(|e| (e.kind, e.code))
            .expect("the error must be a typed AgentRunError");
        assert_eq!(
            code,
            (crate::core::error::ErrorKind::Conflict, "start_in_progress"),
            "the conflict must carry the start_in_progress code: {err:?}"
        );

        // No second row: exactly one job exists (the first's) and it still
        // holds the key. No second worktree was created.
        let jobs = list_jobs(&state_root, None).unwrap();
        assert_eq!(jobs.len(), 1, "exactly one job row, got {:?}", jobs.len());
        let keys: Vec<String> = {
            let conn = crate::core::job::open_state_db(&state_root).unwrap();
            let mut stmt = conn
                .prepare("SELECT idempotency_key FROM jobs WHERE idempotency_key IS NOT NULL")
                .unwrap();
            stmt.query_map([], |row| row.get::<_, String>(0))
                .unwrap()
                .collect::<Result<_, _>>()
                .unwrap()
        };
        assert_eq!(keys, vec!["key-abc".to_string()]);

        // Once the first start has recorded its pid the key is idempotent.
        let mut first = JobMetadata::load(&state_root, "first1234").unwrap();
        first.pid = Some(std::process::id());
        first.save(&state_root).unwrap();
        let out = run(&config, &args).expect("a retry of a started keyed start must not fail");
        assert_eq!(out.data["job_id"].as_str().unwrap(), "first1234");
        assert!(
            out.stdout_lines
                .join("\n")
                .contains("already started (idempotent)"),
            "expected an idempotent message, got {:?}",
            out.stdout_lines
        );
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
    }

    /// A keyed start whose job already ran (the row holds a pid) is answered
    /// idempotent BEFORE any slow work: with Hindsight recall enabled for the
    /// job, the repeated request must not call the memory server at all.
    #[test]
    fn test_start_keyed_idempotent_repeat_answers_before_recall() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let (mock, url) = crate::core::hindsight_mock::HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/keyed-bank/memories/recall",
            crate::core::hindsight_mock::MockResponse::with(
                200,
                r#"{"results":[{"text":"recalled fact"}]}"#,
            ),
        );
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            hindsight_url: Some(url),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        // A started row: claimed and launched (a pid was recorded).
        let wt = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("first1234");
        seed_claimed_row(
            &state_root,
            "first1234",
            "test-repo",
            Some("key-abc"),
            &wt,
            "job/first1234",
            0,
        );
        let mut first = JobMetadata::load(&state_root, "first1234").unwrap();
        first.pid = Some(std::process::id());
        first.save(&state_root).unwrap();

        let args = StartArgs {
            idempotency_key: Some("key-abc".to_string()),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            engine: Some("antigravity".to_string()),
            hindsight: Some(HindsightFlag::On),
            hindsight_bank: Some("keyed-bank".to_string()),
            ..Default::default()
        };

        // The repeated request is answered at once with the existing job id.
        let out = run(&config, &args).expect("an idempotent repeat must not fail");
        assert_eq!(
            out.data["job_id"].as_str().unwrap(),
            "first1234",
            "the idempotent answer must carry the existing job id"
        );

        // No memory recall happened: the answer was returned before the
        // recall step.
        let recalls = mock
            .recorded()
            .iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .count();
        assert_eq!(
            recalls, 0,
            "an idempotent repeat must not call the memory server"
        );
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
    }

    /// A keyed start whose first request is still in its recall (a fresh row,
    /// no pid) is answered `409 start_in_progress` BEFORE any slow work: the
    /// repeated request must not call the memory server at all.
    #[test]
    fn test_start_keyed_in_progress_repeat_conflicts_before_recall() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let (mock, url) = crate::core::hindsight_mock::HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/keyed-bank/memories/recall",
            crate::core::hindsight_mock::MockResponse::with(
                200,
                r#"{"results":[{"text":"recalled fact"}]}"#,
            ),
        );
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            hindsight_url: Some(url),
            hindsight_enabled: true,
            hindsight_auto_recall: true,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        // A freshly claimed row: the first start is still preparing.
        let wt = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("first1234");
        seed_claimed_row(
            &state_root,
            "first1234",
            "test-repo",
            Some("key-abc"),
            &wt,
            "job/first1234",
            0,
        );

        let args = StartArgs {
            idempotency_key: Some("key-abc".to_string()),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            engine: Some("antigravity".to_string()),
            hindsight: Some(HindsightFlag::On),
            hindsight_bank: Some("keyed-bank".to_string()),
            ..Default::default()
        };

        // The repeated request is answered at once with the conflict.
        let err = run(&config, &args)
            .expect_err("a retry of an in-progress keyed start must be a conflict");
        let code = err
            .chain()
            .find_map(|e| e.downcast_ref::<crate::core::error::AgentRunError>())
            .map(|e| (e.kind, e.code))
            .expect("the error must be a typed AgentRunError");
        assert_eq!(
            code,
            (crate::core::error::ErrorKind::Conflict, "start_in_progress"),
            "the conflict must carry the start_in_progress code: {err:?}"
        );

        // No memory recall happened: the conflict was returned before the
        // recall step.
        let recalls = mock
            .recorded()
            .iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .count();
        assert_eq!(
            recalls, 0,
            "a conflict repeat must not call the memory server"
        );
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
    }

    /// A keyed row a crashed/failed worker left behind (no pid, no exit code,
    /// and `compute_status` has ended it as failed) is a stale claim: a later
    /// retry with the same key takes it over -- the orphaned worktree is
    /// removed, the row is replaced, and the start proceeds.
    #[test]
    fn test_start_keyed_stale_claim_is_taken_over_so_retry_can_start() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        // A stale claimed row: claimed > 2 min ago, never ran (no pid/exit).
        // Its worktree directory exists (the crashed start created it).
        let old_wt = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("stale9999");
        let private_repo =
            crate::core::repos::ensure_private_repo(&config, "test-repo", &project_dir, "HEAD")
                .unwrap();
        create_worktree(&private_repo, &old_wt, "job/stale9999", "HEAD").unwrap();
        seed_claimed_row(
            &state_root,
            "stale9999",
            "test-repo",
            Some("key-old"),
            &old_wt,
            "job/stale9999",
            10,
        );

        let out = run(
            &config,
            &StartArgs {
                idempotency_key: Some("key-old".to_string()),
                project: "test-repo".to_string(),
                prompt: "retry after crash".to_string(),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .expect("a retry after a crashed start must be able to claim the key");
        let new_id = out.data["job_id"].as_str().unwrap().to_string();
        assert_ne!(new_id, "stale9999", "the stale row must be replaced");

        // The orphaned worktree of the crashed start is gone and the stale row
        // is deleted; only the new job remains, holding the key.
        assert!(!old_wt.exists(), "stale worktree must be removed");
        let jobs = list_jobs(&state_root, None).unwrap();
        assert_eq!(jobs.len(), 1, "exactly one job row remains");
        assert_eq!(jobs[0].job_id, new_id);
    }

    /// Two concurrent starts with the SAME idempotency key (the operator
    /// retrying after a client timeout while the first clone is still slow)
    /// produce exactly one job: the winner claims the key and starts, the
    /// loser sees the winner's in-flight claim and gets `409
    /// start_in_progress` (or, if the winner already recorded its pid, the
    /// same job id idempotently). A request after the launch always gets the
    /// same job id.
    #[test]
    fn test_start_concurrent_same_key_slow_clone_one_job() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // A slow engine: it stays alive for a while, so the first start is
        // still in flight (row claimed, active-start mark set) when the second
        // start's claim runs.
        let fake_bin = temp_dir.path().join("slow-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nsleep 0.6\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        type StartResult = std::result::Result<CommandOutput, anyhow::Error>;
        let barrier = std::sync::Arc::new(std::sync::Barrier::new(2));
        let mk = |cfg: Config, b: std::sync::Arc<std::sync::Barrier>| {
            let args = StartArgs {
                idempotency_key: Some("key-race".to_string()),
                project: "test-repo".to_string(),
                prompt: "raced".to_string(),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            };
            move || -> StartResult {
                b.wait();
                run(&cfg, &args)
            }
        };
        let h1 = std::thread::spawn(mk(config.clone(), std::sync::Arc::clone(&barrier)));
        let h2 = std::thread::spawn(mk(config.clone(), barrier));
        let r1 = h1.join().unwrap();
        let r2 = h2.join().unwrap();

        // Exactly one of the two concurrent requests starts a job; the other
        // gets the `start_in_progress` 409 (the winner's claim was still in
        // flight) or, if the winner already recorded its pid, resolves to the
        // same job id idempotently.
        let winner_id = match (r1, r2) {
            (Ok(w), Ok(l)) => {
                // Both resolved idempotently (the slower one saw the winner's
                // pid): they must be the same job.
                assert_eq!(
                    w.data["job_id"].as_str(),
                    l.data["job_id"].as_str(),
                    "both idempotent answers must name the same job"
                );
                w.data["job_id"].as_str().unwrap().to_string()
            }
            (Ok(w), Err(e)) | (Err(e), Ok(w)) => {
                assert!(
                    e.chain()
                        .find_map(|err| err.downcast_ref::<crate::core::error::AgentRunError>())
                        .is_some_and(|t| {
                            t.kind == crate::core::error::ErrorKind::Conflict
                                && t.code == "start_in_progress"
                        }),
                    "the losing concurrent request must get a start_in_progress conflict, got: {e:?}"
                );
                w.data["job_id"].as_str().unwrap().to_string()
            }
            (Err(e1), Err(e2)) => {
                panic!("one of the two concurrent starts must succeed: {e1:?}, {e2:?}")
            }
        };

        let jobs = list_jobs(&state_root, None).unwrap();
        assert_eq!(jobs.len(), 1, "exactly one job row, got {:?}", jobs.len());

        // Exactly one worktree directory was created.
        let wt_root = workspace_root.join(".agent-jobs").join("test-repo");
        let dirs: Vec<_> = std::fs::read_dir(&wt_root)
            .unwrap()
            .filter_map(|e| e.ok())
            .filter(|e| e.path().is_dir())
            .collect();
        assert_eq!(
            dirs.len(),
            1,
            "exactly one worktree directory, got {:?}",
            dirs.len()
        );

        // A request after the launch gets the same job id idempotently.
        let out = run(
            &config,
            &StartArgs {
                idempotency_key: Some("key-race".to_string()),
                project: "test-repo".to_string(),
                prompt: "raced".to_string(),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .expect("a request after the launch must resolve idempotently");
        assert_eq!(out.data["job_id"].as_str().unwrap(), winner_id);
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
        assert!(
            !crate::core::job::is_active_start(&winner_id),
            "a confirmed launch must clear the in-progress mark"
        );
    }

    /// A start that claimed its key but then failed (the launch could not
    /// confirm a pid) must release the key and leave no row, so a later retry
    /// with the same key can start a fresh job instead of failing forever on
    /// the unique-key violation.
    #[test]
    fn test_start_keyed_failed_launch_releases_key_and_row() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Non-executable fake engine: the launch fails (no pid ever confirmed).
        let antigravity = temp_dir.path().join("fake-antigravity");
        std::fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&antigravity, std::fs::Permissions::from_mode(0o644)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        let args = StartArgs {
            idempotency_key: Some("key-fail".to_string()),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            engine: Some("antigravity".to_string()),
            ..Default::default()
        };
        let err = run(&config, &args).expect_err("launch must fail");
        let msg = err.to_string();
        assert!(!msg.is_empty(), "failed start must surface an error");

        // The row and the key are both gone: no job row remains at all.
        let jobs = list_jobs(&state_root, None).unwrap();
        assert!(
            jobs.is_empty(),
            "a failed start must leave no row, got {:?} job(s)",
            jobs.len()
        );
        // The worktree it created is torn down too.
        let wt_root = workspace_root.join(".agent-jobs").join("test-repo");
        let dirs: Vec<_> = if wt_root.is_dir() {
            std::fs::read_dir(&wt_root)
                .unwrap()
                .filter_map(|e| e.ok())
                .filter(|e| e.path().is_dir())
                .collect()
        } else {
            vec![]
        };
        assert!(
            dirs.is_empty(),
            "worktree must be removed after a failed start"
        );

        // Make the engine executable now, then retry with the same key: the key
        // was released by the failed start, so the retry must start a fresh job.
        std::fs::set_permissions(&antigravity, std::fs::Permissions::from_mode(0o755)).unwrap();
        let out = run(&config, &args).expect("a retry after a released key must be able to start");
        assert!(out.data["job_id"].is_string());
        let jobs = list_jobs(&state_root, None).unwrap();
        assert_eq!(jobs.len(), 1);
        assert_eq!(
            jobs[0].job_id,
            out.data["job_id"].as_str().unwrap(),
            "the retry must start a fresh job"
        );
    }

    /// The worker is at its parallel limit because the keyed request's own job
    /// (started by the operator's first, timed-out attempt) is one of the
    /// running jobs: the retry must NOT be refused by the limit its own job
    /// occupies, but find its job through the key and answer idempotently.
    #[test]
    fn test_start_keyed_at_parallel_limit_finds_own_job_instead_of_limit() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        let fake_bin = temp_dir.path().join("fake-agent.sh");
        std::fs::write(&fake_bin, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&fake_bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: fake_bin,
            max_parallel: 1,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        // The operator's first (timed-out) attempt started a job that is now
        // running: the worker is at its limit because of this very job.
        let wt = workspace_root
            .join(".agent-jobs")
            .join("test-repo")
            .join("live12345");
        let seeded = JobMetadata {
            job_id: "live12345".to_string(),
            project: "test-repo".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: wt.clone(),
            branch: "job/live12345".to_string(),
            base_ref: "HEAD".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: Some(std::process::id()),
            pid_start_time: None,
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: Some(false),
            auto_recall: Some(false),
            auto_retain: Some(false),
            hindsight_bank: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            proxy: None,
            max_runtime: None,
            started_at: Some(Utc::now()),
            hindsight_query: None,
            sandbox_info: None,
            engine: Some("antigravity".to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        seeded.insert_new(&state_root, Some("key-cap")).unwrap();

        // A request WITHOUT the key is refused by the limit (the running job
        // is a different one from its point of view).
        let err = run(
            &config,
            &StartArgs {
                project: "test-repo".to_string(),
                prompt: "another job".to_string(),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .expect_err("an unkeyed start at the limit must be refused");
        assert!(
            err.chain()
                .find_map(|e| e.downcast_ref::<crate::core::error::AgentRunError>())
                .is_some_and(|e| e.code == "parallel_limit"),
            "the limit must be enforced for a different job: {err:?}"
        );

        // The retry of the timed-out request (same key) finds its own job
        // instead of hitting the limit.
        let out = run(
            &config,
            &StartArgs {
                idempotency_key: Some("key-cap".to_string()),
                project: "test-repo".to_string(),
                prompt: "p".to_string(),
                engine: Some("antigravity".to_string()),
                ..Default::default()
            },
        )
        .expect("a keyed retry at the limit must not be refused by its own job");
        assert_eq!(out.data["job_id"].as_str().unwrap(), "live12345");
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
    }

    /// A start fails (the launch cannot confirm a pid) while a second request
    /// with the same key is waiting (`409 start_in_progress`): the failed
    /// start rolls its row back and releases the key, so a later retry starts
    /// a fresh job instead of failing forever.
    #[test]
    fn test_start_keyed_first_fails_while_second_waits_then_retry_starts() {
        use std::os::unix::fs::PermissionsExt;
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let workspace_root = temp_dir.path().join("workspace");
        let project_dir = workspace_root.join("test-repo");
        init_fixture_repo(&project_dir);

        // Non-executable engine: both starts fail once they get to the launch.
        let antigravity = temp_dir.path().join("fake-antigravity");
        std::fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        std::fs::set_permissions(&antigravity, std::fs::Permissions::from_mode(0o644)).unwrap();

        let state_root = temp_dir.path().join("state");
        let config = Config {
            repos_root: workspace_root.clone().join(".agent-repos"),
            workspace_root: workspace_root.clone(),
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();

        let args = StartArgs {
            idempotency_key: Some("key-wait".to_string()),
            project: "test-repo".to_string(),
            prompt: "do something".to_string(),
            engine: Some("antigravity".to_string()),
            ..Default::default()
        };

        // The first start claims the key, then fails the launch; its guard
        // rolls the row back and releases the key. The second request waits
        // (bounded) for the first's row to appear, then sends the same key: it
        // either gets the `start_in_progress` conflict (the first is still in
        // flight) or, if the first has already rolled back, fails its own
        // launch. Neither leaves a row behind.
        let first_config = config.clone();
        let first_args = args.clone();
        let second_config = config.clone();
        let second_args = args.clone();
        let second_state = state_root.clone();
        let first = std::thread::spawn(move || run(&first_config, &first_args));
        let second = std::thread::spawn(move || {
            let deadline = std::time::Instant::now() + std::time::Duration::from_secs(2);
            while list_jobs(&second_state, None).unwrap().is_empty()
                && std::time::Instant::now() < deadline
            {
                std::thread::sleep(std::time::Duration::from_millis(10));
            }
            run(&second_config, &second_args)
        });
        let r1 = first.join().unwrap();
        let r2 = second.join().unwrap();

        assert!(
            r1.is_err(),
            "the first start must fail the launch with a non-executable engine"
        );
        match r2 {
            Err(e) => {
                let is_conflict = e
                    .chain()
                    .find_map(|err| err.downcast_ref::<crate::core::error::AgentRunError>())
                    .is_some_and(|t| {
                        t.kind == crate::core::error::ErrorKind::Conflict
                            && t.code == "start_in_progress"
                    });
                let is_launch_failure = format!("{e:?}").contains("not executable");
                assert!(
                    is_conflict || is_launch_failure,
                    "the waiting second request must get start_in_progress or fail its own launch, got: {e:?}"
                );
            }
            Ok(_) => panic!("the second start must not succeed while the engine cannot launch"),
        }

        // The failed start left no row and released the key.
        let jobs = list_jobs(&state_root, None).unwrap();
        assert!(
            jobs.is_empty(),
            "the failed start must leave no row, got {:?} job(s)",
            jobs.len()
        );

        // A later retry with the same key starts a fresh job (the engine is
        // made executable so it can launch).
        std::fs::set_permissions(&antigravity, std::fs::Permissions::from_mode(0o755)).unwrap();
        let out = run(&config, &args).expect("a retry after a released key must be able to start");
        assert!(out.data["job_id"].is_string());
        assert_eq!(list_jobs(&state_root, None).unwrap().len(), 1);
    }
}
