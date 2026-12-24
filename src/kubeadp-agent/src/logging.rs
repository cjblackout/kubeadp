// Copyright Contributors to the kubeadp project

//! Log of the `kubeadp-agent` daemon processes (`worker`, `orchestrator` and
//! `repo-sync`): one JSON object per line on stderr with
//! - `time`: RFC 3339, UTC, milliseconds
//! - `level`: `trace`, `debug`, `info`, `warn` or `error`
//! - `component`: the `component` field of the event, else its module
//! - `job` / `session`: when the event names one
//! - `message` and the other fields of the event
//!
//! Secrets in strings are masked before the line is encoded. The level comes
//! from `KUBEADP_LOG_LEVEL` (default `info`), else from `RUST_LOG`; both accept
//! the directives of `tracing_subscriber::EnvFilter`.

use std::fmt;

use chrono::{SecondsFormat, Utc};
use serde_json::{Map, Value};
use tracing::field::{Field, Visit};
use tracing::{Event, Subscriber};
use tracing_subscriber::fmt::format::Writer;
use tracing_subscriber::fmt::{FmtContext, FormatEvent, FormatFields, MakeWriter};
use tracing_subscriber::registry::LookupSpan;
use tracing_subscriber::EnvFilter;

use crate::core::redact::redact_secrets;

/// Environment variable controlling the daemon log level.
pub const LOG_LEVEL_ENV: &str = "KUBEADP_LOG_LEVEL";

/// Default maximum length for redacted error reasons logged at server level.
pub const MAX_ERROR_REASON_LEN: usize = 200;

/// The first valid filter of the two variables, else `info`.
fn configured_filter() -> EnvFilter {
    [LOG_LEVEL_ENV, "RUST_LOG"]
        .iter()
        .filter_map(|name| std::env::var(name).ok())
        .filter(|value| !value.trim().is_empty())
        .find_map(|value| EnvFilter::try_new(value.trim()).ok())
        .unwrap_or_else(|| EnvFilter::new("info"))
}

/// Redacts secrets in `s` and returns the sanitized UTF-8 string.
fn redact_str(s: &str) -> String {
    let redacted = redact_secrets(s.as_bytes());
    String::from_utf8_lossy(&redacted).into_owned()
}

/// Truncates and redacts an engine error message into a safe single-line reason
/// suitable for server-level daemon logs.
pub fn error_reason(text: &str) -> String {
    let first_line = text
        .lines()
        .map(str::trim)
        .find(|l| !l.is_empty())
        .unwrap_or("");
    let cleaned: String = first_line
        .chars()
        .map(|c| if c.is_control() { ' ' } else { c })
        .collect();
    let redacted = redact_str(cleaned.trim());
    if redacted.chars().count() <= MAX_ERROR_REASON_LEN {
        redacted
    } else {
        let mut out: String = redacted.chars().take(MAX_ERROR_REASON_LEN).collect();
        out.push_str("...");
        out
    }
}

/// Derives a concise component name from a tracing metadata target.
fn component_from_target(target: &str) -> String {
    let trimmed = target
        .strip_prefix("kubeadp_agent::")
        .unwrap_or(target)
        .replace('_', "-");
    if trimmed.is_empty() {
        "agent".to_string()
    } else {
        trimmed
    }
}

/// Formats an event as one JSON line.
struct JsonLines {
    default_component: &'static str,
}

impl<S, N> FormatEvent<S, N> for JsonLines
where
    S: Subscriber + for<'a> LookupSpan<'a>,
    N: for<'a> FormatFields<'a> + 'static,
{
    fn format_event(
        &self,
        _ctx: &FmtContext<'_, S, N>,
        mut writer: Writer<'_>,
        event: &Event<'_>,
    ) -> fmt::Result {
        let mut visitor = JsonVisitor::default();
        event.record(&mut visitor);
        let component = visitor.component.unwrap_or_else(|| {
            match component_from_target(event.metadata().target()).as_str() {
                "kubeadp-agent" => self.default_component.to_string(),
                other => other.to_string(),
            }
        });
        let mut line = Map::new();
        line.insert(
            "time".into(),
            Utc::now()
                .to_rfc3339_opts(SecondsFormat::Millis, true)
                .into(),
        );
        line.insert(
            "level".into(),
            event.metadata().level().as_str().to_lowercase().into(),
        );
        line.insert("component".into(), component.into());
        for (name, value) in [("job", visitor.job), ("session", visitor.session)] {
            if let Some(value) = value.filter(|v| !v.is_empty()) {
                line.insert(name.into(), value.into());
            }
        }
        line.insert(
            "message".into(),
            redact_str(&visitor.message.unwrap_or_default()).into(),
        );
        line.extend(visitor.fields);
        writeln!(writer, "{}", Value::Object(line))
    }
}

#[derive(Default)]
struct JsonVisitor {
    component: Option<String>,
    job: Option<String>,
    session: Option<String>,
    message: Option<String>,
    fields: Map<String, Value>,
}

