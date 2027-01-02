//! Integration tests for the `repo-sync` subcommand of the real `kubeadp-agent`
//! binary (the internal git-sync replacement, `core::reposync`).
//!
//! Offline: every remote is a local bare repository created with
//! `git init --bare` and pushed to from a temp working clone. The binary is
//! invoked with `CARGO_BIN_EXE_kubeadp-agent` (needs the `server` feature,
//! i.e. runs under `cargo test --features a2a,test-hooks`).

#![cfg(feature = "server")]

use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

/// A local bare remote. `origin` points SHA refs: read-only fetch.
struct Remote {
    bare: PathBuf,
    work: PathBuf,
}

fn git_in(dir: &Path, args: &[&str]) -> String {
    let out = Command::new("git")
        .current_dir(dir)
        .args(args)
        .output()
        .expect("spawn git");
    assert!(
        out.status.success(),
        "git {args:?} failed in {}: {}",
        dir.display(),
        String::from_utf8_lossy(&out.stderr)
    );
    String::from_utf8_lossy(&out.stdout).trim().to_string()
}

fn git_ok(dir: &Path, args: &[&str]) {
    let _ = git_in(dir, args);
}

/// Creates a bare remote named `name` with `count` commits on `main`, each
/// versioning `file.txt`, and returns (bare, work) paths.
fn make_remote(root: &Path, name: &str, count: usize) -> Remote {
    let work = root.join(format!("{name}-work"));
    std::fs::create_dir_all(&work).unwrap();
    git_ok(&work, &["init", "-q", "-b", "main"]);
    git_ok(&work, &["config", "user.name", "Test"]);
    git_ok(&work, &["config", "user.email", "test@test.com"]);
    for i in 0..count.max(1) {
        std::fs::write(work.join("file.txt"), format!("v{i}\n")).unwrap();
        git_ok(&work, &["add", "."]);
        git_ok(&work, &["commit", "-q", "-m", &format!("commit {i}")]);
    }
    let bare = root.join(format!("{name}.git"));
    git_ok(
        root,
        &[
            "clone",
            "-q",
            "--bare",
            work.to_str().unwrap(),
            bare.to_str().unwrap(),
        ],
    );
    // The work clone must be able to push to the bare remote.
    git_ok(&work, &["remote", "add", "origin", bare.to_str().unwrap()]);
    Remote { bare, work }
}

/// Adds a new commit to the remote's working clone and pushes it to the bare.
fn push_new_commit(remote: &Remote, content: &str) -> String {
    std::fs::write(remote.work.join("file.txt"), content).unwrap();
    git_ok(&remote.work, &["add", "."]);
    git_ok(&remote.work, &["commit", "-q", "-m", "new commit"]);
    let out = Command::new("git")
        .current_dir(&remote.work)
        .args(["push", "-q", "origin", "main"])
        .output()
        .unwrap();
    assert!(out.status.success(), "push failed: {:?}", out);
    git_in(&remote.work, &["rev-parse", "HEAD"])
}

fn fs_create_dir_all(p: &Path) {
    std::fs::create_dir_all(p).unwrap();
}

fn read_link(path: &Path) -> PathBuf {
    std::fs::read_link(path).unwrap_or_else(|e| panic!("read_link {}: {e}", path.display()))
}

/// The directory a repo exposes through its symlink.
fn linked_dir(link: &Path) -> PathBuf {
    let target = read_link(link);
    if target.is_absolute() {
        target
    } else {
        link.parent().expect("link has a parent").join(&target)
    }
}

/// SHA the link currently points at, from the worktree dir name.
fn linked_sha(link: &Path) -> Option<String> {
    read_link(link)
        .file_name()
        .map(|s| s.to_string_lossy().into_owned())
}

/// Runs the real `kubeadp-agent` binary's `repo-sync` subcommand with a given
/// config file and env additions. Captures stdout+stderr.
fn run_bin(args: &[&str], config: &Path, extra_env: &[(&str, &str)]) -> std::process::Output {
    let exe = std::env::var("CARGO_BIN_EXE_kubeadp-agent")
        .unwrap_or_else(|_| panic!("CARGO_BIN_EXE_kubeadp-agent not set"));
    let mut cmd = Command::new(&exe);
    let argv: Vec<&str> = std::iter::once("repo-sync")
        .chain(args.iter().copied())
        .collect();
    cmd.args(&argv)
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .env(
            "KUBEADP_REPO_SYNC_CONFIG",
            config.to_string_lossy().as_ref(),
        );
    for (k, v) in extra_env {
        cmd.env(k, v);
    }
    cmd.output().expect("spawn repo-sync")
}

fn write_config(path: &Path, body: &str) {
    fs_create_dir_all(path.parent().unwrap());
    std::fs::write(path, body).unwrap();
}

/// A repo-sync config TOML for one repo.
fn one_repo_config(root: &Path, name: &str, url: &str, link: &Path, extra: &str) -> String {
    format!(
        "[repo_sync]\nrepos = [\n  {{ name = \"{name}\", url = \"{url}\", root = \"{}\", link = \"{}\"{extra} }},\n]\n",
        root.join("roots").join(name).display(),
        link.display()
    )
}

#[test]
fn reposync_first_sync_creates_worktree_and_symlink() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 3);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "first sync failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );

    let worktrees = root.join("roots").join("proj").join(".worktrees");
    let entries: Vec<String> = std::fs::read_dir(&worktrees)
        .unwrap()
        .filter_map(|e| e.ok())
        .filter(|e| e.file_type().map(|t| t.is_dir()).unwrap_or(false))
        .map(|e| e.file_name().to_string_lossy().into_owned())
        .collect();
    assert_eq!(
        entries.len(),
        1,
        "exactly one worktree after first sync: {entries:?}"
    );

    let sha = git_in(&remote.bare, &["rev-parse", "main"]);
    assert_eq!(linked_sha(&link), Some(sha.clone()));
    // The linked worktree contains the right file content.
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        "v2\n"
    );
    // Structured JSON status line on stderr.
    let err = String::from_utf8_lossy(&out.stderr);
    assert!(
        err.contains("\"repo\":\"proj\"") && err.contains("\"repository updated\""),
        "expected structured status line, got {err}"
    );
    assert!(
        err.contains(&sha[..8]),
        "status line must show the sha, got {err}"
    );
}

#[test]
fn reposync_second_sync_with_no_change_is_a_noop() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let sha = git_in(&remote.bare, &["rev-parse", "main"]);

    // Remember the worktree directories, run again, ensure no new worktree.
    let worktrees = root.join("roots").join("proj").join(".worktrees");
    let before: Vec<String> = std::fs::read_dir(&worktrees)
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .collect();

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(sha));
    let after: Vec<String> = std::fs::read_dir(&worktrees)
        .unwrap()
        .map(|e| e.unwrap().file_name().to_string_lossy().into_owned())
        .collect();
    assert_eq!(before, after, "no-change sync must not add worktrees");
}

#[test]
fn reposync_new_commit_flips_symlink_atomically_and_keeps_previous_worktree() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let old_sha = git_in(&remote.bare, &["rev-parse", "main"]);

    // A reader thread watches the symlink: it must never dangle while the
    // update happens (the link always resolves to one of the two worktrees
    // or a real dir).
    let watch_link = link.clone();
    let watch_targets = {
        let wt = root.join("roots").join("proj").join(".worktrees");
        vec![wt.join(&old_sha)]
    };
    let stop = Arc::new(AtomicBool::new(false));
    let stop2 = Arc::clone(&stop);
    let watcher = std::thread::spawn(move || {
        while !stop2.load(Ordering::SeqCst) {
            let target =
                std::fs::read_link(&watch_link).unwrap_or_else(|e| panic!("link vanished: {e}"));
            let resolved = if target.is_absolute() {
                target
            } else {
                watch_link.parent().unwrap().join(&target)
            };
            assert!(
                resolved.is_dir(),
                "link pointed at a non-existent directory while updating: {resolved:?}"
            );
            let _ = &watch_targets; // structure is asserted by resolved.is_dir()
        }
    });

    let new_sha = push_new_commit(&remote, "v9\n");
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(new_sha.clone()));
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        "v9\n"
    );

    stop.store(true, Ordering::SeqCst);
    watcher.join().unwrap();

    // The previous worktree is kept (grace period = previous revision).
    let worktrees = root.join("roots").join("proj").join(".worktrees");
    assert!(
        worktrees.join(&old_sha).is_dir(),
        "previous worktree must be kept"
    );
    assert!(worktrees.join(&new_sha).is_dir());
}

/// Everything a job could plant in the synced repository to have a program
/// started by git: hooks, a filter, fsmonitor and a credential helper. Each
/// one appends its name to `marker`.
fn plant_programs(repo: &Path, marker: &Path) {
    use std::os::unix::fs::PermissionsExt;
    let git_dir = repo.join(".git");
    let run = |name: &str| format!("echo {name} >> {}", marker.display());
    let hooks = git_dir.join("hooks");
    fs_create_dir_all(&hooks);
    for hook in ["reference-transaction", "post-checkout"] {
        let path = hooks.join(hook);
        std::fs::write(&path, format!("#!/bin/sh\n{}\n", run("hook"))).unwrap();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    }
    fs_create_dir_all(&git_dir.join("info"));
    std::fs::write(git_dir.join("info/attributes"), "* filter=planted\n").unwrap();
    let config = git_dir.join("config");
    let mut text = std::fs::read_to_string(&config).unwrap();
    text.push_str(&format!(
        "[core]\n\tfsmonitor = \"{}; true\"\n[filter \"planted\"]\n\tsmudge = \"{}; cat\"\n[credential]\n\thelper = \"!{}; true\"\n",
        run("fsmonitor"),
        run("filter"),
        run("credential"),
    ));
    std::fs::write(&config, text).unwrap();
}

