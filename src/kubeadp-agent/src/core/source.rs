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

use anyhow::{bail, Context, Result};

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

/// The file beside the source `root` that says the checkout is not in its
/// place: a folder is there, or repo-sync could not clone the repository yet.
/// Repo-sync writes and removes it; the start script of the Agent removes it for
/// a project without repositories. Its content is one line of reason, without
/// any credential.
pub fn place_taken_marker(root: &Path) -> Option<PathBuf> {
    let name = root.file_name()?.to_str()?;
    Some(root.parent()?.join(format!(".place-taken-{name}")))
}

/// The reason recorded in the marker `path`, or a stable fallback when the
/// marker has no content (a folder in the place of the checkout).
pub fn place_taken_reason(path: &Path, checkout: &Path) -> String {
    fs::read_to_string(path)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| {
            format!(
                "another folder is in its place, {}; the log of repo-sync names the cause and the remedy",
                checkout.display()
            )
        })
}

/// The reasons recorded against every checked-out-later repository of the
/// workspace: `(key, reason)` for each marker that exists.
pub fn place_taken_reasons(workspace_root: &Path) -> Vec<(String, String)> {
    let roots = workspace_root.join(".roots");
    let mut out = Vec::new();
    let Ok(entries) = fs::read_dir(&roots) else {
        return out;
    };
    for entry in entries.flatten() {
        let name = entry.file_name();
        let name = name.to_string_lossy().into_owned();
        let Some(key) = name.strip_prefix(".place-taken-") else {
            continue;
        };
        let Some((project, context)) = key.split_once('.') else {
            continue;
        };
        let key = format!("{project}/{context}");
        let marker = entry.path();
        let checkout = crate::core::workspace_layout::project_checkout(workspace_root, &key);
        out.push((key, place_taken_reason(&marker, &checkout)));
    }
    out.sort();
    out
}

