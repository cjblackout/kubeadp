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
        let mut sessions = HashMap::new();
        {
            let sql = if has_rc_column {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, COALESCE(remote_control, '')                      FROM session_state ORDER BY name"
            } else {
                "SELECT name, pid, start_time, start_time_epoch, uptime_secs, restart_count,                             last_exit_reason, status, last_health_result, engine, ''                      FROM session_state ORDER BY name"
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
                    last_exit_reason, status, last_health_result, engine, remote_control, updated_at
                ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)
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
}