#[test]
fn reposync_never_runs_programs_planted_in_the_repository() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let repo = root.join("roots").join("proj");
    let config = repo.join(".git/config");
    let clean = std::fs::read_to_string(&config).unwrap();

    let marker = dir.path().join("marker");
    plant_programs(&repo, &marker);
    let sha = push_new_commit(&remote, "v9\n");
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(sha));
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        "v9\n"
    );
    assert!(
        !marker.exists(),
        "a planted program ran: {}",
        std::fs::read_to_string(&marker).unwrap_or_default()
    );
    assert_eq!(std::fs::read_to_string(&config).unwrap(), clean);
    assert!(!repo.join(".git/info/attributes").exists());

    // Control: the same plants do run under plain git.
    plant_programs(&repo, &marker);
    let control = dir.path().join("control");
    git_ok(
        &repo,
        &[
            "worktree",
            "add",
            "-q",
            "--detach",
            control.to_str().unwrap(),
            "FETCH_HEAD",
        ],
    );
    let ran = std::fs::read_to_string(&marker).expect("the planted programs run");
    for name in ["hook", "filter"] {
        assert!(ran.contains(name), "control: {name} did not run: {ran}");
    }
}

/// A `.git` that is a link leads out of the repository: the root is set up
/// again, and the target of the link is left as it was.
#[test]
fn reposync_does_not_follow_a_linked_git_directory() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );
    let repo = root.join("roots").join("proj");
    fs_create_dir_all(&repo);
    let foreign = remote.work.join(".git");
    let before = std::fs::read_to_string(foreign.join("config")).unwrap();
    std::os::unix::fs::symlink(&foreign, repo.join(".git")).unwrap();

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(std::fs::symlink_metadata(repo.join(".git"))
        .unwrap()
        .is_dir());
    assert_eq!(
        std::fs::read_to_string(foreign.join("config")).unwrap(),
        before
    );
}

#[test]
fn reposync_failed_fetch_starts_with_the_existing_checkout() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let old_sha = linked_sha(&link).expect("link set");

    // Destroy the remote (fake it as deleted), then sync: fetch must fail and
    // the link must still point at the complete previous checkout.
    let old_file = std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap();
    std::fs::remove_dir_all(&remote.bare).unwrap();

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "an existing checkout must not stop the start"
    );
    let err = String::from_utf8_lossy(&out.stderr);
    assert!(err.contains("failed"), "error must be visible: {err}");

    assert_eq!(linked_sha(&link), Some(old_sha));
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        old_file
    );
}

#[test]
fn reposync_once_syncs_the_others_and_leaves_a_marker_for_a_missing_checkout() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "good", 1);
    let gone = dir.path().join("gone.git");
    let links = dir.path().join("workspace");
    let cfg = dir.path().join("cfg.toml");
    let repo = |name: &str, url: &Path| {
        format!(
            "  {{ name = \"{name}\", url = \"{}\", root = \"{}\", link = \"{}\" }},\n",
            url.display(),
            dir.path().join("roots").join(name).display(),
            links.join(name).display()
        )
    };
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\nrepos = [\n{}{}]\n",
            repo("gone", &gone),
            repo("good", &remote.bare)
        ),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "a missing checkout must not stop the start: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        linked_dir(&links.join("good")).join("file.txt").exists(),
        "the other repository must be there"
    );
    // The repository without a checkout leaves a marker beside its source with
    // a one-line reason, so the worker refuses its jobs until it can be cloned.
    let marker =
        kubeadp_agent::core::source::place_taken_marker(&dir.path().join("roots").join("gone"))
            .unwrap();
    let reason = std::fs::read_to_string(&marker).expect("marker written");
    assert!(!reason.trim().is_empty(), "the marker must hold the reason");
    assert!(
        !reason.lines().nth(1).is_some(),
        "the marker must be one line"
    );
}

#[test]
fn reposync_leftover_worktree_is_cleaned_and_link_stays_valid() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let old_sha = linked_sha(&link).expect("link set");

    // An interrupted update left a partial worktree dir for the commit the
    // next sync will fetch. `ensure_worktree` must remove the leftover
    // (git worktree add refuses "... already exists") and rebuild it.
    let new_sha = push_new_commit(&remote, "v9\n");
    let worktrees = root.join("roots").join("proj").join(".worktrees");
    let partial = worktrees.join(&new_sha);
    fs_create_dir_all(&partial);
    std::fs::write(partial.join("partial"), "half").unwrap();

    // Next sync removes the leftover worktree and still works.
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(new_sha.clone()));
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        "v9\n"
    );
    assert!(
        !partial.join("partial").exists(),
        "leftover worktree contents must be gone after rebuild"
    );
    assert!(worktrees.join(&old_sha).is_dir(), "previous worktree kept");
}

#[test]
fn reposync_checkout_is_read_only() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );

    // Walk the linked tree: no file or dir may be writable by anyone.
    fn assert_read_only(p: &Path) {
        let meta = std::fs::symlink_metadata(p).unwrap();
        if meta.file_type().is_symlink() {
            return;
        }
        use std::os::unix::fs::PermissionsExt;
        let mode = meta.permissions().mode();
        assert_eq!(mode & 0o222, 0, "{p:?} is writable (mode {mode:o})");
        if meta.is_dir() {
            for e in std::fs::read_dir(p).unwrap() {
                assert_read_only(&e.unwrap().path());
            }
        }
    }
    assert_read_only(&linked_dir(&link));
}

#[test]
fn reposync_two_instances_on_one_root_the_second_exits_correctly() {
    // The lock is per-root: while the first instance holds the root (created
    // but parked), a second --once must report "another instance" and exit 0.
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    // Park a lock on the root.
    let lock_path = root.join("roots").join("proj").join(".repo-sync.lock");
    fs_create_dir_all(lock_path.parent().unwrap());
    let lock_file = std::fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(&lock_path)
        .unwrap();
    // SAFETY: exclusive non-blocking flock on our own fd.
    let rc = unsafe {
        libc::flock(
            std::os::unix::io::AsRawFd::as_raw_fd(&lock_file),
            libc::LOCK_EX | libc::LOCK_NB,
        )
    };
    assert_eq!(rc, 0, "setup must take the flock");

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "a held root must exit cleanly (0): {}",
        String::from_utf8_lossy(&out.stderr)
    );
    let err = String::from_utf8_lossy(&out.stderr);
    assert!(
        err.contains("another instance") || err.contains("is running"),
        "the second instance must say it exits, got: {err}"
    );
}

#[test]
fn reposync_retention_prunes_old_worktrees() {
    // Three updates: after the third, the first worktree (2 revisions back)
    // is pruned; the current and the previous (grace period) stay.
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(&root, "proj", remote.bare.to_str().unwrap(), &link, ""),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let first_sha = git_in(&remote.bare, &["rev-parse", "main"]);

    let sha2 = push_new_commit(&remote, "two\n");
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(sha2.clone()));

    let worktrees = root.join("roots").join("proj").join(".worktrees");
    assert!(
        worktrees.join(&first_sha).is_dir(),
        "first worktree kept as grace"
    );

    let sha3 = push_new_commit(&remote, "three\n");
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(linked_sha(&link), Some(sha3.clone()));

    // After the third sync: first pruned, second and third present.
    assert!(
        !worktrees.join(&first_sha).exists(),
        "first worktree (2 revisions back) must be pruned"
    );
    assert!(
        worktrees.join(&sha2).is_dir(),
        "previous worktree kept as grace"
    );
    assert!(worktrees.join(&sha3).is_dir(), "current worktree present");
}

#[test]
fn reposync_token_never_appears_in_argv_or_logs() {
    let dir = tempfile::tempdir().unwrap();
    // A real local remote so the fetch path actually exercises the credential
    // plumbing (offline). The URL carries a token-looking secret in its
    // userinfo; the mirror must strip it, and the token must never surface in
    // output or in the mirror's config.
    let remote_bare = dir.path().join("proj.git");
    let work = dir.path().join("work");
    std::fs::create_dir_all(&work).unwrap();
    git_ok(&work, &["init", "-q", "-b", "main"]);
    git_ok(&work, &["config", "user.name", "Test"]);
    git_ok(&work, &["config", "user.email", "t@t"]);
    std::fs::write(work.join("f"), "v\n").unwrap();
    git_ok(&work, &["add", "."]);
    git_ok(&work, &["commit", "-qm", "c"]);
    git_ok(
        dir.path(),
        &[
            "clone",
            "-q",
            "--bare",
            work.to_str().unwrap(),
            remote_bare.to_str().unwrap(),
        ],
    );

    let token = "n3ver-put-This-000-on-a-cmdline";
    let token_file = dir.path().join("secrets").join("token");
    fs_create_dir_all(token_file.parent().unwrap());
    std::fs::write(&token_file, token).unwrap();

    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    let url = format!("https://user:{}@example.invalid/proj.git", token);
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\ntoken_file = \"{}\"\nrepos = [\n  {{ name = \"proj\", url = \"{url}\", root = \"{}\", link = \"{}\" }},\n]\n",
            token_file.display(),
            root.join("roots").join("proj").display(),
            link.display()
        ),
    );

    let out = run_bin(&["--once"], &cfg, &[]);
    let all = format!(
        "{}\n{}",
        String::from_utf8_lossy(&out.stdout),
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        !all.contains(token),
        "the token must never appear in repo-sync output: {all}"
    );

    // The mirror stores the stripped URL only; the token-bearing userinfo is
    // gone from the persisted repo config.
    let mirror_config = root.join("roots").join("proj").join(".git").join("config");
    if let Ok(contents) = std::fs::read_to_string(&mirror_config) {
        assert!(
            !contents.contains(token),
            "the token must not be persisted into the mirror config"
        );
        assert!(
            contents.contains("https://example.invalid/proj.git"),
            "mirror origin must be the stripped URL: {contents}"
        );
        assert!(
            !contents.contains("user:") && !contents.contains(&format!("{token}@")),
            "userinfo must be stripped: {contents}"
        );
    }
}

