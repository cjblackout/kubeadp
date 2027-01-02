//! `projects` -- read-only introspection of the project checkouts that
//! `start <PROJECT>` accepts: every entry of the workspace `projects`
//! directory that is a git repository, with per-repo git freshness and
//! jobs-database counters.
//!
//! Repositories live under `<workspace>/projects/<name>`. Stray git
//! directories that sit directly in the workspace root are not listed, and
//! the empty default repository (created for jobs without a project) is
//! excluded from the listing even though its internal name is still
//! accepted by `start`/`jobs`.
//!
//! The command never fails because one field cannot be read: each `git`
//! call runs with a short hard timeout, and any spawn failure, timeout, or
//! non-zero exit is reported as `unknown` for that field only.

use std::collections::{BTreeSet, HashMap};
use std::fs;
use std::io::Read;
use std::path::Path;
use std::process::Stdio;
use std::time::{Duration, Instant};

use anyhow::Result;
use serde_json::json;

use crate::core::args::ProjectsArgs;
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobStatus};
use crate::core::output::CommandOutput;
use crate::core::source::place_taken_reasons;
use crate::core::workspace_layout::{is_valid_key, project_checkout, project_source, repositories};
/// Hard cap for one `git` lookup. The commands issue only local operations
/// (`rev-parse`, `log -1`), so a few seconds is a wide margin over any
/// healthy run while still bounding a hung git (network remote, NFS stall).
const GIT_TIMEOUT: Duration = Duration::from_secs(4);

const POLL_INTERVAL: Duration = Duration::from_millis(50);

/// Placeholder reported when a field cannot be determined.
const UNKNOWN: &str = "unknown";

const SHALLOW_NOTE: &str =
    "shallow clones: only the checked-out branch exists; --ref <other-branch> will not resolve";

/// Runs `git <args...>` in `dir` and returns the trimmed stdout when the
/// process exits zero within `GIT_TIMEOUT`. Returns `None` on spawn
/// failure, timeout, or non-zero exit -- the caller reports `unknown` for
/// the affected field and never fails the whole command.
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
                component = "projects",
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
    // steal this git helper's exit status between the `try_wait()` polls; on
    // the rare TOCTOU ECHILD the status is handed back from the reaper's
    // stash and we use its real success flag instead of treating it as a failure.
    let tracked = crate::core::reaper::TrackedChild::new(child.id());
    let deadline = Instant::now() + GIT_TIMEOUT;
    let success = loop {
        // Recover an ECHILD (the reaper won the TOCTOU race) into the child's
        // real status; otherwise keep the original graceful degradation.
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
        } else {
            if Instant::now() >= deadline {
                let _ = child.kill();
                let _ = child.wait();
                return None;
            }
            std::thread::sleep(POLL_INTERVAL);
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

/// Checkout branch: the symbolic ref HEAD points at, `(detached)` when HEAD
/// itself is the result of `rev-parse --abbrev-ref HEAD`, `unknown` when the
/// lookup failed (e.g. a repo with no commits yet).
fn branch_name(dir: &Path) -> String {
    match git_stdout(dir, &["rev-parse", "--abbrev-ref", "HEAD"]).as_deref() {
        Some("HEAD") => "(detached)".to_string(),
        Some(name) if !name.is_empty() => name.to_string(),
        _ => UNKNOWN.to_string(),
    }
}

/// `(short sha, committer date ISO, subject)` from `git log -1`, or
/// `unknown`/empty/empty when the lookup failed. The subject is the last
/// `|`-split piece so subjects containing `|` survive.
fn head_info(dir: &Path) -> (String, String, String) {
    let line = git_stdout(dir, &["log", "-1", "--format=%h|%cI|%s"]);
    let fields: Option<Vec<String>> = line
        .as_deref()
        .map(|l| -> Vec<String> { l.splitn(3, '|').map(str::to_string).collect() })
        .filter(|f| f.len() == 3);
    match fields {
        Some(f) => (f[0].clone(), f[1].clone(), f[2].clone()),
        None => (UNKNOWN.to_string(), String::new(), String::new()),
    }
}

fn is_shallow(dir: &Path) -> bool {
    git_stdout(dir, &["rev-parse", "--is-shallow-repository"]).as_deref() == Some("true")
}

/// mtime of the canonicalized checkout directory (git-sync replaces the
/// directory on each sync, so the mtime tracks freshness), formatted as a
/// UTC wall-clock string. `unknown` when it cannot be determined.
fn checked_out_at(dir: &Path) -> String {
    let mtime = fs::canonicalize(dir)
        .ok()
        .and_then(|canon| fs::metadata(&canon).and_then(|m| m.modified()).ok())
        .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok());
    mtime
        .and_then(|d| {
            chrono::DateTime::<chrono::Utc>::from_timestamp(d.as_secs() as i64, d.subsec_nanos())
        })
        .map(|dt| dt.format("%Y-%m-%d %H:%M:%S").to_string())
        .unwrap_or_else(|| UNKNOWN.to_string())
}

