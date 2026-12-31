//! Per-turn git checkpoints on the run's own worktree (design E4,
//! revert/unrevert).
//!
//! `revert` is engine-independent: it does not talk to the engine process at
//! all, only to the git repository the run works in. The emulation layer
//! takes a lightweight checkpoint commit at the start of every turn (before
//! the wrapped engine runs in the worktree); `revert` then `git reset
//! --hard <checkpoint>`s the worktree back to that state, and `unrevert` puts
//! the work back (an own branch whose tip is the checkpoint's commit).
//!
//! Only the run's OWN worktree is ever touched. The project's shared clone,
//! the private bare repo that hosts job worktrees (`core::repos`), and any
//! other branch are never modified -- everything here runs `git -C <workdir>`
//! against the worktree itself and moves only refs that live under the
//! per-run namespace.
//!
//! Refs follow `core::git` conventions: git is invoked through
//! [`crate::core::git::hardened_git`] (isolated config, no terminal prompt)
//! and processes are tracked through [`crate::core::reaper::output_tracked`]
//! so the in-server reaper never races them.

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};

use anyhow::{bail, Context, Result};

use crate::engine::run::Run;

/// Monotonic suffix so two checkpoints taken in the same process can never
/// collide on their temporary index file.
static TEMP_INDEX_SEQ: AtomicUsize = AtomicUsize::new(0);

/// A temporary git index file that is removed when dropped. The checkpoint
/// machinery stages the worktree into this index (not the worktree's real
/// index) so taking a snapshot never disturbs the user's staged state.
///
/// The file lives in the worktree's own gitdir, never in `/tmp`: a job sandbox
/// replaces `/tmp` with a private, discarded tmp, but the worktree's gitdir
/// (the per-worktree admin dir for a job, `.git` for a session) is writable by
/// the run's sandbox. Git never `add -A`s its own admin dir, so the temp index
/// can never leak into a checkpoint.
struct TempIndex {
    path: PathBuf,
}

impl TempIndex {
    fn new(run: &Run, workdir: &Path, policy: Option<&Path>) -> Result<Self> {
        let seq = TEMP_INDEX_SEQ.fetch_add(1, Ordering::Relaxed);
        let out = run_git(workdir, policy, &["rev-parse", "--absolute-git-dir"])?;
        let git_dir = String::from_utf8_lossy(&out.stdout).trim().to_string();
        let path = Path::new(&git_dir).join(format!(
            "kubeadp-ckpt-{}-{}-{}.idx",
            run.id,
            std::process::id(),
            seq
        ));
        Ok(Self { path })
    }
}

impl Drop for TempIndex {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.path);
        let _ = std::fs::remove_file(format!("{}.lock", self.path.display()).as_str());
    }
}

/// The ref under which this run's checkpoint history is kept
/// (`refs/engine-checkpoints/<run id>`). Per-run, so it can never collide
/// with another run's checkpoints or with project branches.
pub fn checkpoint_ref(run: &Run) -> String {
    format!("refs/engine-checkpoints/{}", run.id)
}

/// The ref under which [`unrevert`] preserves the work that was reset away
/// (`refs/engine-checkpoints-work/<run id>`). Kept OUTSIDE the
/// `refs/engine-checkpoints/<run id>` namespace: git cannot have both a ref
/// and a directory of the same name, so a sub-path like
/// `refs/engine-checkpoints/<id>/work` would collide with the checkpoint ref
/// itself.
pub fn work_ref(run: &Run) -> String {
    format!("refs/engine-checkpoints-work/{}", run.id)
}

/// The git command for `workdir`: hardened (see [`crate::core::git::harden_git`])
/// and -- when `policy` names the policy file of the run that owns the
/// worktree -- wrapped in that run's sandbox (see
/// [`crate::core::git::worktree_git_command`]). Every git call here touches a
/// run-writable worktree, so a filter, smudge program or fsmonitor the run
/// planted in the worktree's gitdir would otherwise execute with the worker's
/// environment (which carries the git credentials). `policy` is `None` only
/// for worktrees no run can write (the unit-test repositories).
fn git(workdir: &Path, policy: Option<&Path>) -> Result<std::process::Command> {
    crate::core::git::worktree_git_command(policy, workdir)
}

