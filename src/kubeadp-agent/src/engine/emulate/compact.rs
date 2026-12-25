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

fn git(workdir: &Path) -> std::process::Command {
    let mut cmd = crate::core::git::hardened_git();
    cmd.arg("-C").arg(workdir);
    cmd
}

/// Reads up to `limit` recent commit subjects from the run's worktree
/// (`git log --oneline`), newest first. Returns an empty list when the
/// worktree has no commits yet.
pub fn recent_commits(workdir: &Path, limit: usize) -> Result<Vec<String>> {
    let output = output_tracked(git(workdir).args(["log", "--oneline", "-n", &limit.to_string()]))
        .with_context(|| format!("git log failed in {}", workdir.display()))?;
    if !output.status.success() {
        // A worktree with no commits yet makes `git log` fail ("does not have
        // any commits yet"); that is an empty history for the summary, not an
        // error.
        if worktree_has_ref(workdir) {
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

fn worktree_has_ref(workdir: &Path) -> bool {
    let out = output_tracked(git(workdir).args(["rev-parse", "--verify", "--quiet", "HEAD"]));
    out.map(|o| o.status.success()).unwrap_or(false)
}

/// The worktree's uncommitted state summary (`git status --porcelain` is
/// non-empty when there are changes), one short line per change.
pub fn worktree_changes(workdir: &Path, limit: usize) -> Result<Vec<String>> {
    let output =
        output_tracked(git(workdir).args(["status", "--porcelain", "--untracked-files=normal"]))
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
pub fn build_summary(workdir: &Path) -> Result<String> {
    let commits = recent_commits(workdir, 30)?;
    let changes = worktree_changes(workdir, 50)?;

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

/// The source summary of the worktree a fork job was copied from, used as the
/// first-prompt context of a fork's first retry (SPEC 3.6). Returns `None`
/// when the source worktree is gone or unreadable rather than failing: the
/// fork must still be retryable without the context.
pub fn source_fork_summary(workdir: &Path) -> Option<String> {
    let summary = build_summary(workdir).ok()?;
    if summary.trim().is_empty() {
        return None;
    }
    Some(summary)
}