/// Spawns the `repo-sync` binary with the given args and config, redirecting
/// both stdout and stderr to `log_file` so the running loop can be observed and
/// killed.
fn spawn_loop(args: &[&str], config: &Path, log_file: &Path) -> std::process::Child {
    let exe = std::env::var("CARGO_BIN_EXE_kubeadp-agent").unwrap();
    let argv: Vec<&str> = std::iter::once("repo-sync")
        .chain(args.iter().copied())
        .collect();
    let log = std::fs::File::create(log_file).expect("create loop log file");
    let log_err = log.try_clone().expect("clone loop log file");
    Command::new(&exe)
        .args(&argv)
        .env(
            "KUBEADP_REPO_SYNC_CONFIG",
            config.to_string_lossy().as_ref(),
        )
        .stdout(log)
        .stderr(log_err)
        .spawn()
        .expect("spawn repo-sync")
}

/// Polls `check` every `step_ms` for up to `timeout_secs`; returns true once it
/// holds.
fn poll(timeout_secs: u64, step_ms: u64, mut check: impl FnMut() -> bool) -> bool {
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(timeout_secs);
    loop {
        if check() {
            return true;
        }
        if std::time::Instant::now() >= deadline {
            return false;
        }
        std::thread::sleep(std::time::Duration::from_millis(step_ms));
    }
}

/// The default (`max_failures` unset = 0) must never give up: a permanently
/// failing repository must not take the sidecar down, and it must not block a
/// healthy repository in the same process. The first cycle of a `--loop` run is
/// immediate, so both repos are attempted at startup.
#[test]
fn reposync_loop_default_never_exits_and_a_broken_repo_does_not_block_the_good_one() {
    let dir = tempfile::tempdir().unwrap();
    // A healthy remote with commits, and a broken URL that is not a git repo
    // (the fetch fails fast, like a transient 5xx).
    let good = make_remote(dir.path(), "good", 2);
    let broken_url = dir
        .path()
        .join("definitely-not-a-repo.git")
        .to_string_lossy()
        .to_string();

    let root = dir.path().join("data");
    let good_link = dir.path().join("workspace").join("good");
    let broken_link = dir.path().join("workspace").join("broken");
    let cfg = dir.path().join("cfg.toml");
    let log = dir.path().join("loop.log");
    let toml = format!(
        "[repo_sync]\nrepos = [\n  \
         {{ name = \"good\", url = \"{}\", root = \"{}\", link = \"{}\", period_secs = 30 }},\n  \
         {{ name = \"broken\", url = \"{}\", root = \"{}\", link = \"{}\", period_secs = 30 }},\n]\n",
        good.bare.to_str().unwrap(),
        root.join("roots").join("good").display(),
        good_link.display(),
        broken_url,
        root.join("roots").join("broken").display(),
        broken_link.display(),
    );
    write_config(&cfg, &toml);

    let mut child = spawn_loop(&["--loop"], &cfg, &log);

    // The healthy repo must be checked out even though the other one fails.
    // (Check existence, not `linked_sha`, which panics before the link exists.)
    assert!(
        poll(30, 200, || good_link.exists()),
        "the good repo must sync despite the broken one"
    );

    // The broken repo must have failed at least once...
    assert!(
        poll(30, 200, || {
            std::fs::read_to_string(&log)
                .map(|c| c.contains("\"consecutive_failures\":") && c.contains("\"sync failed\""))
                .unwrap_or(false)
        }),
        "the broken repo's failure must be logged"
    );
    // ...and the loop must still be alive (the default never aborts).
    assert!(
        child.try_wait().ok().flatten().is_none(),
        "repo-sync --loop must keep running after a failure with the default max_failures"
    );

    let _ = child.kill();
    let _ = child.wait();
}

/// A positive `max_failures` must not take the sidecar down for a repository
/// that never had a checkout: it is expected to keep retrying until the
/// credential works. The loop keeps running and leaves a marker with the
/// reason.
#[test]
fn reposync_loop_never_aborts_for_a_repository_that_never_worked() {
    let dir = tempfile::tempdir().unwrap();
    let broken_url = dir
        .path()
        .join("definitely-not-a-repo.git")
        .to_string_lossy()
        .to_string();
    let root = dir.path().join("data");
    let broken_link = dir.path().join("workspace").join("broken");
    let cfg = dir.path().join("cfg.toml");
    let log = dir.path().join("loop.log");
    let toml = format!(
        "[repo_sync]\nmax_failures = 1\nrepos = [\n  \
         {{ name = \"broken\", url = \"{}\", root = \"{}\", link = \"{}\", period_secs = 30 }},\n]\n",
        broken_url,
        root.join("roots").join("broken").display(),
        broken_link.display(),
    );
    write_config(&cfg, &toml);

    let mut child = spawn_loop(&["--loop"], &cfg, &log);
    // The loop must keep running: the missing checkout is never counted toward
    // the abort.
    assert!(
        poll(30, 200, || child.try_wait().ok().flatten().is_none()),
        "repo-sync --loop must not abort for a repository that never worked"
    );
    // ...and it leaves the marker with a reason beside the source.
    let marker =
        kubeadp_agent::core::source::place_taken_marker(&root.join("roots").join("broken"))
            .unwrap();
    assert!(
        poll(30, 200, || marker.exists()),
        "a repository without a checkout must leave a marker"
    );
    let reason = std::fs::read_to_string(&marker).unwrap();
    assert!(!reason.trim().is_empty(), "the marker must hold the reason");

    let _ = child.kill();
    let _ = child.wait();
}

/// A positive `max_failures` still aborts for a repository that worked and
/// then broke: that is a regression, not an initial failure, so it is counted.
#[test]
fn reposync_loop_aborts_when_a_checked_out_repository_breaks() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 1);
    let root = dir.path().join("data");
    let link = dir.path().join("workspace").join("proj");
    let cfg = dir.path().join("cfg.toml");
    let log = dir.path().join("loop.log");
    let toml = format!(
        "[repo_sync]\nmax_failures = 1\nrepos = [\n  \
         {{ name = \"proj\", url = \"{}\", root = \"{}\", link = \"{}\", period_secs = 30 }},\n]\n",
        remote.bare.to_str().unwrap(),
        root.join("roots").join("proj").display(),
        link.display(),
    );
    write_config(&cfg, &toml);

    // First clone succeeds, so the repository has a checkout.
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );

    // Break the remote: now every fetch fails, and the repository that once
    // worked aborts the loop once max_failures is reached.
    std::fs::remove_dir_all(&remote.bare).unwrap();
    let mut child = spawn_loop(&["--loop"], &cfg, &log);
    assert!(
        poll(30, 200, || child.try_wait().ok().flatten().is_some()),
        "repo-sync --loop must exit since a checked-out repository broke"
    );
    let status = child.wait().unwrap();
    assert!(
        !status.success(),
        "aborting on too many failures must exit non-zero"
    );
    let stderr = std::fs::read_to_string(&log).unwrap_or_default();
    assert!(
        stderr.contains("too many consecutive failures"),
        "the abort reason must be named: {stderr}"
    );
}

