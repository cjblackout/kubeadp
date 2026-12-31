// Copyright Contributors to the kubeadp project

//! Structured JSON logging for `kubeadp-agent` daemon processes (`worker`,
//! `orchestrator`, and `repo-sync`): one JSON object per line on stderr.
//!
//! Field names match the Go server and controller (`internal/logging`):
//! `time`, `level`, `component`, `message`, `error` (full cause chain, up to
//! 4 KiB, masked), `action` (`retry`|`gave-up`|`degraded`|`ignored`), `attempt`,
//! `nextRetry`, `hint`, `job`, `session`, `engine`, `project`, `objectKind`,
//! `namespace`, `objectName`, `target`, `targetStatus`, `method`, `route`,
//! `status`, `user`, `requestId`, `stack` (up to 8 KiB, masked), `suppressed`,
//! `failureEnded`, `total`, `failedFor`.
//!
//! Masking uses compiled `regex` patterns (shared with `internal/logging`) and
//! runs in one place for every emitted line. The level comes from
//! `KUBEADP_LOG_LEVEL` (default `info`), else from `RUST_LOG`.

use std::cell::Cell;
use std::collections::HashMap;
use std::fmt;
use std::io::Write;
#[cfg(test)]
use std::sync::Arc;
use std::sync::{LazyLock, Mutex, OnceLock};
use std::time::{Duration, Instant};

use chrono::{SecondsFormat, Utc};
use regex::Regex;
use serde_json::{Map, Value};
use tracing::field::{Field, Visit};
use tracing::{Event, Subscriber};
use tracing_subscriber::fmt::format::Writer;
use tracing_subscriber::fmt::{FmtContext, FormatEvent, FormatFields, MakeWriter};
use tracing_subscriber::registry::LookupSpan;
use tracing_subscriber::EnvFilter;

/// Environment variable controlling the daemon log level.
pub const LOG_LEVEL_ENV: &str = "KUBEADP_LOG_LEVEL";

/// HTTP header carrying the request id between server, daemon, and CLI.
pub const REQUEST_ID_HEADER: &str = "x-request-id";

/// Maximum length in bytes of the `error` field (and other string fields).
pub const MAX_ERROR_BYTES: usize = 4 * 1024;

/// Maximum length in bytes of a panic `stack` field.
pub const MAX_STACK_BYTES: usize = 8 * 1024;

/// Minimum interval between two repeated lines of the same failure episode.
pub const RATE_INTERVAL: Duration = Duration::from_secs(10 * 60);

/// Entries without a report for this long are dropped silently.
const RATE_DROP_AFTER: Duration = Duration::from_secs(60 * 60);

/// Distinct normalized causes tracked per failure episode.
const MAX_RATE_CAUSES: usize = 5;

/// Maximum number of tracked failure episodes.
const MAX_RATE_ENTRIES: usize = 10_000;

/// Share-link path prefix whose first segment after the prefix is a credential.
const SHARE_PATH_PREFIX: &str = "/s/";

/// Truncation marker matching `internal/logging`.
const TRUNCATED_SUFFIX: &str = " ...[truncated]";

// ---------------------------------------------------------------------------
// Secret masking patterns (matching internal/logging/logging.go)
// ---------------------------------------------------------------------------

