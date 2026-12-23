//! Per-run message queue for the antigravity send-message mid-run emulation
//! (design E4, B3).
//!
//! The claude PTY engines deliver a message into a live session directly; a
//! batch engine such as antigravity has no live prompt channel once a turn is
//! running. The emulation layer therefore keeps a per-run queue stored in
//! `a2a_message` table (origin/sender 'api') or lazily imported from legacy
//! worktree files.
//! Messages written while the run is paused are held there; resuming (or
//! the start of the next turn) drains the queue and feeds it to the wrapped
//! engine as one continuation prompt.

use rusqlite::params;
use std::fs::{File, OpenOptions};
use std::io::{BufRead, BufReader, Write};
use std::path::{Path, PathBuf};

use crate::engine::run::Run;

/// The queue file name (per worktree, keyed by run id, legacy).
pub const QUEUE_FILE_NAME: &str = ".engine-message-queue";

/// Escape a message into a single line: newlines become the two characters
/// `\n`, existing backslashes are doubled so the decoding is unambiguous.
pub fn escape_message(message: &str) -> String {
    message.replace('\\', "\\\\").replace('\n', "\\n")
}

/// The inverse of [`escape_message`]: restores newlines and single backslashes.
pub fn unescape_message(line: &str) -> String {
    let mut out = String::with_capacity(line.len());
    let mut chars = line.chars();
    while let Some(c) = chars.next() {
        if c == '\\' {
            match chars.next() {
                Some('n') => out.push('\n'),
                Some('\\') => out.push('\\'),
                _ => out.push(c),
            }
        } else {
            out.push(c);
        }
    }
    out
}

/// The queue file path for `run`: `<workdir>/.engine-message-queue`.
pub fn queue_path(run: &Run) -> PathBuf {
    run.workdir.join(QUEUE_FILE_NAME)
}

/// Appends `message` to the run's queue (in `a2a_message` table in state.sqlite if available,
/// falling back to file if no state database is present). Returns the number of messages now queued.
pub fn enqueue(run: &Run, message: &str) -> Result<usize, std::io::Error> {
    // If a state.sqlite exists in workdir or state_root, use table
    if let Some(state_root) = find_state_root(run) {
        if let Ok(db) = crate::state::StateDb::open(&state_root) {
            if let Ok(conn) = db.connection() {
                let msg_id = format!("msg-{}", uuid::Uuid::new_v4());
                let now = chrono::Utc::now().timestamp();
                conn.execute(
                    "INSERT INTO a2a_message (run_id, message_id, fake, sender, hop, framed, queued_at) \
                     VALUES (?1, ?2, 0, 'api', 0, ?3, ?4)",
                    params![run.id, msg_id, message, now],
                )
                .map_err(std::io::Error::other)?;
                return len(run);
            }
        }
    }

    let path = queue_path(run);
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)?;
    }
    let before = len(run).unwrap_or(0);
    let mut file = OpenOptions::new().create(true).append(true).open(&path)?;
    writeln!(file, "{}", escape_message(message))?;
    file.flush()?;
    Ok(before + 1)
}

/// The number of messages currently queued for `run`.
pub fn len(run: &Run) -> Result<usize, std::io::Error> {
    let mut total = 0;
    if let Some(state_root) = find_state_root(run) {
        if let Ok(db) = crate::state::StateDb::open(&state_root) {
            if let Ok(conn) = db.connection() {
                if let Ok(n) = conn.query_row(
                    "SELECT COUNT(*) FROM a2a_message WHERE run_id = ?1 AND sender = 'api' AND injected_at IS NULL",
                    params![run.id],
                    |row| row.get::<_, usize>(0),
                ) {
                    total += n;
                }
            }
        }
    }

    let path = queue_path(run);
    if path.exists() {
        if let Ok(file) = File::open(&path) {
            let reader = BufReader::new(file);
            for l in reader.lines().map_while(Result::ok) {
                if !l.trim().is_empty() {
                    total += 1;
                }
            }
        }
    }
    Ok(total)
}

/// The messages currently queued for `run`, in order.
pub fn peek(run: &Run) -> Result<Vec<String>, std::io::Error> {
    let mut messages = Vec::new();
    if let Some(state_root) = find_state_root(run) {
        if let Ok(db) = crate::state::StateDb::open(&state_root) {
            if let Ok(conn) = db.connection() {
                if let Ok(mut stmt) = conn.prepare(
                    "SELECT framed FROM a2a_message \
                     WHERE run_id = ?1 AND sender = 'api' AND injected_at IS NULL \
                     ORDER BY queued_at ASC, message_id ASC",
                ) {
                    if let Ok(rows) = stmt.query_map(params![run.id], |row| row.get::<_, String>(0))
                    {
                        for msg in rows.flatten() {
                            messages.push(msg);
                        }
                    }
                }
            }
        }
    }

    let path = queue_path(run);
    if path.exists() {
        messages.extend(read_legacy(&path));
    }
    Ok(messages)
}