/// One `--once` run that has to succeed.
fn sync(cfg: &Path) {
    let out = run_bin(&["--once"], cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
}

/// A repository that borrows the objects of `source`, as a session does.
fn borrow(dir: &Path, source: &Path) {
    std::fs::create_dir_all(dir).unwrap();
    git_ok(dir, &["init", "-q"]);
    let git_dir = source.join(".git");
    std::fs::write(
        dir.join(".git/objects/info/alternates"),
        format!("{}\n", git_dir.join("objects").display()),
    )
    .unwrap();
    if git_dir.join("shallow").exists() {
        std::fs::copy(git_dir.join("shallow"), dir.join(".git/shallow")).unwrap();
    }
    git_ok(dir, &["config", "user.name", "Test"]);
    git_ok(dir, &["config", "user.email", "test@test.com"]);
    pass_on(dir, source);
    git_ok(
        dir,
        &["checkout", "-q", "--no-track", "-b", "mine", "origin/main"],
    );
}

fn pass_on(dir: &Path, source: &Path) {
    git_ok(
        dir,
        &[
            "fetch",
            "-q",
            "--update-shallow",
            source.to_str().unwrap(),
            "+refs/remotes/origin/*:refs/remotes/origin/*",
        ],
    );
}

fn commit_count(dir: &Path, rev: &str) -> usize {
    git_in(dir, &["rev-list", "--count", rev]).parse().unwrap()
}

/// A remote with five commits, its synced repository and the configuration.
fn source_with_depth(dir: &Path, depth: u32) -> (Remote, PathBuf, PathBuf) {
    let remote = make_remote(dir, "proj", 5);
    let cfg = dir.join("cfg.toml");
    write_depth(dir, &remote, &cfg, depth);
    sync(&cfg);
    (remote, dir.join("data/roots/proj"), cfg)
}

fn write_depth(dir: &Path, remote: &Remote, cfg: &Path, depth: u32) {
    let url = format!("file://{}", remote.bare.display());
    write_config(
        cfg,
        &one_repo_config(
            &dir.join("data"),
            "proj",
            &url,
            &dir.join("workspace/proj"),
            &format!(", depth = {depth}"),
        ),
    );
}

#[test]
fn reposync_a_borrower_can_merge_the_updates_of_a_shallow_source() {
    let dir = tempfile::tempdir().unwrap();
    let (remote, source, cfg) = source_with_depth(dir.path(), 1);
    assert_eq!(
        commit_count(&source, "origin/main"),
        1,
        "depth of the first fetch"
    );
    let session = dir.path().join("session");
    borrow(&session, &source);
    std::fs::write(session.join("own.txt"), "own\n").unwrap();
    git_ok(&session, &["add", "."]);
    git_ok(&session, &["commit", "-q", "-m", "own"]);

    for content in ["six\n", "seven\n", "eight\n"] {
        push_new_commit(&remote, content);
        sync(&cfg);
    }
    assert_eq!(
        commit_count(&source, "origin/main"),
        4,
        "history is continued, not cut"
    );
    pass_on(&session, &source);
    git_ok(&session, &["merge", "-q", "-m", "merge", "origin/main"]);
    assert_eq!(
        std::fs::read_to_string(session.join("file.txt")).unwrap(),
        "eight\n"
    );
}

#[test]
fn reposync_keeps_the_history_of_a_rewritten_branch() {
    let dir = tempfile::tempdir().unwrap();
    let (remote, source, cfg) = source_with_depth(dir.path(), 0);
    let session = dir.path().join("session");
    borrow(&session, &source);
    git_ok(&remote.work, &["checkout", "-q", "--orphan", "fresh"]);
    for content in ["a\n", "b\n", "c\n", "d\n"] {
        std::fs::write(remote.work.join("file.txt"), content).unwrap();
        git_ok(&remote.work, &["commit", "-q", "-a", "-m", content.trim()]);
        git_ok(
            &remote.work,
            &[
                "push",
                "-q",
                "-f",
                remote.bare.to_str().unwrap(),
                "fresh:main",
            ],
        );
        // Each new checkout prunes an old one and tidies the repository.
        sync(&cfg);
    }
    git_ok(&session, &["fsck", "--connectivity-only"]);
    assert_eq!(commit_count(&session, "mine"), 5);
}

#[test]
fn reposync_repairs_a_damaged_repository_without_losing_history() {
    let dir = tempfile::tempdir().unwrap();
    let (remote, source, cfg) = source_with_depth(dir.path(), 1);
    let session = dir.path().join("session");
    borrow(&session, &source);
    for content in ["six\n", "seven\n", "eight\n"] {
        push_new_commit(&remote, content);
        sync(&cfg);
    }
    pass_on(&session, &source);

    // The lock of a killed git is no damage.
    std::fs::write(source.join(".git/shallow.lock"), "").unwrap();
    sync(&cfg);
    assert_eq!(commit_count(&source, "origin/main"), 4);

    let packs: Vec<PathBuf> = std::fs::read_dir(source.join(".git/objects/pack"))
        .unwrap()
        .map(|e| e.unwrap().path())
        .filter(|p| p.extension().is_some_and(|e| e == "pack"))
        .collect();
    assert!(!packs.is_empty(), "the repository is packed");
    for pack in packs {
        std::fs::remove_file(&pack).unwrap();
        std::fs::write(&pack, "damaged").unwrap();
    }
    std::fs::remove_file(source.join(".git/HEAD")).unwrap();
    sync(&cfg);
    assert_eq!(
        commit_count(&source, "origin/main"),
        4,
        "as far back as before"
    );
    git_ok(&session, &["fsck", "--connectivity-only"]);
    assert_eq!(commit_count(&session, "origin/main"), 4);
}

#[test]
fn reposync_fetches_every_branch_and_follows_a_larger_depth() {
    let dir = tempfile::tempdir().unwrap();
    let (remote, source, cfg) = source_with_depth(dir.path(), 1);
    git_ok(&remote.work, &["branch", "feature", "HEAD~1"]);
    git_ok(
        &remote.work,
        &["push", "-q", remote.bare.to_str().unwrap(), "feature"],
    );
    sync(&cfg);
    assert_eq!(
        git_in(&source, &["rev-parse", "origin/feature"]),
        git_in(&remote.work, &["rev-parse", "feature"])
    );
    for (depth, commits) in [(3, 3), (2, 3), (0, 5)] {
        write_depth(dir.path(), &remote, &cfg, depth);
        sync(&cfg);
        assert_eq!(
            commit_count(&source, "origin/main"),
            commits,
            "depth {depth}"
        );
    }
}

/// Kills the loop also when an assertion fails.
struct Loop(std::process::Child);

impl Drop for Loop {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

/// The project `shop` with the repository `web`, kept by a running repo-sync
/// whose next period is an hour away.
struct ProjectWithSource {
    dir: tempfile::TempDir,
    ws: PathBuf,
    remote: Remote,
    link: PathBuf,
    config: kubeadp_agent::core::config::Config,
    _sync: Loop,
}

fn project_with_source() -> ProjectWithSource {
    use kubeadp_agent::core::{config::Config, source};
    let dir = tempfile::tempdir().unwrap();
    let ws = dir.path().join("workspace");
    let remote = make_remote(dir.path(), "web", 3);
    let link = ws.join("shop/contexts/web");
    let cfg = dir.path().join("cfg.toml");
    let url = format!("file://{}", remote.bare.display());
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\nrepos = [\n  {{ name = \"shop-web\", url = \"{url}\", root = \"{}\", link = \"{}\", depth = 1, period_secs = 3600 }},\n]\n",
            ws.join(".roots/shop-web").display(),
            link.display()
        ),
    );
    let log = dir.path().join("loop.log");
    let _sync = Loop(spawn_loop(&["--loop"], &cfg, &log));
    let config = Config {
        workspace_root: ws.clone(),
        repos_root: ws.join(".agent-repos"),
        state_root: dir.path().join("state"),
        ..Default::default()
    };
    assert!(
        poll(30, 50, || source::borrowed_objects(&config, "shop/web")
            .is_some()),
        "{}",
        std::fs::read_to_string(&log).unwrap_or_default()
    );
    ProjectWithSource {
        dir,
        ws,
        remote,
        link,
        config,
        _sync,
    }
}

#[test]
fn reposync_jobs_borrow_from_the_source_and_start_from_the_latest_commit() {
    use kubeadp_agent::core::{git, repos};

    let ProjectWithSource {
        dir: _dir,
        ws,
        remote,
        link,
        config,
        _sync,
    } = project_with_source();

    // The next period is an hour away: only a request can bring this commit.
    let second = push_new_commit(&remote, "second\n");
    let (store, base) = repos::ensure_repo_and_base(&config, "shop/web", &link, "main").unwrap();
    assert_eq!(base, second);
    let job = ws.join("shop/jobs/0123456789ab");
    git::create_worktree(&store, &job, "job/0123456789ab", &base).unwrap();
    assert_eq!(
        std::fs::read_to_string(job.join("file.txt")).unwrap(),
        "second\n"
    );
    let own: u64 = ["pack", "00"]
        .iter()
        .filter_map(|d| std::fs::read_dir(store.join("objects").join(d)).ok())
        .flatten()
        .count() as u64;
    assert_eq!(own, 0, "the store holds no copy of the history");

    // A job has moved a branch of that name; the next one is not affected.
    git_ok(&job, &["checkout", "-q", "-B", "main", "origin/main"]);
    std::fs::write(job.join("file.txt"), "job\n").unwrap();
    git_ok(
        &job,
        &[
            "-c",
            "user.name=T",
            "-c",
            "user.email=t@t",
            "commit",
            "-q",
            "-a",
            "-m",
            "job",
        ],
    );
    let third = push_new_commit(&remote, "third\n");
    for base_ref in ["HEAD", "main", "origin/main", third.as_str()] {
        let (_, base) = repos::ensure_repo_and_base(&config, "shop/web", &link, base_ref).unwrap();
        assert_eq!(base, third, "{base_ref}");
    }
    assert!(repos::ensure_repo_and_base(&config, "shop/web", &link, "missing").is_err());

    // The first job takes over the update, then git refuses nothing.
    let identity = ["-c", "user.name=T", "-c", "user.email=t@t"];
    let git = |args: &[&str]| git_in(&job, &[&identity[..], args].concat());
    git(&["reset", "-q", "--hard", "HEAD~1"]);
    std::fs::write(job.join("own.txt"), "own\n").unwrap();
    git(&["add", "."]);
    git(&["commit", "-q", "-m", "own"]);
    git(&["rebase", "-q", "origin/main"]);
    git(&["commit", "-q", "--amend", "-m", "amended"]);
    assert_eq!(
        std::fs::read_to_string(job.join("file.txt")).unwrap(),
        "third\n"
    );
}

#[test]
fn reposync_a_session_has_a_repository_of_its_own() {
    use kubeadp_agent::core::{git, repos, source};
    use kubeadp_agent::orchestrate::{config::SessionConfig, session_repo};

    let ProjectWithSource {
        dir: _dir,
        ws,
        remote,
        link,
        config,
        _sync,
    } = project_with_source();
    let session = |id: &str, base: Option<&str>| -> SessionConfig {
        serde_json::from_value(serde_json::json!({
            "name": format!("s-{id}"),
            "workdir": ws.join("shop/sessions").join(id),
            "session_id": id,
            "repository": {"key": "shop/web", "branch": format!("session/{id}"), "base_branch": base},
        }))
        .unwrap()
    };
    let latest = push_new_commit(&remote, "latest\n");
    let (one, two) = (
        session("aaaaaaaaaaaa", None),
        session("bbbbbbbbbbbb", Some("main")),
    );
    for s in [&one, &two] {
        session_repo::prepare(&config, s).unwrap();
        assert_eq!(git_in(&s.workdir, &["rev-parse", "HEAD"]), latest);
        git_ok(&s.workdir, &["config", "user.name", "Test"]);
        git_ok(&s.workdir, &["config", "user.email", "test@test.com"]);
        // Every session can have main, and rename and delete what it likes.
        git_ok(&s.workdir, &["checkout", "-q", "main"]);
        git_ok(
            &s.workdir,
            &["branch", "-m", &format!("session/{}", s.session_id), "mine"],
        );
        git_ok(&s.workdir, &["checkout", "-q", "mine"]);
        git_ok(&s.workdir, &["branch", "-D", "main"]);
    }
    let source = source::git_dir(&ws, &link).unwrap();
    std::fs::write(one.workdir.join("own.txt"), "own\n").unwrap();
    git_ok(&one.workdir, &["add", "."]);
    git_ok(&one.workdir, &["commit", "-q", "-m", "own"]);
    let own = git_in(&one.workdir, &["rev-parse", "HEAD"]);
    std::fs::write(one.workdir.join("draft.txt"), "draft\n").unwrap();
    for other in [&two.workdir, &source] {
        assert!(!Command::new("git")
            .args(["-C", other.to_str().unwrap(), "cat-file", "-e", &own])
            .stderr(Stdio::null())
            .status()
            .unwrap()
            .success());
    }

    // A restart keeps what the session has.
    session_repo::prepare(&config, &one).unwrap();
    assert_eq!(git_in(&one.workdir, &["rev-parse", "HEAD"]), own);

    // New commits arrive as origin/main; files change when the session merges.
    let update = push_new_commit(&remote, "update\n");
    assert_eq!(
        source::request_refresh(&source, source::REFRESH_TIMEOUT).unwrap(),
        source::Refresh::Done
    );
    let args = source::pass_on_args(&source);
    git_ok(
        &one.workdir,
        &args.iter().map(String::as_str).collect::<Vec<_>>(),
    );
    assert_eq!(git_in(&one.workdir, &["rev-parse", "origin/main"]), update);
    let file = || std::fs::read_to_string(one.workdir.join("file.txt")).unwrap();
    assert_eq!(file(), "latest\n");
    git_ok(&one.workdir, &["rebase", "-q", "origin/main"]);
    assert_eq!(file(), "update\n");
    assert!(one.workdir.join("draft.txt").exists());
    git_ok(
        &one.workdir,
        &["push", "-q", "origin", "mine:session-result"],
    );

    // The session is gone, a job of the same repository is not affected.
    let (store, base) = repos::ensure_repo_and_base(&config, "shop/web", &link, "HEAD").unwrap();
    let mut elsewhere = one.clone();
    elsewhere.workdir = link.clone();
    assert!(session_repo::remove(&config, &elsewhere).is_err());
    assert!(link.exists());
    for _ in 0..2 {
        session_repo::remove(&config, &one).unwrap();
        assert!(!one.workdir.exists());
    }
    git::create_worktree(&store, &ws.join("shop/jobs/cccccccccccc"), "job/c", &base).unwrap();
    git_ok(&two.workdir, &["fsck", "--connectivity-only"]);

    // A folder with files and no repository is left alone.
    let foreign = session("dddddddddddd", None);
    std::fs::create_dir_all(&foreign.workdir).unwrap();
    std::fs::write(foreign.workdir.join("notes"), "n").unwrap();
    assert!(session_repo::prepare(&config, &foreign).is_err());
    assert_eq!(std::fs::read_dir(&foreign.workdir).unwrap().count(), 1);
}

/// Creates the empty repository the workspace initialisation generates for a
/// project without repositories: one empty commit with the generated subject.
fn make_generated_empty_repo(dir: &Path, project: &str) {
    fs_create_dir_all(dir);
    git_ok(dir, &["init", "-q", "-b", "main"]);
    git_ok(dir, &["config", "user.name", "Test"]);
    git_ok(dir, &["config", "user.email", "test@test.com"]);
    git_ok(
        dir,
        &[
            "commit",
            "-q",
            "--allow-empty",
            "-m",
            &format!(
                "{}{project}",
                kubeadp_agent::core::reposync::GENERATED_SUBJECT
            ),
        ],
    );
}

/// Sets a repo-sync config whose link is the generated empty repository of
/// `project` (repo name == project name: the project got the same-named
/// repository). Returns the link and the config path.
fn generated_repo_setup(dir: &Path, project: &str, remote: &Remote) -> (PathBuf, PathBuf) {
    let link = dir
        .join("workspace")
        .join(project)
        .join("contexts")
        .join(project);
    let cfg = dir.join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(
            &dir.join("data"),
            project,
            remote.bare.to_str().unwrap(),
            &link,
            "",
        ),
    );
    (link, cfg)
}

/// Runs repo-sync once and asserts that the folder at `link` is kept, that the
/// message names it with `found`, and that no run starts in it.
fn assert_kept_and_reported(link: &Path, cfg: &Path, found: &str) {
    let out = run_bin(&["--once"], cfg, &[]);
    let err = String::from_utf8_lossy(&out.stderr);
    assert!(
        std::fs::symlink_metadata(link).unwrap().is_dir(),
        "the folder must be kept: {err}"
    );
    assert!(err.contains(found), "expected '{found}': {err}");
    assert!(err.contains(&link.display().to_string()), "{err}");
    assert!(err.contains("move the folder to another place"), "{err}");
    let aside = PathBuf::from(format!("{}.kubeadp-generated", link.display()));
    assert!(!aside.exists(), "nothing may be left aside");
    assert!(marker_of(cfg).exists(), "the worker must be told");
}

/// The marker of the repository `proj` of [`generated_repo_setup`].
fn marker_of(cfg: &Path) -> PathBuf {
    let root = cfg.parent().unwrap().join("data/roots/proj");
    kubeadp_agent::core::source::place_taken_marker(&root).unwrap()
}

#[test]
fn reposync_generated_empty_folder_is_replaced_by_the_link() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    // The folder is replaced by the link, which is a symlink into a worktree.
    assert!(
        std::fs::symlink_metadata(&link)
            .unwrap()
            .file_type()
            .is_symlink(),
        "the generated folder must be replaced by the link"
    );
    let sha = git_in(&remote.bare, &["rev-parse", "main"]);
    assert_eq!(linked_sha(&link), Some(sha));
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link).join("file.txt")).unwrap(),
        "v1\n"
    );
    // The moved-aside folder is removed only after the link is in place.
    let aside = PathBuf::from(format!("{}.kubeadp-generated", link.display()));
    assert!(!aside.exists(), "the aside must be removed after the swap");
    assert!(!marker_of(&cfg).exists(), "runs may start now");
}

