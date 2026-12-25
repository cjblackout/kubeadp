//! Compact emulation: summarise-then-restart (design E4, B3).
//!
//! A native compact (claude PTY's `/compact`) rewrites the harness's own
//! context window in place. Engines without a native compact get the
//! emulated path: the emulation layer summarises what the run has done so
//! far (from the run's own git worktree and checkpoint history), records
//! the summary in `run_meta` (migration 5) and writes a compact record file
//! in the job's data directory (outside the worktree, so it never shows up
//! in its git status or diff), and restarts the run through the wrapped
//! engine with a continuation prompt that carries the summary.
//!
//! The summary is derived entirely from the run's own repository: the commit
//! history on the run's branch since its base and the current uncommitted
//! worktree state, using the same hardened-git helpers as [`crate::core::git`].
//! No engine process is consulted -- the summarised context is the worktree.

use std::path::{Path, PathBuf};

use anyhow::{Context, Result};

use crate::core::reaper::output_tracked;
use crate::engine::run::{Run, RunKind};

/// The file `compact` writes recording the emulated compaction (summary +
/// the continuation prompt it produced).
pub const COMPACT_META_FILE: &str = ".engine-compact.json";

/// The continuation prompt marker: whatever the engine receives after a
/// compaction is framed as the compacted context, not a new task.
pub const COMPACT_PROMPT_PREFIX: &str =
    "[engine compacted context follows; continue the same task from this summary]";

/// The result of an emulated compaction.
#[derive(Debug, Clone, PartialEq, serde::Serialize)]
pub struct CompactSummary {
    /// The human/machine-readable summary of the run's work so far.
    pub summary: String,
    /// The continuation prompt to feed the wrapped engine on restart.
    pub next_prompt: String,
    /// The checkpoint sha the summary was taken at, when one exists.
    pub checkpoint: Option<String>,
}

/// The path of the compact record for `run`: in the job's data directory
/// (`<state_root>/job-data/<job_id>`) when the state root is resolvable, so
/// the record never shows up in the worktree's git status, diff, or the
/// carried changes of a fork; otherwise the legacy worktree location.
pub fn compact_meta_path(run: &Run) -> PathBuf {
    if run.kind == RunKind::Job {
        if let Some(state_root) = find_state_root(run) {
            return crate::core::job_data::job_data_dir(&state_root, &run.id)
                .join(COMPACT_META_FILE);
        }
    }
    run.workdir.join(COMPACT_META_FILE)
}

/// The git command for `workdir`: hardened and -- when `policy` names the
/// policy file of the run that owns the worktree -- wrapped in that run's
/// sandbox (see [`crate::core::git::worktree_git_command`]). Every call here
/// touches a run-writable worktree (`git status` runs the clean filter for
/// stat-changed files), so a filter the run planted in the worktree's gitdir
/// would otherwise execute with the worker's environment. `policy` is `None`
/// only for worktrees no run can write (the unit-test repositories).
fn git(workdir: &Path, policy: Option<&Path>) -> Result<std::process::Command> {
    crate::core::git::worktree_git_command(policy, workdir)
}

/// Reads up to `limit` recent commit subjects from the run's worktree
/// (`git log --oneline`), newest first. Returns an empty list when the
/// worktree has no commits yet.
pub fn recent_commits(workdir: &Path, policy: Option<&Path>, limit: usize) -> Result<Vec<String>> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(["log", "--oneline", "-n", &limit.to_string()]);
    let output = output_tracked(&mut cmd)
        .with_context(|| format!("git log failed in {}", workdir.display()))?;
    if !output.status.success() {
        // A worktree with no commits yet makes `git log` fail ("does not have
        // any commits yet"); that is an empty history for the summary, not an
        // error.
        if worktree_has_ref(workdir, policy) {
            return Err(anyhow::Error::msg(format!(
                "git log failed in {}: {}",
                workdir.display(),
                String::from_utf8_lossy(&output.stderr).trim()
            )));
        }
        return Ok(Vec::new());
    }
    Ok(String::from_utf8_lossy(&output.stdout)
        .lines()
        .map(|l| l.trim().to_string())
        .filter(|l| !l.is_empty())
        .collect())
}

fn worktree_has_ref(workdir: &Path, policy: Option<&Path>) -> bool {
    let Ok(mut cmd) = git(workdir, policy) else {
        return false;
    };
    cmd.args(["rev-parse", "--verify", "--quiet", "HEAD"]);
    let out = output_tracked(&mut cmd);
    out.map(|o| o.status.success()).unwrap_or(false)
}

