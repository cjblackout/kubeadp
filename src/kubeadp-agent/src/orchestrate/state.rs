use crate::orchestrate::logging::rfc3339_now;
use crate::orchestrate::remote_control::SessionRemoteControlStatus;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::fs;
use std::path::Path;
use std::sync::Mutex;
use std::time::SystemTime;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum SessionStatus {
    Starting,
    Restarting,
    Running,
    Backoff,
    Failed,
    Stopped,
    /// The engine shows a start screen nobody answers.
    #[serde(rename = "start_blocked")]
    StartBlocked,
}

impl std::fmt::Display for SessionStatus {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            SessionStatus::Starting => write!(f, "starting"),
            SessionStatus::Restarting => write!(f, "restarting"),
            SessionStatus::Running => write!(f, "running"),
            SessionStatus::Backoff => write!(f, "backoff"),
            SessionStatus::Failed => write!(f, "failed"),
            SessionStatus::Stopped => write!(f, "stopped"),
            SessionStatus::StartBlocked => write!(f, "start_blocked"),
        }
    }
}

impl SessionStatus {
    /// Parses a status string produced by `Display`/serde (lowercase);
    /// returns `None` for unrecognized values.
    pub fn parse(s: &str) -> Option<Self> {
        match s {
            "starting" => Some(SessionStatus::Starting),
            "restarting" => Some(SessionStatus::Restarting),
            "running" => Some(SessionStatus::Running),
            "backoff" => Some(SessionStatus::Backoff),
            "failed" => Some(SessionStatus::Failed),
            "stopped" => Some(SessionStatus::Stopped),
            "start_blocked" => Some(SessionStatus::StartBlocked),
            _ => None,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct SessionState {
    pub name: String,
    pub pid: Option<u32>,
    pub start_time: Option<String>,
    pub start_time_epoch: Option<u64>,
    pub uptime_secs: Option<f64>,
    pub restart_count: u32,
    pub last_exit_reason: Option<String>,
    pub status: SessionStatus,
    pub last_health_result: Option<String>,
    /// The engine this session runs on (`"claude-code"`, `"antigravity"`, ...). `None`
    /// for sessions created before engine selection existed (they are claude
    /// sessions by definition). Resolved from request > config > role default
    /// at start (E1 §3.1) and persisted so the session survives a
    /// restart on the same engine (E5).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub engine: Option<String>,
    /// Persistent desired state (`Some("stopped")` when explicitly stopped via
    /// the sessions API; cleared on start, restart, or apply).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub desired_state: Option<String>,
    /// The session's remote control as reported by the engine's output.
    /// `None` when the engine does not report it (OpenCode, disabled).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub remote_control: Option<SessionRemoteControlStatus>,
    /// Last readable, redacted lines of the terminal when the session entered
    /// `StartBlocked`. Empty/absent otherwise.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub start_blocked_lines: Vec<String>,
    /// The note the session-clone init container left next to the session
    /// workdir (the kept folder of a changed repository address, or a blocked
    /// ref change). Read at every session start; `None` when the workdir has
    /// no note. Reported as `repo_note` so the control plane can surface it
    /// in the AgentSession conditions.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub repo_note: Option<String>,
}

impl SessionState {
    pub fn new(name: String) -> Self {
        Self {
            name,
            pid: None,
            start_time: None,
            start_time_epoch: None,
            uptime_secs: None,
            restart_count: 0,
            last_exit_reason: None,
            status: SessionStatus::Starting,
            last_health_result: None,
            engine: None,
            desired_state: None,
            remote_control: None,
            start_blocked_lines: Vec::new(),
            repo_note: None,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct SupervisorState {
    pub supervisor_pid: u32,
    pub heartbeat: String,
    /// Whole-second epoch of the last heartbeat, kept in sync for readers of
    /// older binaries (the row schema predates the millisecond precision).
    pub heartbeat_epoch: u64,
    /// Millisecond epoch of the last heartbeat (migration 4
    /// `heartbeat_epoch_ms`). The stale-heartbeat check computes the age
    /// from this field: whole-second truncation loses up to two seconds
    /// (one on each end), which made a strict `age > threshold` comparison
    /// read a ~1.4 s age as 1 s and miss the threshold.
    #[serde(default)]
    pub heartbeat_epoch_ms: u64,
    pub status: String,
    pub sessions: HashMap<String, SessionState>,
}

pub fn now_epoch_millis() -> u64 {
    SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

impl SupervisorState {
    pub fn new(pid: u32) -> Self {
        let now_ms = now_epoch_millis();
        Self {
            supervisor_pid: pid,
            heartbeat: rfc3339_now(),
            heartbeat_epoch: now_ms / 1000,
            heartbeat_epoch_ms: now_ms,
            status: "running".to_string(),
            sessions: HashMap::new(),
        }
    }

    pub fn update_heartbeat(&mut self) {
        let now_ms = now_epoch_millis();
        self.heartbeat = rfc3339_now();
        self.heartbeat_epoch = now_ms / 1000;
        self.heartbeat_epoch_ms = now_ms;
    }
}

fn state_db_path(state_root: &Path) -> std::path::PathBuf {
    crate::core::job::state_db_path(state_root)
}

/// Persists the supervisor state into the shared per-pod state database
/// (`<state_root>/state.sqlite`): the single `supervisor_state` row plus one
/// `session_state` row per session, written in ONE transaction.
///
/// # Writers and readers
/// The supervisor process is the only writer (its session threads and the
/// heartbeat loop write through here; SQLite's WAL locking serializes
/// concurrent writers, the busy timeout waits briefly for one). Readers
/// (`agent-orchestrate status`, this module's load) use read-only
/// connections. `synchronous=NORMAL` keeps the existing heartbeat cadence
/// from hammering the disk: in WAL mode a crash never corrupts the database,
/// only a power loss may drop the most recent commits.
///
/// # Layout
/// `supervisor_state` is a single row (`id = 1`): pid, started, heartbeat,
/// status and a `version` for the row schema. `session_state` holds one row
/// per session with the fields of [`SessionState`]. Rows of sessions that
/// are no longer part of `state` (the in-memory map is authoritative) are
/// removed, so a config change also removes them from the store.
pub fn save_supervisor_state(state_root: &Path, state: &SupervisorState) -> Result<(), String> {
    let db = crate::state::StateDb::open(state_root).map_err(|e| e.to_string())?;
    db.sessions().save(state)
}

/// Order of the writes of [`save_shared_state`].
static SAVE_ORDER: Mutex<()> = Mutex::new(());

/// Write the current shared state. The copy is taken after the turn to write
/// is reached: a session thread that copied first and wrote last would put an
/// old status of another session back into the database. The state itself is
/// locked only for the copy, never during the write. A failure is logged here
/// (one line per failure period); the next change or heartbeat writes again.
pub fn save_shared_state(state_root: &Path, shared: &Mutex<SupervisorState>) {
    let _turn = SAVE_ORDER.lock().unwrap_or_else(|e| e.into_inner());
    let current = shared.lock().unwrap_or_else(|e| e.into_inner()).clone();
    match save_supervisor_state(state_root, &current) {
        Ok(()) => crate::logging::succeeded("supervisor-state:save"),
        Err(err) => crate::logging::fail_event(
            tracing::Level::ERROR,
            "supervisor-state:save",
            &crate::logging::FailureContext {
                component: "orchestrator",
                msg: "failed to write supervisor state",
                ..Default::default()
            },
            "retry",
            &err,
        ),
    }
}

pub fn load_supervisor_state(state_root: &Path) -> Result<Option<SupervisorState>, String> {
    let db_path = state_db_path(state_root);
    if !db_path.exists() {
        return Ok(None);
    }
    let db = crate::state::StateDb::open(state_root).map_err(|e| e.to_string())?;
    db.sessions().load()
}

pub fn import_legacy_state(
    state_file: &Path,
    state_root: &Path,
) -> Result<Option<SupervisorState>, String> {
    if !state_file.exists() {
        return Ok(None);
    }
    let content = fs::read_to_string(state_file).map_err(|e| {
        format!(
            "Failed to read legacy state file {}: {}",
            state_file.display(),
            e
        )
    })?;
    let parsed: Option<SupervisorState> = serde_json::from_str(&content).ok();

    let migrated_path = state_file.with_file_name(format!(
        "{}.migrated",
        state_file
            .file_name()
            .map(|n| n.to_string_lossy().to_string())
            .unwrap_or_else(|| "state".to_string())
    ));
    fs::rename(state_file, &migrated_path).map_err(|e| {
        format!(
            "Failed to rename legacy state file {} to {}: {}",
            state_file.display(),
            migrated_path.display(),
            e
        )
    })?;

    let legacy = match parsed {
        Some(state) => state,
        None => {
            // Quarantined above; the caller logs and continues with the
            // database state (fresh on a new store).
            return Ok(None);
        }
    };

    match load_supervisor_state(state_root) {
        Ok(Some(_)) => Ok(None),
        Ok(None) => {
            save_supervisor_state(state_root, &legacy)?;
            Ok(Some(legacy))
        }
        Err(e) => Err(e),
    }
}

#[derive(Debug, PartialEq)]
pub enum StatusCheckError {
    StaleHeartbeat { age_secs: f64, threshold_secs: f64 },
    SessionFailed { failed_sessions: Vec<String> },
    Stopped { reason: String },
}

/// The heartbeat age in milliseconds at `now_epoch_ms`. The sub-second
/// heartbeat (migration 4 `heartbeat_epoch_ms`) is used when present; a state
/// written by an older binary carries 0 there and falls back to the
/// whole-second `heartbeat_epoch` (conservative: never underestimates the
/// age, adds only the current second's fraction).
fn heartbeat_age_ms(state: &SupervisorState, now_epoch_ms: u64) -> f64 {
    let hb_ms = if state.heartbeat_epoch_ms > 0 {
        state.heartbeat_epoch_ms
    } else {
        state.heartbeat_epoch.saturating_mul(1000)
    };
    if now_epoch_ms >= hb_ms {
        (now_epoch_ms - hb_ms) as f64
    } else {
        0.0
    }
}

/// Validates heartbeat freshness and checks if supervisor or any session is in stopped/failed status.
pub fn check_status(
    state: &SupervisorState,
    stale_threshold_secs: f64,
) -> Result<(), StatusCheckError> {
    evaluate_status_at(state, stale_threshold_secs, now_epoch_millis())
}

/// [`check_status`] at an explicit `now_epoch_ms`, so the threshold boundary
/// (age exactly at and just above the threshold) is testable without racing
/// the wall clock.
pub fn evaluate_status_at(
    state: &SupervisorState,
    stale_threshold_secs: f64,
    now_epoch_ms: u64,
) -> Result<(), StatusCheckError> {
    if state.status == "stopped" {
        return Err(StatusCheckError::Stopped {
            reason: "Supervisor state is stopped".to_string(),
        });
    }

    let mut stopped = Vec::new();
    for (name, session) in &state.sessions {
        if session.status == SessionStatus::Stopped {
            stopped.push(name.clone());
        }
    }
    if !stopped.is_empty() {
        stopped.sort();
        return Err(StatusCheckError::Stopped {
            reason: format!("session(s) in stopped state: {:?}", stopped),
        });
    }

    // Strict, monotonic comparison at millisecond precision: an age exactly
    // at the threshold is still fresh, one millisecond above it is stale.
    let age_ms = heartbeat_age_ms(state, now_epoch_ms);
    if age_ms > stale_threshold_secs * 1000.0 {
        return Err(StatusCheckError::StaleHeartbeat {
            age_secs: age_ms / 1000.0,
            threshold_secs: stale_threshold_secs,
        });
    }

    let mut failed = Vec::new();
    for (name, session) in &state.sessions {
        if session.status == SessionStatus::Failed {
            failed.push(name.clone());
        }
    }

    if !failed.is_empty() {
        failed.sort();
        return Err(StatusCheckError::SessionFailed {
            failed_sessions: failed,
        });
    }

    Ok(())
}

/// Validates daemon readiness for `/readyz`: checks that the supervisor is not
/// stopped and its heartbeat is fresh. Individual session failures or stopped
/// sessions do not make the daemon unready (they are visible via session status
/// and the CLI healthcheck).
pub fn check_daemon_readiness(
    state: &SupervisorState,
    stale_threshold_secs: f64,
) -> Result<(), StatusCheckError> {
    evaluate_daemon_readiness_at(state, stale_threshold_secs, now_epoch_millis())
}

/// [`check_daemon_readiness`] at an explicit `now_epoch_ms`.
pub fn evaluate_daemon_readiness_at(
    state: &SupervisorState,
    stale_threshold_secs: f64,
    now_epoch_ms: u64,
) -> Result<(), StatusCheckError> {
    if state.status == "stopped" {
        return Err(StatusCheckError::Stopped {
            reason: "Supervisor state is stopped".to_string(),
        });
    }

    let age_ms = heartbeat_age_ms(state, now_epoch_ms);
    if age_ms > stale_threshold_secs * 1000.0 {
        return Err(StatusCheckError::StaleHeartbeat {
            age_secs: age_ms / 1000.0,
            threshold_secs: stale_threshold_secs,
        });
    }

    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::env;
    use std::sync::Arc;
    use std::thread;

    fn test_state_root(tag: &str) -> std::path::PathBuf {
        let dir = env::temp_dir().join(format!("test_state_db_{}_{}", tag, std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn sample_state(pid: u32) -> SupervisorState {
        let mut state = SupervisorState::new(pid);
        let mut sess = SessionState::new("sess1".to_string());
        sess.status = SessionStatus::Running;
        sess.pid = Some(1001);
        state.sessions.insert("sess1".to_string(), sess);
        state
    }

    #[test]
    fn test_save_and_load_roundtrip() {
        let root = test_state_root("roundtrip");

        let mut state = sample_state(42);
        let mut sess = SessionState::new("antigravity-sess".to_string());
        sess.status = SessionStatus::Backoff;
        sess.engine = Some("antigravity".to_string());
        sess.restart_count = 7;
        sess.last_exit_reason = Some("exit: 1".to_string());
        sess.start_time = Some("2026-01-01T00:00:00Z".to_string());
        sess.start_time_epoch = Some(1234);
        sess.uptime_secs = Some(42.5);
        state.sessions.insert("antigravity-sess".to_string(), sess);

        save_supervisor_state(&root, &state).expect("save must succeed");
        assert!(state_db_path(&root).exists());

        let read = load_supervisor_state(&root)
            .expect("load must succeed")
            .expect("a saved state must be present");
        assert_eq!(read.supervisor_pid, 42);
        assert_eq!(read.status, "running");
        assert_eq!(read.sessions["sess1"].status, SessionStatus::Running);
        assert_eq!(read.sessions["sess1"].pid, Some(1001));
        assert_eq!(
            read.sessions["antigravity-sess"].engine.as_deref(),
            Some("antigravity")
        );
        assert_eq!(read.sessions["antigravity-sess"].restart_count, 7);
        assert_eq!(
            read.sessions["antigravity-sess"]
                .last_exit_reason
                .as_deref(),
            Some("exit: 1")
        );
        assert_eq!(read.sessions["antigravity-sess"].uptime_secs, Some(42.5));

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_absent_store_loads_none() {
        let root = test_state_root("absent");
        let loaded = load_supervisor_state(&root).expect("absent db must not be an error");
        assert!(loaded.is_none(), "no supervisor state written yet");
        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_save_prunes_sessions_removed_from_the_state() {
        let root = test_state_root("prune");
        let mut state = sample_state(1);
        state
            .sessions
            .insert("extra".to_string(), SessionState::new("extra".to_string()));
        save_supervisor_state(&root, &state).unwrap();

        let mut next = sample_state(2);
        next.sessions.remove("extra");
        save_supervisor_state(&root, &next).unwrap();

        let read = load_supervisor_state(&root).unwrap().unwrap();
        assert!(!read.sessions.contains_key("extra"));
        let _ = fs::remove_dir_all(&root);
    }

    /// The real gain: the supervisor state survives a restart. Write state,
    /// close every connection (process exit), reopen and load again.
    #[test]
    fn test_restart_reopens_and_resumes() {
        let root = test_state_root("restart");

        let mut first = sample_state(111);
        first.sessions.get_mut("sess1").unwrap().restart_count = 3;
        first.sessions.get_mut("sess1").unwrap().last_exit_reason = Some("signal: 9".to_string());
        save_supervisor_state(&root, &first).unwrap();

        // Simulated process exit: a fresh process reopens the same database.
        let second = load_supervisor_state(&root)
            .expect("reopen must succeed")
            .expect("state must survive the restart");
        assert_eq!(second.supervisor_pid, 111);
        assert_eq!(second.sessions["sess1"].restart_count, 3);
        assert_eq!(
            second.sessions["sess1"].last_exit_reason.as_deref(),
            Some("signal: 9")
        );
        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_corrupt_database_is_a_clear_error() {
        let root = test_state_root("corrupt");
        let db_path = state_db_path(&root);
        fs::write(&db_path, b"this is not a sqlite database at all").unwrap();

        // The writer fails loud (WAL cannot be enabled on a corrupt file).
        let save_err = save_supervisor_state(&root, &sample_state(1)).unwrap_err();
        assert!(
            save_err.contains("state database"),
            "save error must name the database: {save_err}"
        );
        // The reader reports a clear error as well, never a silent empty state.
        let load_err = load_supervisor_state(&root).unwrap_err();
        assert!(
            load_err.contains("state database") || load_err.contains("corrupted"),
            "load error must name the database: {load_err}"
        );
        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_import_legacy_state_file_once() {
        let root = test_state_root("import");
        let legacy_file = root.join("claude-supervisor-state.json");
        let legacy = r#"{"supervisor_pid":4242,"heartbeat":"2026-01-01T00:00:00Z","heartbeat_epoch":100,"status":"running","sessions":{"old":{"name":"old","pid":55,"start_time":null,"start_time_epoch":null,"uptime_secs":null,"restart_count":4,"last_exit_reason":"exit: 2","status":"failed","last_health_result":null}}}"#;
        fs::write(&legacy_file, legacy).unwrap();

        let imported = import_legacy_state(&legacy_file, &root)
            .expect("import must succeed")
            .expect("state must be imported");
        assert_eq!(imported.supervisor_pid, 4242);
        assert_eq!(imported.sessions["old"].restart_count, 4);

        // The file is renamed to *.migrated exactly once.
        assert!(!legacy_file.exists());
        assert!(root.join("claude-supervisor-state.json.migrated").exists());

        // The imported state is readable from the store.
        let read = load_supervisor_state(&root).unwrap().unwrap();
        assert_eq!(read.sessions["old"].status, SessionStatus::Failed);

        // A second start (the file no longer exists) imports nothing.
        let again = import_legacy_state(&legacy_file, &root).unwrap();
        assert!(again.is_none());

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_restarting_session_survives_reload_not_stopped() {
        let root = test_state_root("restarting-reload");
        let mut st = SupervisorState::new(std::process::id());
        let mut sess = SessionState::new("sess-r".to_string());
        sess.status = SessionStatus::Restarting;
        sess.desired_state = None;
        st.sessions.insert("sess-r".to_string(), sess);

        save_supervisor_state(&root, &st).unwrap();
        let reloaded = load_supervisor_state(&root).unwrap().unwrap();
        let s = &reloaded.sessions["sess-r"];
        assert_eq!(s.status, SessionStatus::Restarting);
        assert_eq!(s.desired_state, None);

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_import_never_overwrites_newer_db_state() {
        let root = test_state_root("import-newer");
        save_supervisor_state(&root, &sample_state(1)).unwrap();

        let legacy_file = root.join("claude-supervisor-state.json");
        let legacy = r#"{"supervisor_pid":4242,"heartbeat":"2026-01-01T00:00:00Z","heartbeat_epoch":100,"status":"running","sessions":{}}"#;
        fs::write(&legacy_file, legacy).unwrap();

        let imported = import_legacy_state(&legacy_file, &root).unwrap();
        assert!(imported.is_none(), "the db state must not be overwritten");
        assert!(!legacy_file.exists(), "the file is still renamed");
        let read = load_supervisor_state(&root).unwrap().unwrap();
        assert_eq!(read.supervisor_pid, 1);

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_import_corrupt_legacy_file_quarantines() {
        let root = test_state_root("import-corrupt");
        let legacy_file = root.join("claude-supervisor-state.json");
        fs::write(&legacy_file, b"{ not json").unwrap();

        let imported = import_legacy_state(&legacy_file, &root)
            .expect("a corrupt file is quarantined, not an error");
        assert!(imported.is_none());
        assert!(!legacy_file.exists());
        assert!(root.join("claude-supervisor-state.json.migrated").exists());
        assert!(load_supervisor_state(&root).unwrap().is_none());

        let _ = fs::remove_dir_all(&root);
    }

    #[test]
    fn test_check_status_healthy() {
        let mut state = SupervisorState::new(100);
        let mut sess = SessionState::new("sess1".to_string());
        sess.status = SessionStatus::Running;
        state.sessions.insert("sess1".to_string(), sess);

        let res = check_status(&state, 10.0);
        assert_eq!(res, Ok(()));
    }

    #[test]
    fn test_check_status_stale_heartbeat() {
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch = 1000; // Old epoch
        state.heartbeat_epoch_ms = 1_000_000;
        let res = check_status(&state, 5.0);
        assert!(matches!(res, Err(StatusCheckError::StaleHeartbeat { .. })));
    }

    /// The stale threshold boundary at millisecond precision: a heartbeat
    /// written 1.2 s ago with a 1 s threshold is stale, an age exactly at the
    /// threshold is still fresh, one millisecond above it is stale.
    #[test]
    fn test_check_status_threshold_boundary() {
        let now_ms = now_epoch_millis();

        // Heartbeat written 1.2 s ago, threshold 1: stale.
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch_ms = now_ms - 1200;
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        let res = evaluate_status_at(&state, 1.0, now_ms);
        assert!(
            matches!(res, Err(StatusCheckError::StaleHeartbeat { age_secs, .. }) if age_secs > 1.0),
            "an age of 1.2 s must exceed a 1 s threshold"
        );

        // Age exactly at the threshold: still fresh (strict comparison).
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch_ms = now_ms - 1000;
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        assert_eq!(evaluate_status_at(&state, 1.0, now_ms), Ok(()));

        // One millisecond above the threshold: stale.
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch_ms = now_ms - 1001;
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        assert!(matches!(
            evaluate_status_at(&state, 1.0, now_ms),
            Err(StatusCheckError::StaleHeartbeat { .. })
        ));
    }

    /// A state written by an older binary (no millisecond epoch) falls back
    /// to the whole-second epoch: a multi-second-old heartbeat is still
    /// detected as stale.
    #[test]
    fn test_check_status_falls_back_to_whole_second_epoch() {
        let now_ms = now_epoch_millis();
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch_ms = 0; // older writer
        state.heartbeat_epoch = (now_ms - 5000) / 1000;
        let res = evaluate_status_at(&state, 1.0, now_ms);
        assert!(matches!(res, Err(StatusCheckError::StaleHeartbeat { .. })));
    }

    /// A sub-second heartbeat age never reads as stale: whole-second
    /// truncation on both ends could previously add up to two phantom
    /// seconds to the computed age.
    #[test]
    fn test_check_status_sub_second_age_stays_fresh() {
        let now_ms = now_epoch_millis();
        let mut state = SupervisorState::new(100);
        state.heartbeat_epoch_ms = now_ms - 800;
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        assert_eq!(evaluate_status_at(&state, 1.0, now_ms), Ok(()));
    }

    #[test]
    fn test_check_status_failed_session() {
        let mut state = SupervisorState::new(100);
        let mut sess = SessionState::new("sess1".to_string());
        sess.status = SessionStatus::Failed;
        state.sessions.insert("sess1".to_string(), sess);

        let res = check_status(&state, 15.0);
        assert_eq!(
            res,
            Err(StatusCheckError::SessionFailed {
                failed_sessions: vec!["sess1".to_string()]
            })
        );
    }

    #[test]
    fn test_check_status_supervisor_stopped() {
        let mut state = SupervisorState::new(100);
        state.status = "stopped".to_string();
        let res = check_status(&state, 15.0);
        assert!(matches!(res, Err(StatusCheckError::Stopped { .. })));
    }

    #[test]
    fn test_check_status_session_stopped() {
        let mut state = SupervisorState::new(100);
        let mut sess = SessionState::new("sess1".to_string());
        sess.status = SessionStatus::Stopped;
        state.sessions.insert("sess1".to_string(), sess);

        let res = check_status(&state, 15.0);
        assert!(matches!(res, Err(StatusCheckError::Stopped { .. })));
    }

    #[test]
    fn test_check_daemon_readiness_ignores_session_failures() {
        let mut state = SupervisorState::new(100);
        let mut failed = SessionState::new("sess1".to_string());
        failed.status = SessionStatus::Failed;
        state.sessions.insert("sess1".to_string(), failed);

        let mut stopped = SessionState::new("sess2".to_string());
        stopped.status = SessionStatus::Stopped;
        state.sessions.insert("sess2".to_string(), stopped);

        assert_eq!(check_daemon_readiness(&state, 15.0), Ok(()));
    }

    #[test]
    fn test_check_daemon_readiness_fails_on_stopped_supervisor_or_stale_heartbeat() {
        let mut state = SupervisorState::new(100);
        state.status = "stopped".to_string();
        assert!(matches!(
            check_daemon_readiness(&state, 15.0),
            Err(StatusCheckError::Stopped { .. })
        ));

        let mut stale = SupervisorState::new(100);
        stale.heartbeat_epoch = 1000;
        stale.heartbeat_epoch_ms = 1_000_000;
        assert!(matches!(
            evaluate_daemon_readiness_at(&stale, 15.0, 1_020_000),
            Err(StatusCheckError::StaleHeartbeat { .. })
        ));
    }

    /// Threads that change one shared state and save it: after the last save
    /// the database holds the last status of every session.
    #[test]
    fn test_shared_saves_never_restore_an_old_status() {
        let root = Arc::new(test_state_root("shared-order"));
        let shared = Arc::new(std::sync::Mutex::new(SupervisorState::new(1)));
        let handles: Vec<_> = (0..8u32)
            .map(|i| {
                let (root, shared) = (Arc::clone(&root), Arc::clone(&shared));
                thread::spawn(move || {
                    let name = format!("sess-{i}");
                    for count in 1..=20u32 {
                        {
                            let mut st = shared.lock().unwrap();
                            let sess = st
                                .sessions
                                .entry(name.clone())
                                .or_insert_with(|| SessionState::new(name.clone()));
                            sess.restart_count = count;
                        }
                        save_shared_state(&root, &shared);
                        let stored = load_supervisor_state(&root).unwrap().unwrap();
                        assert_eq!(stored.sessions[&name].restart_count, count);
                    }
                })
            })
            .collect();
        for handle in handles {
            handle.join().unwrap();
        }
    }

    /// Concurrent writers (the supervisor's session threads + heartbeat loop)
    /// never lose writes and never corrupt the store, while a reader using a
    /// read-only connection sees a valid state on every read.
    #[test]
    fn test_concurrent_writes_with_read_only_reader() {
        let root = Arc::new(test_state_root("concurrent"));

        // Write an initial valid state so the reader can start immediately.
        save_supervisor_state(&root, &SupervisorState::new(999)).unwrap();

        let stop = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let failures = Arc::new(std::sync::atomic::AtomicU64::new(0));
        let writes = Arc::new(std::sync::atomic::AtomicU64::new(0));

        // 8 concurrent writer threads.
        let mut handles = Vec::new();
        for i in 0..8u32 {
            let root_c = Arc::clone(&root);
            let stop_c = Arc::clone(&stop);
            let writes_c = Arc::clone(&writes);
            handles.push(thread::spawn(move || {
                let mut state = SupervisorState::new(i);
                let sess = SessionState::new(format!("sess-{i}"));
                state.sessions.insert(format!("sess-{i}"), sess);
                let mut count = 0u64;
                while !stop_c.load(std::sync::atomic::Ordering::Relaxed) {
                    count += 1;
                    state
                        .sessions
                        .get_mut(&format!("sess-{i}"))
                        .unwrap()
                        .restart_count = count as u32;
                    if save_supervisor_state(&root_c, &state).is_ok() {
                        writes_c.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                    }
                }
            }));
        }

        // Reader thread: load through a read-only connection in a loop.
        let root_r = Arc::clone(&root);
        let stop_r = Arc::clone(&stop);
        let failures_c = Arc::clone(&failures);
        let reader = thread::spawn(move || {
            let deadline = std::time::Instant::now() + std::time::Duration::from_millis(300);
            while std::time::Instant::now() < deadline
                && !stop_r.load(std::sync::atomic::Ordering::Relaxed)
            {
                // An errored load during concurrent writes counts as a failure.
                if load_supervisor_state(&root_r).is_err() {
                    failures_c.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                }
                thread::sleep(std::time::Duration::from_millis(1));
            }
        });

        thread::sleep(std::time::Duration::from_millis(310));
        stop.store(true, std::sync::atomic::Ordering::Relaxed);

        for h in handles {
            let _ = h.join();
        }
        let _ = reader.join();

        assert_eq!(
            failures.load(std::sync::atomic::Ordering::Relaxed),
            0,
            "a read-only reader must never see an error during concurrent writes"
        );
        assert!(
            writes.load(std::sync::atomic::Ordering::Relaxed) > 0,
            "concurrent writers must have made progress"
        );

        // After the writers stop, the store is readable and holds the last
        // writer's session (each write replaces the session set, so exactly
        // one remains).
        let final_state = load_supervisor_state(&root).unwrap().unwrap();
        assert_eq!(final_state.sessions.len(), 1);

        let _ = fs::remove_dir_all(&*root);
    }
}