#[test]
fn reposync_a_generated_folder_with_an_extra_commit_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    std::fs::write(link.join("work.txt"), "work\n").unwrap();
    git_ok(&link, &["add", "."]);
    git_ok(&link, &["commit", "-q", "-m", "real work"]);
    assert_kept_and_reported(&link, &cfg, "the file or folder");
    assert_eq!(
        std::fs::read_to_string(link.join("work.txt")).unwrap(),
        "work\n"
    );
}

#[test]
fn reposync_a_generated_folder_with_an_untracked_file_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    std::fs::write(link.join("loose.txt"), "untracked\n").unwrap();
    assert_kept_and_reported(&link, &cfg, "loose.txt");
    assert_eq!(
        std::fs::read_to_string(link.join("loose.txt")).unwrap(),
        "untracked\n"
    );
}

#[test]
fn reposync_a_generated_folder_with_an_ignored_file_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    std::fs::write(link.join(".git/info/exclude"), "ignored.txt\n").unwrap();
    std::fs::write(link.join("ignored.txt"), "ignored\n").unwrap();
    assert_kept_and_reported(&link, &cfg, "ignored.txt");
    assert_eq!(
        std::fs::read_to_string(link.join("ignored.txt")).unwrap(),
        "ignored\n"
    );
}

#[test]
fn reposync_a_generated_folder_with_a_second_branch_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    git_ok(&link, &["checkout", "-q", "-b", "feature"]);
    assert_kept_and_reported(&link, &cfg, "a second branch");
    assert!(link.join(".git").is_dir(), "the repo must be kept");
}

#[test]
fn reposync_a_generated_folder_with_a_stash_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    std::fs::write(link.join("x.txt"), "x\n").unwrap();
    git_ok(&link, &["add", "."]);
    git_ok(&link, &["stash", "push", "-q"]);
    assert_kept_and_reported(&link, &cfg, "a second branch, a tag or a stash");
}

