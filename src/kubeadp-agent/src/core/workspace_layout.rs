//! Workspace project layout: where project checkouts live in the workspace
//! and how a pre-upgrade ("flat") workspace is migrated in place.
//!
//! The canonical layout keeps the checkout of every Git context with a
//! relative (single-component) mount path in the `projects/` directory below
//! the workspace root, so `<workspace>/projects/<name>`. The legacy direct
//! path `<workspace>/<name>` is kept as a compatibility symlink to the
//! `projects/` checkout so that existing prompts, jobs, worktrees, and session
//! transcripts that reference the old path keep working. Absolute mount paths
//! are never moved.
//!
//! [`should_list_project`] decides which workspace entries are listed projects
//! (git repositories, never the `projects/` dir itself). [`project_source`]
//! reports a checkout's origin for the dashboard. [`migrate_workspace_layout`]
//! is the worker-startup safety net that relocates the legacy default
//! repository (`<workspace>/workspace`) into `<workspace>/projects/workspace`
//! and leaves a compat symlink behind; Git context checkouts are re-linked by
//! the operator through repo-sync, and stray repositories at the root are
//! intentionally left alone (they are not projects). A pre-existing
//! `projects/workspace` is now listed like every other repository; only the
//! one-time migration of the flat legacy checkout is special.

use std::fs;
use std::io::Read;
use std::path::{Component, Path, PathBuf};
use std::process::Stdio;
use std::time::{Duration, Instant};

/// Directory name below the workspace root that holds the project checkouts.
pub const PROJECTS_DIR_NAME: &str = "projects";

/// Internal name of the legacy default repository, kept only for the one-time
/// migration of a pre-upgrade (`<workspace>/workspace`) checkout.
const LEGACY_REPOSITORY_NAME: &str = "workspace";

/// Hard cap for one `git` lookup, mirroring the `projects` command.
const GIT_TIMEOUT: Duration = Duration::from_secs(4);

/// Resolved path of the `projects/` directory of a workspace.
pub fn projects_dir(workspace_root: &Path) -> PathBuf {
    workspace_root.join(PROJECTS_DIR_NAME)
}

/// The repository a project is checked out from: `<workspace>/projects/<project>`,
/// or the direct path `<workspace>/<project>` of a workspace without the
/// `projects/` layout.
pub fn project_checkout(workspace_root: &Path, project: &str) -> PathBuf {
    let checkout = projects_dir(workspace_root).join(project);
    if checkout.exists() {
        checkout
    } else {
        workspace_root.join(project)
    }
}

/// Whether a git context mount path belongs in the `projects/` directory: it
/// resolves to a single component directly under the workspace root (the
/// relative, non-sub-path, non-absolute case). Sub-path mounts (a deeper
/// relative path) and absolute mount paths are not moved. A mount whose single
/// component is `projects` itself is rejected separately by the operator, so
/// this stays a pure shape check.
pub fn is_relative_projects_mount(workspace_root: &Path, mount_path: &Path) -> bool {
    let ws = workspace_root.components().collect::<Vec<_>>();
    let mp = mount_path.components().collect::<Vec<_>>();
    let Some(rel) = mp.strip_prefix(ws.as_slice()).filter(|c| !c.is_empty()) else {
        return false;
    };
    rel.len() == 1 && matches!(rel[0], Component::Normal(_))
}

/// Whether an entry of the workspace root is a listed project: a git
/// repository (a directory containing `.git`, symlink followed) that is not
/// nested under the `projects/` directory (those are listed by name
/// separately).
pub fn should_list_project(name: &str, dir: &Path) -> bool {
    if name.starts_with('.') || name == PROJECTS_DIR_NAME {
        return false;
    }
    dir.is_dir() && dir.join(".git").exists()
}

/// The source of a project checkout for display: the repository `origin`
/// (credentials stripped) when it has one, otherwise the marker used for a
/// repository created locally in the workspace (e.g. the default project).
pub fn project_source(project_dir: &Path) -> String {
    match git_stdout(project_dir, &["remote", "get-url", "origin"]) {
        Some(url) => crate::core::repos::strip_url_userinfo(&url),
        None => "created in the workspace".to_string(),
    }
}

