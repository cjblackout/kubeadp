// Copyright Contributors to the kubeadp project

use anyhow::{Context, Result};
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};

/// Returns the root directory holding per-job XDG data directories (`<state_root>/job-data`).
pub fn job_data_root(state_root: &Path) -> PathBuf {
    state_root.join("job-data")
}

/// Returns the per-job data root (`<state_root>/job-data/<job_id>`).
pub fn job_data_dir(state_root: &Path, job_id: &str) -> PathBuf {
    job_data_root(state_root).join(job_id)
}

/// Per-job XDG base directories under `<state_root>/job-data/<job_id>`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PerJobXdgDirs {
    pub root: PathBuf,
    pub data: PathBuf,
    pub state: PathBuf,
    pub cache: PathBuf,
}

impl PerJobXdgDirs {
    pub fn for_job(state_root: &Path, job_id: &str) -> Self {
        let root = job_data_dir(state_root, job_id);
        Self {
            data: root.join("data"),
            state: root.join("state"),
            cache: root.join("cache"),
            root,
        }
    }
}

fn create_dir_0700(path: &Path) -> Result<()> {
    fs::create_dir_all(path)
        .with_context(|| format!("failed to create directory '{}'", path.display()))?;
    fs::set_permissions(path, fs::Permissions::from_mode(0o700))
        .with_context(|| format!("failed to set 0700 permissions on '{}'", path.display()))?;
    Ok(())
}

/// Creates `<state_root>/job-data/<job_id>/{data,state,cache}` with mode `0700`
/// and seeds opencode auth files (`auth.json`, `mcp-auth.json`) from
/// `sandbox_home` when present.
pub fn prepare_job_data_dirs(
    state_root: &Path,
    job_id: &str,
    sandbox_home: &Path,
    engine: Option<&str>,
) -> Result<PerJobXdgDirs> {
    let dirs = PerJobXdgDirs::for_job(state_root, job_id);
    create_dir_0700(&dirs.root)?;
    create_dir_0700(&dirs.data)?;
    create_dir_0700(&dirs.state)?;
    create_dir_0700(&dirs.cache)?;

    if engine == Some("opencode") {
        seed_opencode_auth(sandbox_home, &dirs.data)?;
    }

    Ok(dirs)
}

fn seed_opencode_auth(sandbox_home: &Path, data_dir: &Path) -> Result<()> {
    let src_dir = sandbox_home.join(".local").join("share").join("opencode");
    let dst_dir = data_dir.join("opencode");

    for file_name in ["auth.json", "mcp-auth.json"] {
        let src = src_dir.join(file_name);
        if !src.is_file() {
            continue;
        }
        create_dir_0700(&dst_dir)?;
        let dst = dst_dir.join(file_name);
        fs::copy(&src, &dst).with_context(|| {
            format!(
                "failed to copy opencode auth file '{}' to '{}'",
                src.display(),
                dst.display()
            )
        })?;
        fs::set_permissions(&dst, fs::Permissions::from_mode(0o600))
            .with_context(|| format!("failed to set 0600 permissions on '{}'", dst.display()))?;
    }

    Ok(())
}

/// Returns whether `meta` should use a per-job XDG data directory.
///
/// New jobs always get a per-job directory, and retries of jobs that already
/// have `job-data/<job_id>` reuse it. A retry/resume of a legacy job (no
/// `job-data/<job_id>` directory and `retry_count > 0` or `conversation_id`
/// already recorded) falls back to the shared `HOME` data directory so its
/// existing conversation is not lost.
pub fn should_use_per_job_data_dir_for(
    dir_exists: bool,
    retry_count: u32,
    has_conversation_id: bool,
) -> bool {
    if dir_exists {
        return true;
    }
    !(retry_count > 0 || has_conversation_id)
}

pub fn should_use_per_job_data_dir(
    state_root: &Path,
    meta: &crate::core::job::JobMetadata,
) -> bool {
    // The home of the job lies in the same directory and exists for every job.
    should_use_per_job_data_dir_for(
        PerJobXdgDirs::for_job(state_root, &meta.job_id)
            .data
            .exists(),
        meta.retry_count,
        meta.conversation_id.is_some(),
    )
}