struct ProjectRow {
    name: String,
    path: String,
    source: String,
    branch: String,
    head: String,
    head_date: String,
    head_subject: String,
    shallow: bool,
    checked_out_at: String,
    jobs_running: u64,
    jobs_total: u64,
    /// Reason a repository has no checkout yet; empty when it is present.
    note: String,
}

/// `(running, total)` job counts per project from the jobs database.
fn job_counters(config: &Config) -> Result<HashMap<String, (u64, u64)>> {
    let mut counters: HashMap<String, (u64, u64)> = HashMap::new();
    for meta in list_jobs(&config.state_root, None)? {
        let running = compute_status(&meta, &config.state_root) == JobStatus::Running;
        let entry = counters.entry(meta.project.clone()).or_insert((0, 0));
        entry.1 += 1;
        if running {
            entry.0 += 1;
        }
    }
    Ok(counters)
}

/// Branches of a single project checkout.
#[derive(Debug, Clone, serde::Serialize, PartialEq, Eq)]
pub struct ProjectBranches {
    pub branches: Vec<String>,
    pub default: String,
}

/// Lists the local and origin remote branches of the repository `name` (its
/// key), or `None` when the name is invalid or no git repository exists there.
pub fn branches_for_project(config: &Config, name: &str) -> Option<ProjectBranches> {
    if !is_valid_key(name) {
        return None;
    }
    let dir = project_checkout(&config.workspace_root, name);
    if !dir.is_dir() || !dir.join(".git").exists() {
        return None;
    }

    let mut set = BTreeSet::new();
    if let Some(local) = git_stdout(
        &dir,
        &["for-each-ref", "--format=%(refname:short)", "refs/heads"],
    ) {
        for line in local.lines().map(str::trim).filter(|l| !l.is_empty()) {
            set.insert(line.to_string());
        }
    }
    if let Some(remote) = git_stdout(
        &dir,
        &[
            "for-each-ref",
            "--format=%(refname:short)",
            "refs/remotes/origin",
        ],
    ) {
        for line in remote.lines().map(str::trim).filter(|l| !l.is_empty()) {
            if line == "origin/HEAD" || line == "HEAD" {
                continue;
            }
            let stripped = line.strip_prefix("origin/").unwrap_or(line);
            if !stripped.is_empty() {
                set.insert(stripped.to_string());
            }
        }
    }

    let default = git_stdout(
        &dir,
        &["symbolic-ref", "--short", "refs/remotes/origin/HEAD"],
    )
    .map(|s| s.strip_prefix("origin/").unwrap_or(&s).to_string())
    .filter(|s| !s.is_empty() && s != "HEAD")
    .or_else(|| {
        git_stdout(&dir, &["rev-parse", "--abbrev-ref", "HEAD"])
            .filter(|s| !s.is_empty() && s != "HEAD")
    })
    .unwrap_or_default();

    Some(ProjectBranches {
        branches: set.into_iter().collect(),
        default,
    })
}