/// Idempotently migrates the legacy default repository to the `projects/`
/// layout at startup.
///
/// A pre-upgrade workspace keeps the default project (a job without a project)
/// as a real directory at `<workspace>/workspace`. This moves it to
/// `<workspace>/projects/workspace` (data preserved, never deleted) and leaves
/// a compatibility symlink at the old path. Git-context checkouts are not
/// touched here: the operator re-links them through repo-sync (their data stays
/// in `.roots/`), and stray repositories at the workspace root are
/// intentionally left alone (they are not projects).
///
/// Returns the number of repositories migrated (0 or 1). `Err` is returned
/// only on an IO failure mid-move; a missing workspace or an already-migrated
/// layout is `Ok(0)`.
pub fn migrate_workspace_layout(workspace_root: &Path) -> Result<usize, std::io::Error> {
    let legacy = workspace_root.join(LEGACY_REPOSITORY_NAME);
    let target = projects_dir(workspace_root).join(LEGACY_REPOSITORY_NAME);

    // Only a real repository still at the legacy path is migrated; an absent
    // path or a symlink (already migrated) is a no-op.
    if legacy.is_symlink() || !(legacy.is_dir() && legacy.join(".git").exists()) {
        return Ok(0);
    }
    if target.symlink_metadata().is_ok() {
        // A counterpart already exists: never delete data, leave both in place.
        return Ok(0);
    }
    fs::create_dir_all(projects_dir(workspace_root))?;
    fs::rename(&legacy, &target)?;
    // Compatibility symlink at the old path (best effort; a failure must not
    // lose the data that is now safely in projects/).
    let _ = std::os::unix::fs::symlink(&target, &legacy);
    Ok(1)
}

