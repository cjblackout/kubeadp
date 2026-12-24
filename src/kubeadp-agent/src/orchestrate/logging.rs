// Copyright Contributors to the kubeadp project

use chrono::{SecondsFormat, Utc};

/// The current time in UTC as RFC 3339, e.g. "2026-10-01T07:12:34Z".
pub fn rfc3339_now() -> String {
    Utc::now().to_rfc3339_opts(SecondsFormat::Secs, true)
}

/// Logs a lifecycle event of the supervisor or of a session. The level follows
/// from the wording of the message.
pub fn log_event(session_name: &str, message: &str) {
    let supervisor = session_name.eq_ignore_ascii_case("supervisor");
    let component = if supervisor {
        "orchestrator"
    } else {
        "supervisor"
    };
    let session = (!supervisor).then_some(session_name);
    let lower = message.to_ascii_lowercase();
    if lower.starts_with("error")
        || lower.starts_with("configuration error")
        || lower.contains("failed to ")
        || lower.contains("fatal")
    {
        tracing::error!(component, session, "{message}");
    } else if lower.starts_with("warn") || lower.contains("warning:") {
        tracing::warn!(component, session, "{message}");
    } else {
        tracing::info!(component, session, "{message}");
    }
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
