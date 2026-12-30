//! Persistent, bounded, per-session *event* log for the sessions API.
//!
//! This is separate from the raw terminal ring buffer ([`SessionLogs`]): the
//! terminal stays live on the Terminal tab (served from the ring through the
//! attach endpoint) and the transcript stays on the Transcript page. What this
//! module records instead is a sequence of *facts* about a session -- started,
//! stopped, restarted, signed in/out, a turn beginning and ending (with its
//! duration and token use when the engine reports them), the model, a
//! compaction, waiting for the user, an error with its reason, remote control
//! turning on/off.
//!
//! Each event is stored as one JSON line in the persistent state database
//! (see [`crate::state::sessions::SessionStore::append_session_event`]), so the
//! log (a) follows the same structured shape as every other log of the crate
//! and (b) survives a restart of the agent. It is bounded per session: the
//! store prunes the oldest events beyond a cap. Live terminal and conversation
//! content are never copied into it.
//!
//! When the store is unavailable (no `server` build, or the database failed to
//! open) recording is a silent no-op and reads return no events -- the session
//! itself continues to work regardless.

use std::sync::Arc;

#[cfg(feature = "server")]
use crate::state::sessions::SessionStore;

/// A handle to the persistent, per-session event log.
///
/// Cheap to clone; safe to share between session threads and the sessions API.
#[derive(Clone, Default)]
pub struct SessionEvents {
    #[cfg(feature = "server")]
    store: Option<Arc<SessionStore>>,
}

impl SessionEvents {
    /// An event sink with no backing store (recording is a no-op).
    pub fn disabled() -> Self {
        Self::default()
    }

    /// An event sink bound to the given persistent session store.
    #[cfg(feature = "server")]
    pub fn from_store(store: Option<Arc<SessionStore>>) -> Self {
        Self { store }
    }

    /// Appends one structured event for `session_name`.
    ///
    /// `event` is a short stable verb (e.g. `started`, `turn_started`, `error`),
    /// `message` a human description in the prose style of the other logs, and
    /// `extra` optional structured fields (duration_ms, tokens, model, reason,
    /// remote_control, ...) serialised as JSON. The event is written as a single
    /// JSON line in the same shape as the rest of the crate's logs and survives
    /// a restart. Errors are swallowed: an event must never break a session.
    pub fn record(
        &self,
        session_name: &str,
        event: &str,
        message: &str,
        extra: &[(&str, serde_json::Value)],
    ) {
        #[cfg(feature = "server")]
        {
            let Some(store) = &self.store else {
                return;
            };
            let mut obj = serde_json::Map::new();
            obj.insert(
                "time".to_string(),
                serde_json::Value::String(crate::orchestrate::logging::rfc3339_now()),
            );
            obj.insert(
                "level".to_string(),
                serde_json::Value::String("info".to_string()),
            );
            obj.insert(
                "component".to_string(),
                serde_json::Value::String("session".to_string()),
            );
            obj.insert(
                "event".to_string(),
                serde_json::Value::String(event.to_string()),
            );
            obj.insert(
                "session".to_string(),
                serde_json::Value::String(session_name.to_string()),
            );
            obj.insert(
                "message".to_string(),
                serde_json::Value::String(crate::logging::mask_secrets(message)),
            );
            for (k, v) in extra {
                let value = match v {
                    serde_json::Value::String(s) => crate::logging::mask_secrets(s).into(),
                    other => other.clone(),
                };
                obj.insert((*k).to_string(), value);
            }
            let line = serde_json::Value::Object(obj).to_string();
            let ts = crate::orchestrate::state::now_epoch_millis() as i64;
            let key = format!("session-events:{session_name}");
            match store.append_session_event(session_name, ts, &line) {
                Ok(()) => crate::logging::succeeded(&key),
                Err(cause) => crate::logging::fail_event(
                    tracing::Level::WARN,
                    &key,
                    &crate::logging::FailureContext {
                        component: "session",
                        session: Some(session_name),
                        msg: "an event of the session is missing in its log",
                        ..Default::default()
                    },
                    "degraded",
                    &cause,
                ),
            }
        }
        #[cfg(not(feature = "server"))]
        {
            let _ = (session_name, event, message, extra);
        }
    }

    /// The newest up to `n` events of `session_name`, oldest first. Empty when
    /// the session has no events (or no store).
    pub fn tail(&self, session_name: &str, n: usize) -> Result<Vec<String>, String> {
        #[cfg(feature = "server")]
        {
            let Some(store) = self.store.as_ref() else {
                return Ok(Vec::new());
            };
            Ok(store
                .tail_session_events(session_name, n)?
                .unwrap_or_default())
        }
        #[cfg(not(feature = "server"))]
        {
            let _ = (session_name, n);
            Ok(Vec::new())
        }
    }

    /// Deletes every persisted event of `session_name` (used when a session is
    /// deleted, so a recreated same-name session starts with an empty log).
    /// Best-effort: never blocks a session.
    pub fn delete(&self, session_name: &str) {
        #[cfg(feature = "server")]
        {
            let Some(store) = &self.store else {
                return;
            };
            let _ = store.delete_session_events(session_name);
        }
        #[cfg(not(feature = "server"))]
        {
            let _ = session_name;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn disabled_records_and_tails_nothing() {
        let e = SessionEvents::disabled();
        e.record("s", "stopped", "session stopped", &[]);
        assert_eq!(e.tail("s", 10), Ok(Vec::new()));
    }

    #[cfg(feature = "server")]
    #[test]
    fn record_and_tail_round_trip_keeps_extra_fields() {
        let dir = tempfile::tempdir().expect("tempdir");
        let db = crate::state::StateDb::open(dir.path()).expect("open db");
        let store = Arc::new(SessionStore::new(db));
        let events = SessionEvents::from_store(Some(store.clone()));
        events.record(
            "s1",
            "started",
            "session started",
            &[
                ("engine", serde_json::json!("claude")),
                ("model", serde_json::json!("claude-sonnet-4-5")),
            ],
        );
        events.record(
            "s1",
            "error",
            "refused: Bearer secret-abc",
            &[("reason", serde_json::json!("Bearer secret-def"))],
        );
        let tail = events.tail("s1", 10).expect("events");
        assert_eq!(tail.len(), 2);
        let first: serde_json::Value = serde_json::from_str(&tail[0]).expect("json");
        assert_eq!(first["event"], "started");
        assert_eq!(first["engine"], "claude");
        assert_eq!(first["model"], "claude-sonnet-4-5");
        assert_eq!(first["session"], "s1");
        assert!(tail[1].contains("refused: Bearer"));
        assert!(!tail[1].contains("secret-"), "secret kept: {}", tail[1]);
    }
}
