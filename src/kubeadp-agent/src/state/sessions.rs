//! Session store for supervisor and session state.

#[cfg(feature = "server")]
use super::StateDb;
#[cfg(feature = "server")]
use rusqlite::{params, params_from_iter, Connection, OpenFlags};
#[cfg(feature = "server")]
use std::collections::HashMap;
#[cfg(feature = "server")]
use std::time::SystemTime;

#[cfg(feature = "server")]
pub use crate::orchestrate::state::{SessionState, SessionStatus, SupervisorState};

#[cfg(feature = "server")]
const SUPERVISOR_STATE_ROW_VERSION: i64 = 1;

/// Upper bound on persisted session-events rows kept per session. The log is
/// pruned to this many newest rows on every append.
#[cfg(feature = "server")]
const MAX_SESSION_EVENTS_PER_SESSION: i64 = 2000;

/// Store handle for supervisor state and session states.
#[derive(Debug, Clone)]
pub struct SessionStore {
    #[cfg(feature = "server")]
    db: StateDb,
}

impl SessionStore {
    #[cfg(feature = "server")]
    pub fn new(db: StateDb) -> Self {
        Self { db }
    }

    #[cfg(not(feature = "server"))]
    pub fn new(_db: super::StateDb) -> Self {
        Self {}
    }