static PEM_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?s)-----BEGIN [A-Z0-9 ]+-----.*?(?:-----END [A-Z0-9 ]+-----|$)").unwrap()
});
static SECRET_KEY_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r#"(?i)\b(?P<k>password|passwd|token|secret|api[-_]?key|credentials?)\b(?P<sep>\s*[:=]\s*)(?:"[^"]*"|[^\s,;}&'"]+)"#).unwrap()
});
static BEARER_RE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+").unwrap());
static BASIC_RE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"(?i)\bbasic\s+[A-Za-z0-9+/=]{8,}").unwrap());
static JWT_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"\beyJ[A-Za-z0-9_-]+\.?[A-Za-z0-9_-]*\.?[A-Za-z0-9_-]*\b").unwrap()
});
static GITHUB_TOKEN_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"\b(?:gh[posur]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|glpat-[A-Za-z0-9_-]{16,}|AKIA[A-Z0-9]{16}|AGE-SECRET-KEY-[A-Za-z0-9]+)\b").unwrap()
});
static SK_KEY_RE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"\bsk-[A-Za-z0-9_-]{16,}\b").unwrap());
static JSON_SECRET_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r#"(?i)"(?P<k>password|passwd|token|secret|api[-_]?key|authorization|credentials?|access[-_]?token|refresh[-_]?token|client[-_]?secret|session[_-]?token)"\s*:\s*"(?:[^"\\]|\\.)*""#).unwrap()
});
static JSON_ESCAPED_SECRET_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r#"(?i)\\"(?P<k>password|passwd|token|secret|api[-_]?key|authorization|credentials?|access[-_]?token|refresh[-_]?token|client[-_]?secret|session[_-]?token)\\"\s*:\s*\\"(?:[^"\\]|\\.)*?\\""#).unwrap()
});
static QUERY_SECRET_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r#"(?i)(?P<p>[?&])(?P<k>access[_-]?token|auth[_-]?token|code|state|client[_-]?secret|refresh[_-]?token|session[_-]?token|password|secret|api[_-]?key|jwt|sig(?:nature)?)=[^&\s"']+"#).unwrap()
});
static URL_CRED_RE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"://(?P<u>[^/\s:@]+):[^@\s/]+@").unwrap());

// Cause normalization patterns (matching internal/logging/rate.go).
static TIMESTAMP_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})").unwrap()
});
static UID_RE: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}")
        .unwrap()
});
static HEX_RE: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\b[0-9a-fA-F]{12,}\b").unwrap());
static DIGITS_RE: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\d+").unwrap());

/// The first valid filter of the two variables, else `info`.
fn configured_filter() -> EnvFilter {
    [LOG_LEVEL_ENV, "RUST_LOG"]
        .iter()
        .filter_map(|name| std::env::var(name).ok())
        .filter(|value| !value.trim().is_empty())
        .find_map(|value| EnvFilter::try_new(value.trim()).ok())
        .unwrap_or_else(|| EnvFilter::new("info"))
}

/// Truncates `s` to at most `limit` bytes on a UTF-8 boundary and appends
/// `" ...[truncated]"` when truncated.
pub fn truncate_utf8(s: &str, limit: usize) -> String {
    if s.len() <= limit {
        return s.to_string();
    }
    let mut cut = limit;
    while cut > 0 && !s.is_char_boundary(cut) {
        cut -= 1;
    }
    let mut out = String::with_capacity(cut + TRUNCATED_SUFFIX.len());
    out.push_str(&s[..cut]);
    out.push_str(TRUNCATED_SUFFIX);
    out
}

