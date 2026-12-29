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
