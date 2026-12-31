//! Worktree source-summary helpers (fork context, SPEC 3.6).
//!
//! Compaction is native in every engine (claude, opencode, antigravity), so
//! there is no emulated summarise-then-restart path any more. What remains in
//! this module are the helpers that derive a short summary of a worktree's
//! state -- used as the first-prompt context of a fork job's first retry --
//! from the run's own git worktree, using the same hardened-git helpers as
//! [`crate::core::git`]. No engine process is consulted: the source context is
//! the worktree.

use std::path::Path;

use anyhow::{Context, Result};

use crate::core::reaper::output_tracked;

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

/// Builds the worktree source summary: the commit history on its branch plus
/// its current uncommitted state, one short line per entry. Pure read; does
/// not touch the run registry or state database. A directory that is not a
/// git worktree yields an empty list (its state line reads "no git history"),
/// so a plain copied fork worktree still produces a usable summary.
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

/// How long a compaction may take before its outcome is judged.
pub const COMPACTION_LIMIT: std::time::Duration = std::time::Duration::from_secs(300);

/// Upper bound on joining a compaction stdout reader after the child exits:
/// the reader drains the tail of the stream into the probe, so the outcome can
/// be judged only once it has been joined; a bounded join keeps a stuck reader
/// from blocking the caller.
pub const READER_JOIN_LIMIT: std::time::Duration = std::time::Duration::from_secs(5);

/// Common error outcomes of a compaction child process across engines.
#[derive(Debug)]
pub enum CompactError {
    EngineFailure { text: String },
    NonZero { code: Option<i32>, last: String },
    Timeout,
    Probe(String),
}

/// Formats the `/compact` prompt with optional user guidance.
pub fn compact_prompt(instructions: Option<&str>) -> String {
    match instructions {
        Some(text) if !text.trim().is_empty() => format!("/compact {}", text.trim()),
        _ => "/compact".to_string(),
    }
}

/// Formats the last assistant output snippet for compaction error messages.
pub fn compact_tail(last: &str) -> String {
    if last.trim().is_empty() {
        "no assistant text was emitted".to_string()
    } else {
        last.to_string()
    }
}

/// The source summary of the worktree a fork job was copied from, used as the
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