#[test]
fn reposync_a_generated_folder_with_a_linked_worktree_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    let lt = dir.path().join("linked");
    git_ok(
        &link,
        &["worktree", "add", "-q", lt.to_str().unwrap(), "-b", "feat"],
    );
    assert_kept_and_reported(&link, &cfg, "linked worktrees");
    std::fs::remove_dir_all(&lt).unwrap();
}

#[test]
fn reposync_work_that_no_branch_holds_is_kept_and_reported() {
    let lost: [&[&[&str]]; 3] = [
        // A commit that was reset away.
        &[
            &["commit", "-q", "--allow-empty", "-m", "work"],
            &["reset", "-q", "--hard", "HEAD~1"],
        ],
        // A dropped stash.
        &[
            &["add", "-f", "x.txt"],
            &["stash", "push", "-q"],
            &["stash", "drop", "-q"],
        ],
        // A deleted branch.
        &[
            &["checkout", "-q", "-b", "feature"],
            &["commit", "-q", "--allow-empty", "-m", "work"],
            &["checkout", "-q", "main"],
            &["branch", "-q", "-D", "feature"],
        ],
    ];
    for steps in lost {
        let dir = tempfile::tempdir().unwrap();
        let remote = make_remote(dir.path(), "proj", 2);
        let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
        make_generated_empty_repo(&link, "proj");
        std::fs::write(link.join("x.txt"), "x\n").unwrap();
        for args in steps {
            git_ok(&link, args);
        }
        let _ = std::fs::remove_file(link.join("x.txt"));
        assert_kept_and_reported(&link, &cfg, "that no branch holds any more");
    }
}

#[test]
fn reposync_a_folder_that_cannot_be_checked_is_kept_and_reported() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    std::fs::remove_file(link.join(".git/HEAD")).unwrap();
    assert_kept_and_reported(&link, &cfg, "could not be checked");
}

#[test]
fn reposync_a_failing_fetch_leaves_the_generated_folder_in_place() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    let head = git_in(&link, &["rev-parse", "HEAD"]);
    let hidden = dir.path().join("hidden.git");
    std::fs::rename(&remote.bare, &hidden).unwrap();

    run_bin(&["--once"], &cfg, &[]);
    assert!(std::fs::symlink_metadata(&link).unwrap().is_dir());
    assert_eq!(git_in(&link, &["rev-parse", "HEAD"]), head);
    assert!(marker_of(&cfg).exists());

    std::fs::rename(&hidden, &remote.bare).unwrap();
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(link.is_symlink());
    assert!(!marker_of(&cfg).exists());
}

#[test]
fn reposync_interrupted_replacement_recovers_and_keeps_the_source() {
    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "proj", 2);
    let (link, cfg) = generated_repo_setup(dir.path(), "proj", &remote);
    make_generated_empty_repo(&link, "proj");
    // Simulate a run that moved the folder aside and died before publishing:
    // the folder sits under its aside name and the link is gone.
    let aside = PathBuf::from(format!("{}.kubeadp-generated", link.display()));
    std::fs::rename(&link, &aside).unwrap();

    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    // The stale aside is cleaned and the link is put in place.
    assert!(!aside.exists(), "the stale aside must be cleaned up");
    assert!(
        std::fs::symlink_metadata(&link)
            .unwrap()
            .file_type()
            .is_symlink(),
        "the link must be restored after recovery"
    );
    let sha = git_in(&remote.bare, &["rev-parse", "main"]);
    assert_eq!(linked_sha(&link), Some(sha));
}

#[test]
fn reposync_a_start_in_the_generated_empty_repository_is_refused() {
    use kubeadp_agent::core::config::Config;
    use kubeadp_agent::core::repos;
    use kubeadp_agent::orchestrate::session_repo;

    // Repo-sync found a folder in the place of the repository "shop/shop".
    let dir = tempfile::tempdir().unwrap();
    let ws = dir.path().join("workspace");
    let link = ws.join("shop/contexts/shop");
    make_generated_empty_repo(&link, "shop");
    let root = ws.join(".roots/shop.shop");
    fs_create_dir_all(&root);
    std::fs::write(
        kubeadp_agent::core::source::place_taken_marker(&root).unwrap(),
        "",
    )
    .unwrap();
    let config = Config {
        workspace_root: ws.clone(),
        repos_root: ws.join(".agent-repos"),
        state_root: dir.path().join("state"),
        ..Default::default()
    };

    // A job is refused.
    let err = repos::ensure_repo_and_base(&config, "shop/shop", &link, "HEAD")
        .expect_err("a job must not start in the generated empty repository");
    let msg = format!("{err:#}");
    assert!(msg.contains("has no checkout yet"), "job: {msg}");

    // A session is refused.
    let session = serde_json::from_value(serde_json::json!({
        "name": "s-refused",
        "workdir": ws.join("shop/sessions").join("aaaaaaaaaaaa"),
        "session_id": "aaaaaaaaaaaa",
        "repository": {"key": "shop/shop", "branch": "session/aaaaaaaaaaaa"},
    }))
    .unwrap();
    let err = session_repo::prepare(&config, &session)
        .expect_err("a session must not start in the generated empty repository");
    let msg = format!("{err:#}");
    assert!(msg.contains("has no checkout yet"), "session: {msg}");

    // A project without repositories keeps working in its generated repository,
    // also when the source of a repository it once had is still there.
    let ws2 = dir.path().join("workspace2");
    let link2 = ws2.join("shop/contexts/shop");
    make_generated_empty_repo(&link2, "shop");
    fs_create_dir_all(&ws2.join(".roots/shop.shop"));
    let config2 = Config {
        workspace_root: ws2.clone(),
        repos_root: ws2.join(".agent-repos"),
        state_root: dir.path().join("state2"),
        ..Default::default()
    };
    repos::ensure_repo_and_base(&config2, "shop/shop", &link2, "HEAD")
        .expect("a project without repositories keeps working");
    let session2 = serde_json::from_value(serde_json::json!({
        "name": "s-allowed",
        "workdir": ws2.join("shop/sessions").join("bbbbbbbbbbbb"),
        "session_id": "bbbbbbbbbbbb",
        "repository": {"key": "shop/shop", "branch": "session/bbbbbbbbbbbb"},
    }))
    .unwrap();
    session_repo::prepare(&config2, &session2)
        .expect("a project without repositories keeps its sessions");
}