/// Masks credential-looking text in `s` using compiled regex patterns matching
/// `internal/logging/logging.go`. Safe on arbitrary UTF-8 input.
pub fn mask_secrets(s: &str) -> String {
    if s.is_empty() {
        return String::new();
    }
    let s = PEM_RE.replace_all(s, "-----BEGIN [redacted]");
    let s = SECRET_KEY_RE.replace_all(&s, "${k}${sep}[redacted]");
    let s = BEARER_RE.replace_all(&s, "Bearer [redacted]");
    let s = BASIC_RE.replace_all(&s, "Basic [redacted]");
    let s = GITHUB_TOKEN_RE.replace_all(&s, "[redacted]");
    let s = SK_KEY_RE.replace_all(&s, "[redacted]");
    let s = JWT_RE.replace_all(&s, "[redacted]");
    let s = JSON_SECRET_RE.replace_all(&s, r#""$k":"[redacted]""#);
    let s = JSON_ESCAPED_SECRET_RE.replace_all(&s, r#"\"$k\":\"[redacted]\""#);
    let s = QUERY_SECRET_RE.replace_all(&s, "${p}${k}=[redacted]");
    let s = URL_CRED_RE.replace_all(&s, "://${u}:[redacted]@");
    s.into_owned()
}

/// Returns a request path that is safe to write to the log: strips any query
/// string and redacts the token segment of share links (`/s/<token>`).
pub fn safe_path(path: &str) -> String {
    let without_query = path.split('?').next().unwrap_or(path);
    let Some(rest) = without_query.strip_prefix(SHARE_PATH_PREFIX) else {
        return without_query.to_string();
    };
    if let Some(slash) = rest.find('/') {
        format!("{SHARE_PATH_PREFIX}[redacted]{}", &rest[slash..])
    } else {
        format!("{SHARE_PATH_PREFIX}[redacted]")
    }
}

/// Formats an error text for the `error` field: masks secrets and keeps up to
/// 4 KiB of the full cause chain. Line breaks are escaped by the JSON encoder.
pub fn error_value(text: &str) -> String {
    truncate_utf8(&mask_secrets(text.trim()), MAX_ERROR_BYTES)
}

/// Formats an `std::error::Error` including its complete `.source()` chain.
pub fn error_chain(err: &(dyn std::error::Error + 'static)) -> String {
    let mut chain = err.to_string();
    let mut current = err.source();
    while let Some(source) = current {
        let next = source.to_string();
        if !next.is_empty() && !chain.contains(&next) {
            chain.push_str(": ");
            chain.push_str(&next);
        }
        current = source.source();
    }
    error_value(&chain)
}

/// Formats a panic stack trace for the `stack` field: masked and capped at
/// 8 KiB.
pub fn stack_value(stack: &str) -> String {
    truncate_utf8(&mask_secrets(stack), MAX_STACK_BYTES)
}

thread_local! {
    static IN_PANIC_HOOK: Cell<bool> = const { Cell::new(false) };
}

struct PanicGuard;
impl Drop for PanicGuard {
    fn drop(&mut self) {
        IN_PANIC_HOOK.with(|flag| flag.set(false));
    }
}

/// Installs a panic hook that emits one JSON error line with the panic message
/// and captured backtrace in `stack`. A per-thread flag prevents recursion if
/// the logger itself panics, falling back to a plain line on stderr.
pub fn install_panic_hook() {
    let default_hook = std::panic::take_hook();
    std::panic::set_hook(Box::new(move |info| {
        let reentered = IN_PANIC_HOOK.with(|flag| {
            let was = flag.get();
            flag.set(true);
            was
        });
        let payload = if let Some(s) = info.payload().downcast_ref::<&str>() {
            (*s).to_string()
        } else if let Some(s) = info.payload().downcast_ref::<String>() {
            s.clone()
        } else {
            "unknown panic payload".to_string()
        };
        let location = info
            .location()
            .map(|l| format!(" at {}:{}", l.file(), l.line()))
            .unwrap_or_default();
        if reentered {
            let _ = writeln!(
                std::io::stderr(),
                "panic (re-entrant, logger failed): {payload}{location}"
            );
            return;
        }
        let _guard = PanicGuard;
        let stack = std::backtrace::Backtrace::force_capture().to_string();
        let res = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            tracing::error!(
                component = "panic",
                action = "gave-up",
                error = %error_value(&format!("panic: {payload}{location}")),
                stack = %stack_value(&stack),
                "panic in daemon thread"
            );
            if !tracing::dispatcher::has_been_set() {
                default_hook(info);
            }
        }));
        if res.is_err() {
            let _ = writeln!(
                std::io::stderr(),
                "panic (logger panicked): {payload}{location}"
            );
        }
    }));
}

// ---------------------------------------------------------------------------
// Repetition control (mirrors internal/logging/rate.go)
// ---------------------------------------------------------------------------

#[derive(Clone)]
struct RateCause {
    normalized: String,
    last_seen: Instant,
}