fn run_git(workdir: &Path, policy: Option<&Path>, args: &[&str]) -> Result<std::process::Output> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(args);
    let output = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git {}' in {}",
            args.join(" "),
            workdir.display()
        )
    })?;
    if !output.status.success() {
        bail!(
            "git {} failed in {}: {}",
            args.join(" "),
            workdir.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }
    Ok(output)
}

/// Runs a git command with extra environment variables set AFTER the
/// hardening. `harden_git` removes `GIT_INDEX_FILE` (a caller could otherwise
/// redirect git at a different index); setting it here, after hardening, is the
/// intended use for the checkpoint's temporary index. Paths are passed as
/// `OsStr` (never stringified) so a non-UTF-8 temporary path cannot become an
/// empty `GIT_INDEX_FILE`. `GIT_INDEX_FILE` is on the run policy's env allow
/// list so the value set here reaches the git process inside the run's sandbox.
fn run_git_env(
    workdir: &Path,
    policy: Option<&Path>,
    extra_env: &[(&str, &std::ffi::OsStr)],
    args: &[&str],
) -> Result<std::process::Output> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(args);
    for (k, v) in extra_env {
        cmd.env(k, v);
    }
    let output = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
        format!(
            "Failed to execute 'git {}' in {}",
            args.join(" "),
            workdir.display()
        )
    })?;
    if !output.status.success() {
        bail!(
            "git {} failed in {}: {}",
            args.join(" "),
            workdir.display(),
            String::from_utf8_lossy(&output.stderr).trim()
        );
    }
    Ok(output)
}

/// Whether the run's worktree is usable as a git repository (has an initial
/// commit to checkpoint from). A fresh worktree with no commits cannot be
/// checkpointed; the emulation reports that as a missing checkpoint rather
/// than an error.
pub fn worktree_has_commit(workdir: &Path, policy: Option<&Path>) -> Result<bool> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(["rev-parse", "HEAD"]);
    let output = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("git rev-parse failed in {}", workdir.display()))?;
    Ok(output.status.success())
}

/// Reads the current `HEAD` of the run's worktree, or `None` when the
/// worktree has no commit yet.
pub fn head_sha(workdir: &Path, policy: Option<&Path>) -> Result<Option<String>> {
    if !worktree_has_commit(workdir, policy)? {
        return Ok(None);
    }
    let output = run_git(workdir, policy, &["rev-parse", "HEAD"])?;
    Ok(Some(
        String::from_utf8_lossy(&output.stdout).trim().to_string(),
    ))
}

/// Whether a checkpoint exists for `run`.
pub fn checkpoint_exists(run: &Run, policy: Option<&Path>) -> Result<bool> {
    let mut cmd = git(&run.workdir, policy)?;
    cmd.args([
        "rev-parse",
        "--verify",
        "--quiet",
        &format!("{}^{{commit}}", checkpoint_ref(run)),
    ]);
    let output = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("git rev-parse failed in {}", run.workdir.display()))?;
    Ok(output.status.success())
}

/// The checkpoint commit sha for `run`, or `None` when none exists yet.
pub fn checkpoint_sha(run: &Run, policy: Option<&Path>) -> Result<Option<String>> {
    if !checkpoint_exists(run, policy)? {
        return Ok(None);
    }
    let output = run_git(&run.workdir, policy, &["rev-parse", &checkpoint_ref(run)])?;
    Ok(Some(
        String::from_utf8_lossy(&output.stdout).trim().to_string(),
    ))
}