    /// Loads the supervisor state via a read-only connection.
    #[cfg(feature = "server")]
    pub fn load(&self) -> Result<Option<SupervisorState>, String> {
        let db_path = StateDb::db_path(self.db.state_root());
        if !db_path.exists() {
            return Ok(None);
        }
        let conn = Connection::open_with_flags(&db_path, OpenFlags::SQLITE_OPEN_READ_ONLY)
            .map_err(|e| {
                format!(
                    "Failed to open state database {} read-only: {}",
                    db_path.display(),
                    e
                )
            })?;
        conn.busy_timeout(std::time::Duration::from_secs(5))
            .map_err(|e| format!("Failed to set busy timeout on {}: {}", db_path.display(), e))?;

        // The heartbeat millisecond epoch (migration 4) is read when the
        // column exists; the read-only reader never migrates, so a database
        // written by an older binary selects a literal 0 and the stale check
        // falls back to the whole-second `heartbeat_epoch`.
        let has_ms_column: bool = {
            let mut stmt = conn
                .prepare("PRAGMA table_info(supervisor_state)")
                .map_err(|e| {
                    format!(
                        "Failed to inspect the supervisor_state table in {}: {}",
                        db_path.display(),
                        e
                    )
                })?;
            let rows = stmt
                .query_map([], |row| row.get::<_, String>(1))
                .map_err(|e| {
                    format!(
                        "Failed to read the supervisor_state columns in {}: {}",
                        db_path.display(),
                        e
                    )
                })?;
            let columns: Vec<String> = rows.filter_map(|c| c.ok()).collect();
            columns.iter().any(|c| c == "heartbeat_epoch_ms")
        };
        let supervisor_sql = if has_ms_column {
            "SELECT supervisor_pid, heartbeat, heartbeat_epoch, heartbeat_epoch_ms, status, version                  FROM supervisor_state WHERE id = 1"
        } else {
            "SELECT supervisor_pid, heartbeat, heartbeat_epoch, 0, status, version                  FROM supervisor_state WHERE id = 1"
        };

        let (pid, heartbeat, heartbeat_epoch, heartbeat_epoch_ms, status, version): (
            i64,
            String,
            i64,
            i64,
            String,
            i64,
        ) = match conn.query_row(supervisor_sql, [], |row| {
            Ok((
                row.get(0)?,
                row.get(1)?,
                row.get(2)?,
                row.get(3)?,
                row.get(4)?,
                row.get(5)?,
            ))
        }) {
            Ok(row) => row,
            Err(rusqlite::Error::QueryReturnedNoRows) => return Ok(None),
            Err(e) => {
                return Err(format!(
                    "Failed to read the supervisor state from {} (is the file corrupted?): {}",
                    db_path.display(),
                    e
                ));
            }
        };
        if version > SUPERVISOR_STATE_ROW_VERSION {
            return Err(format!(
                "Supervisor state in {} was written by a newer version (schema {} > {})",
                db_path.display(),
                version,
                SUPERVISOR_STATE_ROW_VERSION
            ));
        }

        // Backward compatibility: databases written before the
        // remote_control column existed (the reader never migrates).
        let has_rc_column: bool = {
            let mut stmt = conn
                .prepare("PRAGMA table_info(session_state)")
                .map_err(|e| {
                    format!(
                        "Failed to inspect the session_state table in {}: {}",
                        db_path.display(),
                        e
                    )
                })?;
            let columns: Vec<String> = stmt
                .query_map([], |row| row.get::<_, String>(1))
                .map_err(|e| {
                    format!(
                        "Failed to read the session_state table in {}: {}",
                        db_path.display(),
                        e
                    )
                })?
                .filter_map(|c| c.ok())
                .collect();
            columns.iter().any(|c| c == "remote_control")
        };
        // Backward compatibility: databases written before the
        // repo_note column existed (the reader never migrates).
        let has_repo_note_column: bool = {
            let mut stmt = conn
                .prepare("PRAGMA table_info(session_state)")
                .map_err(|e| {
                    format!(
                        "Failed to inspect the session_state table in {}: {}",
                        db_path.display(),
                        e
                    )
                })?;
            let columns: Vec<String> = stmt
                .query_map([], |row| row.get::<_, String>(1))
                .map_err(|e| {
                    format!(
                        "Failed to read the session_state table in {}: {}",
                        db_path.display(),
                        e
                    )
                })?
                .filter_map(|c| c.ok())
                .collect();
            columns.iter().any(|c| c == "repo_note")
        };
        let mut sessions = HashMap::new();
        {
            let sql = if has_rc_column && has_repo_note_column {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, COALESCE(remote_control, ''), COALESCE(repo_note, '')                             FROM session_state ORDER BY name"
            } else if has_rc_column {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, COALESCE(remote_control, ''), ''                             FROM session_state ORDER BY name"
            } else if has_repo_note_column {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, '', COALESCE(repo_note, '')                             FROM session_state ORDER BY name"
            } else {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, '', ''                             FROM session_state ORDER BY name"
            };
            let mut stmt = conn.prepare(sql).map_err(|e| {
                format!(
                    "Failed to read session state from {}: {}",
                    db_path.display(),
                    e
                )
            })?;
            let rows = stmt
                .query_map([], |row| {
                    Ok((
                        row.get::<_, String>(0)?,
                        row.get::<_, Option<i64>>(1)?,
                        row.get::<_, Option<String>>(2)?,
                        row.get::<_, Option<i64>>(3)?,
                        row.get::<_, Option<f64>>(4)?,
                        row.get::<_, i64>(5)?,
                        row.get::<_, Option<String>>(6)?,
                        row.get::<_, String>(7)?,
                        row.get::<_, Option<String>>(8)?,
                        row.get::<_, Option<String>>(9)?,
                        row.get::<_, Option<String>>(10)?,
                        row.get::<_, Option<String>>(11)?,
                    ))
                })
                .map_err(|e| {
                    format!(
                        "Failed to read session state from {}: {}",
                        db_path.display(),
                        e
                    )
                })?;
            for row in rows {
                let (
                    name,
                    pid,
                    start_time,
                    start_time_epoch,
                    uptime_secs,
                    restart_count,
                    last_exit_reason,
                    status_raw,
                    last_health_result,
                    engine,
                    remote_control_raw,
                    repo_note_raw,
                ) = row.map_err(|e| {
                    format!("Corrupted session state in {}: {}", db_path.display(), e)
                })?;
                let status = SessionStatus::parse(&status_raw).ok_or_else(|| {
                    format!(
                        "Corrupted session state in {}: unrecognized status '{}' for session '{}'",
                        db_path.display(),
                        status_raw,
                        name
                    )
                })?;
                let remote_control = remote_control_raw.filter(|s| !s.is_empty()).and_then(|s| {
                    serde_json::from_str::<
                        crate::orchestrate::remote_control::SessionRemoteControlStatus,
                    >(&s)
                    .ok()
                });
                sessions.insert(
                    name.clone(),
                    SessionState {
                        name,
                        pid: pid.map(|p| p as u32),
                        start_time,
                        start_time_epoch: start_time_epoch.map(|e| e as u64),
                        uptime_secs,
                        restart_count: restart_count as u32,
                        last_exit_reason,
                        status,
                        last_health_result,
                        engine,
                        desired_state: None,
                        remote_control,
                        start_blocked_lines: Vec::new(),
                        repo_note: repo_note_raw.filter(|s| !s.is_empty()),
                    },
                );
            }
        }

        Ok(Some(SupervisorState {
            supervisor_pid: pid as u32,
            heartbeat,
            heartbeat_epoch: heartbeat_epoch as u64,
            heartbeat_epoch_ms: heartbeat_epoch_ms.max(0) as u64,
            status,
            sessions,
        }))
    }