struct RateEntry {
    first: Instant,
    last_report: Instant,
    last_logged: Instant,
    suppressed: u64,
    total: u64,
    causes: Vec<RateCause>,
    component: String,
    msg: String,
    job: Option<String>,
    session: Option<String>,
    object_kind: Option<String>,
    namespace: Option<String>,
    object_name: Option<String>,
}

/// Decision returned by [`rate_check`].
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RateDecision {
    pub should_log: bool,
    pub suppressed: u64,
}

static RATE_STATE: OnceLock<Mutex<HashMap<String, RateEntry>>> = OnceLock::new();

fn rate_map() -> &'static Mutex<HashMap<String, RateEntry>> {
    RATE_STATE.get_or_init(|| Mutex::new(HashMap::new()))
}

/// Strips volatile substrings (RFC 3339 timestamps, UUIDs, 12+ char hex runs,
/// `resourceVersion`, and digits) so a changed cause is recognized while a
/// changing retry counter is not mistaken for a new cause.
pub fn normalize_cause(cause: &str) -> String {
    let s = TIMESTAMP_RE.replace_all(cause, "T");
    let s = UID_RE.replace_all(&s, "UID");
    let s = HEX_RE.replace_all(&s, "HEX");
    let s = s.replace("resourceVersion", "rv");
    DIGITS_RE.replace_all(&s, "N").into_owned()
}

/// Context attached to a rate-limited failure episode so the emitted lines and
/// closing line name the same component and object.
#[derive(Default, Clone)]
pub struct FailureContext<'a> {
    pub component: &'a str,
    pub msg: &'a str,
    pub job: Option<&'a str>,
    pub session: Option<&'a str>,
    pub object_kind: Option<&'a str>,
    pub namespace: Option<&'a str>,
    pub object_name: Option<&'a str>,
}

/// Evaluates the repetition control for `key` and `cause` at `now`.
fn rate_check_at(
    map: &mut HashMap<String, RateEntry>,
    key: &str,
    ctx: &FailureContext<'_>,
    cause: &str,
    now: Instant,
) -> RateDecision {
    map.retain(|_, e| now.saturating_duration_since(e.last_report) <= RATE_DROP_AFTER);
    if map.len() >= MAX_RATE_ENTRIES && !map.contains_key(key) {
        if let Some(oldest_key) = map
            .iter()
            .min_by_key(|(_, e)| e.last_report)
            .map(|(k, _)| k.clone())
        {
            map.remove(&oldest_key);
        }
    }

    let normalized = normalize_cause(cause);
    if let Some(entry) = map.get_mut(key) {
        entry.last_report = now;
        entry.total += 1;
        let changed =
            if let Some(existing) = entry.causes.iter_mut().find(|c| c.normalized == normalized) {
                existing.last_seen = now;
                false
            } else {
                if entry.causes.len() >= MAX_RATE_CAUSES {
                    if let Some((idx, _)) = entry
                        .causes
                        .iter()
                        .enumerate()
                        .min_by_key(|(_, c)| c.last_seen)
                    {
                        entry.causes.remove(idx);
                    }
                }
                entry.causes.push(RateCause {
                    normalized,
                    last_seen: now,
                });
                true
            };
        let due = changed || now.saturating_duration_since(entry.last_logged) >= RATE_INTERVAL;
        if due {
            let suppressed = entry.suppressed;
            entry.suppressed = 0;
            entry.last_logged = now;
            RateDecision {
                should_log: true,
                suppressed,
            }
        } else {
            entry.suppressed += 1;
            RateDecision {
                should_log: false,
                suppressed: entry.suppressed,
            }
        }
    } else {
        map.insert(
            key.to_string(),
            RateEntry {
                first: now,
                last_report: now,
                last_logged: now,
                suppressed: 0,
                total: 1,
                causes: vec![RateCause {
                    normalized,
                    last_seen: now,
                }],
                component: ctx.component.to_string(),
                msg: ctx.msg.to_string(),
                job: ctx.job.map(str::to_string),
                session: ctx.session.map(str::to_string),
                object_kind: ctx.object_kind.map(str::to_string),
                namespace: ctx.namespace.map(str::to_string),
                object_name: ctx.object_name.map(str::to_string),
            },
        );
        RateDecision {
            should_log: true,
            suppressed: 0,
        }
    }
}