/// Seeds a forked child job's per-job data directory from its parent job's
/// per-job data directory (copying `opencode.db` as a standalone, consistent
/// database, plus `auth.json` and `mcp-auth.json` if present). If the parent
/// has no per-job data directory (legacy job), this is a no-op.
pub fn seed_fork_job_data(
    state_root: &Path,
    parent_job_id: &str,
    child_job_id: &str,
) -> Result<()> {
    let parent_root = job_data_dir(state_root, parent_job_id);
    if !parent_root.is_dir() {
        return Ok(());
    }
    let child_dirs = PerJobXdgDirs::for_job(state_root, child_job_id);
    create_dir_0700(&child_dirs.root)?;
    create_dir_0700(&child_dirs.data)?;
    create_dir_0700(&child_dirs.state)?;
    create_dir_0700(&child_dirs.cache)?;

    let src_opencode = parent_root.join("data").join("opencode");
    if src_opencode.is_dir() {
        let dst_opencode = child_dirs.data.join("opencode");
        create_dir_0700(&dst_opencode)?;
        let src_db = src_opencode.join("opencode.db");
        if src_db.is_file() {
            copy_opencode_db(&src_db, &dst_opencode.join("opencode.db"))?;
        }
        for file_name in ["auth.json", "mcp-auth.json"] {
            let src = src_opencode.join(file_name);
            if !src.is_file() {
                continue;
            }
            let dst = dst_opencode.join(file_name);
            fs::copy(&src, &dst).with_context(|| {
                format!(
                    "failed to copy fork opencode file '{}' to '{}'",
                    src.display(),
                    dst.display()
                )
            })?;
            fs::set_permissions(&dst, fs::Permissions::from_mode(0o600)).with_context(|| {
                format!("failed to set 0600 permissions on '{}'", dst.display())
            })?;
        }
    }

    Ok(())
}

/// Copies the parent's opencode database into the child as a standalone,
/// consistent database file, including data that is still in the parent's
/// `-wal` file.
fn copy_opencode_db(src: &Path, dst: &Path) -> Result<()> {
    let conn =
        rusqlite::Connection::open_with_flags(src, rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY)
            .with_context(|| {
                format!(
                    "failed to open parent opencode database '{}'",
                    src.display()
                )
            })?;
    let dst_sql = dst.to_string_lossy().replace('\'', "''");
    conn.execute_batch(&format!("VACUUM INTO '{dst_sql}';"))
        .with_context(|| {
            format!(
                "failed to copy fork opencode database '{}' to '{}'",
                src.display(),
                dst.display()
            )
        })?;
    fs::set_permissions(dst, fs::Permissions::from_mode(0o600))
        .with_context(|| format!("failed to set 0600 permissions on '{}'", dst.display()))?;
    Ok(())
}

/// Removes `<state_root>/job-data/<job_id>` if it exists.
pub fn remove_job_data_dir(state_root: &Path, job_id: &str) -> std::io::Result<()> {
    let dir = job_data_dir(state_root, job_id);
    if dir.exists() {
        fs::remove_dir_all(&dir)?;
    }
    Ok(())
}

/// Ensures an opencode conversation's stored `directory` in `opencode.db`
/// exists before resuming it on retry. When the folder where the conversation
/// last ran is gone (for example a clone inside a previous run's private
/// `/tmp`), rewrites the row to `meta.worktree_path` so `opencode run
/// --session <id>` does not fail with `Location not found`.
pub fn repair_opencode_session_directory(
    state_root: &Path,
    sandbox_home: &Path,
    meta: &crate::core::job::JobMetadata,
    conversation_id: &str,
) -> Result<bool> {
    let db_path = if should_use_per_job_data_dir(state_root, meta) {
        PerJobXdgDirs::for_job(state_root, &meta.job_id)
            .data
            .join("opencode")
            .join("opencode.db")
    } else {
        sandbox_home
            .join(".local")
            .join("share")
            .join("opencode")
            .join("opencode.db")
    };
    repair_opencode_session_directory_at(&db_path, conversation_id, &meta.worktree_path)
}

/// Rewrites `directory` for `conversation_id` in `db_path` to `worktree_path`
/// when the recorded directory no longer exists on disk. Checks `session_v2`
/// (OpenCode v2) and falls back to `session` (older OpenCode schemas).
pub fn repair_opencode_session_directory_at(
    db_path: &Path,
    conversation_id: &str,
    worktree_path: &Path,
) -> Result<bool> {
    if !db_path.is_file() {
        return Ok(false);
    }
    let conn = rusqlite::Connection::open(db_path)
        .with_context(|| format!("failed to open opencode database '{}'", db_path.display()))?;
    for table in ["session_v2", "session"] {
        let has_table: bool = conn
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?1)",
                [table],
                |row| row.get(0),
            )
            .unwrap_or(false);
        if !has_table {
            continue;
        }
        let select_sql = format!("SELECT directory FROM {table} WHERE id = ?1");
        let existing: Option<String> =
            match conn.query_row(&select_sql, [conversation_id], |row| row.get(0)) {
                Ok(dir) => Some(dir),
                Err(rusqlite::Error::QueryReturnedNoRows) => None,
                Err(e) => {
                    return Err(e).with_context(|| {
                        format!(
                        "failed to query {table}.directory for session '{conversation_id}' in '{}'",
                        db_path.display()
                    )
                    });
                }
            };
        let Some(dir) = existing else {
            continue;
        };
        if Path::new(&dir).is_dir() {
            return Ok(false);
        }
        let target = worktree_path.to_string_lossy();
        let update_sql = format!("UPDATE {table} SET directory = ?1 WHERE id = ?2");
        conn.execute(
            &update_sql,
            rusqlite::params![target.as_ref(), conversation_id],
        )
        .with_context(|| {
            format!(
                "failed to update {table}.directory for session '{conversation_id}' in '{}'",
                db_path.display()
            )
        })?;
        tracing::info!(
            component = "worker",
            session_id = conversation_id,
            table,
            old_directory = %dir,
            new_directory = %target,
            "rewrote missing opencode session directory to job worktree"
        );
        return Ok(true);
    }
    Ok(false)
}