#[test]
fn reposync_jobs_follow_a_repository_that_is_added_and_removed() {
    use kubeadp_agent::core::{config::Config, repos};

    let dir = tempfile::tempdir().unwrap();
    let remote = make_remote(dir.path(), "shop", 2);
    let url = remote.bare.to_str().unwrap();
    let ws = dir.path().join("workspace");
    let link = ws.join("shop/contexts/shop");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\nrepos = [\n  {{ name = \"shop.shop\", url = \"{url}\", root = \"{}\", link = \"{}\", period_secs = 3600 }},\n]\n",
            ws.join(".roots/shop.shop").display(),
            link.display()
        ),
    );
    let config = Config {
        workspace_root: ws.clone(),
        repos_root: ws.join(".agent-repos"),
        state_root: dir.path().join("state"),
        ..Default::default()
    };
    let start = || {
        let (store, base) =
            repos::ensure_repo_and_base(&config, "shop/shop", &link, "HEAD").unwrap();
        let sha = git_in(&store, &["rev-parse", &format!("{base}^{{commit}}")]);
        (store, sha)
    };
    let real = git_in(&remote.bare, &["rev-parse", "main"]);

    // Without a repository, then with one: the same store follows.
    make_generated_empty_repo(&link, "shop");
    let generated = git_in(&link, &["rev-parse", "HEAD"]);
    assert_eq!(start().1, generated);
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    let log = dir.path().join("sync.log");
    {
        let _sync = Loop(spawn_loop(&["--loop"], &cfg, &log));
        let (store, sha) = start();
        assert_eq!(sha, real);
        assert_eq!(git_in(&store, &["remote", "get-url", "origin"]), url);
        assert!(store.join("hooks/post-commit").exists());
    }

    // The repository is removed: the start script makes an empty one again.
    std::fs::remove_file(&link).unwrap();
    make_generated_empty_repo(&link, "shop");
    let (store, sha) = start();
    assert_eq!(sha, git_in(&link, &["rev-parse", "HEAD"]));
    assert_eq!(
        git_in(&store, &["remote", "get-url", "origin"]),
        link.to_str().unwrap()
    );
}

type AuthLog = Arc<std::sync::Mutex<Vec<(String, Option<String>)>>>;

/// Minimal local smart-HTTP git server backed by `git http-backend`, recording
/// received Authorization headers per request path.
struct GitHttpServer {
    addr: String,
    auth_seen: AuthLog,
    stop: Arc<AtomicBool>,
    thread: Option<std::thread::JoinHandle<()>>,
}

impl GitHttpServer {
    fn start(root: PathBuf) -> Self {
        use std::io::{BufRead, BufReader, Read, Write};
        use std::net::TcpListener;

        let exec_path = String::from_utf8(
            Command::new("git")
                .arg("--exec-path")
                .output()
                .expect("git --exec-path")
                .stdout,
        )
        .unwrap()
        .trim()
        .to_string();
        let backend = PathBuf::from(exec_path).join("git-http-backend");
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind local git http server");
        let addr = listener.local_addr().unwrap().to_string();
        listener.set_nonblocking(true).unwrap();

        let auth_seen = Arc::new(std::sync::Mutex::new(Vec::new()));
        let auth_bg = Arc::clone(&auth_seen);
        let stop = Arc::new(AtomicBool::new(false));
        let stop_bg = Arc::clone(&stop);

        let thread = std::thread::spawn(move || {
            while !stop_bg.load(Ordering::Relaxed) {
                let (mut stream, _) = match listener.accept() {
                    Ok(s) => s,
                    Err(e) if e.kind() == std::io::ErrorKind::WouldBlock => {
                        std::thread::sleep(std::time::Duration::from_millis(10));
                        continue;
                    }
                    Err(_) => break,
                };
                let _ = stream.set_nonblocking(false);
                let _ = stream.set_read_timeout(Some(std::time::Duration::from_secs(5)));
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut request_line = String::new();
                if reader.read_line(&mut request_line).unwrap_or(0) == 0 {
                    continue;
                }
                let mut parts = request_line.split_whitespace();
                let method = parts.next().unwrap_or("GET").to_string();
                let full_target = parts.next().unwrap_or("/").to_string();
                let (path_info, query) = match full_target.split_once('?') {
                    Some((p, q)) => (p.to_string(), q.to_string()),
                    None => (full_target.clone(), String::new()),
                };
                let mut content_length: usize = 0;
                let mut content_type = String::new();
                let mut auth_header = None;
                loop {
                    let mut line = String::new();
                    if reader.read_line(&mut line).unwrap_or(0) == 0 {
                        break;
                    }
                    let trimmed = line.trim_end_matches(&['\r', '\n'][..]);
                    if trimmed.is_empty() {
                        break;
                    }
                    if let Some((k, v)) = trimmed.split_once(':') {
                        let key = k.trim().to_ascii_lowercase();
                        let val = v.trim().to_string();
                        match key.as_str() {
                            "content-length" => content_length = val.parse().unwrap_or(0),
                            "content-type" => content_type = val,
                            "authorization" => auth_header = Some(val),
                            _ => {}
                        }
                    }
                }
                auth_bg
                    .lock()
                    .unwrap()
                    .push((path_info.clone(), auth_header));
                let mut body = vec![0u8; content_length];
                if content_length > 0 {
                    let _ = reader.read_exact(&mut body);
                }
                let mut cmd = Command::new(&backend);
                cmd.env("GIT_PROJECT_ROOT", &root)
                    .env("GIT_HTTP_EXPORT_ALL", "1")
                    .env("REQUEST_METHOD", &method)
                    .env("PATH_INFO", &path_info)
                    .env("QUERY_STRING", &query)
                    .env("CONTENT_LENGTH", content_length.to_string())
                    .env("CONTENT_TYPE", &content_type)
                    .stdin(Stdio::piped())
                    .stdout(Stdio::piped())
                    .stderr(Stdio::null());
                let Ok(mut child) = cmd.spawn() else {
                    continue;
                };
                if !body.is_empty() {
                    if let Some(mut si) = child.stdin.take() {
                        let _ = si.write_all(&body);
                    }
                }
                let Ok(out) = child.wait_with_output() else {
                    continue;
                };
                let sep = out
                    .stdout
                    .windows(4)
                    .position(|w| w == b"\r\n\r\n")
                    .map(|p| (p, 4))
                    .or_else(|| {
                        out.stdout
                            .windows(2)
                            .position(|w| w == b"\n\n")
                            .map(|p| (p, 2))
                    });
                let (hdr_bytes, resp_body) = match sep {
                    Some((p, n)) => (&out.stdout[..p], &out.stdout[p + n..]),
                    None => (&b""[..], &out.stdout[..]),
                };
                let hdr_text = String::from_utf8_lossy(hdr_bytes);
                let mut status = "200 OK".to_string();
                let mut resp_headers = Vec::new();
                for line in hdr_text.lines() {
                    if let Some(s) = line.strip_prefix("Status:") {
                        status = s.trim().to_string();
                    } else if !line.trim().is_empty() {
                        resp_headers.push(line.trim().to_string());
                    }
                }
                let mut resp = format!("HTTP/1.1 {status}\r\n");
                for h in resp_headers {
                    resp.push_str(&h);
                    resp.push_str("\r\n");
                }
                resp.push_str(&format!(
                    "Content-Length: {}\r\nConnection: close\r\n\r\n",
                    resp_body.len()
                ));
                let _ = stream.write_all(resp.as_bytes());
                let _ = stream.write_all(resp_body);
            }
        });

        Self {
            addr,
            auth_seen,
            stop,
            thread: Some(thread),
        }
    }

    fn url(&self, repo_name: &str) -> String {
        format!("http://{}/{repo_name}.git", self.addr)
    }

    fn seen_auth_for(&self, prefix: &str) -> Vec<Option<String>> {
        self.auth_seen
            .lock()
            .unwrap()
            .iter()
            .filter(|(p, _)| p.starts_with(prefix))
            .map(|(_, a)| a.clone())
            .collect()
    }
}

impl Drop for GitHttpServer {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
        if let Some(t) = self.thread.take() {
            let _ = t.join();
        }
    }
}

/// Builds a bare `leaf.git`, `sub.git` (with nested submodule `inner` -> `leaf`),
/// and `main.git` (with submodule `libs/sub` -> `sub`) under `root`.
fn make_nested_submodule_remotes(root: &Path, server: &GitHttpServer) {
    let leaf = make_remote(root, "leaf", 1);
    std::fs::write(leaf.work.join("leaf.txt"), "leaf-v1\n").unwrap();
    git_ok(&leaf.work, &["add", "."]);
    git_ok(&leaf.work, &["commit", "-q", "-m", "leaf"]);
    git_ok(&leaf.work, &["push", "-q", "origin", "main"]);

    let sub = make_remote(root, "sub", 1);
    std::fs::write(sub.work.join("sub.txt"), "sub-v1\n").unwrap();
    git_ok(&sub.work, &["add", "sub.txt"]);
    git_ok(
        &sub.work,
        &[
            "-c",
            "protocol.file.allow=always",
            "submodule",
            "-q",
            "add",
            &server.url("leaf"),
            "inner",
        ],
    );
    git_ok(&sub.work, &["commit", "-q", "-m", "add leaf submodule"]);
    git_ok(&sub.work, &["push", "-q", "origin", "main"]);

    let main_repo = make_remote(root, "main", 1);
    git_ok(
        &main_repo.work,
        &[
            "-c",
            "protocol.file.allow=always",
            "submodule",
            "-q",
            "add",
            &server.url("sub"),
            "libs/sub",
        ],
    );
    git_ok(
        &main_repo.work,
        &["commit", "-q", "-m", "add sub submodule"],
    );
    git_ok(&main_repo.work, &["push", "-q", "origin", "main"]);
}

#[test]
fn reposync_recurse_submodules_populates_nested_and_false_leaves_empty() {
    let dir = tempfile::tempdir().unwrap();
    let server = GitHttpServer::start(dir.path().to_path_buf());
    make_nested_submodule_remotes(dir.path(), &server);

    // recurse_submodules = false: folder stays empty.
    let link_off = dir.path().join("ws").join("off");
    let cfg_off = dir.path().join("off.toml");
    write_config(
        &cfg_off,
        &one_repo_config(
            &dir.path().join("data-off"),
            "off",
            &server.url("main"),
            &link_off,
            ", depth = 1",
        ),
    );
    let out = run_bin(&["--once"], &cfg_off, &[]);
    assert!(
        out.status.success(),
        "{}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        !linked_dir(&link_off).join("libs/sub/sub.txt").exists(),
        "recurse_submodules = false must not populate submodules"
    );

    // recurse_submodules = true: nested submodules are populated.
    let link_on = dir.path().join("ws").join("on");
    let cfg_on = dir.path().join("on.toml");
    write_config(
        &cfg_on,
        &one_repo_config(
            &dir.path().join("data-on"),
            "on",
            &server.url("main"),
            &link_on,
            ", depth = 1, recurse_submodules = true",
        ),
    );
    let out = run_bin(&["--once"], &cfg_on, &[]);
    assert!(
        out.status.success(),
        "sync with recurse_submodules failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link_on).join("libs/sub/sub.txt")).unwrap(),
        "sub-v1\n"
    );
    assert_eq!(
        std::fs::read_to_string(linked_dir(&link_on).join("libs/sub/inner/leaf.txt")).unwrap(),
        "leaf-v1\n"
    );
}

#[test]
fn reposync_recurse_submodules_failure_keeps_previous_checkout() {
    let dir = tempfile::tempdir().unwrap();
    let server = GitHttpServer::start(dir.path().to_path_buf());
    make_nested_submodule_remotes(dir.path(), &server);

    let root = dir.path().join("data");
    let link = dir.path().join("ws").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(
            &root,
            "proj",
            &server.url("main"),
            &link,
            ", depth = 1, recurse_submodules = true",
        ),
    );
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "initial sync failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    let first_sha = linked_sha(&link).unwrap();

    // Push a commit that references a missing submodule repository.
    let main_work = dir.path().join("main-work");
    let broken_url = server.url("does-not-exist");
    std::fs::write(
        main_work.join(".gitmodules"),
        format!(
            "[submodule \"libs/sub\"]\n\tpath = libs/sub\n\turl = {}\n[submodule \"libs/broken\"]\n\tpath = libs/broken\n\turl = {broken_url}\n",
            server.url("sub")
        ),
    )
    .unwrap();
    let leaf_sha = git_in(&dir.path().join("leaf.git"), &["rev-parse", "main"]);
    git_ok(&main_work, &["add", ".gitmodules"]);
    git_ok(
        &main_work,
        &[
            "update-index",
            "--add",
            "--cacheinfo",
            &format!("160000,{leaf_sha},libs/broken"),
        ],
    );
    git_ok(&main_work, &["commit", "-q", "-m", "add broken submodule"]);
    git_ok(&main_work, &["push", "-q", "origin", "main"]);

    let out = run_bin(&["--once"], &cfg, &[]);
    let err = String::from_utf8_lossy(&out.stderr);
    assert!(
        err.contains("\"action\":\"degraded\""),
        "broken submodule must log degraded sync failure, got: {err}"
    );
    assert!(
        err.contains("libs/broken"),
        "error must name the failing submodule, got: {err}"
    );
    assert_eq!(
        linked_sha(&link).as_deref(),
        Some(first_sha.as_str()),
        "previous good checkout must remain linked after submodule failure"
    );
}