/// Fails when repo-sync could not put the checkout of the repository `key` in
/// its place yet, because a folder is there or the repository has no checkout.
/// The error names the reason the marker holds.
pub fn require_checkout(workspace_root: &Path, key: &str, checkout: &Path) -> Result<()> {
    let Some((project, context)) = crate::core::workspace_layout::split_key(key) else {
        return Ok(());
    };
    let root = workspace_root
        .join(".roots")
        .join(format!("{project}.{context}"));
    if let Some(marker) = place_taken_marker(&root) {
        if marker.exists() {
            bail!(
                "the repository '{key}' has no checkout yet: {}",
                place_taken_reason(&marker, checkout)
            );
        }
    }
    Ok(())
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
/// boundary of a shallow history is the union of the lines already in `git_dir`
/// and those of `source`, so a repository made before its source kept its
/// boundary is repaired at every call. It is written atomically and only when
/// it changes; the alternates file is kept pointing at the source.
pub fn borrow_objects(git_dir: &Path, source: &Path) -> Result<()> {
    let info = git_dir.join("objects").join("info");
    fs::create_dir_all(&info).with_context(|| format!("failed to create {}", info.display()))?;
    let alternates = info.join("alternates");
    let wanted = format!("{}\n", source.join("objects").display());
    if fs::read_to_string(&alternates).ok().as_deref() != Some(wanted.as_str()) {
        fs::write(&alternates, wanted)
            .with_context(|| format!("failed to write {}", alternates.display()))?;
    }
    // The boundary: the union of the lines this repository already has and the
    // source's. Repo-sync never removes a line it wrote, so keeping the old
    // lines only makes the job's own boundary a little wider than the source's
    // latest one -- never wrong for walking the history, because git only
    // stops at a boundary it knows and what is borrowed stays valid.
    let from = |path: &Path| -> Vec<String> {
        fs::read_to_string(path)
            .map(|s| {
                s.lines()
                    .map(str::trim)
                    .filter(|l| !l.is_empty())
                    .map(str::to_string)
                    .collect()
            })
            .unwrap_or_default()
    };
    let shallow_path = git_dir.join("shallow");
    let mut lines = from(&shallow_path);
    for line in from(&source.join("shallow")) {
        if !lines.contains(&line) {
            lines.push(line);
        }
    }
    if !lines.is_empty() {
        let content = format!("{}\n", lines.join("\n"));
        if fs::read_to_string(&shallow_path).ok().as_deref() != Some(content.as_str()) {
            let dir = git_dir;
            let mut tmp = tempfile::NamedTempFile::new_in(dir)
                .with_context(|| format!("failed to create a temp file in {}", dir.display()))?;
            std::io::Write::write_all(&mut tmp, content.as_bytes())
                .with_context(|| format!("failed to write {}", shallow_path.display()))?;
            tmp.persist(&shallow_path)
                .with_context(|| format!("failed to write {}", shallow_path.display()))?;
        }
    }
    Ok(())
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
            // The answer may have come between the two looks: a failure renames
            // the request, a success removes it.
            if fs::remove_file(&failed).is_ok() {
                return Ok(Refresh::Failed);
            }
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

    fn borrow_fixture() -> (tempfile::TempDir, PathBuf, PathBuf) {
        let tmp = tempfile::tempdir().unwrap();
        let git_dir = tmp.path().join("job.git");
        let source = tmp.path().join("source.git");
        fs::create_dir_all(git_dir.join("objects").join("info")).unwrap();
        fs::create_dir_all(source.join("objects")).unwrap();
        (tmp, git_dir, source)
    }

    #[test]
    fn borrow_objects_unions_an_old_boundary_with_the_source() {
        let (_tmp, git_dir, source) = borrow_fixture();
        // The job repository predates its source and carries an older, narrower
        // boundary.
        fs::write(git_dir.join("shallow"), "aaaa\n").unwrap();
        fs::write(source.join("shallow"), "aaaa\nbbbb\n").unwrap();

        borrow_objects(&git_dir, &source).unwrap();

        assert_eq!(
            fs::read_to_string(git_dir.join("shallow")).unwrap(),
            "aaaa\nbbbb\n",
            "the boundary is the union of both, in the job's order first"
        );
        assert_eq!(
            fs::read_to_string(git_dir.join("objects").join("info").join("alternates")).unwrap(),
            format!("{}\n", source.join("objects").display()),
            "the borrow is in place"
        );
    }

    #[test]
    fn borrow_objects_is_idempotent() {
        let (_tmp, git_dir, source) = borrow_fixture();
        fs::write(source.join("shallow"), "aaaa\nbbbb\n").unwrap();
        borrow_objects(&git_dir, &source).unwrap();
        let after_first = fs::read_to_string(git_dir.join("shallow")).unwrap();

        borrow_objects(&git_dir, &source).unwrap();

        assert_eq!(
            fs::read_to_string(git_dir.join("shallow")).unwrap(),
            after_first,
            "a second call rewrites nothing (idempotence)"
        );
        assert_eq!(
            fs::read_to_string(git_dir.join("objects").join("info").join("alternates")).unwrap(),
            format!("{}\n", source.join("objects").display())
        );
    }

    #[test]
    fn a_marker_holds_its_reason_and_require_checkout_names_it() {
        let tmp = tempfile::tempdir().unwrap();
        let workspace = tmp.path().join("workspace");
        fs::create_dir_all(&workspace).unwrap();
        let roots = workspace.join(".roots");
        fs::create_dir_all(&roots).unwrap();
        let root = roots.join("proj.ctx");
        let marker = place_taken_marker(&root).unwrap();

        // No marker: the checkout is required and allowed.
        assert!(
            require_checkout(&workspace, "proj/ctx", &workspace.join("proj")).is_ok(),
            "no marker must let the checkout pass"
        );

        // A marker with a one-line reason is reported by require_checkout.
        fs::write(&marker, "cannot clone: authentication failed\n").unwrap();
        let reasons = place_taken_reasons(&workspace);
        assert_eq!(reasons.len(), 1);
        assert_eq!(reasons[0].0, "proj/ctx");
        assert_eq!(reasons[0].1, "cannot clone: authentication failed");

        let err = require_checkout(&workspace, "proj/ctx", &workspace.join("proj"))
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("cannot clone: authentication failed"),
            "require_checkout must name the marker reason: {err}"
        );

        // An empty marker (a folder in the place of the checkout) still fails
        // and reports a stable fallback.
        fs::write(&marker, "").unwrap();
        let err = require_checkout(&workspace, "proj/ctx", &workspace.join("proj"))
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("another folder is in its place"),
            "an empty marker must fall back to the folder message: {err}"
        );
    }
}