/// The worktree's uncommitted state summary (`git status --porcelain` is
/// non-empty when there are changes), one short line per change. `git status`
/// executes the clean filter for stat-changed files, so `policy` follows the
/// run that owns the worktree.
pub fn worktree_changes(
    workdir: &Path,
    policy: Option<&Path>,
    limit: usize,
) -> Result<Vec<String>> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(["status", "--porcelain", "--untracked-files=normal"]);
    let output = output_tracked(&mut cmd)
        .with_context(|| format!("git status failed in {}", workdir.display()))?;
    if !output.status.success() {
        return Ok(Vec::new());
    }
    Ok(String::from_utf8_lossy(&output.stdout)
        .lines()
        .take(limit)
        .map(|l| l.trim().to_string())
        .filter(|l| !l.is_empty())
        .collect())
}

/// Builds the emulated compact summary for a worktree: the commit history on
/// its branch plus its current uncommitted state, one short line per entry.
/// Pure read; does not touch the run registry or state database. A directory
/// that is not a git worktree yields an empty list (its state line reads
/// "no git history"), so a plain copied fork worktree still produces a
/// usable summary.
pub fn build_summary(workdir: &Path, policy: Option<&Path>) -> Result<String> {
    let commits = recent_commits(workdir, policy, 30)?;
    let changes = worktree_changes(workdir, policy, 50)?;

    let mut lines: Vec<String> = Vec::new();
    if commits.is_empty() {
        lines.push("history: (no commits yet)".to_string());
    } else {
        lines.push(format!("history ({} commits):", commits.len()));
        for c in &commits {
            lines.push(format!("  {c}"));
        }
    }
    if changes.is_empty() {
        lines.push("worktree: clean".to_string());
    } else {
        lines.push(format!("worktree ({} changed entries):", changes.len()));
        for c in &changes {
            lines.push(format!("  {c}"));
        }
    }
    Ok(lines.join("\n"))
}

/// The compact summary of the worktree a fork job was copied from, used as the
/// first-prompt context of a fork's first retry (SPEC 3.6). Returns `None`
/// when the source worktree is gone or unreadable rather than failing: the
/// fork must still be retryable without the context.
pub fn source_fork_summary(workdir: &Path, policy: Option<&Path>) -> Option<String> {
    let summary = build_summary(workdir, policy).ok()?;
    if summary.trim().is_empty() {
        return None;
    }
    Some(summary)
}

/// Produces the emulated compact summary for `run` and writes the compact
/// record to `run_meta` table (and file next to worktree). `instructions` is
/// the compaction instruction text carried into the continuation prompt (so a
/// kubeadp-started compaction always reaches the agent's compaction
/// instructions). `cause` is one of `automatic`, `action`, or `retry`,
/// recorded so the run status can report why the last compaction happened.
/// Returns the summary.
pub fn summarise_and_write(
    run: &Run,
    policy: Option<&Path>,
    restarted_prompt: Option<&str>,
    instructions: Option<&str>,
    cause: &str,
) -> Result<CompactSummary> {
    let checkpoints = crate::engine::emulate::revert::checkpoint_sha(run, policy)?;
    let body = build_summary(&run.workdir, policy)?;
    let summary = match &checkpoints {
        Some(ck) => format!("checkpoint: {ck}\n{body}"),
        None => body,
    };

    let continuation = restarted_prompt.unwrap_or("continue").trim().to_string();
    let continuation = match instructions.map(str::trim).filter(|s| !s.is_empty()) {
        Some(i) => format!("{continuation}\n\ncompaction instructions: {i}"),
        None => continuation,
    };
    let next_prompt = format!("{COMPACT_PROMPT_PREFIX}\n\n{summary}\n\n{continuation}");

    // Record into run_meta table if state database is resolvable
    if let Some(state_root) = find_state_root(run) {
        if let Ok(db) = crate::state::StateDb::open(&state_root) {
            let _ = db
                .runs_meta()
                .record_compact(&run.id, run.kind, &summary, cause, None, None);
        }
    }

    let meta = serde_json::json!({
        "summarised_at": chrono::Utc::now().to_rfc3339(),
        "checkpoint": checkpoints,
        "summary": summary,
        "next_prompt": next_prompt,
    });
    let path = compact_meta_path(run);
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("failed to create {}", parent.display()))?;
    }
    std::fs::write(&path, serde_json::to_string_pretty(&meta)?)
        .with_context(|| format!("failed to write compact record {}", path.display()))?;

    Ok(CompactSummary {
        summary,
        next_prompt,
        checkpoint: checkpoints,
    })
}

