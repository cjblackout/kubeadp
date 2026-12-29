//! The source repository of a context: the one repo-sync maintains, and the
//! only place the history of the repository is stored.
//!
//! The job store of the repository and the copy of every session borrow its
//! objects (git alternates) and hold only what their runs add. Repo-sync never
//! deletes an object, so what is borrowed stays valid. Nobody else writes to
//! the source: whoever needs the latest state asks repo-sync for it
//! ([`request_refresh`]) and then takes over the refs ([`pass_on_args`]).

use std::fs;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use anyhow::{Context, Result};

/// Written by repo-sync after every fetch: the depth the history was fetched
/// with. Its presence says that the repository keeps its history.
pub const DEPTH_FILE: &str = "kubeadp-depth";

/// Takes over the branches of the source as remote branches.
pub const PASS_ON_REFSPEC: &str = "+refs/remotes/origin/*:refs/remotes/origin/*";

const REQUEST_PREFIX: &str = ".refresh-";
const FAILED_SUFFIX: &str = ".failed";
const REFRESH_POLL: Duration = Duration::from_millis(100);
/// How long a start waits for the latest state. An existing checkout is used
/// after that.
pub const REFRESH_TIMEOUT: Duration = Duration::from_secs(60);

/// The git directory of the source `checkout` belongs to, or `None` when no
/// repo-sync that keeps the history maintains it (a repository created in the
/// workspace, one of an earlier release).
///
/// The checkout is a link in the workspace, so where it leads is checked: the
/// result becomes part of sandbox policies.
pub fn git_dir(workspace_root: &Path, checkout: &Path) -> Option<PathBuf> {
    let worktree = checkout.canonicalize().ok()?;
    let entry = worktree
        .join(crate::core::git::worktree_gitdir_target(&worktree)?)
        .canonicalize()
        .ok()?;
    let git_dir = entry.parent()?.parent()?;
    let roots = workspace_root.join(".roots").canonicalize().ok()?;
    (git_dir.file_name()? == ".git"
        && git_dir.parent()?.parent()? == roots
        && git_dir.join(DEPTH_FILE).is_file())
    .then(|| git_dir.to_path_buf())
}

/// The objects a run on the repository `key` reads from its source.
pub fn borrowed_objects(config: &crate::core::config::Config, key: &str) -> Option<PathBuf> {
    crate::core::workspace_layout::split_key(key)?;
    let checkout = crate::core::workspace_layout::project_checkout(&config.workspace_root, key);
    Some(git_dir(&config.workspace_root, &checkout)?.join("objects"))
}

/// The objects of all sources of a project, for its sessions.
pub fn borrowed_in_project(config: &crate::core::config::Config, project: &str) -> Vec<PathBuf> {
    crate::core::workspace_layout::repositories(&config.workspace_root)
        .into_iter()
        .filter(|(key, _)| {
            crate::core::workspace_layout::split_key(key).is_some_and(|(p, _)| p == project)
        })
        .filter_map(|(key, _)| borrowed_objects(config, &key))
        .collect()
}

/// Makes the new git directory `git_dir` borrow the objects of `source`. The
/// boundary of a shallow history is copied once: the history of the source only
/// grows, so it stays valid, and later refs bring their own.
pub fn borrow_objects(git_dir: &Path, source: &Path) -> Result<()> {
    let info = git_dir.join("objects").join("info");
    fs::create_dir_all(&info).with_context(|| format!("failed to create {}", info.display()))?;
    let alternates = info.join("alternates");
    let wanted = format!("{}\n", source.join("objects").display());
    if fs::read_to_string(&alternates).ok().as_deref() == Some(wanted.as_str()) {
        return Ok(());
    }
    let shallow = source.join("shallow");
    if shallow.is_file() && !git_dir.join("shallow").exists() {
        fs::copy(&shallow, git_dir.join("shallow"))
            .with_context(|| format!("failed to copy {}", shallow.display()))?;
    }
    fs::write(&alternates, wanted)
        .with_context(|| format!("failed to write {}", alternates.display()))
}

/// The arguments of the git that takes over the branches of `source`.
pub fn pass_on_args(source: &Path) -> Vec<String> {
    vec![
        "fetch".to_string(),
        "-q".to_string(),
        "--prune".to_string(),
        "--no-auto-gc".to_string(),
        "--update-shallow".to_string(),
        source.to_string_lossy().into_owned(),
        PASS_ON_REFSPEC.to_string(),
    ]
}

/// The answer to a request for the latest state.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Refresh {
    Done,
    /// The Git server could not be reached or refused.
    Failed,
    /// No repo-sync answered in time.
    Unanswered,
}

