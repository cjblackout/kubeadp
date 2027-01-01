//! The repository of a session: a copy of its own in the folder of the
//! session, on the branch `session/<id>`.
//!
//! The copy borrows the history from the source repo-sync maintains
//! ([`crate::core::source`]) and holds what the session adds. The session has
//! all of git in it, and nothing it does there reaches the source or another
//! run. New commits of the Git server are passed on as `origin/*`; branches and
//! files change only when the session takes them over.

use std::path::Path;
use std::process::Command;

use anyhow::{bail, Context, Result};

use super::config::{SessionConfig, SessionRepository};
use crate::core::config::Config;
use crate::core::source;
use crate::core::workspace_layout::project_checkout;

/// How often the source is looked at for commits to pass on.
pub const PASS_ON_INTERVAL: std::time::Duration = std::time::Duration::from_secs(15);

/// Suffix of the note file the session-clone init container writes next to
/// the session workdir when it changed the session's repository (the kept
/// folder of a changed url, or a blocked ref change). The daemon reads it at
/// every session start and never deletes it; the init container of a fresh
/// clone removes it.
pub const REPO_NOTE_SUFFIX: &str = "kubeadp-repo-note";

/// Reads the one-line note next to the session workdir (the file named after
/// the workdir plus [`REPO_NOTE_SUFFIX`]). `None` when the file is absent,
/// empty, or unreadable: the absence of a note is not an error.
pub fn read_repo_note(workdir: &Path) -> Option<String> {
    let file_name = workdir.file_name()?.to_str()?;
    let path = workdir
        .parent()?
        .join(format!("{file_name}.{REPO_NOTE_SUFFIX}"));
    let content = std::fs::read_to_string(path).ok()?;
    let line = content.lines().next()?.trim().to_string();
    if line.is_empty() {
        None
    } else {
        Some(line)
    }
}