impl JsonVisitor {
    fn record_string_value(&mut self, name: &str, value: String) {
        match name {
            "component" => self.component = Some(value),
            "job" | "job_id" => self.job = Some(value),
            "session" | "session_name" => self.session = Some(value),
            "message" => self.message = Some(value),
            other => {
                self.fields
                    .insert(other.to_string(), Value::String(redact_str(&value)));
            }
        }
    }
}

impl Visit for JsonVisitor {
    fn record_debug(&mut self, field: &Field, value: &dyn fmt::Debug) {
        let name = field.name();
        let s = format!("{value:?}");
        if name == "message" {
            self.message = Some(s);
        } else {
            self.record_string_value(name, s);
        }
    }

    fn record_str(&mut self, field: &Field, value: &str) {
        self.record_string_value(field.name(), value.to_string());
    }

    fn record_bool(&mut self, field: &Field, value: bool) {
        self.fields
            .insert(field.name().to_string(), Value::Bool(value));
    }

    fn record_i64(&mut self, field: &Field, value: i64) {
        self.fields
            .insert(field.name().to_string(), Value::from(value));
    }

    fn record_u64(&mut self, field: &Field, value: u64) {
        self.fields
            .insert(field.name().to_string(), Value::from(value));
    }

    fn record_f64(&mut self, field: &Field, value: f64) {
        self.fields
            .insert(field.name().to_string(), Value::from(value));
    }

    fn record_error(&mut self, field: &Field, value: &(dyn std::error::Error + 'static)) {
        self.record_string_value(field.name(), error_reason(&value.to_string()));
    }
}

fn subscriber<W>(
    default_component: &'static str,
    filter: EnvFilter,
    writer: W,
) -> impl Subscriber + Send + Sync
where
    W: for<'w> MakeWriter<'w> + Send + Sync + 'static,
{
    tracing_subscriber::fmt()
        .with_env_filter(filter)
        .event_format(JsonLines { default_component })
        .with_writer(writer)
        .finish()
}

/// Starts the log of a daemon process. A second call changes nothing.
pub fn init(default_component: &'static str) {
    let _ = tracing::subscriber::set_global_default(subscriber(
        default_component,
        configured_filter(),
        std::io::stderr,
    ));
}

/// Warnings of a command line call as plain text on stderr.
pub fn init_plain() {
    let _ = tracing_subscriber::fmt()
        .with_env_filter(EnvFilter::new("warn"))
        .with_writer(std::io::stderr)
        .with_target(false)
        .without_time()
        .try_init();
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;
    use std::sync::{Arc, Mutex};

    #[derive(Clone, Default)]
    struct SharedBuf(Arc<Mutex<Vec<u8>>>);

    impl Write for SharedBuf {
        fn write(&mut self, buf: &[u8]) -> std::io::Result<usize> {
            self.0.lock().unwrap().extend_from_slice(buf);
            Ok(buf.len())
        }

        fn flush(&mut self) -> std::io::Result<()> {
            Ok(())
        }
    }

    fn lines_of(filter: &str, events: impl FnOnce()) -> Vec<Value> {
        let buf = SharedBuf::default();
        let sink = buf.clone();
        let log = subscriber("worker", EnvFilter::new(filter), move || sink.clone());
        tracing::subscriber::with_default(log, events);
        let bytes = buf.0.lock().unwrap().clone();
        String::from_utf8(bytes)
            .unwrap()
            .lines()
            .map(|l| serde_json::from_str(l).expect("each line is JSON"))
            .collect()
    }

    #[test]
    fn an_event_is_one_json_line_with_masked_secrets() {
        let lines = lines_of("debug", || {
            tracing::info!(
                component = "runner",
                job = "job-123",
                session = None::<&str>,
                count = 3u64,
                token = "ghp_123456789012345678901234567890",
                "job started with password=\"hunter2hunter2\""
            );
            tracing::debug!(target: "kubeadp_agent", "debug line");
            tracing::trace!("filtered out");
        });
        assert_eq!(lines.len(), 2);
        assert!(lines[0]["time"].as_str().unwrap().ends_with('Z'));
        assert_eq!(lines[0]["level"], "info");
        assert_eq!(lines[0]["component"], "runner");
        assert_eq!(lines[0]["job"], "job-123");
        assert_eq!(lines[0]["count"], 3);
        assert!(lines[0].get("session").is_none());
        let first = lines[0].to_string();
        assert!(!first.contains("1234567890"), "{first}");
        assert!(!first.contains("hunter2"), "{first}");
        assert_eq!(lines[1]["level"], "debug");
        assert_eq!(lines[1]["component"], "worker");
        assert_eq!(lines[1]["message"], "debug line");
    }

    #[test]
    fn error_reason_truncates_and_redacts_first_line() {
        let raw = format!(
            "\n  engine failed with Bearer secret_token_1234567890 {}\nsecond line prompt text",
            "x".repeat(300)
        );
        let reason = error_reason(&raw);
        assert!(!reason.contains("secret_token_1234567890"));
        assert!(!reason.contains("second line prompt text"));
        assert!(reason.ends_with("..."));
        assert!(reason.len() <= MAX_ERROR_REASON_LEN + 3);
    }
}
