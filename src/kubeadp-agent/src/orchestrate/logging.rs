// Copyright Contributors to the kubeadp project

use chrono::{SecondsFormat, Utc};

/// The current time in UTC as RFC 3339, e.g. "2026-10-01T07:12:34Z".
pub fn rfc3339_now() -> String {
    Utc::now().to_rfc3339_opts(SecondsFormat::Secs, true)
}

/// Logs a lifecycle event of the supervisor or of a session at `info` level.
/// Callers emitting warnings or errors should use `tracing::warn!` /
/// `tracing::error!` (or [`log_error`]); the level is never derived from the
/// wording of the message.
pub fn log_event(session_name: &str, message: &str) {
    let supervisor = session_name.eq_ignore_ascii_case("supervisor");
    let component = if supervisor {
        "orchestrator"
    } else {
        "supervisor"
    };
    let session = (!supervisor).then_some(session_name);
    tracing::info!(component, session, "{message}");
}

/// Logs an error event of the supervisor or of a session with an explicit cause.
pub fn log_error(session_name: &str, action: &str, error: &str, message: &str) {
    let supervisor = session_name.eq_ignore_ascii_case("supervisor");
    let component = if supervisor {
        "orchestrator"
    } else {
        "supervisor"
    };
    let session = (!supervisor).then_some(session_name);
    tracing::error!(component, session, action, error = %error, "{message}");
}

/// Facts about a session's process exit, passed together so the log line stays
/// one structured JSON record of facts and never free screen text.
#[derive(Debug, Clone)]
pub struct SessionExit {
    pub session_name: String,
    pub engine: String,
    pub exit_code: Option<i32>,
    pub exit_signal: Option<i32>,
    pub uptime_secs: f64,
    pub restart_count: u32,
    pub supervisor_stopped: bool,
    pub next: String,
    pub reason: String,
}

/// Logs a session's process-exit as *facts*: engine, exit code or signal,
/// uptime, restart count, whether the supervisor stopped it, what happens next
/// and a short reason. Structured fields, one JSON line — never the raw screen
/// or conversation text (that is what `SessionLogs` and the PTY broadcast are
/// for; it must not appear in the process log).
pub fn log_exit(exit: &SessionExit) {
    let supervisor = exit.session_name.eq_ignore_ascii_case("supervisor");
    let component = if supervisor {
        "orchestrator"
    } else {
        "supervisor"
    };
    let session = (!supervisor).then_some(exit.session_name.as_str());
    tracing::info!(
        component,
        session,
        engine = %exit.engine,
        exit_code = exit.exit_code,
        exit_signal = exit.exit_signal,
        uptime_secs = exit.uptime_secs,
        restart_count = exit.restart_count,
        supervisor_stopped = exit.supervisor_stopped,
        next = %exit.next,
        reason = %exit.reason,
        "session process exited"
    );
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_rfc3339_format() {
        let ts = rfc3339_now();
        assert_eq!(ts.len(), 20);
        assert!(ts.ends_with('Z'));
        assert_eq!(&ts[10..11], "T");
        assert_eq!(&ts[4..5], "-");
        assert_eq!(&ts[7..8], "-");
    }

    #[test]
    fn test_log_event_does_not_panic() {
        log_event("test-session", "test message");
    }
}
