// Copyright Contributors to the kubeadp project

//! Shared typed log entry model and per-engine log parsers.
//!
//! Both job-level (`/api/v1/jobs/{id}/log`) and agent-level (`/api/v1/logs`)
//! endpoints use [`LogEntry`] so clients never have to parse raw engine text.

use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::sync::atomic::{AtomicU64, Ordering};

/// Global counter for unknown engine log lines that fell back to `kind=raw` on
/// the control plane.
static UNKNOWN_LOG_LINES: AtomicU64 = AtomicU64::new(0);

/// Returns the total number of unknown log lines observed across engines.
pub fn unknown_log_line_count() -> u64 {
    UNKNOWN_LOG_LINES.load(Ordering::Relaxed)
}

/// Increments the unknown log line warning counter and returns the new value.
pub fn record_unknown_log_line() -> u64 {
    UNKNOWN_LOG_LINES.fetch_add(1, Ordering::Relaxed) + 1
}

/// Plane of a log entry: `data` (engine session transcript) or `control`
/// (worker, sandbox, provider, and daemon lifecycle).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum LogPlane {
    Data,
    Control,
}

impl LogPlane {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Data => "data",
            Self::Control => "control",
        }
    }
}

/// Typed kind of a log entry.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum LogKind {
    Prompt,
    Assistant,
    Reasoning,
    ToolCall,
    ToolResult,
    Final,
    Banner,
    Sandbox,
    ProviderError,
    Quota,
    Status,
    Exit,
    Raw,
}

/// Severity level of a log entry.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum LogLevel {
    Debug,
    Info,
    Warn,
    Error,
}

/// Structured log entry returned by `?format=json` and `/api/v1/logs`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct LogEntry {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub ts: Option<String>,
    pub plane: LogPlane,
    pub kind: LogKind,
    pub level: LogLevel,
    pub text: String,
    pub job_id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub tool: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub status: Option<String>,
    /// Arguments of a tool call; also set on its result when the engine
    /// reports both in one event.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub input: Option<Value>,
    /// Entries with the same step belong together: the pieces of a streamed
    /// text, or a tool call and its result.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub step: Option<String>,
}

impl LogEntry {
    pub fn new(
        plane: LogPlane,
        kind: LogKind,
        level: LogLevel,
        text: impl Into<String>,
        job_id: impl Into<String>,
    ) -> Self {
        Self {
            ts: None,
            plane,
            kind,
            level,
            text: text.into(),
            job_id: job_id.into(),
            tool: None,
            status: None,
            input: None,
            step: None,
        }
    }

    pub fn with_ts(mut self, ts: Option<String>) -> Self {
        self.ts = ts;
        self
    }

    pub fn with_tool(mut self, tool: Option<String>) -> Self {
        self.tool = tool;
        self
    }

    pub fn with_status(mut self, status: Option<String>) -> Self {
        self.status = status;
        self
    }

    pub fn with_input(mut self, input: Option<Value>) -> Self {
        self.input = input.filter(|v| !v.is_null());
        self
    }

    pub fn with_step(mut self, step: Option<String>) -> Self {
        self.step = step;
        self
    }

    /// Control-plane entry for a JSON event an engine parser does not
    /// recognize. The raw line is kept in the log file only; the parsed
    /// entry carries at most the event name, never line content.
    pub fn unrecognized_event(event: Option<&str>, job_id: &str) -> Self {
        record_unknown_log_line();
        let text = match event {
            Some(name) if !name.is_empty() => format!("Unrecognized event: {name}"),
            _ => "Unrecognized event".to_string(),
        };
        Self::new(
            LogPlane::Control,
            LogKind::Raw,
            LogLevel::Warn,
            text,
            job_id,
        )
    }

    /// Control-plane entry for a plain (non-JSON) line that matches no known
    /// worker, sandbox, or provider pattern.
    pub fn unrecognized_plain_line(job_id: &str) -> Self {
        record_unknown_log_line();
        Self::new(
            LogPlane::Control,
            LogKind::Raw,
            LogLevel::Warn,
            "Unrecognized control line",
            job_id,
        )
    }
}

/// Extracts an optional timestamp from a JSON object: a string as it is, a
/// number as milliseconds since the epoch.
pub fn extract_ts(val: &Value) -> Option<String> {
    let ts = val
        .get("ts")
        .or_else(|| val.get("timestamp"))
        .or_else(|| val.get("time"))?;
    match ts {
        Value::String(s) => Some(s.clone()),
        other => chrono::DateTime::from_timestamp_millis(other.as_i64()?)
            .map(|t| t.to_rfc3339_opts(chrono::SecondsFormat::Millis, true)),
    }
}