pub fn run(config: &Config, _args: &ProjectsArgs) -> Result<CommandOutput> {
    let counters = job_counters(config)?;
    let mut rows: Vec<ProjectRow> = Vec::new();
    for (name, dir) in repositories(&config.workspace_root) {
        let (head, head_date, head_subject) = head_info(&dir);
        let (jobs_running, jobs_total) = counters.get(&name).copied().unwrap_or((0, 0));
        rows.push(ProjectRow {
            path: dir.display().to_string(),
            source: project_source(&dir),
            name,
            branch: branch_name(&dir),
            head,
            head_date,
            head_subject,
            shallow: is_shallow(&dir),
            checked_out_at: checked_out_at(&dir),
            jobs_running,
            jobs_total,
            note: String::new(),
        });
    }
    // A repository whose checkout could not be made yet is reported too, with
    // the reason the marker holds, so the control plane can name it.
    let mut seen: std::collections::HashSet<String> = rows.iter().map(|r| r.name.clone()).collect();
    for (name, reason) in place_taken_reasons(&config.workspace_root) {
        if !seen.insert(name.clone()) {
            continue;
        }
        let checkout = project_checkout(&config.workspace_root, &name)
            .display()
            .to_string();
        rows.push(ProjectRow {
            name,
            path: checkout,
            source: String::new(),
            branch: String::new(),
            head: String::new(),
            head_date: String::new(),
            head_subject: String::new(),
            shallow: false,
            checked_out_at: String::new(),
            jobs_running: 0,
            jobs_total: 0,
            note: reason,
        });
    }
    rows.sort_by(|a, b| a.name.cmp(&b.name));

    let mut output = CommandOutput::new(json!({ "projects": [] }));
    if rows.is_empty() {
        output.push_out(format!(
            "No repositories found under {}",
            config.workspace_root.display()
        ));
        return Ok(output);
    }

    let name_w = rows
        .iter()
        .map(|r| r.name.chars().count())
        .max()
        .unwrap_or(0)
        .max(7);
    let branch_w = rows
        .iter()
        .map(|r| r.branch.chars().count())
        .max()
        .unwrap_or(0)
        .max(6);
    let head_w = rows
        .iter()
        .map(|r| r.head.chars().count())
        .max()
        .unwrap_or(0)
        .max(4);

    output.push_out(format!(
        "{:<nw$} {:<bw$} {:<hw$} {:<19} JOBS",
        "PROJECT",
        "BRANCH",
        "HEAD",
        "LAST SYNC",
        nw = name_w,
        bw = branch_w,
        hw = head_w
    ));
    for r in &rows {
        let synced = if r.head_date.is_empty() {
            UNKNOWN.to_string()
        } else {
            r.head_date.clone()
        };
        output.push_out(format!(
            "{:<nw$} {:<bw$} {:<hw$} {:<19} {}/{}",
            r.name,
            r.branch,
            r.head,
            synced,
            r.jobs_running,
            r.jobs_total,
            nw = name_w,
            bw = branch_w,
            hw = head_w
        ));
    }
    if rows.iter().any(|r| r.shallow) {
        output.push_out(SHALLOW_NOTE.to_string());
    }

    let entries_json: Vec<serde_json::Value> = rows
        .iter()
        .map(|r| {
            json!({
                "name": r.name,
                "path": r.path,
                "source": r.source,
                "branch": r.branch,
                "head": r.head,
                "head_date": r.head_date,
                "head_subject": r.head_subject,
                "shallow": r.shallow,
                "checked_out_at": r.checked_out_at,
                "jobs_running": r.jobs_running,
                "jobs_total": r.jobs_total,
                "note": r.note,
            })
        })
        .collect();
    output.data["projects"] = json!(entries_json);

    Ok(output)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::job::{ensure_state_store, JobMetadata};
    use std::path::PathBuf;
    use std::process::Command;

    /// Initializes an empty git repo with one initial commit (same
    /// convention as `init_fixture_repo` in start.rs).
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

    fn save_job(state_root: &Path, job_id: &str, project: &str) {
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
            created_at: chrono::Utc::now(),
            worktree_path: PathBuf::from("/tmp/missing-wt"),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();
    }

    fn make_config(temp: &tempfile::TempDir, workspace: &Path) -> Config {
        let state_dir = temp.path().join("state");
        ensure_state_store(&state_dir).unwrap();
        Config {
            repos_root: workspace.to_path_buf().join(".agent-repos"),
            workspace_root: workspace.to_path_buf(),
            state_root: state_dir,
            ..Default::default()
        }
    }

    fn entry<'a>(projects: &'a [serde_json::Value], name: &str) -> &'a serde_json::Value {
        projects
            .iter()
            .find(|v| v["name"].as_str() == Some(name))
            .unwrap_or_else(|| panic!("no project entry named '{name}' in {:?}", projects))
    }

    #[test]
    fn test_projects_lists_repos_with_freshness_and_jobs() {
        let temp = tempfile::tempdir().unwrap();
        let workspace = temp.path().join("workspace");
        let projects = workspace.join("projects");
        fs::create_dir_all(&projects).unwrap();

        // Two real repos and a symlink to one, all inside the projects
        // directory. A stray repo at the workspace root and the empty default
        // repository are NOT listed: projects come from the projects
        // directory only.
        init_repo(&projects.join("alpha"));
        init_repo(&projects.join("beta"));
        #[cfg(unix)]
        std::os::unix::fs::symlink(projects.join("beta"), projects.join("beta-link")).unwrap();
        init_repo(&workspace.join("stray"));
        init_repo(&workspace.join("workspace")); // the empty default repository
        fs::create_dir_all(projects.join("plain")).unwrap();
        fs::write(projects.join("notes.txt"), "not a dir").unwrap();

        // Two jobs for alpha (no live PID -> none of them Running), none for
        // beta, one for a project that is not a checkout, and one for the
        // default repository (which is still accepted but not listed).
        let config = make_config(&temp, &workspace);
        save_job(&config.state_root, "prjjob01", "alpha");
        save_job(&config.state_root, "prjjob02", "alpha");
        save_job(&config.state_root, "prjjob03", "ghost");
        save_job(&config.state_root, "prjjob04", "workspace");

        let out = run(&config, &ProjectsArgs {}).unwrap();

        let projects_json = out.data["projects"]
            .as_array()
            .unwrap_or_else(|| panic!("payload must carry a projects array, got {:?}", out.data));
        let names: Vec<&str> = projects_json
            .iter()
            .map(|v| v["name"].as_str().unwrap())
            .collect();
        assert_eq!(
            names,
            ["alpha", "beta", "beta-link"],
            "only git dirs (or symlinks to them) in the projects directory are listed: {names:?}"
        );

        let alpha = entry(projects_json, "alpha");
        // Real commit made by init_repo: short sha, ISO committer date, subject "init".
        let head = alpha["head"].as_str().unwrap();
        assert!(
            head.len() >= 7 && !head.contains(' '),
            "short sha, got '{head}'"
        );
        assert_eq!(alpha["head_subject"].as_str().unwrap(), "init");
        assert!(
            alpha["head_date"].as_str().unwrap().contains('T'),
            "committer date must be ISO 8601, got {:?}",
            alpha["head_date"]
        );
        // Committed repo: branch is a real symbolic ref, not unknown.
        assert!(
            alpha["branch"].as_str().unwrap() != UNKNOWN,
            "branch of a committed repo must be resolved"
        );
        assert!(
            !alpha["shallow"].as_bool().unwrap(),
            "plain repos are not shallow"
        );
        assert_ne!(
            alpha["checked_out_at"].as_str().unwrap(),
            UNKNOWN,
            "checkout dir mtime must be resolvable"
        );
        // path and source are always reported.
        assert_eq!(
            alpha["path"].as_str().unwrap(),
            projects.join("alpha").display().to_string()
        );
        assert_eq!(
            alpha["source"].as_str().unwrap(),
            "created in the workspace",
            "a repo without an origin is created in the workspace"
        );
        assert_eq!(alpha["jobs_total"].as_u64().unwrap(), 2);
        assert_eq!(alpha["jobs_running"].as_u64().unwrap(), 0);

        let beta = entry(projects_json, "beta");
        assert_eq!(beta["jobs_total"].as_u64().unwrap(), 0);
        assert_eq!(beta["jobs_running"].as_u64().unwrap(), 0);

        // Human table: aligned header, then one row per project. No shallow
        // repos here, so no note line.
        let table = out.stdout_lines.join("\n");
        assert!(
            out.stdout_lines[0].starts_with("PROJECT"),
            "header line, got: {}",
            out.stdout_lines[0]
        );
        assert!(
            out.stdout_lines[0].contains("BRANCH")
                && out.stdout_lines[0].contains("HEAD")
                && out.stdout_lines[0].ends_with("JOBS")
        );
        assert!(
            table.contains("alpha") && table.contains("beta"),
            "table rows, got:\n{table}"
        );
        assert!(
            !table.contains("plain") && !table.contains("stray"),
            "non-repo and stray entries must not appear:\n{table}"
        );
        assert!(
            !table.contains("shallow clones"),
            "no note without shallow repos"
        );
        assert_eq!(out.exit_code, 0);
    }

    #[test]
    fn test_projects_without_repositories_projects_dir_and_workspace_are_listed() {
        let temp = tempfile::tempdir().unwrap();
        let workspace = temp.path().join("workspace");
        let projects = workspace.join("projects");
        fs::create_dir_all(&projects).unwrap();
        init_repo(&projects.join("alpha"));
        // A pre-existing workspace repository in the projects directory is listed
        // like any other; the operator no longer creates or hides it.
        init_repo(&projects.join("workspace"));
        let config = make_config(&temp, &workspace);
        save_job(&config.state_root, "prjjob01", "workspace");

        let out = run(&config, &ProjectsArgs {}).unwrap();
        let projects_json = out.data["projects"].as_array().unwrap();
        let names: Vec<&str> = projects_json
            .iter()
            .map(|v| v["name"].as_str().unwrap())
            .collect();
        assert_eq!(
            names,
            ["alpha", "workspace"],
            "a pre-existing workspace repository is listed like any other: {names:?}"
        );
    }

    #[test]
    fn test_projects_empty_workspace_reports_notice() {
        let temp = tempfile::tempdir().unwrap();
        let workspace = temp.path().join("workspace");
        fs::create_dir_all(&workspace).unwrap();
        let config = make_config(&temp, &workspace);

        let out = run(&config, &ProjectsArgs {}).unwrap();
        assert_eq!(
            out.stdout_lines,
            [format!(
                "No repositories found under {}",
                workspace.display()
            )],
            "exactly one notice line for an empty workspace"
        );
        assert!(out.data["projects"].as_array().unwrap().is_empty());
        assert_eq!(out.exit_code, 0);
    }

    #[test]
    fn test_projects_missing_workspace_reports_notice() {
        let temp = tempfile::tempdir().unwrap();
        let non_existent = temp.path().join("nowhere");
        let config = make_config(&temp, &non_existent);

        let out = run(&config, &ProjectsArgs {}).unwrap();
        assert!(
            out.stdout_lines[0].starts_with("No repositories found under"),
            "unreadable workspace is an empty list, not an error, got: {:?}",
            out.stdout_lines
        );
        assert!(out.data["projects"].as_array().unwrap().is_empty());
    }

    #[test]
    fn test_projects_detached_head_and_shallow_note() {
        let temp = tempfile::tempdir().unwrap();
        let workspace = temp.path().join("workspace");
        let projects = workspace.join("projects");
        fs::create_dir_all(&projects).unwrap();

        // A full repo plus a shallow clone of it: the clone must be flagged
        // shallow and trigger the note line.
        init_repo(&projects.join("full"));
        // `file://` is required: `--depth` on a plain local path is ignored.
        let status = Command::new("git")
            .args([
                "clone",
                "--depth",
                "1",
                &format!("file://{}", projects.join("full").display()),
                &projects.join("shallow-one").to_string_lossy(),
            ])
            .status()
            .unwrap();
        assert!(status.success(), "shallow clone failed");

        // Detach HEAD in the full repo.
        let status = Command::new("git")
            .current_dir(projects.join("full"))
            .args(["checkout", "--detach", "HEAD"])
            .status()
            .unwrap();
        assert!(status.success(), "detached checkout failed");

        let config = make_config(&temp, &workspace);
        let out = run(&config, &ProjectsArgs {}).unwrap();

        let projects_json = out.data["projects"].as_array().unwrap();
        assert_eq!(
            entry(projects_json, "full")["branch"].as_str().unwrap(),
            "(detached)",
            "detached HEAD is reported as (detached)"
        );
        assert!(entry(projects_json, "shallow-one")["shallow"]
            .as_bool()
            .unwrap());
        assert!(!entry(projects_json, "full")["shallow"].as_bool().unwrap());
        let table = out.stdout_lines.join("\n");
        assert!(
            table.contains(SHALLOW_NOTE),
            "shallow clones must trigger the note line:\n{table}"
        );
    }

    #[test]
    fn test_branches_for_project_lists_branches_and_default() {
        let temp = tempfile::tempdir().unwrap();
        let workspace = temp.path().join("workspace");
        let projects = workspace.join("projects");
        let repo = projects.join("alpha");
        fs::create_dir_all(&repo).unwrap();
        init_repo(&repo);

        let status = Command::new("git")
            .current_dir(&repo)
            .args(["branch", "feature/one"])
            .status()
            .unwrap();
        assert!(status.success(), "git branch failed");

        let config = make_config(&temp, &workspace);
        let res = branches_for_project(&config, "alpha").expect("expected branches");
        assert!(res.branches.contains(&"feature/one".to_string()));
        assert!(!res.default.is_empty());
        assert!(branches_for_project(&config, "missing").is_none());
        assert!(branches_for_project(&config, "../escape").is_none());
    }
}