/// Asks repo-sync to fetch now and waits for it, at most `timeout`. Requests of
/// several callers are answered by one fetch.
pub fn request_refresh(source: &Path, timeout: Duration) -> Result<Refresh> {
    let root = source
        .parent()
        .context("the source repository has no parent directory")?;
    let request = root.join(format!(
        "{REQUEST_PREFIX}{}",
        crate::core::job::generate_run_id()
    ));
    let mut failed = request.clone().into_os_string();
    failed.push(FAILED_SUFFIX);
    let failed = PathBuf::from(failed);
    fs::write(&request, "").with_context(|| format!("failed to write {}", request.display()))?;
    let deadline = Instant::now() + timeout;
    loop {
        if failed.exists() {
            let _ = fs::remove_file(&failed);
            return Ok(Refresh::Failed);
        }
        if !request.exists() {
            return Ok(Refresh::Done);
        }
        if Instant::now() >= deadline {
            let _ = fs::remove_file(&request);
            return Ok(Refresh::Unanswered);
        }
        std::thread::sleep(REFRESH_POLL);
    }
}

/// The open requests of the repository at `root`, for repo-sync.
pub fn open_requests(root: &Path) -> Vec<PathBuf> {
    fs::read_dir(root)
        .into_iter()
        .flatten()
        .flatten()
        .filter(|e| {
            let name = e.file_name();
            let name = name.to_string_lossy();
            name.starts_with(REQUEST_PREFIX) && !name.ends_with(FAILED_SUFFIX)
        })
        .map(|e| e.path())
        .collect()
}

/// Answers `requests`, taken before the fetch they are answered with.
pub fn answer_requests(requests: &[PathBuf], fetched: bool) {
    for request in requests {
        // A caller that gave up has removed its request.
        let _ = if fetched {
            fs::remove_file(request)
        } else {
            let mut failed = request.clone().into_os_string();
            failed.push(FAILED_SUFFIX);
            fs::rename(request, failed)
        };
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_request_is_answered_failed_or_given_up() {
        let tmp = tempfile::tempdir().unwrap();
        let git_dir = tmp.path().join(".git");
        fs::create_dir(&git_dir).unwrap();
        for fetched in [true, false] {
            let root = tmp.path().to_path_buf();
            let sync = std::thread::spawn(move || loop {
                let open = open_requests(&root);
                if !open.is_empty() {
                    answer_requests(&open, fetched);
                    return;
                }
                std::thread::sleep(Duration::from_millis(5));
            });
            let answer = request_refresh(&git_dir, Duration::from_secs(20)).unwrap();
            sync.join().unwrap();
            assert_eq!(
                answer,
                if fetched {
                    Refresh::Done
                } else {
                    Refresh::Failed
                }
            );
        }
        assert_eq!(
            request_refresh(&git_dir, Duration::from_millis(1)).unwrap(),
            Refresh::Unanswered
        );
        assert_eq!(
            fs::read_dir(tmp.path()).unwrap().count(),
            1,
            "nothing is left"
        );
    }

    #[test]
    fn only_a_checkout_of_repo_sync_has_a_source() {
        let tmp = tempfile::tempdir().unwrap();
        let ws = tmp.path();
        let make = |root: &Path| {
            let entry = root.join(".git/worktrees/abc");
            let tree = root.join(".worktrees/abc");
            fs::create_dir_all(&entry).unwrap();
            fs::create_dir_all(&tree).unwrap();
            fs::write(tree.join(".git"), "gitdir: ../../.git/worktrees/abc\n").unwrap();
            tree
        };
        let root = ws.join(".roots/shop-web");
        let tree = make(&root);
        fs::create_dir_all(ws.join("shop/contexts")).unwrap();
        let checkout = ws.join("shop/contexts/web");
        std::os::unix::fs::symlink(&tree, &checkout).unwrap();
        assert_eq!(git_dir(ws, &checkout), None, "history is not kept yet");
        fs::write(root.join(".git").join(DEPTH_FILE), "1").unwrap();
        let expected = root.canonicalize().unwrap().join(".git");
        assert_eq!(git_dir(ws, &checkout), Some(expected));

        // A link a run has bent to a repository of its own.
        let planted = make(&ws.join("shop/sessions/a"));
        fs::write(ws.join("shop/sessions/a/.git").join(DEPTH_FILE), "1").unwrap();
        fs::remove_file(&checkout).unwrap();
        std::os::unix::fs::symlink(&planted, &checkout).unwrap();
        assert_eq!(git_dir(ws, &checkout), None);
    }
}