/// A JSON value as text: strings without quotes, everything else as JSON.
pub fn value_text(val: &Value) -> String {
    match val {
        Value::String(s) => s.clone(),
        other => other.to_string(),
    }
}

/// Checks if a text string contains a quota / rate-limit marker: the same
/// shared list the job status classification uses, so the log view and the
/// job status agree on what a quota line is.
pub fn has_quota_marker(text: &str) -> bool {
    crate::core::job::text_has_quota_marker(text)
}

/// Parses a plain (non-JSON) control-plane line emitted by the worker,
/// sandbox, or provider stderr.
pub fn parse_plain_control_line(line: &str, job_id: &str) -> LogEntry {
    let trimmed = line.trim();
    if let Some(rest) = trimmed.strip_prefix("[agent-run:ctl] ") {
        let lower = rest.to_ascii_lowercase();
        let (kind, level) = if lower.contains("sandbox") {
            (LogKind::Sandbox, LogLevel::Warn)
        } else if has_quota_marker(rest) {
            (LogKind::Quota, LogLevel::Error)
        } else if lower.contains("retry") || lower.contains("error") || lower.contains("failed") {
            (LogKind::ProviderError, LogLevel::Warn)
        } else if lower.contains("exit") {
            (LogKind::Exit, LogLevel::Info)
        } else if lower.contains("status") {
            (LogKind::Status, LogLevel::Info)
        } else {
            (LogKind::Banner, LogLevel::Info)
        };
        return LogEntry::new(LogPlane::Control, kind, level, rest, job_id);
    }

    if has_quota_marker(trimmed) {
        return LogEntry::new(
            LogPlane::Control,
            LogKind::Quota,
            LogLevel::Error,
            trimmed,
            job_id,
        );
    }

    let lower = trimmed.to_ascii_lowercase();
    if lower.starts_with("error:") || lower.contains("fatal") {
        return LogEntry::new(
            LogPlane::Control,
            LogKind::ProviderError,
            LogLevel::Error,
            trimmed,
            job_id,
        );
    }
    if lower.starts_with("warn:") || lower.contains("sandbox") {
        return LogEntry::new(
            LogPlane::Control,
            LogKind::Sandbox,
            LogLevel::Warn,
            trimmed,
            job_id,
        );
    }
    if trimmed.starts_with("===") || trimmed.starts_with("---") {
        return LogEntry::new(
            LogPlane::Control,
            LogKind::Banner,
            LogLevel::Info,
            trimmed,
            job_id,
        );
    }

    LogEntry::unrecognized_plain_line(job_id)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::config::Config;
    use crate::engine::{
        antigravity::AntigravityEngine, claude_code::ClaudeCodeEngine, opencode::OpenCodeEngine,
        Engine,
    };
    use std::path::PathBuf;
    use std::sync::Arc;

    #[test]
    fn golden_opencode_log_stream() {
        let eng = OpenCodeEngine::new(Arc::new(Config::default()));
        let raw = include_str!("../../tests/fixtures/logs/opencode.ndjson");
        let lines: Vec<&str> = raw.lines().collect();
        let before = unknown_log_line_count();
        let entries = eng.parse_stream(&lines, "job-oc");
        assert_eq!(entries.len(), 9);
        assert_eq!(entries[0].plane, LogPlane::Data);
        assert_eq!(entries[0].kind, LogKind::Status);
        assert_eq!(entries[1].kind, LogKind::Assistant);
        assert_eq!(entries[2].kind, LogKind::Reasoning);
        assert_eq!(entries[3].kind, LogKind::ToolCall);
        assert_eq!(entries[3].tool.as_deref(), Some("bash"));
        assert_eq!(entries[4].kind, LogKind::ToolResult);
        assert_eq!(entries[4].text, "file.txt");
        assert_eq!(entries[4].input.as_ref().unwrap()["command"], "ls -la");
        assert_eq!(entries[4].step.as_deref(), Some("c1"));
        assert_eq!(entries[4].ts.as_deref(), Some("2026-12-23T01:23:11.664Z"));
        assert_eq!(entries[6].plane, LogPlane::Control);
        assert_eq!(entries[6].kind, LogKind::Quota);
        assert_eq!(entries[7].plane, LogPlane::Control);
        assert_eq!(entries[7].kind, LogKind::Sandbox);
        assert_eq!(entries[8].plane, LogPlane::Control);
        assert_eq!(entries[8].kind, LogKind::Raw);
        assert!(unknown_log_line_count() > before);
    }

    #[test]
    fn golden_claude_log_stream() {
        let eng = ClaudeCodeEngine::new(PathBuf::from("claude"), None);
        let raw = include_str!("../../tests/fixtures/logs/claude.ndjson");
        let lines: Vec<&str> = raw.lines().collect();
        let entries = eng.parse_stream(&lines, "job-cl");
        let kinds: Vec<_> = entries.iter().map(|e| (e.plane, e.kind)).collect();
        assert_eq!(
            kinds,
            [
                (LogPlane::Data, LogKind::Status),
                (LogPlane::Data, LogKind::Reasoning),
                (LogPlane::Data, LogKind::Assistant),
                (LogPlane::Data, LogKind::ToolCall),
                (LogPlane::Data, LogKind::ToolResult),
                (LogPlane::Data, LogKind::Assistant),
                (LogPlane::Data, LogKind::Final),
                (LogPlane::Control, LogKind::Quota),
                (LogPlane::Control, LogKind::ProviderError),
                (LogPlane::Control, LogKind::Raw),
            ]
        );
        assert_eq!(entries[3].input.as_ref().unwrap()["file_path"], "README.md");
        assert_eq!(entries[3].step, entries[4].step);
    }

    #[test]
    fn golden_agy_log_stream() {
        let eng = AntigravityEngine::new(Arc::new(Config::default()));
        let raw = include_str!("../../tests/fixtures/logs/agy.ndjson");
        let lines: Vec<&str> = raw.lines().collect();
        let entries = eng.parse_stream(&lines, "job-agy");
        let kinds: Vec<_> = entries.iter().map(|e| (e.plane, e.kind)).collect();
        assert_eq!(
            kinds,
            [
                (LogPlane::Data, LogKind::Status),
                (LogPlane::Data, LogKind::Assistant),
                (LogPlane::Data, LogKind::Assistant),
                (LogPlane::Data, LogKind::Status),
                (LogPlane::Data, LogKind::ToolCall),
                (LogPlane::Data, LogKind::ToolResult),
                (LogPlane::Data, LogKind::Final),
                (LogPlane::Control, LogKind::Quota),
                (LogPlane::Control, LogKind::Banner),
                (LogPlane::Control, LogKind::Raw),
            ]
        );
        assert_eq!(entries[1].text, "Inspecting the ");
        assert_eq!(entries[1].step, entries[2].step);
        assert_eq!(entries[5].tool.as_deref(), Some("run_command"));
        assert_eq!(entries[5].text, "README.md");
        assert_eq!(entries[5].input.as_ref().unwrap()["CommandLine"], "ls -la");
        assert_eq!(entries[5].step, entries[4].step);
        assert_eq!(entries[6].text, "Done");
    }

    /// Unique word that marks every content field in the streams below.
    const MARKER: &str = "ZEBRA_MARKER_7f3a";

    /// No control-plane entry may carry the marker: the whole serialized
    /// entry (text, tool, status, input, step) is checked.
    fn assert_control_free_of_content(entries: &[LogEntry]) {
        for entry in entries {
            if entry.plane != LogPlane::Control {
                continue;
            }
            let serialized = serde_json::to_string(entry).unwrap();
            assert!(
                !serialized.contains(MARKER),
                "control entry contains message content: {serialized}"
            );
        }
    }

    #[test]
    fn opencode_control_plane_never_carries_content() {
        let eng = OpenCodeEngine::new(Arc::new(Config::default()));
        let raw = [
            format!(r#"{{"type":"text","part":{{"text":"{MARKER}"}}}}"#),
            format!(r#"{{"type":"reasoning","part":{{"text":"{MARKER}"}}}}"#),
            format!(
                r#"{{"type":"tool_use","part":{{"tool":"bash","callID":"c1","state":{{"status":"running","input":{{"command":"{MARKER}"}}}}}}}}"#
            ),
            format!(
                r#"{{"type":"tool_use","part":{{"callID":"c1","state":{{"status":"completed","output":"{MARKER}"}}}}}}"#
            ),
            format!(r#"{{"type":"step_finish","part":{{"reason":"{MARKER}"}}}}"#),
            format!(
                r#"{{"type":"error","error":{{"data":{{"message":"{MARKER}","statusCode":429}}}}}}"#
            ),
            format!(r#"{{"type":"weird_event","detail":"{MARKER}"}}"#),
            MARKER.to_string(),
        ];
        let lines: Vec<&str> = raw.iter().map(String::as_str).collect();
        let entries = eng.parse_stream(&lines, "job-oc");
        assert_control_free_of_content(&entries);
        // The data plane still carries the content.
        assert!(entries
            .iter()
            .any(|e| e.plane == LogPlane::Data && e.text.contains(MARKER)));
    }

    #[test]
    fn claude_control_plane_never_carries_content() {
        let eng = ClaudeCodeEngine::new(PathBuf::from("claude"), None);
        let raw = [
            format!(
                r#"{{"type":"user","message":{{"content":[{{"type":"text","text":"{MARKER}"}}]}}}}"#
            ),
            format!(
                r#"{{"type":"assistant","message":{{"content":[{{"type":"text","text":"{MARKER}"}},{{"type":"thinking","thinking":"{MARKER}"}},{{"type":"tool_use","id":"t1","name":"tool","input":{{"prompt":"{MARKER}"}}}},{{"type":"tool_result","tool_use_id":"t1","content":"{MARKER}"}}]}}}}"#
            ),
            format!(
                r#"{{"type":"system","subtype":"api_retry","status":"error","note":"{MARKER}"}}"#
            ),
            format!(
                r#"{{"type":"system","subtype":"rate_limit_event","rate_limit_info":{{"status":"rejected","detail":"{MARKER}"}}}}"#
            ),
            format!(r#"{{"type":"rate_limit_event","status":"rejected","note":"{MARKER}"}}"#),
            format!(
                r#"{{"type":"result","is_error":true,"subtype":"error_during_execution","result":"{MARKER}","usage":{{"input_tokens":1,"output_tokens":2}}}}"#
            ),
            format!(r#"{{"type":"weird_event","detail":"{MARKER}"}}"#),
            MARKER.to_string(),
        ];
        let lines: Vec<&str> = raw.iter().map(String::as_str).collect();
        let entries = eng.parse_stream(&lines, "job-cl");
        assert_control_free_of_content(&entries);
        // The data plane still carries the content.
        assert!(entries
            .iter()
            .any(|e| e.plane == LogPlane::Data && e.text.contains(MARKER)));
    }

    #[test]
    fn antigravity_control_plane_never_carries_content() {
        let eng = AntigravityEngine::new(Arc::new(Config::default()));
        let raw = [
            format!(
                r#"{{"event":"step_update","step_update":{{"step_type":"agent_response","text_delta":"{MARKER}"}}}}"#
            ),
            format!(
                r#"{{"event":"step_update","step_update":{{"step_type":"tool","tool_name":"run_command","state":"ACTIVE","tool_info":{{"parameters":{{"CommandLine":"{MARKER}"}}}}}}}}"#
            ),
            format!(
                r#"{{"event":"step_update","step_update":{{"step_type":"tool","state":"COMPLETE","tool_info":{{"output":"{MARKER}"}}}}}}"#
            ),
            format!(r#"{{"event":"result","result":{{"status":"FAILED","error":"{MARKER}"}}}}"#),
            format!(
                r#"{{"event":"result","result":{{"status":"SUCCESS","response":"{MARKER}"}}}}"#
            ),
            format!(r#"{{"status":"FAILED","output":"{MARKER}"}}"#),
            format!(r#"{{"event":"weird","data":"{MARKER}"}}"#),
            MARKER.to_string(),
        ];
        let lines: Vec<&str> = raw.iter().map(String::as_str).collect();
        let entries = eng.parse_stream(&lines, "job-agy");
        assert_control_free_of_content(&entries);
        // The data plane still carries the content.
        assert!(entries
            .iter()
            .any(|e| e.plane == LogPlane::Data && e.text.contains(MARKER)));
    }

    #[test]
    fn quota_markers_do_not_match_incidental_429_substrings() {
        // Numbers that merely contain "429" must not be classified as quota:
        // the log view uses the same shared marker list as the job status,
        // which has no bare "429" substring.
        assert!(!has_quota_marker("copied 14290 files to the target"));
        assert!(!has_quota_marker("relay listening on port 4293"));
        assert!(!has_quota_marker("spawned pid 4291 for the job"));
        assert!(!has_quota_marker("request id 0a429b12 accepted"));
        // Real markers are still detected.
        assert!(has_quota_marker("provider returned 429 Too Many Requests"));
        assert!(has_quota_marker("insufficient_quota: contact support"));
        assert!(has_quota_marker("quota exceeded"));
    }
}