/// Checks the global repetition limiter for `key` and `cause`.
pub fn rate_check(key: &str, ctx: &FailureContext<'_>, cause: &str) -> RateDecision {
    if key.is_empty() {
        return RateDecision {
            should_log: true,
            suppressed: 0,
        };
    }
    let mut map = rate_map().lock().unwrap_or_else(|e| e.into_inner());
    rate_check_at(&mut map, key, ctx, cause, Instant::now())
}

/// Rate-limited failure reporter: checks repetition control, emits the line at
/// `level` with `action`, `error`, object fields, and `suppressed` count when
/// due. Call [`succeeded`] when the operation recovers to emit the closing line.
pub fn fail_event(
    level: tracing::Level,
    key: &str,
    ctx: &FailureContext<'_>,
    action: &str,
    cause: &str,
) {
    let decision = rate_check(key, ctx, cause);
    if !decision.should_log {
        return;
    }
    let suppressed = (decision.suppressed > 0).then_some(decision.suppressed);
    let err_val = error_value(cause);
    match level {
        tracing::Level::ERROR => tracing::error!(
            component = %ctx.component,
            job = ctx.job,
            session = ctx.session,
            object_kind = ctx.object_kind,
            namespace = ctx.namespace,
            object_name = ctx.object_name,
            action = %action,
            error = %err_val,
            suppressed = suppressed,
            "{}",
            ctx.msg
        ),
        tracing::Level::WARN => tracing::warn!(
            component = %ctx.component,
            job = ctx.job,
            session = ctx.session,
            object_kind = ctx.object_kind,
            namespace = ctx.namespace,
            object_name = ctx.object_name,
            action = %action,
            error = %err_val,
            suppressed = suppressed,
            "{}",
            ctx.msg
        ),
        _ => tracing::info!(
            component = %ctx.component,
            job = ctx.job,
            session = ctx.session,
            object_kind = ctx.object_kind,
            namespace = ctx.namespace,
            object_name = ctx.object_name,
            action = %action,
            error = %err_val,
            suppressed = suppressed,
            "{}",
            ctx.msg
        ),
    }
}