/// Stages the ENTIRE worktree into the temporary index selected by
/// `index_env` (the worktree's real index is left untouched) and returns the
/// sha of the resulting tree. `git read-tree HEAD` seeds the temp index with
/// the current tree (so deletions are recorded relative to HEAD), and
/// `git add -A` overlays every tracked edit, new file and deletion.
fn snapshot_tree(
    workdir: &Path,
    policy: Option<&Path>,
    index_env: &[(&str, &std::ffi::OsStr)],
) -> Result<String> {
    run_git_env(workdir, policy, index_env, &["read-tree", "HEAD"])?;
    run_git_env(workdir, policy, index_env, &["add", "-A"])?;
    let out = run_git_env(workdir, policy, index_env, &["write-tree"])?;
    let tree = String::from_utf8_lossy(&out.stdout).trim().to_string();
    if tree.is_empty() {
        bail!("git write-tree produced no tree in {}", workdir.display());
    }
    Ok(tree)
}

/// Creates a commit object with `parent` as its parent and `tree` as its
/// tree, without touching HEAD, any branch or the worktree's index. Returns
/// the new commit sha.
fn commit_tree(
    workdir: &Path,
    policy: Option<&Path>,
    tree: &str,
    parent: &str,
    message: &str,
) -> Result<String> {
    let out = run_git(
        workdir,
        policy,
        &["commit-tree", tree, "-p", parent, "-m", message],
    )?;
    let sha = String::from_utf8_lossy(&out.stdout).trim().to_string();
    if sha.is_empty() {
        bail!(
            "git commit-tree produced no commit in {}",
            workdir.display()
        );
    }
    Ok(sha)
}

/// The tree sha of the commit `sha` points at.
fn tree_of(workdir: &Path, policy: Option<&Path>, sha: &str) -> Result<String> {
    let out = run_git(workdir, policy, &["rev-parse", &format!("{sha}^{{tree}}")])?;
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

/// The parent commit of `sha`, or `None` for a root commit.
fn parent_of(workdir: &Path, policy: Option<&Path>, sha: &str) -> Result<Option<String>> {
    let mut cmd = git(workdir, policy)?;
    cmd.args(["rev-parse", "--verify", "--quiet", &format!("{sha}^1")]);
    let out = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("git rev-parse failed in {}", workdir.display()))?;
    if !out.status.success() {
        return Ok(None);
    }
    Ok(Some(
        String::from_utf8_lossy(&out.stdout).trim().to_string(),
    ))
}

/// Takes a checkpoint of `run`'s current worktree state: commits any
/// uncommitted changes onto the per-run checkpoint ref. Returns the
/// checkpoint sha.
///
/// This is a *snapshot*, not a rewrite of history: the current `HEAD` is
/// left untouched. The checkpoint commit is parented at the current `HEAD`
/// and advanced onto [`checkpoint_ref`] afterwards, so the worktree's own
/// branch and the project never move.
pub fn take_checkpoint(run: &Run, policy: Option<&Path>, label: &str) -> Result<String> {
    let workdir = &run.workdir;
    std::fs::create_dir_all(workdir)
        .with_context(|| format!("failed to create worktree dir {}", workdir.display()))?;

    let parent = head_sha(workdir, policy)?.ok_or_else(|| {
        anyhow::anyhow!(
            "cannot checkpoint {}: the worktree has no commit yet",
            workdir.display()
        )
    })?;

    let idx = TempIndex::new(run, workdir, policy)?;
    let index_env = &[("GIT_INDEX_FILE", idx.path.as_os_str())];
    let tree = snapshot_tree(workdir, policy, index_env)?;

    // Compare the snapshot with the existing checkpoint (if any): the worktree
    // must not be re-recorded while it still holds exactly the state the
    // checkpoint already captures (same tree, anchored at the same commit).
    // Without this, undoing an edit and taking another checkpoint would reuse
    // the old checkpoint and a revert would resurrect the undone edit.
    if let Some(existing) = checkpoint_sha(run, policy)? {
        if tree_of(workdir, policy, &existing)? == tree
            && parent_of(workdir, policy, &existing)?.as_deref() == Some(parent.as_str())
        {
            return Ok(existing);
        }
    }

    // The snapshot equals HEAD's tree: there is nothing to record, so point
    // the checkpoint ref at HEAD itself (which also covers the case where no
    // checkpoint exists yet) and `revert` has something to reset to.
    let head_tree_out = run_git(workdir, policy, &["rev-parse", "HEAD^{tree}"])?;
    let head_tree = String::from_utf8_lossy(&head_tree_out.stdout)
        .trim()
        .to_string();
    if tree == head_tree {
        run_git(
            workdir,
            policy,
            &["update-ref", &checkpoint_ref(run), &parent],
        )?;
        return Ok(parent);
    }

    // Commit the tree without touching HEAD: `commit-tree` creates a commit
    // object parented at the current HEAD, and only the per-run checkpoint ref
    // is moved to point at it.
    let message = format!("engine checkpoint {}: run {}", label.trim(), run.id);
    let sha = commit_tree(workdir, policy, &tree, &parent, &message)?;
    run_git(workdir, policy, &["update-ref", &checkpoint_ref(run), &sha])?;
    Ok(sha)
}