fn run(mut cmd: Command, what: &str) -> Result<String> {
    let out = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("failed to run git {what}"))?;
    if !out.status.success() {
        bail!(
            "git {what} failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

/// Creates the copy of a session that has none yet. It is made beside the
/// folder and renamed into place, so an interrupted start leaves no half copy.
pub fn prepare(config: &Config, session: &SessionConfig) -> Result<()> {
    let Some(repository) = &session.repository else {
        return Ok(());
    };
    let workdir = &session.workdir;
    if workdir.join(".git").exists() {
        return Ok(());
    }
    let parent = workdir
        .parent()
        .context("the folder of the session has no parent")?;
    std::fs::create_dir_all(parent)
        .with_context(|| format!("failed to create {}", parent.display()))?;
    let building = tempfile::Builder::new()
        .prefix(".new-session-")
        .tempdir_in(parent)
        .with_context(|| format!("failed to write in {}", parent.display()))?;
    create_copy(config, repository, building.path())?;
    // Replaces an empty folder; one with files is refused and stays as it is.
    std::fs::rename(building.path(), workdir).with_context(|| {
        format!(
            "{} exists without a repository, but is not empty",
            workdir.display()
        )
    })?;
    let _ = building.into_path();
    Ok(())
}

fn create_copy(config: &Config, repository: &SessionRepository, dir: &Path) -> Result<()> {
    let checkout = project_checkout(&config.workspace_root, &repository.key);
    let git = |args: &[&str]| -> Result<String> {
        // No run has started in the folder yet.
        let mut cmd = crate::core::git::fresh_worktree_git(dir)?;
        cmd.args(args);
        run(cmd, args.first().copied().unwrap_or_default())
    };
    let in_checkout = |args: &[&str]| -> Result<String> {
        let mut cmd = crate::core::git::hardened_git(&checkout)?;
        cmd.args(args);
        run(cmd, args.first().copied().unwrap_or_default())
    };
    if !checkout.join(".git").exists() {
        bail!(
            "the repository '{}' is not available at {}",
            repository.key,
            checkout.display()
        );
    }
    // The rights of a temporary folder are for its owner only.
    std::fs::set_permissions(dir, std::os::unix::fs::PermissionsExt::from_mode(0o775))?;
    git(&["init", "-q"])?;
    let origin = in_checkout(&["remote", "get-url", "origin"]);
    if let Ok(origin) = &origin {
        let origin = crate::core::repos::strip_url_userinfo(origin);
        git(&["remote", "add", "origin", &origin])?;
    }
    match source::git_dir(&config.workspace_root, &checkout) {
        Some(source) => {
            let answer = source::request_refresh(&source, source::REFRESH_TIMEOUT)?;
            if answer != source::Refresh::Done {
                tracing::warn!(
                    component = "session",
                    repository = %repository.key,
                    error = ?answer,
                    action = "degraded",
                    "the repository could not be refreshed; the session starts from its last state"
                );
            }
            source::borrow_objects(&dir.join(".git"), &source)?;
            let args = source::pass_on_args(&source);
            git(&args.iter().map(String::as_str).collect::<Vec<_>>())?;
        }
        // Created in the workspace, for a project without repositories.
        None => {
            crate::core::source::require_checkout(
                &config.workspace_root,
                &repository.key,
                &checkout,
            )?;
            let from = checkout.to_string_lossy();
            git(&["fetch", "-q", &from, "+refs/heads/*:refs/remotes/origin/*"])?;
        }
    }
    let base = match repository.base_branch.as_deref().filter(|b| !b.is_empty()) {
        Some(branch) => format!("refs/remotes/origin/{branch}"),
        None => in_checkout(&["rev-parse", "HEAD"])?,
    };
    git(&[
        "checkout",
        "-q",
        "--no-track",
        "-b",
        &repository.branch,
        &base,
    ])
    .with_context(|| format!("the session cannot start from '{base}'"))?;
    crate::core::contexts::populate_submodules_from_checkout(dir, &checkout)?;
    Ok(())
}

/// Removes the copy of a deleted session. Only a folder at the place of a
/// session, `<workspace>/<project>/sessions/<id>`, is removed.
pub fn remove(config: &Config, session: &SessionConfig) -> Result<()> {
    let Some(repository) = &session.repository else {
        return Ok(());
    };
    let Some((project, _)) = crate::core::workspace_layout::split_key(&repository.key) else {
        return Ok(());
    };
    let sessions = config
        .workspace_root
        .join(project)
        .join(crate::core::workspace_layout::SESSIONS_DIR);
    let workdir = &session.workdir;
    if workdir.parent() != Some(sessions.as_path()) || workdir.file_name().is_none() {
        bail!("{} is not the folder of a session", workdir.display());
    }
    match std::fs::remove_dir_all(workdir) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => {
            Err(e).with_context(|| format!("failed to remove {}", workdir.display()))
        }
        _ => Ok(()),
    }
}

/// The state of the branches of the source, to notice new commits.
fn source_state(config: &Config, key: &str) -> Option<(std::path::PathBuf, String)> {
    let checkout = project_checkout(&config.workspace_root, key);
    let source = source::git_dir(&config.workspace_root, &checkout)?;
    let mut cmd = crate::core::git::hardened_git(&checkout).ok()?;
    cmd.args([
        "for-each-ref",
        "--format=%(refname) %(objectname)",
        "refs/remotes/origin",
    ]);
    Some((source, run(cmd, "for-each-ref").ok()?))
}

/// Passes new commits on to the sessions. `passed` holds what each session has
/// received; the caller keeps it between the rounds.
pub fn pass_on(
    config: &Config,
    sessions: &[SessionConfig],
    passed: &mut std::collections::HashMap<String, String>,
) {
    passed.retain(|name, _| sessions.iter().any(|s| &s.name == name));
    let mut states = std::collections::HashMap::new();
    for session in sessions {
        let Some(repository) = &session.repository else {
            continue;
        };
        if !session.workdir.join(".git").is_dir() {
            continue;
        }
        let state = states
            .entry(repository.key.clone())
            .or_insert_with(|| source_state(config, &repository.key));
        let Some((source, refs)) = state else {
            continue;
        };
        if passed.get(&session.name) == Some(refs) {
            continue;
        }
        let done = crate::core::git::pass_on_git(config, &session.workdir, source)
            .and_then(|cmd| run(cmd, "fetch"));
        match done {
            Ok(_) => {
                crate::logging::succeeded(&format!("session-pass-on:{}", session.name));
                passed.insert(session.name.clone(), refs.clone());
            }
            // The session may hold a lock at the moment; the next round tries
            // again.
            Err(e) => {
                let key = format!("session-pass-on:{}", session.name);
                let error = format!("{e:#}");
                let decision = crate::logging::rate_check(
                    &key,
                    &crate::logging::FailureContext {
                        component: "session",
                        msg: "new commits could not be passed on",
                        object_name: Some(&session.name),
                        ..Default::default()
                    },
                    &error,
                );
                if decision.should_log {
                    tracing::warn!(
                        component = "session",
                        session = %session.name,
                        error = %error,
                        action = "retry",
                        "new commits could not be passed on"
                    );
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn read_repo_note_absent_empty_and_one_line() {
        let dir = tempfile::tempdir().unwrap();
        let workdir = dir.path().join("sessions").join("s1");
        std::fs::create_dir_all(&workdir).unwrap();

        // No note file at all.
        assert_eq!(read_repo_note(&workdir), None);

        // An empty or whitespace-only note is absent.
        let note = workdir.parent().unwrap().join("s1.kubeadp-repo-note");
        std::fs::write(&note, "\n").unwrap();
        assert_eq!(read_repo_note(&workdir), None);

        // The one line the init container wrote.
        std::fs::write(&note, "ref-applied feat\n").unwrap();
        assert_eq!(
            read_repo_note(&workdir).as_deref(),
            Some("ref-applied feat")
        );
    }
}