/// Closes open failure episodes matching `key` or prefix `key:` and logs one
/// `info` line per closed episode with `failureEnded = true`, `total`,
/// `failedFor`, and `suppressed` (when > 0).
pub fn succeeded(key: &str) {
    if key.is_empty() {
        return;
    }
    let prefix = format!("{key}:");
    let closed: Vec<RateEntry> = {
        let mut map = rate_map().lock().unwrap_or_else(|e| e.into_inner());
        let keys: Vec<String> = map
            .keys()
            .filter(|k| k.as_str() == key || k.starts_with(&prefix))
            .cloned()
            .collect();
        keys.into_iter().filter_map(|k| map.remove(&k)).collect()
    };
    let now = Instant::now();
    for e in closed {
        let failed_for = humantime::format_duration(Duration::from_secs(
            now.saturating_duration_since(e.first).as_secs(),
        ))
        .to_string();
        let suppressed = (e.suppressed > 0).then_some(e.suppressed);
        tracing::info!(
            component = %e.component,
            job = e.job.as_deref(),
            session = e.session.as_deref(),
            object_kind = e.object_kind.as_deref(),
            namespace = e.namespace.as_deref(),
            object_name = e.object_name.as_deref(),
            failure_ended = true,
            total = e.total,
            failed_for = %failed_for,
            suppressed = suppressed,
            "failure ended: {}",
            e.msg
        );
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

/// Maps snake_case tracing field names to the canonical camelCase keys shared
/// with `internal/logging`.
fn canonical_field_name(name: &str) -> &str {
    match name {
        "job_id" => "job",
        "session_name" => "session",
        "request_id" => "requestId",
        "object_kind" => "objectKind",
        "object_name" => "objectName",
        "next_retry" => "nextRetry",
        "target_status" => "targetStatus",
        "failure_ended" => "failureEnded",
        "failed_for" => "failedFor",
        other => other,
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
        for (name, value) in [
            ("job", visitor.job),
            ("session", visitor.session),
            ("requestId", visitor.request_id),
        ] {
            if let Some(value) = value.filter(|v| !v.is_empty()) {
                line.insert(name.into(), value.into());
            }
        }
        line.insert(
            "message".into(),
            truncate_utf8(
                &mask_secrets(&visitor.message.unwrap_or_default()),
                MAX_ERROR_BYTES,
            )
            .into(),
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
    request_id: Option<String>,
    message: Option<String>,
    fields: Map<String, Value>,
}

impl JsonVisitor {
    fn record_string_value(&mut self, name: &str, value: String) {
        let canonical = canonical_field_name(name);
        match canonical {
            "component" => self.component = Some(value),
            "job" => self.job = Some(value),
            "session" => self.session = Some(value),
            "requestId" => self.request_id = Some(value),
            "message" => self.message = Some(value),
            "stack" => {
                self.fields
                    .insert("stack".to_string(), Value::String(stack_value(&value)));
            }
            "error" => {
                self.fields
                    .insert("error".to_string(), Value::String(error_value(&value)));
            }
            other => {
                let sanitized = truncate_utf8(&mask_secrets(&value), MAX_ERROR_BYTES);
                self.fields
                    .insert(other.to_string(), Value::String(sanitized));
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
        self.fields.insert(
            canonical_field_name(field.name()).to_string(),
            Value::Bool(value),
        );
    }

    fn record_i64(&mut self, field: &Field, value: i64) {
        self.fields.insert(
            canonical_field_name(field.name()).to_string(),
            Value::from(value),
        );
    }

    fn record_u64(&mut self, field: &Field, value: u64) {
        self.fields.insert(
            canonical_field_name(field.name()).to_string(),
            Value::from(value),
        );
    }

    fn record_f64(&mut self, field: &Field, value: f64) {
        self.fields.insert(
            canonical_field_name(field.name()).to_string(),
            Value::from(value),
        );
    }

    fn record_error(&mut self, field: &Field, value: &(dyn std::error::Error + 'static)) {
        self.record_string_value(field.name(), error_chain(value));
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

/// Captures the JSON log lines a closure emits, for tests that must assert on
/// the log output of a code path (for example "an unchanged repo-sync writes no
/// line"). Uses the same JSON formatter as production so the assertion matches
/// what an operator actually sees.
#[cfg(test)]
pub(crate) fn capture_lines(
    default_component: &'static str,
    filter: &str,
    f: impl FnOnce(),
) -> Vec<Value> {
    let buf = CaptureBuf::default();
    let sink = buf.clone();
    let log = subscriber(default_component, EnvFilter::new(filter), move || {
        sink.clone()
    });
    tracing::subscriber::with_default(log, f);
    let bytes = buf.0.lock().unwrap().clone();
    String::from_utf8(bytes)
        .unwrap()
        .lines()
        .map(|l| serde_json::from_str(l).expect("each log line is JSON"))
        .collect()
}

#[cfg(test)]
#[derive(Clone, Default)]
struct CaptureBuf(Arc<Mutex<Vec<u8>>>);

#[cfg(test)]
impl Write for CaptureBuf {
    fn write(&mut self, buf: &[u8]) -> std::io::Result<usize> {
        self.0.lock().unwrap().extend_from_slice(buf);
        Ok(buf.len())
    }
    fn flush(&mut self) -> std::io::Result<()> {
        Ok(())
    }
}

/// Starts the log of a daemon process and installs the JSON panic hook.
/// A second call changes nothing.
pub fn init(default_component: &'static str) {
    let installed = tracing::subscriber::set_global_default(subscriber(
        default_component,
        configured_filter(),
        std::io::stderr,
    ))
    .is_ok();
    if installed {
        install_panic_hook();
    }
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
    use std::sync::Arc;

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
    fn mask_secrets_matches_shared_table() {
        let raw = std::fs::read_to_string(
            std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR"))
                .join("../../tests/testdata/log_masking_cases.json"),
        )
        .expect("read shared log_masking_cases.json");
        let cases: Vec<Value> = serde_json::from_str(&raw).expect("parse log_masking_cases.json");
        for case in cases {
            let input = case["input"].as_str().expect("input string");
            let want = case["want"].as_str().expect("want string");
            assert_eq!(mask_secrets(input), want, "input={input}");
        }
    }

    #[test]
    fn mask_secrets_handles_arbitrary_utf8_prefixes_without_panicking() {
        let keywords = [
            "Basic dXNlcjpwYXNz",
            "sk-0123456789abcdef",
            "token: äöüß—€🚀",
            r#"{"token":"äöü\"—€🚀"}"#,
            "?access_token=äöü&x=1",
            "https://ä:ö@example.com/p",
            "-----BEGIN RSA PRIVATE KEY-----\näöü",
            "ghp_0123456789abcdefXYZ",
            "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc",
        ];
        let pad = "äöüß—€🚀";
        for kw in keywords {
            let full = format!("{pad}{kw}{pad}");
            let indices: Vec<usize> = full.char_indices().map(|(i, _)| i).collect();
            for start in &indices {
                for end in indices.iter().filter(|e| **e >= *start) {
                    let slice = &full[*start..*end];
                    let out = mask_secrets(slice);
                    assert!(std::str::from_utf8(out.as_bytes()).is_ok());
                }
            }
        }
    }

    #[test]
    fn an_event_is_one_json_line_with_masked_secrets() {
        let lines = lines_of("debug", || {
            tracing::info!(
                component = "runner",
                job = "job-123",
                session = None::<&str>,
                request_id = "req-42",
                count = 3u64,
                token = "ghp_123456789012345678901234567890",
                "job started with PASSWORD=\"hunter2\""
            );
            tracing::debug!(target: "kubeadp_agent", "debug line");
            tracing::trace!("filtered out");
        });
        assert_eq!(lines.len(), 2);
        assert!(lines[0]["time"].as_str().unwrap().ends_with('Z'));
        assert_eq!(lines[0]["level"], "info");
        assert_eq!(lines[0]["component"], "runner");
        assert_eq!(lines[0]["job"], "job-123");
        assert_eq!(lines[0]["requestId"], "req-42");
        assert_eq!(lines[0]["count"], 3);
        assert!(lines[0].get("session").is_none());
        let first = lines[0].to_string();
        assert!(!first.contains("1234567890"), "{first}");
        assert!(!first.contains("hunter2"), "{first}");
    }

    #[test]
    fn fail_event_three_failures_then_success_logs_once_and_closing_line() {
        let ctx = FailureContext {
            component: "a2a",
            msg: "operator policy refresh failed",
            ..Default::default()
        };
        let lines = lines_of("info", || {
            fail_event(
                tracing::Level::WARN,
                "policy:test-3-then-ok",
                &ctx,
                "retry",
                "connection refused attempt 1",
            );
            fail_event(
                tracing::Level::WARN,
                "policy:test-3-then-ok",
                &ctx,
                "retry",
                "connection refused attempt 2",
            );
            fail_event(
                tracing::Level::WARN,
                "policy:test-3-then-ok",
                &ctx,
                "retry",
                "connection refused attempt 3",
            );
            succeeded("policy:test-3-then-ok");
        });
        assert_eq!(lines.len(), 2, "got: {lines:?}");
        assert_eq!(lines[0]["level"], "warn");
        assert_eq!(lines[0]["action"], "retry");
        assert_eq!(lines[1]["level"], "info");
        assert_eq!(lines[1]["failureEnded"], true);
        assert_eq!(lines[1]["total"], 3);
        assert_eq!(lines[1]["suppressed"], 2);
    }

    #[test]
    fn fail_event_per_loop_keys_emit_once_and_close_on_recovery() {
        let loops = [
            (
                "test:mesh-token:agent-a",
                "a2a",
                "mesh token renewal failed",
            ),
            (
                "test:quota:refresh:claude-code:default",
                "quota",
                "quota refresh failed",
            ),
            (
                "test:hindsight:retain-queue",
                "hindsight",
                "hindsight retain queue flush failed",
            ),
            (
                "test:stall-watch:job-1",
                "worker",
                "stall watch check failed",
            ),
            (
                "test:session:crash:sess-1",
                "supervisor",
                "session marked failed",
            ),
            (
                "test:access-token:dir",
                "worker",
                "cannot create the directory for access tokens",
            ),
            ("test:gc:periodic", "gc", "periodic GC task was cancelled"),
        ];
        let lines = lines_of("info", || {
            for (key, component, msg) in loops {
                let ctx = FailureContext {
                    component,
                    msg,
                    ..Default::default()
                };
                for attempt in 1..=3 {
                    fail_event(
                        tracing::Level::WARN,
                        key,
                        &ctx,
                        "retry",
                        &format!("boom attempt {attempt}"),
                    );
                }
                succeeded(key);
            }
        });
        assert_eq!(lines.len(), loops.len() * 2, "got: {lines:?}");
        for i in 0..loops.len() {
            assert_eq!(lines[i * 2]["level"], "warn");
            assert_eq!(lines[i * 2 + 1]["failureEnded"], true);
            assert_eq!(lines[i * 2 + 1]["total"], 3);
            assert_eq!(lines[i * 2 + 1]["suppressed"], 2);
        }
    }

    #[test]
    fn error_value_keeps_full_cause_chain_up_to_4kib() {
        let raw = format!(
            "outer failed\ninner cause with Bearer secret_token_1234567890\nroot cause: {}\nTAIL_MARKER",
            "x".repeat(250)
        );
        let value = error_value(&raw);
        assert!(!value.contains("secret_token_1234567890"), "{value}");
        assert!(value.contains("inner cause"), "{value}");
        assert!(value.contains("TAIL_MARKER"), "{value}");
        let huge = "a".repeat(MAX_ERROR_BYTES + 100);
        let cut = error_value(&huge);
        assert!(cut.ends_with(TRUNCATED_SUFFIX), "{cut}");
        assert!(cut.len() <= MAX_ERROR_BYTES + TRUNCATED_SUFFIX.len());
    }

    #[test]
    fn safe_path_redacts_share_token_and_query() {
        assert_eq!(
            safe_path("/s/abc123secret/ws?token=xyz"),
            "/s/[redacted]/ws"
        );
        assert_eq!(safe_path("/s/abc123secret"), "/s/[redacted]");
        assert_eq!(safe_path("/api/v1/jobs?token=xyz"), "/api/v1/jobs");
    }

    #[test]
    fn rate_limiter_logs_changed_cause_immediately() {
        let mut map = HashMap::new();
        let ctx = FailureContext {
            component: "worker",
            msg: "quota refresh failed",
            ..Default::default()
        };
        let t0 = Instant::now();
        assert_eq!(
            rate_check_at(&mut map, "quota:a", &ctx, "HTTP 500 attempt 1", t0),
            RateDecision {
                should_log: true,
                suppressed: 0
            }
        );
        assert_eq!(
            rate_check_at(
                &mut map,
                "quota:a",
                &ctx,
                "HTTP 500 attempt 2",
                t0 + Duration::from_secs(60)
            ),
            RateDecision {
                should_log: false,
                suppressed: 1
            }
        );
        assert_eq!(
            rate_check_at(
                &mut map,
                "quota:a",
                &ctx,
                "connection refused",
                t0 + Duration::from_secs(120)
            ),
            RateDecision {
                should_log: true,
                suppressed: 1
            }
        );
    }
}