/// Reverts the run's worktree to the latest checkpoint: `git reset --hard` to
/// the checkpoint commit. Returns the sha the worktree now points at.
///
/// The work that is discarded is first preserved on [`work_ref`], so
/// [`unrevert`] can restore it. When the worktree is already at the
/// checkpoint this is a no-op still returning the checkpoint sha.
pub fn revert(run: &Run, policy: Option<&Path>) -> Result<String> {
    let Some(sha) = checkpoint_sha(run, policy)? else {
        bail!(
            "no engine checkpoint exists for run '{}' in {} (nothing to revert to)",
            run.id,
            run.workdir.display()
        );
    };

    let workdir = &run.workdir;

    // Preserve the discarded work before resetting. Checkpoints no longer
    // commit to the branch, so `update-ref work_ref HEAD` alone would lose any
    // uncommitted work and `unrevert` could not bring it back: instead take a
    // full worktree snapshot (the same machinery as a checkpoint) and point
    // work_ref at it. When nothing is uncommitted the snapshot equals HEAD, so
    // work_ref simply re-points at HEAD as before.
    let head = head_sha(workdir, policy)?
        .ok_or_else(|| anyhow::anyhow!("worktree {} has no commit", workdir.display()))?;
    let idx = TempIndex::new(run, workdir, policy)?;
    let index_env = &[("GIT_INDEX_FILE", idx.path.as_os_str())];
    let tree = snapshot_tree(workdir, policy, index_env)?;
    let head_tree_out = run_git(workdir, policy, &["rev-parse", "HEAD^{tree}"])?;
    let head_tree = String::from_utf8_lossy(&head_tree_out.stdout)
        .trim()
        .to_string();
    let work = if tree == head_tree {
        head
    } else {
        commit_tree(
            workdir,
            policy,
            &tree,
            &head,
            &format!("engine pre-revert snapshot: run {}", run.id),
        )?
    };
    run_git(workdir, policy, &["update-ref", &work_ref(run), &work])?;

    // `reset --hard` checks out the checkpoint tree (a smudge filter the run
    // planted runs per path) and `clean -fd` removes untracked files: both
    // must run in the run's sandbox.
    run_git(workdir, policy, &["reset", "--hard", &sha])?;
    // Untracked files are not removed by reset --hard; clean the worktree
    // (scoped to the worktree dir; `.git` is never touched by `git clean`).
    // Ignored files stay: the snapshot above does not hold them, so
    // `unrevert` could not bring them back.
    run_git(workdir, policy, &["clean", "-fd", "--", "."])?;

    Ok(sha)
}