    /// Saves the supervisor state in one transaction.
    #[cfg(feature = "server")]
    pub fn save(&self, state: &SupervisorState) -> Result<(), String> {
        let db_path = StateDb::db_path(self.db.state_root());
        let conn = self.db.connection().map_err(|e| {
            format!(
                "Failed to open state database {}: {:#}",
                db_path.display(),
                e
            )
        })?;

        let now = now_epoch() as i64;
        let tx = conn.unchecked_transaction().map_err(|e| {
            format!(
                "Failed to begin a state transaction on {}: {}",
                db_path.display(),
                e
            )
        })?;

        tx.execute(
            "INSERT INTO supervisor_state (
                id, supervisor_pid, started, heartbeat, heartbeat_epoch, heartbeat_epoch_ms, status, version, updated_at
            ) VALUES (1, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
            ON CONFLICT(id) DO UPDATE SET
                supervisor_pid = excluded.supervisor_pid,
                heartbeat = excluded.heartbeat,
                heartbeat_epoch = excluded.heartbeat_epoch,
                heartbeat_epoch_ms = excluded.heartbeat_epoch_ms,
                status = excluded.status,
                version = excluded.version,
                updated_at = excluded.updated_at",
            params![
                state.supervisor_pid,
                state.heartbeat,
                state.heartbeat,
                state.heartbeat_epoch as i64,
                state.heartbeat_epoch_ms as i64,
                state.status,
                SUPERVISOR_STATE_ROW_VERSION,
                now,
            ],
        )
        .map_err(|e| format!("Failed to save the supervisor state row: {}", e))?;

        for session in state.sessions.values() {
            tx.execute(
                "INSERT INTO session_state (
                    name, pid, start_time, start_time_epoch, uptime_secs, restart_count,
                    last_exit_reason, status, last_health_result, engine, remote_control,
                    repo_note, updated_at
                ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)
                ON CONFLICT(name) DO UPDATE SET
                    pid = excluded.pid,
                    start_time = excluded.start_time,
                    start_time_epoch = excluded.start_time_epoch,
                    uptime_secs = excluded.uptime_secs,
                    restart_count = excluded.restart_count,
                    last_exit_reason = excluded.last_exit_reason,
                    status = excluded.status,
                    last_health_result = excluded.last_health_result,
                    engine = excluded.engine,
                    remote_control = excluded.remote_control,
                    repo_note = excluded.repo_note,
                    updated_at = excluded.updated_at",
                params![
                    session.name,
                    session.pid.map(|p| p as i64),
                    session.start_time,
                    session.start_time_epoch.map(|e| e as i64),
                    session.uptime_secs,
                    session.restart_count,
                    session.last_exit_reason,
                    session.status.to_string(),
                    session.last_health_result,
                    session.engine,
                    session
                        .remote_control
                        .as_ref()
                        .map(|rc| serde_json::to_string(rc).unwrap_or_default()),
                    session.repo_note.as_deref(),
                    now,
                ],
            )
            .map_err(|e| format!("Failed to save session state for '{}': {}", session.name, e))?;
        }

