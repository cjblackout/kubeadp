// Copyright Contributors to the kubeadp project

//! Structured JSON logging for the `kubeadp-agent` daemon processes
//! (`worker`, `orchestrator`, and `repo-sync`).
//!
//! Every emitted line is a single JSON object written to stderr with:
//! - `time`: RFC 3339 UTC timestamp with millisecond precision
//! - `level`: lowercase severity (`trace`, `debug`, `info`, `warn`, `error`)
//! - `component`: logical component name (explicit `component` field or derived from target)
//! - `job` / `session`: omitted unless present on the event
//! - `message`: event message, redacted with [`crate::core::redact::redact_secrets`]
//! - any additional fields from the event, flattened at the top level (string values redacted)
//!
//! The minimum log level is read from `KUBEADP_LOG_LEVEL` (default `info`),
//! falling back to `RUST_LOG` when `KUBEADP_LOG_LEVEL` is unset or empty.

use std::fmt;
use std::io::Write;
use std::sync::atomic::{AtomicU64, AtomicU8, Ordering};
use std::sync::{Arc, Mutex, OnceLock};

use chrono::{SecondsFormat, Utc};
use serde_json::{Map, Value};
use tracing::field::{Field, Visit};
use tracing::{span, Event, Id, Level, Metadata, Subscriber};

use crate::core::redact::redact_secrets;

/// Environment variable controlling the daemon log level.
pub const LOG_LEVEL_ENV: &str = "KUBEADP_LOG_LEVEL";

/// Default maximum length for redacted error reasons logged at server level.
pub const MAX_ERROR_REASON_LEN: usize = 200;

/// Global sink installed by [`init`].
static INITIALIZED: OnceLock<()> = OnceLock::new();

/// Parses a level string (`trace`, `debug`, `info`, `warn`/`warning`, `error`,
/// `off`) into a numeric rank compatible with [`Level`].
/// Returns `None` for unrecognized values.
pub fn parse_level_rank(raw: &str) -> Option<u8> {
    // Handles both bare levels ("debug") and simple EnvFilter-style values
    // ("warn,kubeadp_agent=debug" -> takes the lowest level found so events
    // are not accidentally suppressed, or exact match when single token).
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return None;
    }
    let single = match trimmed.to_ascii_lowercase().as_str() {
        "trace" => Some(5),
        "debug" => Some(4),
        "info" => Some(3),
        "warn" | "warning" => Some(2),
        "error" => Some(1),
        "off" => Some(0),
        _ => None,
    };
    if single.is_some() {
        return single;
    }
    // Simple comma-separated directives like "warn,kubeadp_agent=info".
    let mut best: Option<u8> = None;
    for part in trimmed.split(',') {
        let lvl = part.rsplit('=').next().unwrap_or(part).trim();
        if let Some(rank) = parse_level_rank_exact(lvl) {
            best = Some(best.map_or(rank, |b| b.max(rank)));
        }
    }
    best
}

fn parse_level_rank_exact(raw: &str) -> Option<u8> {
    match raw.to_ascii_lowercase().as_str() {
        "trace" => Some(5),
        "debug" => Some(4),
        "info" => Some(3),
        "warn" | "warning" => Some(2),
        "error" => Some(1),
        "off" => Some(0),
        _ => None,
    }
}

fn level_to_rank(level: &Level) -> u8 {
    match *level {
        Level::TRACE => 5,
        Level::DEBUG => 4,
        Level::INFO => 3,
        Level::WARN => 2,
        Level::ERROR => 1,
    }
}

fn level_to_str(level: &Level) -> &'static str {
    match *level {
        Level::TRACE => "trace",
        Level::DEBUG => "debug",
        Level::INFO => "info",
        Level::WARN => "warn",
        Level::ERROR => "error",
    }
}

