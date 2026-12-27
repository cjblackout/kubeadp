//! Where the contexts, sessions and jobs of a project live in the workspace.
//!
//! ```text
//! <workspace>/<project>/contexts/<context>   clean copy of a repository
//! <workspace>/<project>/sessions/<id>        worktree of a session
//! <workspace>/<project>/jobs/<id>            worktree of a job
//! ```
//!
//! A repository is named by its key `<project>/<context>`. A name without a
//! slash is a repository of an earlier release: its checkout lies in
//! `<workspace>/projects/<name>` or `<workspace>/<name>`, the worktrees of its
//! jobs in `<workspace>/<jobs_dir_name>/<name>/<id>`. Runs of that kind keep
//! their paths, so an upgrade moves nothing that a run has written.
//!
//! [`migrate_workspace_layout`] moves the default repository of a still older
//! workspace (`<workspace>/workspace`) below `projects/`.

use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::{Duration, Instant};

/// The folder of the checkouts of an earlier release.
pub const PROJECTS_DIR_NAME: &str = "projects";

/// The folders of a project.
pub const CONTEXTS_DIR: &str = "contexts";
pub const SESSIONS_DIR: &str = "sessions";
pub const JOBS_DIR: &str = "jobs";

/// The project and the context a repository key names, `None` for the bare name
/// of an earlier release.
pub fn split_key(key: &str) -> Option<(&str, &str)> {
    key.split_once('/')
}

/// Whether `key` names a repository: one or two plain path components. It
/// becomes part of paths, so nothing else may reach them.
pub fn is_valid_key(key: &str) -> bool {
    let plain = |s: &str| {
        !s.is_empty()
            && !s.starts_with('.')
            && !s.contains(['/', '\\', '\0'])
            && !s.chars().any(char::is_whitespace)
    };
    match split_key(key) {
        Some((project, context)) => plain(project) && plain(context),
        None => plain(key),
    }
}

/// The worktree of the job `id` that runs on the repository `key`.
pub fn job_worktree(config: &crate::core::config::Config, key: &str, id: &str) -> PathBuf {
    match split_key(key) {
        Some((project, _)) => config.workspace_root.join(project).join(JOBS_DIR).join(id),
        None => config
            .workspace_root
            .join(&config.jobs_dir_name)
            .join(key)
            .join(id),
    }
}

/// The run a path belongs to, by the place alone.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum RunPlace {
    /// The worktree of a job. `key` is the repository of an earlier release,
    /// which is part of the path; the present layout names the project only.
    Job {
        id: String,
        project: Option<String>,
        key: Option<String>,
    },
    /// The worktree or working directory of a session.
    Session,
}

/// The place `path` lies in, `None` when no run can write it. Both sides are
/// resolved, so a link does not hide the place it leads to.
pub fn run_place(config: &crate::core::config::Config, path: &Path) -> Option<RunPlace> {
    let resolve = |p: &Path| p.canonicalize().unwrap_or_else(|_| p.to_path_buf());
    let path = resolve(path);
    let part = |p: &Path, n: usize| -> Option<String> {
        Some(p.components().nth(n)?.as_os_str().to_str()?.to_string())
    };
    let legacy_jobs = resolve(&config.workspace_root.join(&config.jobs_dir_name));
    if let Ok(rest) = path.strip_prefix(&legacy_jobs) {
        return Some(RunPlace::Job {
            id: part(rest, 1).unwrap_or_default(),
            project: None,
            key: part(rest, 0),
        });
    }
    let rest = path
        .strip_prefix(resolve(&config.workspace_root))
        .ok()?
        .to_path_buf();
    let first = part(&rest, 0)?;
    if first == SESSIONS_DIR {
        return Some(RunPlace::Session);
    }
    if first.starts_with('.') || first == PROJECTS_DIR_NAME {
        return None;
    }
    match part(&rest, 1)?.as_str() {
        JOBS_DIR => Some(RunPlace::Job {
            id: part(&rest, 2).unwrap_or_default(),
            project: Some(first),
            key: None,
        }),
        SESSIONS_DIR => Some(RunPlace::Session),
        _ => None,
    }
}

/// The folders whose content belongs to runs: `jobs` and `sessions` of every
/// project. The operator creates them at the start of the pod.
pub fn run_dirs(workspace_root: &Path) -> Vec<PathBuf> {
    let mut dirs: Vec<PathBuf> = fs::read_dir(workspace_root)
        .into_iter()
        .flatten()
        .flatten()
        .filter(|e| !e.file_name().to_string_lossy().starts_with('.') && !e.path().is_symlink())
        .filter(|e| e.path().join(CONTEXTS_DIR).is_dir())
        .flat_map(|e| [e.path().join(JOBS_DIR), e.path().join(SESSIONS_DIR)])
        .filter(|d| d.is_dir())
        .collect();
    dirs.sort();
    dirs
}