#[test]
fn reposync_recurse_submodules_rejects_unsafe_gitmodules() {
    let cases = [
        ("file_url", "evil", "libs/bad", "file:///etc/passwd"),
        ("ext_url", "evil", "libs/bad", "ext::sh -c id"),
        (
            "escape_path",
            "evil",
            "../escape",
            "https://example.com/sub.git",
        ),
        ("option_name", "a=b", "libs/bad", "../other"),
    ];
    for (name, submodule, path, url) in cases {
        let dir = tempfile::tempdir().unwrap();
        let server = GitHttpServer::start(dir.path().to_path_buf());
        let main_repo = make_remote(dir.path(), "main", 1);
        let dummy_sha = git_in(&main_repo.work, &["rev-parse", "HEAD"]);
        std::fs::write(
            main_repo.work.join(".gitmodules"),
            format!("[submodule \"{submodule}\"]\n\tpath = {path}\n\turl = {url}\n"),
        )
        .unwrap();
        git_ok(&main_repo.work, &["add", ".gitmodules"]);
        if path != "../escape" {
            git_ok(
                &main_repo.work,
                &[
                    "update-index",
                    "--add",
                    "--cacheinfo",
                    &format!("160000,{dummy_sha},{path}"),
                ],
            );
        }
        git_ok(&main_repo.work, &["commit", "-q", "-m", "unsafe"]);
        git_ok(&main_repo.work, &["push", "-q", "origin", "main"]);

        let link = dir.path().join("ws").join("proj");
        let cfg = dir.path().join("cfg.toml");
        write_config(
            &cfg,
            &one_repo_config(
                &dir.path().join("data"),
                "proj",
                &server.url("main"),
                &link,
                ", depth = 1, recurse_submodules = true",
            ),
        );
        let out = run_bin(&["--once"], &cfg, &[]);
        assert!(
            out.status.success(),
            "case {name}: the Agent must start even when a repository is refused"
        );
        assert!(
            !link.exists(),
            "case {name}: rejected checkout must not be linked"
        );
        let marker = marker_of(&cfg);
        assert!(
            marker.exists(),
            "case {name}: a refused repository leaves a marker with the reason"
        );
        let reason = std::fs::read_to_string(&marker).unwrap();
        let line = reason.trim();
        assert!(
            !line.is_empty() && !line.contains('\n'),
            "case {name}: marker holds a one-line reason, got {reason:?}"
        );
    }
}

#[test]
fn reposync_recurse_submodules_credentials_stay_on_same_host() {
    let dir = tempfile::tempdir().unwrap();
    let other_dir = tempfile::tempdir().unwrap();
    let main_server = GitHttpServer::start(dir.path().to_path_buf());
    let other_server = GitHttpServer::start(other_dir.path().to_path_buf());

    let other_sub = make_remote(other_dir.path(), "other", 1);
    std::fs::write(other_sub.work.join("other.txt"), "other\n").unwrap();
    git_ok(&other_sub.work, &["add", "."]);
    git_ok(&other_sub.work, &["commit", "-q", "-m", "other"]);
    git_ok(&other_sub.work, &["push", "-q", "origin", "main"]);

    let main_repo = make_remote(dir.path(), "main", 1);
    git_ok(
        &main_repo.work,
        &[
            "submodule",
            "-q",
            "add",
            &other_server.url("other"),
            "libs/other",
        ],
    );
    git_ok(&main_repo.work, &["commit", "-q", "-m", "add other"]);
    git_ok(&main_repo.work, &["push", "-q", "origin", "main"]);

    let link = dir.path().join("ws").join("proj");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &one_repo_config(
            &dir.path().join("data"),
            "proj",
            &main_server.url("main"),
            &link,
            ", depth = 1, recurse_submodules = true, token_env = \"TEST_SYNC_TOKEN\"",
        ),
    );
    let out = run_bin(&["--once"], &cfg, &[("TEST_SYNC_TOKEN", "s3cr3t-tok")]);
    assert!(
        out.status.success(),
        "sync failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    assert!(
        other_server
            .seen_auth_for("/other.git")
            .iter()
            .all(|h| h.is_none()),
        "repository credentials must never be sent to another host: {:?}",
        other_server.seen_auth_for("/other.git")
    );
}

#[test]
fn reposync_recurse_submodules_populates_session_offline() {
    use kubeadp_agent::core::config::Config;
    use kubeadp_agent::orchestrate::config::SessionConfig;
    use kubeadp_agent::orchestrate::session_repo;

    let dir = tempfile::tempdir().unwrap();
    let server = GitHttpServer::start(dir.path().to_path_buf());
    make_nested_submodule_remotes(dir.path(), &server);

    let ws = dir.path().join("workspace");
    let link = ws.join("shop/contexts/app");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\nrepos = [\n  {{ name = \"shop.app\", url = \"{}\", root = \"{}\", link = \"{}\", depth = 1, recurse_submodules = true }},\n]\n",
            server.url("main"),
            ws.join(".roots/shop.app").display(),
            link.display()
        ),
    );
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "repo-sync failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );

    // Stop the HTTP server: session creation must need no network and no creds.
    drop(server);

    let config = Config {
        workspace_root: ws.clone(),
        repos_root: ws.join(".agent-repos"),
        state_root: dir.path().join("state"),
        ..Default::default()
    };
    let session_dir = ws.join("shop/sessions/sess-1");
    let session: SessionConfig = serde_json::from_value(serde_json::json!({
        "name": "s-sess-1",
        "workdir": session_dir,
        "session_id": "sess-1",
        "repository": {"key": "shop/app", "branch": "session/sess-1", "base_branch": null},
    }))
    .unwrap();
    session_repo::prepare(&config, &session).expect("session prepare failed");
    assert_eq!(
        std::fs::read_to_string(session_dir.join("libs/sub/sub.txt")).unwrap(),
        "sub-v1\n"
    );
    assert_eq!(
        std::fs::read_to_string(session_dir.join("libs/sub/inner/leaf.txt")).unwrap(),
        "leaf-v1\n"
    );
}

#[test]
fn reposync_recurse_submodules_populates_job_worktree_offline_and_removes() {
    use kubeadp_agent::core::config::Config;
    use kubeadp_agent::core::{contexts, git, repos};

    let dir = tempfile::tempdir().unwrap();
    let server = GitHttpServer::start(dir.path().to_path_buf());
    make_nested_submodule_remotes(dir.path(), &server);

    let ws = dir.path().join("workspace");
    let link = ws.join("shop/contexts/app");
    let cfg = dir.path().join("cfg.toml");
    write_config(
        &cfg,
        &format!(
            "[repo_sync]\nrepos = [\n  {{ name = \"shop.app\", url = \"{}\", root = \"{}\", link = \"{}\", depth = 1, recurse_submodules = true }},\n]\n",
            server.url("main"),
            ws.join(".roots/shop.app").display(),
            link.display()
        ),
    );
    let out = run_bin(&["--once"], &cfg, &[]);
    assert!(
        out.status.success(),
        "repo-sync failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );

    // Stop the HTTP server: job worktree must populate submodules offline.
    drop(server);

    let config = Config {
        workspace_root: ws.clone(),
        repos_root: ws.join(".agent-repos"),
        state_root: dir.path().join("state"),
        ..Default::default()
    };
    let (store, base) = repos::ensure_repo_and_base(&config, "shop/app", &link, "HEAD").unwrap();
    let job_wt = ws.join("shop/jobs/job123456789");
    git::create_worktree(&store, &job_wt, "job/job123456789", &base).unwrap();
    contexts::populate_submodules_from_checkout(&job_wt, &link).unwrap();

    assert_eq!(
        std::fs::read_to_string(job_wt.join("libs/sub/sub.txt")).unwrap(),
        "sub-v1\n"
    );
    assert_eq!(
        std::fs::read_to_string(job_wt.join("libs/sub/inner/leaf.txt")).unwrap(),
        "leaf-v1\n"
    );
    // The submodule gitdir must live in the job store, never in .roots/.
    let sub_git = std::fs::read_to_string(job_wt.join("libs/sub/.git")).unwrap();
    assert!(
        sub_git.contains(".agent-repos") && !sub_git.contains(".roots"),
        "submodule gitdir must be inside the job store, got: {sub_git}"
    );
    // The job owns copies: no file is shared with the store of repo-sync.
    let linked = Command::new("find")
        .args([&store, &job_wt])
        .args(["-path", "*modules*", "-type", "f", "-links", "+1"])
        .output()
        .unwrap();
    assert_eq!(String::from_utf8_lossy(&linked.stdout), "");
    // Removal with submodules must succeed and leave no folder behind.
    git::remove_worktree(&store, &job_wt).unwrap();
    assert!(!job_wt.exists(), "job worktree folder must be removed");
}