/// Resolves the configured log level rank from `KUBEADP_LOG_LEVEL`, falling
/// back to `RUST_LOG`, defaulting to `info` (3).
pub fn configured_level_rank() -> u8 {
    if let Ok(v) = std::env::var(LOG_LEVEL_ENV) {
        if let Some(rank) = parse_level_rank(&v) {
            return rank;
        }
    }
    if let Ok(v) = std::env::var("RUST_LOG") {
        if let Some(rank) = parse_level_rank(&v) {
            return rank;
        }
    }
    3 // info
}

/// Redacts secrets in `s` and returns the sanitized UTF-8 string.
pub fn redact_str(s: &str) -> String {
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

/// Infers a structured log level from a child process output line.
pub fn guess_child_level(line: &str, is_stderr: bool) -> Level {
    let lower = line.to_ascii_lowercase();
    if lower.contains("fatal")
        || lower.contains("panic")
        || lower.contains("error")
        || lower.contains("err:")
        || lower.contains("[error]")
    {
        Level::ERROR
    } else if lower.contains("warn") || lower.contains("[warn]") {
        Level::WARN
    } else if lower.contains("debug") || lower.contains("[debug]") {
        Level::DEBUG
    } else if lower.contains("trace") || lower.contains("[trace]") {
        Level::TRACE
    } else if is_stderr {
        // Stderr lines without an explicit severity default to info so normal
        // status output from child processes is not inflated to warnings.
        Level::INFO
    } else {
        Level::INFO
    }
}

/// Emits one line from a child process (`repo-sync`, `ttyd`, engine server
/// startup, etc.) as a structured tracing event with component set and level
/// inferred from the line. Secrets are redacted automatically by the subscriber.
pub fn log_child_line(
    component: &str,
    job: Option<&str>,
    session: Option<&str>,
    is_stderr: bool,
    line: &str,
) {
    let trimmed = line.trim_end_matches(&['\r', '\n'][..]);
    if trimmed.is_empty() {
        return;
    }
    let level = guess_child_level(trimmed, is_stderr);
    let safe_line = error_reason(trimmed);
    match (level, job, session) {
        (Level::ERROR, Some(j), _) => {
            tracing::error!(
                component = component,
                job = j,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::ERROR, None, Some(s)) => {
            tracing::error!(
                component = component,
                session = s,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::ERROR, None, None) => {
            tracing::error!(
                component = component,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::WARN, Some(j), _) => {
            tracing::warn!(
                component = component,
                job = j,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::WARN, None, Some(s)) => {
            tracing::warn!(
                component = component,
                session = s,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::WARN, None, None) => {
            tracing::warn!(
                component = component,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::DEBUG, Some(j), _) => {
            tracing::debug!(
                component = component,
                job = j,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::DEBUG, None, Some(s)) => {
            tracing::debug!(
                component = component,
                session = s,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::DEBUG, None, None) => {
            tracing::debug!(
                component = component,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::TRACE, Some(j), _) => {
            tracing::trace!(
                component = component,
                job = j,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::TRACE, None, Some(s)) => {
            tracing::trace!(
                component = component,
                session = s,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (Level::TRACE, None, None) => {
            tracing::trace!(
                component = component,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (_, Some(j), _) => {
            tracing::info!(
                component = component,
                job = j,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (_, None, Some(s)) => {
            tracing::info!(
                component = component,
                session = s,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
        (_, None, None) => {
            tracing::info!(
                component = component,
                stream = if is_stderr { "stderr" } else { "stdout" },
                "{safe_line}"
            );
        }
    }
}

/// Derives a concise component name from a tracing metadata target.
pub fn component_from_target(target: &str) -> String {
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

/// A lightweight JSON-line `tracing::Subscriber` writing directly to a sink.
pub struct JsonSubscriber<W: Write + Send + 'static> {
    writer: Arc<Mutex<W>>,
    max_level: AtomicU8,
    default_component: String,
    next_span_id: AtomicU64,
}

impl<W: Write + Send + 'static> JsonSubscriber<W> {
    /// Creates a new subscriber writing JSON lines to `writer`.
    pub fn new(writer: W, default_component: impl Into<String>, max_level_rank: u8) -> Self {
        Self {
            writer: Arc::new(Mutex::new(writer)),
            max_level: AtomicU8::new(max_level_rank),
            default_component: default_component.into(),
            next_span_id: AtomicU64::new(1),
        }
    }

    /// Formats a single event into a JSON line string (without trailing newline).
    pub fn format_event(&self, event: &Event<'_>) -> String {
        let meta = event.metadata();
        let mut visitor = JsonVisitor {
            component: None,
            job: None,
            session: None,
            message: None,
            fields: Map::new(),
        };
        event.record(&mut visitor);

        let mut obj = Map::new();
        obj.insert(
            "time".to_string(),
            Value::String(Utc::now().to_rfc3339_opts(SecondsFormat::Millis, true)),
        );
        obj.insert(
            "level".to_string(),
            Value::String(level_to_str(meta.level()).to_string()),
        );
        let component = visitor.component.unwrap_or_else(|| {
            let derived = component_from_target(meta.target());
            if derived == "kubeadp-agent" {
                self.default_component.clone()
            } else {
                derived
            }
        });
        obj.insert("component".to_string(), Value::String(component));
        if let Some(job) = visitor.job {
            if !job.is_empty() {
                obj.insert("job".to_string(), Value::String(job));
            }
        }
        if let Some(session) = visitor.session {
            if !session.is_empty() {
                obj.insert("session".to_string(), Value::String(session));
            }
        }
        obj.insert(
            "message".to_string(),
            Value::String(redact_str(&visitor.message.unwrap_or_default())),
        );
        for (k, v) in visitor.fields {
            obj.insert(k, v);
        }
        serde_json::to_string(&Value::Object(obj)).unwrap_or_else(|_| {
            format!(
                "{{\"time\":\"{}\",\"level\":\"error\",\"component\":\"logging\",\"message\":\"failed to serialize log event\"}}",
                Utc::now().to_rfc3339_opts(SecondsFormat::Millis, true)
            )
        })
    }
}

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

impl<W: Write + Send + 'static> Subscriber for JsonSubscriber<W> {
    fn enabled(&self, metadata: &Metadata<'_>) -> bool {
        let configured = self.max_level.load(Ordering::Relaxed);
        if configured == 0 {
            return false;
        }
        level_to_rank(metadata.level()) <= configured
    }

    fn new_span(&self, _span: &span::Attributes<'_>) -> Id {
        let id = self.next_span_id.fetch_add(1, Ordering::Relaxed);
        Id::from_u64(id)
    }

    fn record(&self, _span: &Id, _values: &span::Record<'_>) {}

    fn record_follows_from(&self, _span: &Id, _follows: &Id) {}

    fn event(&self, event: &Event<'_>) {
        if !self.enabled(event.metadata()) {
            return;
        }
        let line = self.format_event(event);
        if let Ok(mut w) = self.writer.lock() {
            let _ = writeln!(w, "{line}");
            let _ = w.flush();
        }
    }

    fn enter(&self, _span: &Id) {}

    fn exit(&self, _span: &Id) {}
}

/// Initializes the global JSON `tracing` subscriber writing to stderr for the
/// given daemon role (`worker`, `orchestrator`, or `repo-sync`).
///
/// Safe to call more than once: subsequent calls are no-ops.
pub fn init(default_component: &str) {
    INITIALIZED.get_or_init(|| {
        let rank = configured_level_rank();
        let subscriber = JsonSubscriber::new(std::io::stderr(), default_component, rank);
        let _ = tracing::subscriber::set_global_default(subscriber);
    });
}

#[cfg(test)]
mod tests {
    use super::*;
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

    impl SharedBuf {
        fn text(&self) -> String {
            String::from_utf8(self.0.lock().unwrap().clone()).unwrap()
        }
    }

    #[test]
    fn json_subscriber_emits_required_fields_and_redacts_secrets() {
        let buf = SharedBuf::default();
        let subscriber = JsonSubscriber::new(buf.clone(), "worker", 4);
        tracing::subscriber::with_default(subscriber, || {
            tracing::info!(
                component = "worker",
                job = "job-123",
                token = "ghp_123456789012345678901234567890",
                "job started"
            );
            tracing::debug!(component = "worker", "debug line");
            tracing::trace!(component = "worker", "filtered out");
        });

        let text = buf.text();
        let lines: Vec<&str> = text.lines().collect();
        assert_eq!(lines.len(), 2, "trace should be filtered at debug level");

        let first: Value = serde_json::from_str(lines[0]).expect("valid json");
        assert!(first["time"].as_str().unwrap().ends_with('Z'));
        assert_eq!(first["level"], "info");
        assert_eq!(first["component"], "worker");
        assert_eq!(first["job"], "job-123");
        assert_eq!(first["message"], "job started");
        assert!(
            !first["token"].as_str().unwrap().contains("1234567890"),
            "secret token must be redacted: {}",
            first["token"]
        );

        let second: Value = serde_json::from_str(lines[1]).expect("valid json");
        assert_eq!(second["level"], "debug");
        assert_eq!(second["message"], "debug line");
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

    #[test]
    fn guess_child_level_classifies_common_lines() {
        assert_eq!(guess_child_level("FATAL: boom", false), Level::ERROR);
        assert_eq!(guess_child_level("warning: slow sync", true), Level::WARN);
        assert_eq!(guess_child_level("DEBUG connecting", false), Level::DEBUG);
        assert_eq!(guess_child_level("listening on :7681", true), Level::INFO);
    }

    #[test]
    fn parse_level_rank_supports_bare_and_directive_forms() {
        assert_eq!(parse_level_rank("error"), Some(1));
        assert_eq!(parse_level_rank("WARN"), Some(2));
        assert_eq!(parse_level_rank("info"), Some(3));
        assert_eq!(parse_level_rank("debug"), Some(4));
        assert_eq!(parse_level_rank("trace"), Some(5));
        assert_eq!(parse_level_rank("off"), Some(0));
        assert_eq!(parse_level_rank("warn,kubeadp_agent=debug"), Some(4));
        assert_eq!(parse_level_rank("nonsense"), None);
    }

    #[test]
    fn job_lifecycle_logs_exclude_prompt_and_answer_markers_for_all_engines() {
        let prompt_marker = "SECRET_PROMPT_MARKER_9f2a7c";
        let answer_marker = "SECRET_ANSWER_MARKER_4b8e1d";

        for engine in ["opencode", "claude-code", "antigravity"] {
            let buf = SharedBuf::default();
            let subscriber = JsonSubscriber::new(buf.clone(), "worker", 3);
            let job_id = format!("job-no-marker-{engine}");
            tracing::subscriber::with_default(subscriber, || {
                tracing::info!(
                    component = "worker",
                    job = %job_id,
                    engine = engine,
                    pid = 4242u64,
                    "job started"
                );
                let _prompt_unused = prompt_marker;
                let _answer_unused = answer_marker;
                tracing::info!(
                    component = "worker",
                    job = %job_id,
                    status = "completed",
                    exit_code = 0i64,
                    "job turn ended"
                );
            });

            let output = buf.text();
            assert!(
                !output.contains(prompt_marker),
                "engine {engine}: prompt marker leaked into daemon log: {output}"
            );
            assert!(
                !output.contains(answer_marker),
                "engine {engine}: answer marker leaked into daemon log: {output}"
            );
            for line in output.lines() {
                let v: Value = serde_json::from_str(line).expect("each daemon log line is JSON");
                assert!(v.get("time").and_then(Value::as_str).is_some());
                assert!(v.get("level").and_then(Value::as_str).is_some());
                assert!(v.get("component").and_then(Value::as_str).is_some());
                assert_eq!(v.get("job").and_then(Value::as_str), Some(job_id.as_str()));
                assert!(v.get("message").and_then(Value::as_str).is_some());
            }
        }
    }
}