/// The keys of all repositories of the workspace with their checkouts. The name
/// an earlier release used is left out where it leads to a listed checkout.
pub fn repositories(workspace_root: &Path) -> Vec<(String, PathBuf)> {
    let entries = |dir: &Path| -> Vec<(String, PathBuf)> {
        fs::read_dir(dir)
            .into_iter()
            .flatten()
            .flatten()
            .map(|e| (e.file_name().to_string_lossy().into_owned(), e.path()))
            .filter(|(name, _)| !name.starts_with('.'))
            .collect()
    };
    let is_repo = |p: &Path| p.is_dir() && p.join(".git").exists();
    let mut found: Vec<(String, PathBuf)> = Vec::new();
    for (project, dir) in entries(workspace_root) {
        if project == PROJECTS_DIR_NAME || project == SESSIONS_DIR || dir.is_symlink() {
            continue;
        }
        for (context, checkout) in entries(&dir.join(CONTEXTS_DIR)) {
            if is_repo(&checkout) {
                found.push((format!("{project}/{context}"), checkout));
            }
        }
    }
    let keyed: std::collections::HashSet<PathBuf> = found
        .iter()
        .filter_map(|(_, p)| p.canonicalize().ok())
        .collect();
    for (name, checkout) in entries(&projects_dir(workspace_root)) {
        if is_repo(&checkout) && checkout.canonicalize().is_ok_and(|p| !keyed.contains(&p)) {
            found.push((name, checkout));
        }
    }
    found.sort();
    found
}

/// Internal name of the legacy default repository, kept only for the one-time
/// migration of a pre-upgrade (`<workspace>/workspace`) checkout.
const LEGACY_REPOSITORY_NAME: &str = "workspace";

/// Hard cap for one `git` lookup, mirroring the `projects` command.
const GIT_TIMEOUT: Duration = Duration::from_secs(4);

/// Resolved path of the `projects/` directory of a workspace.
pub fn projects_dir(workspace_root: &Path) -> PathBuf {
    workspace_root.join(PROJECTS_DIR_NAME)
}

/// The checkout of the repository `key`.
pub fn project_checkout(workspace_root: &Path, key: &str) -> PathBuf {
    if let Some((project, context)) = split_key(key) {
        return workspace_root
            .join(project)
            .join(CONTEXTS_DIR)
            .join(context);
    }
    let checkout = projects_dir(workspace_root).join(key);
    if checkout.exists() {
        checkout
    } else {
        workspace_root.join(key)
    }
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

    fn config(ws: &Path) -> crate::core::config::Config {
        crate::core::config::Config {
            workspace_root: ws.to_path_buf(),
            jobs_dir_name: ".agent-jobs".to_string(),
            ..Default::default()
        }
    }

    #[test]
    fn a_key_names_the_places_of_its_project() {
        let ws = Path::new("/w");
        let cfg = config(ws);
        assert_eq!(
            project_checkout(ws, "shop/web"),
            Path::new("/w/shop/contexts/web")
        );
        assert_eq!(
            job_worktree(&cfg, "shop/web", "a1"),
            Path::new("/w/shop/jobs/a1")
        );
        assert_eq!(
            job_worktree(&cfg, "web", "a1"),
            Path::new("/w/.agent-jobs/web/a1")
        );
        for key in ["shop/web", "web", "my.repo/a_b-c"] {
            assert!(is_valid_key(key), "{key}");
        }
        for key in [
            "", "/web", "shop/", "a/b/c", "..", "shop/..", "../x", ".git/x", "a b/c",
        ] {
            assert!(!is_valid_key(key), "{key}");
        }
    }

    #[test]
    fn a_path_names_the_run_it_belongs_to() {
        let tmp = tempfile::tempdir().unwrap();
        let ws = tmp.path();
        let cfg = config(ws);
        let job = |id: &str, project: Option<&str>, key: Option<&str>| {
            Some(RunPlace::Job {
                id: id.to_string(),
                project: project.map(str::to_string),
                key: key.map(str::to_string),
            })
        };
        assert_eq!(
            run_place(&cfg, &ws.join("shop/jobs/a1/src")),
            job("a1", Some("shop"), None)
        );
        assert_eq!(
            run_place(&cfg, &ws.join(".agent-jobs/web/a1")),
            job("a1", None, Some("web"))
        );
        for session in ["shop/sessions/b2", "sessions/homelab"] {
            assert_eq!(run_place(&cfg, &ws.join(session)), Some(RunPlace::Session));
        }
        // Repositories may be called like a folder of runs.
        for other in [
            "shop/contexts/jobs",
            "shop/contexts/jobs/jobs/x",
            ".roots/shop/jobs",
            "projects/jobs",
            "scratch",
        ] {
            assert_eq!(run_place(&cfg, &ws.join(other)), None, "{other}");
        }
        // A link leads to the place behind it.
        fs::create_dir_all(ws.join("shop/jobs/a1")).unwrap();
        std::os::unix::fs::symlink(ws.join("shop/jobs/a1"), ws.join("alias")).unwrap();
        assert_eq!(
            run_place(&cfg, &ws.join("alias")),
            job("a1", Some("shop"), None)
        );
    }

    #[test]
    fn an_old_name_of_a_listed_repository_is_left_out() {
        let tmp = tempfile::tempdir().unwrap();
        let ws = tmp.path();
        init_repo(&ws.join("shop/contexts/web"));
        init_repo(&ws.join("shop/jobs/a1"));
        fs::create_dir_all(ws.join("shop/contexts/notes")).unwrap();
        fs::create_dir_all(ws.join("shop/sessions")).unwrap();
        init_repo(&ws.join("projects/old"));
        init_repo(&ws.join("stray"));
        std::os::unix::fs::symlink(ws.join("shop/contexts/web"), ws.join("projects/web")).unwrap();
        let keys: Vec<String> = repositories(ws).into_iter().map(|(k, _)| k).collect();
        assert_eq!(keys, ["old", "shop/web"]);
        assert_eq!(
            run_dirs(ws),
            [ws.join("shop/jobs"), ws.join("shop/sessions")]
        );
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