/// Restores the work that [`revert`] discarded, if any: puts the worktree
/// back at the preserved [`work_ref`] commit. Returns the checkpoint sha, the
/// same anchor [`revert`] reports, so the two operations are symmetric (a
/// caller observes the run back at its checkpoint either way).
pub fn unrevert(run: &Run, policy: Option<&Path>) -> Result<String> {
    let Some(sha) = preserved_work_sha(run, policy)? else {
        bail!(
            "no reverted work is preserved for run '{}' (unrevert before revert, or the checkpoint had no prior work to restore)",
            run.id
        );
    };
    run_git(&run.workdir, policy, &["reset", "--hard", &sha])?;
    Ok(checkpoint_sha(run, policy)?.unwrap_or(sha))
}

/// Returns the sha `revert` preserved on [`work_ref`], or `None` when no
/// revert has happened yet (used to make an unrevert-without-revert a
/// graceful no-op on the emulated surface instead of an error).
pub fn preserved_work_sha(run: &Run, policy: Option<&Path>) -> Result<Option<String>> {
    let mut cmd = git(&run.workdir, policy)?;
    cmd.args(["rev-parse", "--verify", "--quiet", &work_ref(run)]);
    let output = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("git rev-parse failed in {}", run.workdir.display()))?;
    if !output.status.success() {
        return Ok(None);
    }
    let sha = String::from_utf8_lossy(&output.stdout).trim().to_string();
    Ok(Some(sha))
}