/// Logs a startup notice when the legacy shared opencode SQLite database
/// under `sandbox_home` exceeds 1 GiB.
pub fn check_shared_opencode_db(sandbox_home: &Path) {
    let db_path = sandbox_home
        .join(".local")
        .join("share")
        .join("opencode")
        .join("opencode.db");
    if let Ok(meta) = fs::metadata(&db_path) {
        const ONE_GIB: u64 = 1024 * 1024 * 1024;
        if meta.len() > ONE_GIB {
            tracing::warn!(
                component = "worker",
                bytes = meta.len(),
                path = %db_path.display(),
                error = "shared opencode database exceeds 1 GiB",
                action = "degraded",
                "shared opencode database is large; per-job data dirs are used from now on"
            );
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::tempdir;

    #[test]
    fn test_seed_opencode_auth_copies_with_0600_and_skips_when_absent() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let home = tmp.path().join("home");
        let src_dir = home.join(".local/share/opencode");
        fs::create_dir_all(&src_dir).unwrap();
        fs::write(src_dir.join("auth.json"), r#"{"token":"secret"}"#).unwrap();
        // mcp-auth.json intentionally absent

        let dirs = prepare_job_data_dirs(&state_root, "job-1", &home, Some("opencode")).unwrap();
        let dst_auth = dirs.data.join("opencode/auth.json");
        assert!(dst_auth.exists());
        assert_eq!(
            fs::read_to_string(&dst_auth).unwrap(),
            r#"{"token":"secret"}"#
        );
        let mode = fs::metadata(&dst_auth).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);

        assert!(!dirs.data.join("opencode/mcp-auth.json").exists());

        let root_mode = fs::metadata(&dirs.root).unwrap().permissions().mode() & 0o777;
        assert_eq!(root_mode, 0o700);
    }

    #[test]
    fn test_remove_job_data_dir_removes_directory() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let home = tmp.path().join("home");
        let dirs =
            prepare_job_data_dirs(&state_root, "job-clean", &home, Some("opencode")).unwrap();
        assert!(dirs.root.exists());

        remove_job_data_dir(&state_root, "job-clean").unwrap();
        assert!(!dirs.root.exists());
    }

    #[test]
    fn test_should_use_per_job_data_dir_decision() {
        assert!(should_use_per_job_data_dir_for(false, 0, false));
        assert!(!should_use_per_job_data_dir_for(false, 1, true));
        assert!(!should_use_per_job_data_dir_for(false, 0, true));
        assert!(should_use_per_job_data_dir_for(true, 1, true));
    }

    #[test]
    fn test_seed_fork_job_data_copies_db_and_skips_legacy_parent() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let home = tmp.path().join("home");

        // Legacy parent (no job-data dir): no-op.
        seed_fork_job_data(&state_root, "legacy-parent", "child-1").unwrap();
        assert!(!job_data_dir(&state_root, "child-1").exists());

        // Parent with per-job opencode.db and auth file: copied to child with 0600.
        let parent_dirs =
            prepare_job_data_dirs(&state_root, "parent-1", &home, Some("opencode")).unwrap();
        let parent_oc = parent_dirs.data.join("opencode");
        fs::create_dir_all(&parent_oc).unwrap();
        let parent = rusqlite::Connection::open(parent_oc.join("opencode.db")).unwrap();
        parent
            .execute_batch("CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('x');")
            .unwrap();
        drop(parent);
        fs::write(parent_oc.join("auth.json"), r#"{"token":"secret"}"#).unwrap();

        seed_fork_job_data(&state_root, "parent-1", "child-2").unwrap();
        let child_oc = job_data_dir(&state_root, "child-2").join("data/opencode");
        let child_db = child_oc.join("opencode.db");
        let child = rusqlite::Connection::open(&child_db).unwrap();
        let rows: i64 = child
            .query_row("SELECT COUNT(*) FROM t", [], |r| r.get(0))
            .unwrap();
        assert_eq!(rows, 1);
        drop(child);
        assert_eq!(
            fs::metadata(&child_db).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert_eq!(
            fs::read_to_string(child_oc.join("auth.json")).unwrap(),
            r#"{"token":"secret"}"#
        );
    }

    #[test]
    fn test_seed_fork_job_data_copies_wal_db_as_standalone_database() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let home = tmp.path().join("home");

        // WAL-mode parent database with a row that is still in the -wal file;
        // the connection stays open across the fork.
        let parent_dirs =
            prepare_job_data_dirs(&state_root, "parent-wal", &home, Some("opencode")).unwrap();
        let parent_oc = parent_dirs.data.join("opencode");
        fs::create_dir_all(&parent_oc).unwrap();
        let parent = rusqlite::Connection::open(parent_oc.join("opencode.db")).unwrap();
        parent
            .execute_batch("PRAGMA journal_mode=WAL; CREATE TABLE t (v TEXT);")
            .unwrap();
        parent
            .execute("INSERT INTO t VALUES ('in-wal')", [])
            .unwrap();
        assert!(parent_oc.join("opencode.db-wal").exists());

        seed_fork_job_data(&state_root, "parent-wal", "child-wal").unwrap();

        let child_oc = job_data_dir(&state_root, "child-wal").join("data/opencode");
        assert!(
            !child_oc.join("opencode.db-wal").exists(),
            "child must not receive a -wal sidecar"
        );
        assert!(
            !child_oc.join("opencode.db-shm").exists(),
            "child must not receive a -shm sidecar"
        );
        let child = rusqlite::Connection::open(child_oc.join("opencode.db")).unwrap();
        let row: String = child
            .query_row("SELECT v FROM t", [], |r| r.get(0))
            .unwrap();
        assert_eq!(row, "in-wal");
        drop(parent);
    }

    #[test]
    fn test_repair_opencode_session_directory_rewrites_missing_dir_in_session_v2() {
        let tmp = tempdir().unwrap();
        let db = tmp.path().join("opencode.db");
        let worktree = tmp.path().join("worktree");
        fs::create_dir_all(&worktree).unwrap();
        let gone = tmp.path().join("gone-private-tmp");

        let conn = rusqlite::Connection::open(&db).unwrap();
        conn.execute_batch(
            "CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT NOT NULL);",
        )
        .unwrap();
        conn.execute(
            "INSERT INTO session_v2 (id, directory) VALUES (?1, ?2)",
            rusqlite::params!["ses_1", gone.to_string_lossy().as_ref()],
        )
        .unwrap();
        drop(conn);

        let updated = repair_opencode_session_directory_at(&db, "ses_1", &worktree).unwrap();
        assert!(
            updated,
            "expected missing session directory to be rewritten"
        );

        let conn = rusqlite::Connection::open(&db).unwrap();
        let got: String = conn
            .query_row(
                "SELECT directory FROM session_v2 WHERE id = 'ses_1'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(got, worktree.to_string_lossy());

        // Second call sees the existing directory and leaves it alone.
        let second = repair_opencode_session_directory_at(&db, "ses_1", &worktree).unwrap();
        assert!(
            !second,
            "expected existing session directory to be unchanged"
        );
    }

    #[test]
    fn test_repair_opencode_session_directory_keeps_existing_dir_and_handles_missing_db() {
        let tmp = tempdir().unwrap();
        let worktree = tmp.path().join("worktree");
        let existing = tmp.path().join("existing-subdir");
        fs::create_dir_all(&worktree).unwrap();
        fs::create_dir_all(&existing).unwrap();

        let missing_db = tmp.path().join("does-not-exist.db");
        assert!(!repair_opencode_session_directory_at(&missing_db, "ses_1", &worktree).unwrap());

        let db = tmp.path().join("legacy.db");
        let conn = rusqlite::Connection::open(&db).unwrap();
        conn.execute_batch("CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT NOT NULL);")
            .unwrap();
        conn.execute(
            "INSERT INTO session (id, directory) VALUES (?1, ?2)",
            rusqlite::params!["ses_ok", existing.to_string_lossy().as_ref()],
        )
        .unwrap();
        conn.execute(
            "INSERT INTO session (id, directory) VALUES (?1, ?2)",
            rusqlite::params![
                "ses_gone",
                tmp.path().join("gone").to_string_lossy().as_ref()
            ],
        )
        .unwrap();
        drop(conn);

        assert!(!repair_opencode_session_directory_at(&db, "ses_ok", &worktree).unwrap());
        assert!(repair_opencode_session_directory_at(&db, "ses_gone", &worktree).unwrap());

        let conn = rusqlite::Connection::open(&db).unwrap();
        let got_ok: String = conn
            .query_row(
                "SELECT directory FROM session WHERE id = 'ses_ok'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        let got_gone: String = conn
            .query_row(
                "SELECT directory FROM session WHERE id = 'ses_gone'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(got_ok, existing.to_string_lossy());
        assert_eq!(got_gone, worktree.to_string_lossy());
    }
}