        if state.sessions.is_empty() {
            tx.execute("DELETE FROM session_state", [])
                .map_err(|e| format!("Failed to clear session state rows: {}", e))?;
        } else {
            let names: Vec<String> = state.sessions.keys().cloned().collect();
            let placeholders: Vec<String> = (1..=names.len()).map(|i| format!("?{i}")).collect();
            let sql = format!(
                "DELETE FROM session_state WHERE name NOT IN ({})",
                placeholders.join(", ")
            );
            tx.execute(&sql, params_from_iter(names))
                .map_err(|e| format!("Failed to prune session state rows: {}", e))?;
        }

        tx.commit().map_err(|e| {
            format!(
                "Failed to commit the supervisor state to {}: {}",
                db_path.display(),
                e
            )
        })?;
        Ok(())
    }

    /// Inserts or updates an API-applied session configuration in `applied_sessions`.
    #[cfg(feature = "server")]
    pub fn upsert_applied_session(
        &self,
        name: &str,
        config_json: &str,
        config_hash: &str,
    ) -> Result<(), String> {
        let db_path = StateDb::db_path(self.db.state_root());
        let conn = self.db.connection().map_err(|e| {
            format!(
                "Failed to open state database {}: {:#}",
                db_path.display(),
                e
            )
        })?;
        let now = now_epoch() as i64;
        let tx = conn.unchecked_transaction().map_err(|e| {
            format!(
                "Failed to begin transaction on {}: {}",
                db_path.display(),
                e
            )
        })?;
        tx.execute(
            "INSERT INTO applied_sessions (name, config_json, config_hash, created_at, updated_at)
             VALUES (?1, ?2, ?3, ?4, ?4)
             ON CONFLICT(name) DO UPDATE SET
                 config_json = excluded.config_json,
                 config_hash = excluded.config_hash,
                 updated_at = excluded.updated_at",
            params![name, config_json, config_hash, now],
        )
        .map_err(|e| format!("Failed to upsert applied session '{}': {}", name, e))?;
        tx.commit()
            .map_err(|e| format!("Failed to commit applied session '{}': {}", name, e))?;
        Ok(())
    }

    /// Removes an API-applied session from `applied_sessions`. Returns `true` if a row was deleted.
    #[cfg(feature = "server")]
    pub fn delete_applied_session(&self, name: &str) -> Result<bool, String> {
        let db_path = StateDb::db_path(self.db.state_root());
        let conn = self.db.connection().map_err(|e| {
            format!(
                "Failed to open state database {}: {:#}",
                db_path.display(),
                e
            )
        })?;
        let tx = conn.unchecked_transaction().map_err(|e| {
            format!(
                "Failed to begin transaction on {}: {}",
                db_path.display(),
                e
            )
        })?;
        let deleted = tx
            .execute(
                "DELETE FROM applied_sessions WHERE name = ?1",
                params![name],
            )
            .map_err(|e| format!("Failed to delete applied session '{}': {}", name, e))?;
        tx.commit()
            .map_err(|e| format!("Failed to commit delete of '{}': {}", name, e))?;
        Ok(deleted > 0)
    }

    /// Lists all persisted API-applied sessions ordered by name.
    #[cfg(feature = "server")]
    pub fn list_applied_sessions(&self) -> Result<Vec<AppliedSessionRow>, String> {
        let db_path = StateDb::db_path(self.db.state_root());
        if !db_path.exists() {
            return Ok(Vec::new());
        }
        let conn = Connection::open_with_flags(&db_path, OpenFlags::SQLITE_OPEN_READ_ONLY)
            .map_err(|e| {
                format!(
                    "Failed to open state database {} read-only: {}",
                    db_path.display(),
                    e
                )
            })?;
        conn.busy_timeout(std::time::Duration::from_secs(5))
            .map_err(|e| format!("Failed to set busy timeout on {}: {}", db_path.display(), e))?;
        let mut stmt = match conn.prepare(
            "SELECT name, config_json, config_hash, created_at, updated_at FROM applied_sessions ORDER BY name ASC",
        ) {
            Ok(s) => s,
            Err(e) if e.to_string().contains("no such table") => return Ok(Vec::new()),
            Err(e) => return Err(format!("Failed to query applied_sessions: {}", e)),
        };
        let rows = stmt
            .query_map([], |row| {
                Ok(AppliedSessionRow {
                    name: row.get(0)?,
                    config_json: row.get(1)?,
                    config_hash: row.get(2)?,
                    created_at: row.get(3)?,
                    updated_at: row.get(4)?,
                })
            })
            .map_err(|e| format!("Failed to read applied_sessions: {}", e))?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row.map_err(|e| format!("Failed to decode applied_sessions row: {}", e))?);
        }
        Ok(out)
    }

    /// Appends one structured session event to the persistent event log,
    /// bounded per session: after inserting, the oldest `session_events` rows
    /// beyond [`MAX_SESSION_EVENTS_PER_SESSION`] for that session are pruned
    /// in the same transaction, so the log stays bounded and ordered by the
    /// autoincrement `id`.
    /// If the database is unavailable the event is dropped (the event log is
    /// best-effort; it never blocks a session).
    #[cfg(feature = "server")]
    pub fn append_session_event(
        &self,
        name: &str,
        ts: i64,
        event_json: &str,
    ) -> Result<(), String> {
        if event_json.trim().is_empty() {
            return Ok(());
        }
        let db_path = StateDb::db_path(self.db.state_root());
        let conn = self.db.connection().map_err(|e| {
            format!(
                "Failed to open state database {}: {:#}",
                db_path.display(),
                e
            )
        })?;
        let tx = conn.unchecked_transaction().map_err(|e| {
            format!(
                "Failed to begin transaction on {}: {}",
                db_path.display(),
                e
            )
        })?;
        tx.execute(
            "INSERT INTO session_events (session_name, ts, event_json) VALUES (?1, ?2, ?3)",
            params![name, ts, event_json],
        )
        .map_err(|e| format!("Failed to append session event for '{}': {}", name, e))?;
        tx.execute(
            "DELETE FROM session_events WHERE session_name = ?1 AND id <= (
                 SELECT id FROM session_events WHERE session_name = ?1
                 ORDER BY id DESC LIMIT 1 OFFSET ?2
             )",
            params![name, MAX_SESSION_EVENTS_PER_SESSION],
        )
        .map_err(|e| format!("Failed to prune session events for '{}': {}", name, e))?;
        tx.commit()
            .map_err(|e| format!("Failed to commit session event for '{}': {}", name, e))?;
        Ok(())
    }

    /// Returns the last `n` `event_json` lines for the session, oldest first,
    /// ordered by the autoincrement `id`. `None` when the database or the
    /// session is unknown.
    #[cfg(feature = "server")]
    pub fn tail_session_events(&self, name: &str, n: usize) -> Result<Option<Vec<String>>, String> {
        let db_path = StateDb::db_path(self.db.state_root());
        if !db_path.exists() {
            return Ok(None);
        }
        let conn = Connection::open_with_flags(&db_path, OpenFlags::SQLITE_OPEN_READ_ONLY)
            .map_err(|e| {
                format!(
                    "Failed to open state database {} read-only: {}",
                    db_path.display(),
                    e
                )
            })?;
        conn.busy_timeout(std::time::Duration::from_secs(5))
            .map_err(|e| format!("Failed to set busy timeout on {}: {}", db_path.display(), e))?;
        let n = n.max(1) as i64;
        let mut stmt = conn
            .prepare(
                "SELECT event_json FROM (
                     SELECT id, event_json FROM session_events
                     WHERE session_name = ?1
                     ORDER BY id DESC LIMIT ?2
                 ) ORDER BY id ASC",
            )
            .map_err(|e| format!("Failed to prepare session event read: {}", e))?;
        let rows = stmt
            .query_map(params![name, n], |row| row.get::<_, String>(0))
            .map_err(|e| format!("Failed to read session events: {}", e))?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row.map_err(|e| format!("Failed to decode session event: {}", e))?);
        }
        if out.is_empty() {
            return Ok(None);
        }
        Ok(Some(out))
    }

    /// Deletes every persisted event row of `session_name`, so a freshly
    /// recreated same-name session starts with an empty event log. Best-effort:
    /// when the database is unavailable this returns an error and the deletion
    /// of the session still proceeds.
    #[cfg(feature = "server")]
    pub fn delete_session_events(&self, name: &str) -> Result<(), String> {
        let db_path = StateDb::db_path(self.db.state_root());
        if !db_path.exists() {
            return Ok(());
        }
        let conn = self.db.connection().map_err(|e| {
            format!(
                "Failed to open state database {}: {:#}",
                db_path.display(),
                e
            )
        })?;
        conn.execute(
            "DELETE FROM session_events WHERE session_name = ?1",
            params![name],
        )
        .map_err(|e| format!("Failed to delete session events for '{}': {}", name, e))?;
        Ok(())
    }
}