/// Drains the queue: marks the table rows injected, removes the legacy file, and
/// returns the messages in order. The rows are read by the same statement that
/// marks them, so a message that arrives meanwhile stays queued.
pub fn drain(run: &Run) -> Result<Vec<String>, std::io::Error> {
    let mut messages = Vec::new();
    if let Some(state_root) = find_state_root(run) {
        if let Ok(db) = crate::state::StateDb::open(&state_root) {
            if let Ok(conn) = db.connection() {
                messages = mark_injected(&conn, &run.id).map_err(std::io::Error::other)?;
            }
        }
    }

    let path = queue_path(run);
    if path.exists() {
        messages.extend(read_legacy(&path));
        let _ = std::fs::remove_file(&path);
    }
    Ok(messages)
}

fn mark_injected(conn: &rusqlite::Connection, run_id: &str) -> rusqlite::Result<Vec<String>> {
    let mut stmt = conn.prepare(
        "UPDATE a2a_message SET injected_at = ?1, channel = 'drain' \
         WHERE run_id = ?2 AND sender = 'api' AND injected_at IS NULL \
         RETURNING queued_at, message_id, framed",
    )?;
    let now = chrono::Utc::now().timestamp();
    let mut rows = stmt
        .query_map(params![now, run_id], |row| {
            Ok((
                row.get::<_, i64>(0)?,
                row.get::<_, String>(1)?,
                row.get::<_, String>(2)?,
            ))
        })?
        .collect::<rusqlite::Result<Vec<_>>>()?;
    // RETURNING has no order.
    rows.sort();
    Ok(rows.into_iter().map(|(_, _, text)| text).collect())
}

fn read_legacy(path: &Path) -> Vec<String> {
    let Ok(file) = File::open(path) else {
        return Vec::new();
    };
    BufReader::new(file)
        .lines()
        .map_while(Result::ok)
        .filter(|l| !l.trim().is_empty())
        .map(|l| unescape_message(l.trim_end()))
        .collect()
}

/// Whether `path` is a queue file of this module (used by tests and to keep
/// `revert` from treating an abandoned queue as project work).
pub fn is_queue_path(path: &Path) -> bool {
    path.file_name()
        .map(|name| name == QUEUE_FILE_NAME)
        .unwrap_or(false)
}

fn find_state_root(run: &Run) -> Option<PathBuf> {
    // The daemon's global state root, when known (carried on the job view by
    // `Run::from_job`). This is where the authoritative `state.sqlite` lives,
    // so the send-message queue writes to the `a2a_message` table there and
    // never leaves a `.engine-message-queue` file behind in the worktree
    // (which would show up as project work in the diff).
    if let Some(root) = run.meta.get("state_root").and_then(|v| v.as_str()) {
        if Path::new(root).join("state.sqlite").is_file() {
            return Some(PathBuf::from(root));
        }
    }
    if run.workdir.join("state.sqlite").exists() {
        return Some(run.workdir.clone());
    }
    if let Some(parent) = run.workdir.parent() {
        if parent.join("state.sqlite").exists() {
            return Some(parent.to_path_buf());
        }
        if let Some(gp) = parent.parent() {
            if gp.join("state.sqlite").exists() {
                return Some(gp.to_path_buf());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::run::{Run, RunKind};

    /// A message sent to a job whose global state root is known (as the daemon
    /// always provides via `Run::from_job`) must land in the `a2a_message`
    /// table inside `<state_root>/state.sqlite` and never leave a
    /// `.engine-message-queue` file behind inside the worktree (which would
    /// otherwise show up as project work in the diff).
    #[test]
    fn enqueue_uses_state_db_not_worktree_when_state_root_known() {
        let state_root = tempfile::tempdir().unwrap();
        let workdir = tempfile::tempdir().unwrap();

        // Create the authoritative state database so find_state_root resolves it.
        crate::state::StateDb::open(state_root.path()).unwrap();

        let state_root_str = state_root.path().to_string_lossy().into_owned();
        let mut run = Run::new("job-test", RunKind::Job, workdir.path());
        run.meta = serde_json::json!({ "state_root": state_root_str });

        let n = enqueue(&run, "hello from the api").unwrap();
        assert_eq!(n, 1);

        // The message must be readable back through the queue.
        let peeked = peek(&run).unwrap();
        assert_eq!(peeked, vec!["hello from the api".to_string()]);
        assert_eq!(drain(&run).unwrap(), peeked);
        assert!(drain(&run).unwrap().is_empty());

        // No legacy worktree file may appear.
        assert!(
            !workdir.path().join(QUEUE_FILE_NAME).exists(),
            ".engine-message-queue must not be created in the worktree"
        );
    }

    /// Without a resolvable state database the queue still falls back to the
    /// legacy worktree file, so the field keeps working for directories that
    /// have no global state root (test fixtures, ad-hoc runs).
    #[test]
    fn enqueue_falls_back_to_worktree_file_without_state_db() {
        let workdir = tempfile::tempdir().unwrap();
        let run = Run::new("job-fallback", RunKind::Job, workdir.path());

        let n = enqueue(&run, "legacy").unwrap();
        assert_eq!(n, 1);
        assert!(workdir.path().join(QUEUE_FILE_NAME).exists());
        let peeked = peek(&run).unwrap();
        assert_eq!(peeked, vec!["legacy".to_string()]);
    }
}