fn find_state_root(run: &Run) -> Option<PathBuf> {
    if let Some(root) = run.meta.get("state_root").and_then(|v| v.as_str()) {
        if Path::new(root).join("state.sqlite").is_file() {
            return Some(PathBuf::from(root));
        }
    }
    if run.workdir.join("state.sqlite").exists() {
        return Some(run.workdir.clone());
    }
    if let Some(parent) = run.workdir.parent() {
        if parent.join("state.sqlite").exists() {
            return Some(parent.to_path_buf());
        }
        if let Some(gp) = parent.parent() {
            if gp.join("state.sqlite").exists() {
                return Some(gp.to_path_buf());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::run::{Run, RunKind};

    fn init_repo(dir: &Path) {
        std::fs::create_dir_all(dir).unwrap();
        let out = output_tracked(
            crate::core::git::hardened_git(dir.parent().unwrap())
                .unwrap()
                .arg("init")
                .arg("-b")
                .arg("main")
                .arg(dir),
        )
        .unwrap();
        assert!(out.status.success());
        std::process::Command::new("git")
            .args(["-C", dir.to_string_lossy().as_ref()])
            .args(["config", "user.name", "compact-test"])
            .status()
            .unwrap();
        std::process::Command::new("git")
            .args(["-C", dir.to_string_lossy().as_ref()])
            .args(["config", "user.email", "compact@example.com"])
            .status()
            .unwrap();
    }

    #[test]
    fn compact_summary_captures_commits_and_worktree_state() {
        let temp = tempfile::tempdir().unwrap();
        let repo = temp.path().join("repo");
        init_repo(&repo);

        std::fs::write(repo.join("file.txt"), "hello").unwrap();
        std::process::Command::new("git")
            .args(["-C", repo.to_string_lossy().as_ref()])
            .args(["add", "file.txt"])
            .status()
            .unwrap();
        std::process::Command::new("git")
            .args(["-C", repo.to_string_lossy().as_ref()])
            .args(["commit", "-m", "initial commit"])
            .status()
            .unwrap();

        std::fs::write(repo.join("file.txt"), "world").unwrap();

        let run = Run::new("run-1", RunKind::Job, &repo);
        let summary =
            summarise_and_write(&run, None, Some("do next step"), None, "action").unwrap();

        assert!(summary.summary.contains("initial commit"));
        assert!(summary.summary.contains("file.txt"));
        assert!(summary.next_prompt.contains("do next step"));
        assert!(!summary.next_prompt.contains("compaction instructions:"));
        assert!(compact_meta_path(&run).exists());
    }

    #[test]
    fn compact_instructions_reach_the_continuation_prompt() {
        let temp = tempfile::tempdir().unwrap();
        let repo = temp.path().join("repo");
        init_repo(&repo);

        let run = Run::new("run-2", RunKind::Job, &repo);
        let summary = summarise_and_write(
            &run,
            None,
            None,
            Some("keep the decisions and open risks"),
            "action",
        )
        .unwrap();

        // The continuation (default "continue" plus the instructions) is what
        // the restarted run receives, so the instructions must be in it.
        assert!(summary.next_prompt.contains("continue"));
        assert!(summary
            .next_prompt
            .contains("compaction instructions: keep the decisions and open risks"));
        // The summary itself is not polluted by the instructions.
        assert!(!summary.summary.contains("compaction instructions:"));

        // A blank instruction is a no-op.
        let blank = summarise_and_write(&run, None, None, Some("   "), "action").unwrap();
        assert!(!blank.next_prompt.contains("compaction instructions:"));
    }

    #[test]
    fn compact_record_lives_outside_the_worktree() {
        let temp = tempfile::tempdir().unwrap();
        let repo = temp.path().join("repo");
        init_repo(&repo);
        std::fs::write(repo.join("file.txt"), "hello").unwrap();
        std::process::Command::new("git")
            .args(["-C", repo.to_string_lossy().as_ref()])
            .args(["add", "file.txt"])
            .status()
            .unwrap();
        std::process::Command::new("git")
            .args(["-C", repo.to_string_lossy().as_ref()])
            .args(["commit", "-m", "initial commit"])
            .status()
            .unwrap();

        // A resolvable state root (state.sqlite present): the compact record
        // must go to the job data directory, not the worktree.
        let state_root = temp.path().join("state");
        crate::state::StateDb::open(&state_root).unwrap();
        let mut run = Run::new("job-42", RunKind::Job, &repo);
        run.meta["state_root"] = serde_json::json!(state_root);
        summarise_and_write(&run, None, None, None, "action").unwrap();

        assert!(
            !repo.join(COMPACT_META_FILE).exists(),
            "the compact record must not pollute the worktree"
        );
        assert!(worktree_changes(&repo, None, 50)
            .unwrap()
            .iter()
            .all(|l| !l.contains(COMPACT_META_FILE)));
        let expected =
            crate::core::job_data::job_data_dir(&state_root, "job-42").join(COMPACT_META_FILE);
        assert!(
            expected.exists(),
            "the compact record must live in the job data directory"
        );
    }
}