/// Persisted row from `applied_sessions`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AppliedSessionRow {
    pub name: String,
    pub config_json: String,
    pub config_hash: String,
    pub created_at: i64,
    pub updated_at: i64,
}

#[cfg(feature = "server")]
fn now_epoch() -> u64 {
    SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

#[cfg(all(test, feature = "server"))]
mod tests {
    use super::*;

    #[test]
    fn test_save_preserves_started_across_heartbeats() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        let mut st = SupervisorState {
            supervisor_pid: 1234,
            heartbeat: "2026-01-01T00:00:00Z".to_string(),
            heartbeat_epoch: 100,
            heartbeat_epoch_ms: 100_000,
            status: "running".to_string(),
            sessions: std::collections::HashMap::new(),
        };
        store.save(&st).unwrap();
        st.heartbeat = "2026-01-01T00:05:00Z".to_string();
        st.heartbeat_epoch = 400;
        st.heartbeat_epoch_ms = 400_000;
        store.save(&st).unwrap();

        let conn = db.connection().unwrap();
        let (started, heartbeat): (String, String) = conn
            .query_row(
                "SELECT started, heartbeat FROM supervisor_state WHERE id = 1",
                [],
                |row| Ok((row.get(0)?, row.get(1)?)),
            )
            .unwrap();
        assert_eq!(started, "2026-01-01T00:00:00Z");
        assert_eq!(heartbeat, "2026-01-01T00:05:00Z");
    }

    #[test]
    fn test_save_and_load_round_trips_remote_control() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        let mut sessions = std::collections::HashMap::new();
        sessions.insert(
            "rc".to_string(),
            SessionState {
                name: "rc".to_string(),
                pid: Some(42),
                start_time: Some("2026-01-01T00:00:00Z".to_string()),
                start_time_epoch: Some(100),
                uptime_secs: Some(1.0),
                restart_count: 0,
                last_exit_reason: None,
                status: SessionStatus::Running,
                last_health_result: None,
                engine: Some("antigravity".to_string()),
                desired_state: None,
                remote_control: Some(
                    crate::orchestrate::remote_control::SessionRemoteControlStatus {
                        state: "On".to_string(),
                        name: Some("my-host".to_string()),
                        url: Some("https://antigravity.google.com/r/abc12".to_string()),
                        message: None,
                    },
                ),
                start_blocked_lines: Vec::new(),
                repo_note: None,
            },
        );
        let st = SupervisorState {
            supervisor_pid: 1234,
            heartbeat: "2026-01-01T00:00:00Z".to_string(),
            heartbeat_epoch: 100,
            heartbeat_epoch_ms: 100_000,
            status: "running".to_string(),
            sessions,
        };
        store.save(&st).unwrap();
        let loaded = store.load().unwrap();
        let loaded = loaded.unwrap();
        let sess = loaded.sessions.get("rc").expect("session loaded");
        let rc = sess
            .remote_control
            .as_ref()
            .expect("remote control persisted");
        assert_eq!(rc.state, "On");
        assert_eq!(rc.name.as_deref(), Some("my-host"));
        assert_eq!(
            rc.url.as_deref(),
            Some("https://antigravity.google.com/r/abc12")
        );
    }

    #[test]
    fn test_save_and_load_round_trips_repo_note() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        let state = |note: Option<&str>| {
            let mut sessions = std::collections::HashMap::new();
            sessions.insert(
                "note".to_string(),
                SessionState {
                    name: "note".to_string(),
                    pid: None,
                    start_time: None,
                    start_time_epoch: None,
                    uptime_secs: None,
                    restart_count: 0,
                    last_exit_reason: None,
                    status: SessionStatus::Running,
                    last_health_result: None,
                    engine: None,
                    desired_state: None,
                    remote_control: None,
                    start_blocked_lines: Vec::new(),
                    repo_note: note.map(|s| s.to_string()),
                },
            );
            SupervisorState {
                supervisor_pid: 1234,
                heartbeat: "2026-01-01T00:00:00Z".to_string(),
                heartbeat_epoch: 100,
                heartbeat_epoch_ms: 100_000,
                status: "running".to_string(),
                sessions,
            }
        };
        store.save(&state(Some("ref-applied feat"))).unwrap();
        let loaded = store.load().unwrap().unwrap();
        assert_eq!(
            loaded.sessions.get("note").unwrap().repo_note.as_deref(),
            Some("ref-applied feat")
        );
        // A cleared note is persisted as absent.
        store.save(&state(None)).unwrap();
        let loaded = store.load().unwrap().unwrap();
        assert_eq!(
            loaded.sessions.get("note").unwrap().repo_note.as_deref(),
            None
        );
    }

    #[test]
    fn session_events_append_and_tail_ordered_and_bounded() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        let name = "sess-a";
        for i in 0..3 {
            store
                .append_session_event(name, i as i64, &format!(r#"{{"event":"evt{i}"}}"#))
                .unwrap();
        }
        let got = store.tail_session_events(name, 100).unwrap().unwrap();
        assert_eq!(got.len(), 3, "all events returned: {got:?}");
        assert!(got[0].contains("evt0"), "oldest first: {got:?}");
        assert!(got[2].contains("evt2"), "newest last: {got:?}");
        // Unknown session -> None.
        assert!(store.tail_session_events("ghost", 10).unwrap().is_none());
        // An event with only whitespace is dropped.
        store.append_session_event(name, 99, "   ").unwrap();
        let got = store.tail_session_events(name, 100).unwrap().unwrap();
        assert_eq!(got.len(), 3, "whitespace event must be skipped");
    }

    #[test]
    fn session_events_prune_keeps_only_newest_per_session() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        // Append far more than the cap: only the newest MAX_... are kept.
        for i in 0..(MAX_SESSION_EVENTS_PER_SESSION + 50) {
            store
                .append_session_event("s", i, &format!(r#"{{"event":"e{i}"}}"#))
                .unwrap();
        }
        let got = store.tail_session_events("s", 10_000_000).unwrap().unwrap();
        assert_eq!(
            got.len() as i64,
            MAX_SESSION_EVENTS_PER_SESSION,
            "log must stay bounded"
        );
        assert!(
            !got[0].contains("e0"),
            "oldest rows must be pruned: first={}",
            got[0]
        );
    }

    #[test]
    fn session_events_survive_new_store_handle_database_reopen() {
        // A fresh SessionStore over the same database sees the events, proving
        // the session log survives an agent restart.
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path();
        {
            let db = StateDb::open(state_root).unwrap();
            let store = SessionStore::new(db);
            store
                .append_session_event("s", 1, r#"{"event":"started"}"#)
                .unwrap();
            store
                .append_session_event("s", 2, r#"{"event":"stopped"}"#)
                .unwrap();
        }
        let db = StateDb::open(state_root).unwrap();
        let store = SessionStore::new(db);
        let got = store.tail_session_events("s", 10).unwrap().unwrap();
        assert_eq!(got.len(), 2, "events survive a database reopen");
        assert!(got[1].contains("stopped"));
    }

    #[test]
    fn delete_session_events_leaves_no_events_behind() {
        let dir = tempfile::tempdir().unwrap();
        let db = StateDb::open(dir.path()).unwrap();
        let store = SessionStore::new(db.clone());
        for i in 0..4 {
            store
                .append_session_event("s", i as i64, &format!(r#"{{"event":"e{i}"}}"#))
                .unwrap();
        }
        assert_eq!(
            store.tail_session_events("s", 100).unwrap().unwrap().len(),
            4
        );
        store.delete_session_events("s").unwrap();
        // A fresh same-name session must start empty.
        assert!(store.tail_session_events("s", 100).unwrap().is_none());
        // Deleting an unknown session is a no-op, not an error.
        store.delete_session_events("never-existed").unwrap();
    }
}