/// A marker for the paths the emulation layer owns inside a worktree. Kept as
/// a helper so checkpoint logic can decide to exclude them later; today the
/// message queue lives under the worktree root and is treated as project data
/// by `revert` (the queue file is deliberately included in checkpoints so a
/// queued message survives a revert round-trip).
#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::git::hardened_git;
    use crate::engine::run::{Run, RunKind};

    fn init_repo(dir: &Path) -> Result<()> {
        std::fs::create_dir_all(dir)?;
        let out = crate::core::reaper::output_tracked(
            hardened_git(dir.parent().unwrap())?
                .arg("init")
                .arg("-b")
                .arg("main")
                .arg(dir),
        )?;
        assert!(
            out.status.success(),
            "git init failed: {}",
            String::from_utf8_lossy(&out.stderr)
        );
        std::process::Command::new("git")
            .args(["-C", dir.to_string_lossy().as_ref()])
            .args(["config", "user.name", "checkpoint-test"])
            .status()?;
        std::process::Command::new("git")
            .args(["-C", dir.to_string_lossy().as_ref()])
            .args(["config", "user.email", "checkpoint@example.com"])
            .status()?;
        Ok(())
    }

    fn test_run(dir: &Path) -> Run {
        Run::new("ck-run", RunKind::Job, dir)
    }

    #[test]
    fn checkpoint_and_revert_restore_worktree_state() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();

        let run = test_run(&dir);
        assert!(head_sha(&dir, None).unwrap().is_some());
        let before = head_sha(&dir, None).unwrap().unwrap();

        // Empty checkpoint: nothing new to commit, reuses HEAD as the anchor.
        let ck1 = take_checkpoint(&run, None, "turn 0").unwrap();
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "HEAD"]), ck1);

        // The run's branch must NOT have moved (the checkpoint lives on its own ref).
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "main"]), before);

        // Some work happens in the worktree.
        std::fs::write(dir.join("work.txt"), "work\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "some work", None, None).unwrap();
        assert_ne!(head_sha(&dir, None).unwrap().unwrap(), ck1);

        // Revert undoes the work.
        let reverted = revert(&run, None).unwrap();
        assert_eq!(reverted, ck1);
        assert!(!dir.join("work.txt").exists());
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "HEAD"]), ck1);

        // Unrevert brings the work back.
        let restored = unrevert(&run, None).unwrap();
        assert_eq!(restored, reverted);
        assert!(dir.join("work.txt").exists());
    }

    #[test]
    fn revert_keeps_ignored_files() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join(".gitignore"), ".env\nbuild/\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();
        let run = test_run(&dir);
        take_checkpoint(&run, None, "turn 0").unwrap();
        std::fs::write(dir.join(".env"), "A=1\n").unwrap();
        std::fs::create_dir(dir.join("build")).unwrap();
        std::fs::write(dir.join("build/out"), "x").unwrap();
        std::fs::write(dir.join("new.txt"), "x").unwrap();

        revert(&run, None).unwrap();
        assert!(!dir.join("new.txt").exists());
        assert!(dir.join(".env").exists());
        assert!(dir.join("build/out").exists());
    }

    #[test]
    fn revert_without_checkpoint_errors() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();

        let run = test_run(&dir);
        let err = revert(&run, None).unwrap_err().to_string();
        assert!(err.contains("no engine checkpoint exists"), "{err}");
    }

    #[test]
    fn unrevert_without_revert_errors() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();
        let run = test_run(&dir);
        take_checkpoint(&run, None, "turn").unwrap();
        let err = unrevert(&run, None).unwrap_err().to_string();
        assert!(err.contains("no reverted work"), "{err}");
    }

    #[test]
    fn take_checkpoint_leaves_head_and_index_untouched() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();
        let before = head_sha(&dir, None).unwrap().unwrap();

        let run = test_run(&dir);
        // Uncommitted work: a modified tracked file and a new untracked file.
        std::fs::write(dir.join("base.txt"), "base-edited\n").unwrap();
        std::fs::write(dir.join("work.txt"), "work\n").unwrap();

        let ck = take_checkpoint(&run, None, "turn").unwrap();

        // HEAD and the branch must NOT have moved -- the checkpoint is a
        // snapshot on its own private ref, not a commit onto the branch.
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "HEAD"]), before);
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "main"]), before);

        // The worktree's real index is untouched: base.txt's staged blob is
        // still the committed (HEAD) blob, so the user's index did not move.
        // This is asserted by content (the staged blob hash), not by `git
        // status`' stat-cache leading-space column, which is flaky when the
        // base commit and a same-second edit share a file mtime.
        let porcelain = run_git_for_test(&dir, &["status", "--porcelain"]);
        assert!(
            porcelain.contains("?? work.txt"),
            "work.txt should be untracked: {porcelain}"
        );
        let staged_blob = run_git_for_test(&dir, &["ls-files", "--stage", "base.txt"]);
        let head_blob = run_git_for_test(&dir, &["rev-parse", "HEAD:base.txt"]);
        assert!(
            staged_blob.contains(&head_blob),
            "real index for base.txt must still hold the committed blob: staged={staged_blob} head={head_blob}"
        );

        // The checkpoint ref points at a NEW commit (different from HEAD) that
        // captures the uncommitted work.
        assert_ne!(ck, before);
        assert_eq!(
            run_git_for_test(&dir, &["rev-parse", &checkpoint_ref(&run)]),
            ck
        );
        let ck_work = run_git_for_test(&dir, &["show", &format!("{ck}:work.txt")]);
        assert_eq!(ck_work.trim(), "work");
        let ck_base = run_git_for_test(&dir, &["show", &format!("{ck}:base.txt")]);
        assert_eq!(ck_base.trim(), "base-edited");

        // Revert lands on the checkpoint, so the uncommitted work becomes the
        // worktree state (now committed in the checkpoint).
        let reverted = revert(&run, None).unwrap();
        assert_eq!(reverted, ck);
        assert_eq!(run_git_for_test(&dir, &["rev-parse", "HEAD"]), ck);
        assert_eq!(
            std::fs::read_to_string(dir.join("work.txt")).unwrap(),
            "work\n"
        );
        assert_eq!(
            std::fs::read_to_string(dir.join("base.txt")).unwrap(),
            "base-edited\n"
        );
    }

    /// Taking a checkpoint must compare against the EXISTING checkpoint, not
    /// just against HEAD: editing, checkpointing, then undoing the edit brings
    /// the worktree back to the HEAD tree, and a second checkpoint must not
    /// reuse the first (which still captures the edit) but point at HEAD
    /// instead. Otherwise a revert would resurrect the undone edit.
    #[test]
    fn checkpoint_after_undo_points_at_head_not_stale_checkpoint() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();
        let head = head_sha(&dir, None).unwrap().unwrap();

        let run = test_run(&dir);

        // Turn 1: an uncommitted edit; the checkpoint captures it.
        std::fs::write(dir.join("base.txt"), "edited\n").unwrap();
        let ck1 = take_checkpoint(&run, None, "turn 1").unwrap();
        assert_ne!(
            ck1, head,
            "edit must produce a checkpoint distinct from HEAD"
        );
        assert_eq!(
            run_git_for_test(&dir, &["show", &format!("{ck1}:base.txt")]),
            "edited"
        );

        // The edit is undone: the worktree is back to the HEAD tree, but the
        // checkpoint still points at ck1. A second checkpoint must not reuse
        // ck1 (its tree no longer matches the worktree) but re-anchor at HEAD.
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        let ck2 = take_checkpoint(&run, None, "turn 2").unwrap();
        assert_eq!(
            ck2, head,
            "undoing the edit must re-anchor the checkpoint at HEAD, not keep the stale checkpoint"
        );

        // Reverting restores the undone state, not the undone edit.
        let reverted = revert(&run, None).unwrap();
        assert_eq!(reverted, head);
        assert_eq!(
            std::fs::read_to_string(dir.join("base.txt")).unwrap(),
            "base\n",
            "the undone edit must not be resurrected by a revert"
        );
    }

    /// `revert` must preserve UNCOMMITTED work, not just the branch tip: after
    /// a revert, `unrevert` restores both the edited tracked file and the new
    /// untracked file.
    #[test]
    fn revert_preserves_uncommitted_work_for_unrevert() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("work");
        init_repo(&dir).unwrap();
        std::fs::write(dir.join("base.txt"), "base\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&dir, "ck", "base", None, None).unwrap();
        let head = head_sha(&dir, None).unwrap().unwrap();

        let run = test_run(&dir);
        // Empty checkpoint: the worktree has nothing uncommitted, so the
        // checkpoint anchors at HEAD.
        let ck = take_checkpoint(&run, None, "turn").unwrap();
        assert_eq!(ck, head);

        // Uncommitted work: a modified tracked file and a new untracked file.
        std::fs::write(dir.join("base.txt"), "edited\n").unwrap();
        std::fs::write(dir.join("work.txt"), "work\n").unwrap();

        // Revert discards the uncommitted work (back to the checkpoint == HEAD)
        // but must preserve it on the work ref.
        let reverted = revert(&run, None).unwrap();
        assert_eq!(reverted, head);
        assert_eq!(
            std::fs::read_to_string(dir.join("base.txt")).unwrap(),
            "base\n"
        );
        assert!(!dir.join("work.txt").exists());

        // Unrevert restores both the edit and the new file.
        let restored = unrevert(&run, None).unwrap();
        assert_eq!(restored, head);
        assert_eq!(
            std::fs::read_to_string(dir.join("base.txt")).unwrap(),
            "edited\n"
        );
        assert_eq!(
            std::fs::read_to_string(dir.join("work.txt")).unwrap(),
            "work\n"
        );
    }

    fn run_git_for_test(dir: &Path, args: &[&str]) -> String {
        let out =
            crate::core::reaper::output_tracked(hardened_git(dir).unwrap().args(args)).unwrap();
        assert!(
            out.status.success(),
            "git {}: {}",
            args.join(" "),
            String::from_utf8_lossy(&out.stderr)
        );
        String::from_utf8_lossy(&out.stdout).trim().to_string()
    }
}