/// Runs `git <args...>` in `dir` and returns the trimmed stdout when the
/// process exits zero within `GIT_TIMEOUT`. `None` on spawn failure, timeout,
/// or non-zero exit.
fn git_stdout(dir: &Path, args: &[&str]) -> Option<String> {
    // A project checkout is session-writable: a session whose workdir is the
    // checkout can point its `.git` file at a repository of its own config,
    // so while a session owns the checkout the call runs in that session's
    // sandbox (session_owned_git); with no owning session no run can write
    // it and the guarded plain command applies.
    let mut cmd = match crate::core::git::session_owned_git(dir) {
        Ok(c) => c,
        Err(e) => {
            tracing::warn!(
                component = "workspace_layout",
                dir = %dir.display(),
                error = %e,
                action = "degraded",
                "cannot run git in the project checkout; reporting unknown"
            );
            return None;
        }
    };
    let mut child = cmd
        .args(args)
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .ok()?;
    // Register the child so the in-server zombie reaper (PID 1) can never
    // steal this git helper's exit status between the `try_wait()` polls.
    let tracked = crate::core::reaper::TrackedChild::new(child.id());
    let deadline = Instant::now() + GIT_TIMEOUT;
    let success = loop {
        let poll_status = match child.try_wait() {
            Ok(status) => status,
            Err(err) => match tracked.recover_echild(&err) {
                Some(status) => Some(status),
                None => {
                    let _ = child.kill();
                    let _ = child.wait();
                    return None;
                }
            },
        };
        if let Some(status) = poll_status {
            break status.success();
        } else if Instant::now() >= deadline {
            let _ = child.kill();
            let _ = child.wait();
            return None;
        } else {
            std::thread::sleep(Duration::from_millis(50));
        }
    };
    if !success {
        return None;
    }
    let mut buf = Vec::new();
    let mut handle = child.stdout.take()?;
    handle.read_to_end(&mut buf).ok()?;
    Some(String::from_utf8_lossy(&buf).trim().to_string())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::process::Command;

    /// Initializes an empty git repo with one initial commit.
    fn init_repo(project_dir: &Path) {
        fs::create_dir_all(project_dir).unwrap();
        let git = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(project_dir)
                .args(args)
                .status()
                .unwrap();
            assert!(status.success(), "git {args:?} failed");
        };
        git(&["init"]);
        git(&["config", "user.name", "Test"]);
        git(&["config", "user.email", "test@test.com"]);
        fs::write(project_dir.join("repo.txt"), "hello").unwrap();
        git(&["add", "."]);
        git(&["commit", "-m", "init"]);
    }

    #[test]
    fn projects_dir_under_workspace() {
        assert_eq!(
            projects_dir(Path::new("/workspace")),
            PathBuf::from("/workspace/projects")
        );
    }

    #[test]
    fn is_relative_projects_mount_cases() {
        let ws = Path::new("/workspace");
        assert!(is_relative_projects_mount(ws, Path::new("/workspace/app")));
        assert!(is_relative_projects_mount(ws, Path::new("/workspace/app/")));
        // Deeper relative path: not a single component.
        assert!(!is_relative_projects_mount(
            ws,
            Path::new("/workspace/sub/dir")
        ));
        // Absolute path outside the workspace.
        assert!(!is_relative_projects_mount(ws, Path::new("/data/app")));
        // The workspace root itself (no extra component).
        assert!(!is_relative_projects_mount(ws, Path::new("/workspace")));
    }

    #[test]
    fn should_list_project_rules() {
        let ws = tempfile::tempdir().unwrap();
        let ws = ws.path();
        init_repo(&ws.join(PROJECTS_DIR_NAME).join("app"));
        init_repo(&ws.join("workspace"));
        fs::create_dir_all(ws.join("scratch")).unwrap();

        assert!(should_list_project(
            "app",
            &ws.join(PROJECTS_DIR_NAME).join("app")
        ));
        // A pre-existing workspace repository is listed like any other.
        assert!(should_list_project("workspace", &ws.join("workspace")));
        // Scratch / non-repository directories are not listed.
        assert!(!should_list_project("scratch", &ws.join("scratch")));
        // The projects dir itself is not a project by name.
        assert!(!should_list_project(
            PROJECTS_DIR_NAME,
            &ws.join(PROJECTS_DIR_NAME)
        ));
    }

    #[test]
    fn migrate_moves_legacy_default_repo_and_links_back() {
        let ws = tempfile::tempdir().unwrap();
        let ws = ws.path();
        fs::create_dir_all(ws).unwrap();
        init_repo(&ws.join("workspace"));
        // A stray git repo at the root: must NOT be moved (it is not a
        // project, and the default migration only touches the default repo).
        init_repo(&ws.join("stray"));

        let migrated = migrate_workspace_layout(ws).unwrap();
        assert_eq!(migrated, 1);

        // The default repo moved into projects/, old path now a symlink.
        assert!(ws.join("projects").join("workspace").join(".git").exists());
        assert!(
            ws.join("projects")
                .join("workspace")
                .join("repo.txt")
                .exists(),
            "the default repo's data must follow the move"
        );
        assert!(
            ws.join("workspace").is_symlink(),
            "old default path must be a symlink"
        );
        // The stray repo is left exactly where it was.
        assert!(ws.join("stray").is_dir(), "stray repo must not be moved");
        assert!(!ws.join("projects").join("stray").exists());
        // Idempotent: a second run migrates nothing.
        assert_eq!(migrate_workspace_layout(ws).unwrap(), 0);
    }

    #[test]
    fn migrate_is_noop_when_default_absent_or_already_migrated() {
        let ws = tempfile::tempdir().unwrap();
        let ws = ws.path();
        fs::create_dir_all(ws).unwrap();
        // Absent default: no-op.
        assert_eq!(migrate_workspace_layout(ws).unwrap(), 0);

        // Already migrated (only a compat symlink at the old path): no-op.
        fs::create_dir_all(ws.join("projects").join("workspace")).unwrap();
        std::os::unix::fs::symlink(ws.join("projects").join("workspace"), ws.join("workspace"))
            .unwrap();
        assert_eq!(migrate_workspace_layout(ws).unwrap(), 0);
    }

    #[test]
    fn project_source_reports_created_in_workspace_for_originless() {
        let ws = tempfile::tempdir().unwrap();
        let ws = ws.path();
        init_repo(&ws.join("local"));
        assert_eq!(
            project_source(&ws.join("local")),
            "created in the workspace"
        );
    }

    #[test]
    fn project_source_strips_credentials_from_origin() {
        let ws = tempfile::tempdir().unwrap();
        let ws = ws.path();
        init_repo(&ws.join("origin-repo"));
        let git = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(ws.join("origin-repo"))
                .args(args)
                .status()
                .unwrap();
            assert!(status.success(), "git {args:?} failed");
        };
        git(&[
            "remote",
            "add",
            "origin",
            "https://user:tok@example.com/o/r.git",
        ]);
        assert_eq!(
            project_source(&ws.join("origin-repo")),
            "https://example.com/o/r.git"
        );
    }
}
