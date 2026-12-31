// Copyright Contributors to the kubeadp project

//! Canonical parsed engine events and single-source derivations.
//!
//! Each engine adapter translates its raw output lines into [`ParsedEvent`]
//! values. Everything derived from a run's output — structured [`LogEntry`]
//! items, [`EngineEvent`] streams, token [`JobUsage`], [`TodoItem`] lists,
//! final response, and final error — is computed once here instead of being
//! re-implemented per engine.

use crate::engine::logs::{parse_plain_control_line, LogEntry, LogKind, LogLevel, LogPlane};
use crate::engine::run::{EngineEvent, JobUsage, Role, RunStatus, TodoItem};
use serde_json::Value;

/// Canonical event parsed from one raw engine output line.
#[derive(Debug, Clone, PartialEq)]
pub enum ParsedEvent {
    Step {
        ts: Option<String>,
        status: Option<String>,
        reason: String,
        step: Option<String>,
        is_start: bool,
        is_stop: bool,
    },
    Prompt {
        ts: Option<String>,
        text: String,
    },
    AssistantText {
        ts: Option<String>,
        text: String,
        step: Option<String>,
    },
    Reasoning {
        ts: Option<String>,
        text: String,
        step: Option<String>,
    },
    ToolCall {
        ts: Option<String>,
        name: Option<String>,
        text: String,
        input: Option<Value>,
        status: Option<String>,
        step: Option<String>,
        emit_event: bool,
    },
    ToolResult {
        ts: Option<String>,
        name: Option<String>,
        output: String,
        input: Option<Value>,
        status: Option<String>,
        is_error: bool,
        step: Option<String>,
        emit_event: bool,
    },
    Synthetic {
        description: String,
    },
    Todo {
        items: Vec<TodoItem>,
    },
    Usage {
        usage: JobUsage,
    },
    Error {
        ts: Option<String>,
        /// Raw error message (empty when the engine omitted it).
        message: String,
        /// Optional assistant response text emitted alongside a failing result.
        response: Option<String>,
        /// Safe control-plane label for `LogEntry` (never leaks raw content when redacted).
        log_text: String,
        status: Option<String>,
        quota: bool,
        /// Default message for `EngineEvent::Error` when `message` is empty.
        default_event_msg: Option<&'static str>,
        emit_event: bool,
    },
    Completed {
        ts: Option<String>,
        /// Explicit response field, if present (used for `EngineEvent::MessageDelta`).
        response: Option<String>,
        /// Text for `LogEntry::Final` (may fall back to raw line).
        log_text: String,
        status: Option<String>,
        /// Whether `EngineEvent::Done` should report `Done` (true) or `Failed` (false).
        done_ok: bool,
        emit_event: bool,
    },
    Notice {
        ts: Option<String>,
        plane: LogPlane,
        kind: LogKind,
        level: LogLevel,
        text: String,
        status: Option<String>,
    },
    Unrecognized {
        ts: Option<String>,
        event: Option<String>,
    },
    PlainLine {
        line: String,
    },
    CompactBoundary {
        tokens_before: Option<u64>,
        tokens_after: Option<u64>,
    },
    CompactStatus {
        result: Option<String>,
        error: Option<String>,
    },
}

/// Shared JSON-object line pre-parser for all engine parsers.
///
/// Returns `Ok(Value)` when `line` is a JSON object, or `Err(events)` with a
/// [`ParsedEvent::PlainLine`] when `job_id` is `Some` (and empty `Vec` when
/// `job_id` is `None`).
pub fn parse_json_object_line(line: &str, job_id: Option<&str>) -> Result<Value, Vec<ParsedEvent>> {
    let trimmed = line.trim();
    if let Ok(val) = serde_json::from_str::<Value>(trimmed) {
        if val.is_object() {
            return Ok(val);
        }
    }
    Err(job_id
        .map(|_| {
            vec![ParsedEvent::PlainLine {
                line: line.to_string(),
            }]
        })
        .unwrap_or_default())
}

/// Parses an entire multi-line log using a per-line parser.
pub fn parse_log<F>(log: &str, mut parse_line: F) -> Vec<ParsedEvent>
where
    F: FnMut(&str) -> Vec<ParsedEvent>,
{
    log.lines().flat_map(&mut parse_line).collect()
}

/// Converts a single [`ParsedEvent`] into a structured [`LogEntry`], if it
/// should appear in the job log stream.
pub fn event_to_log_entry(ev: &ParsedEvent, job_id: &str) -> Option<LogEntry> {
    match ev {
        ParsedEvent::Step {
            ts,
            status,
            reason,
            step,
            ..
        } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::Status,
                LogLevel::Debug,
                reason,
                job_id,
            )
            .with_ts(ts.clone())
            .with_status(status.clone())
            .with_step(step.clone()),
        ),
        ParsedEvent::Prompt { ts, text } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::Prompt,
                LogLevel::Info,
                text,
                job_id,
            )
            .with_ts(ts.clone()),
        ),
        ParsedEvent::AssistantText { ts, text, step } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::Assistant,
                LogLevel::Info,
                text,
                job_id,
            )
            .with_ts(ts.clone())
            .with_step(step.clone()),
        ),
        ParsedEvent::Reasoning { ts, text, step } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::Reasoning,
                LogLevel::Debug,
                text,
                job_id,
            )
            .with_ts(ts.clone())
            .with_step(step.clone()),
        ),
        ParsedEvent::ToolCall {
            ts,
            name,
            text,
            input,
            status,
            step,
            ..
        } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::ToolCall,
                LogLevel::Info,
                text,
                job_id,
            )
            .with_ts(ts.clone())
            .with_tool(name.clone())
            .with_input(input.clone())
            .with_status(status.clone())
            .with_step(step.clone()),
        ),
        ParsedEvent::ToolResult {
            ts,
            name,
            output,
            input,
            status,
            is_error,
            step,
            ..
        } => Some(
            LogEntry::new(
                LogPlane::Data,
                LogKind::ToolResult,
                if *is_error {
                    LogLevel::Error
                } else {
                    LogLevel::Info
                },
                output,
                job_id,
            )
            .with_ts(ts.clone())
            .with_tool(name.clone())
            .with_input(input.clone())
            .with_status(status.clone())
            .with_step(step.clone()),
        ),
        ParsedEvent::Error {
            ts,
            log_text,
            status,
            quota,
            ..
        } => Some(
            LogEntry::new(
                LogPlane::Control,
                if *quota {
                    LogKind::Quota
                } else {
                    LogKind::ProviderError
                },
                LogLevel::Error,
                log_text,
                job_id,
            )
            .with_ts(ts.clone())
            .with_status(status.clone()),
        ),
        ParsedEvent::Completed {
            ts,
            log_text,
            status,
            ..
        } => {
            if log_text.is_empty() && status.is_none() {
                return None;
            }
            Some(
                LogEntry::new(
                    LogPlane::Data,
                    LogKind::Final,
                    LogLevel::Info,
                    log_text,
                    job_id,
                )
                .with_ts(ts.clone())
                .with_status(status.clone()),
            )
        }
        ParsedEvent::Notice {
            ts,
            plane,
            kind,
            level,
            text,
            status,
        } => Some(
            LogEntry::new(*plane, *kind, *level, text, job_id)
                .with_ts(ts.clone())
                .with_status(status.clone()),
        ),
        ParsedEvent::Unrecognized { ts, event } => {
            Some(LogEntry::unrecognized_event(event.as_deref(), job_id).with_ts(ts.clone()))
        }
        ParsedEvent::PlainLine { line } => Some(parse_plain_control_line(line, job_id)),
        ParsedEvent::Synthetic { .. }
        | ParsedEvent::Todo { .. }
        | ParsedEvent::Usage { .. }
        | ParsedEvent::CompactBoundary { .. }
        | ParsedEvent::CompactStatus { .. } => None,
    }
}

/// Converts a slice of [`ParsedEvent`]s into [`LogEntry`] items.
pub fn log_entries(events: &[ParsedEvent], job_id: &str) -> Vec<LogEntry> {
    events
        .iter()
        .filter_map(|ev| event_to_log_entry(ev, job_id))
        .collect()
}

/// Converts a slice of [`ParsedEvent`]s into engine-neutral [`EngineEvent`]s.
pub fn to_engine_events(events: &[ParsedEvent]) -> Vec<EngineEvent> {
    let mut out = Vec::new();
    for ev in events {
        match ev {
            ParsedEvent::Step {
                is_start, is_stop, ..
            } => {
                if *is_start {
                    out.push(EngineEvent::Status(RunStatus::Running));
                }
                if *is_stop {
                    out.push(EngineEvent::Done {
                        status: RunStatus::Done,
                    });
                }
            }
            ParsedEvent::AssistantText { text, .. } if !text.is_empty() => {
                out.push(EngineEvent::MessageDelta {
                    role: Role::Assistant,
                    text: text.clone(),
                });
            }
            ParsedEvent::ToolCall {
                name,
                input,
                emit_event: true,
                ..
            }
            | ParsedEvent::ToolResult {
                name,
                input,
                emit_event: true,
                ..
            } => {
                out.push(EngineEvent::ToolCall {
                    name: name.clone().unwrap_or_else(|| "tool".to_string()),
                    input: input.clone().unwrap_or(Value::Null),
                });
            }
            ParsedEvent::Synthetic { description } => {
                out.push(EngineEvent::Synthetic {
                    description: description.clone(),
                });
            }
            ParsedEvent::Todo { items } => {
                for item in items {
                    out.push(EngineEvent::Todo(item.clone()));
                }
            }
            ParsedEvent::Completed {
                response,
                done_ok,
                emit_event: true,
                ..
            } => {
                if let Some(text) = response.as_deref().filter(|s| !s.is_empty()) {
                    out.push(EngineEvent::MessageDelta {
                        role: Role::Assistant,
                        text: text.to_string(),
                    });
                }
                out.push(EngineEvent::Done {
                    status: if *done_ok {
                        RunStatus::Done
                    } else {
                        RunStatus::Failed
                    },
                });
            }
            ParsedEvent::Error {
                message,
                response,
                default_event_msg,
                emit_event: true,
                ..
            } => {
                if let Some(text) = response.as_deref().filter(|s| !s.is_empty()) {
                    out.push(EngineEvent::MessageDelta {
                        role: Role::Assistant,
                        text: text.to_string(),
                    });
                }
                let err_msg = if !message.is_empty() {
                    Some(message.clone())
                } else {
                    default_event_msg.map(ToString::to_string)
                };
                if let Some(msg) = err_msg {
                    out.push(EngineEvent::Error { message: msg });
                }
                out.push(EngineEvent::Done {
                    status: RunStatus::Failed,
                });
            }
            ParsedEvent::CompactBoundary {
                tokens_before,
                tokens_after,
            } => {
                out.push(EngineEvent::Compaction {
                    tokens_before: *tokens_before,
                    tokens_after: *tokens_after,
                });
            }
            _ => {}
        }
    }
    out
}

/// Accumulates all [`ParsedEvent::Usage`] items into a single [`JobUsage`].
/// Returns `None` if no usage event was observed.
pub fn usage(events: &[ParsedEvent]) -> Option<JobUsage> {
    let mut acc = JobUsage::default();
    let mut saw_any = false;
    for ev in events {
        if let ParsedEvent::Usage { usage } = ev {
            acc.add(usage);
            saw_any = true;
        }
    }
    saw_any.then_some(acc)
}

/// Returns the LAST [`ParsedEvent::Usage`] item (for engines that report
/// cumulative run-total usage on each result line rather than increments).
pub fn last_usage(events: &[ParsedEvent]) -> Option<JobUsage> {
    events.iter().rev().find_map(|ev| match ev {
        ParsedEvent::Usage { usage } => Some(usage.clone()),
        _ => None,
    })
}

/// Returns the latest [`TodoItem`] snapshot from a sequence of events.
pub fn todos(events: &[ParsedEvent]) -> Vec<TodoItem> {
    let mut last = Vec::new();
    for ev in events {
        if let ParsedEvent::Todo { items } = ev {
            last = items.clone();
        }
    }
    last
}

/// Returns the final non-empty response text from the events.
pub fn final_response(events: &[ParsedEvent], join_sep: &str) -> Option<String> {
    events
        .iter()
        .rev()
        .find_map(|ev| match ev {
            ParsedEvent::Completed {
                response: Some(r), ..
            } if !r.trim().is_empty() => Some(r.clone()),
            _ => None,
        })
        .or_else(|| {
            let parts: Vec<&str> = events
                .iter()
                .filter_map(|ev| match ev {
                    ParsedEvent::AssistantText { text, .. } if !text.trim().is_empty() => {
                        Some(text.as_str())
                    }
                    _ => None,
                })
                .collect();
            if parts.is_empty() {
                None
            } else {
                Some(parts.join(join_sep))
            }
        })
}

/// Returns the error message of the LAST error event, or `None` when the last
/// error event has no text (never falling back to an earlier error).
pub fn final_error(events: &[ParsedEvent]) -> Option<String> {
    let last_err = events
        .iter()
        .rev()
        .find(|ev| matches!(ev, ParsedEvent::Error { .. }))?;
    match last_err {
        ParsedEvent::Error { message, .. } if !message.trim().is_empty() => Some(message.clone()),
        _ => None,
    }
}

/// Returns `true` if the last `Step` finish event completed cleanly (`is_stop`).
pub fn last_step_stopped(events: &[ParsedEvent]) -> bool {
    events
        .iter()
        .rev()
        .find_map(|ev| match ev {
            ParsedEvent::Step {
                is_start: false,
                is_stop,
                ..
            } => Some(*is_stop),
            _ => None,
        })
        .unwrap_or(false)
}

/// Returns `true` if any event is an error.
pub fn has_error(events: &[ParsedEvent]) -> bool {
    events
        .iter()
        .any(|ev| matches!(ev, ParsedEvent::Error { .. }))
}

/// Extracts `TodoItem`s from a JSON array of `{content, status?}` objects.
pub fn parse_todo_array(arr: &[Value]) -> Vec<TodoItem> {
    arr.iter()
        .filter_map(|item| {
            let content = item.get("content")?.as_str()?.to_string();
            let status = item
                .get("status")
                .and_then(|s| s.as_str())
                .map(|s| s.to_string());
            Some(TodoItem { content, status })
        })
        .collect()
}

/// Shared quota refresh helper: configured budgets are enforced locally from
/// the usage ledger first; otherwise the engine's native provider probe runs.
pub fn refresh_quota_with_fallback<F>(
    engine_id: &str,
    config: &crate::core::config::Config,
    conn: &rusqlite::Connection,
    account_key: &str,
    native: F,
) -> Result<Vec<crate::core::quota::model::QuotaSnapshot>, crate::engine::errors::EngineError>
where
    F: FnOnce(
        chrono::DateTime<chrono::Utc>,
    ) -> anyhow::Result<Vec<crate::core::quota::model::QuotaSnapshot>>,
{
    let now = chrono::Utc::now();
    if let Some(snap) = crate::core::quota::providers::ledger::ledger_snapshot_if_budgeted(
        conn,
        engine_id,
        account_key,
        &config.quota.budgets,
        now,
    ) {
        return Ok(vec![snap]);
    }
    native(now).map_err(|e| crate::engine::errors::EngineError::Internal(format!("{e:#}")))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn derive_usage_accumulates_all_fields() {
        let events = vec![
            ParsedEvent::Usage {
                usage: JobUsage {
                    input_tokens: 100,
                    output_tokens: 50,
                    reasoning_tokens: Some(10),
                    cache_tokens: Some(20),
                    cost: Some(0.01),
                },
            },
            ParsedEvent::Usage {
                usage: JobUsage {
                    input_tokens: 200,
                    output_tokens: 75,
                    reasoning_tokens: Some(5),
                    cache_tokens: None,
                    cost: Some(0.02),
                },
            },
        ];
        let total = usage(&events).expect("usage");
        assert_eq!(total.input_tokens, 300);
        assert_eq!(total.output_tokens, 125);
        assert_eq!(total.reasoning_tokens, Some(15));
        assert_eq!(total.cache_tokens, Some(20));
        assert!((total.cost.unwrap() - 0.03).abs() < 1e-9);
    }

    #[test]
    fn derive_todos_keeps_last_snapshot() {
        let events = vec![
            ParsedEvent::Todo {
                items: vec![TodoItem {
                    content: "first".into(),
                    status: Some("pending".into()),
                }],
            },
            ParsedEvent::Todo {
                items: vec![TodoItem {
                    content: "second".into(),
                    status: Some("done".into()),
                }],
            },
        ];
        let got = todos(&events);
        assert_eq!(got.len(), 1);
        assert_eq!(got[0].content, "second");
    }

    #[test]
    fn recorded_output_table_matches_360ab0d0() {
        use crate::core::config::Config;
        use crate::core::job::JobStatus;
        use crate::engine::{
            antigravity::AntigravityEngine, claude_code::ClaudeCodeEngine,
            opencode::OpenCodeEngine, Engine,
        };
        use std::path::PathBuf;
        use std::sync::Arc;

        let cfg = Arc::new(Config::default());
        let agy = AntigravityEngine::new(Arc::clone(&cfg));
        let claude = ClaudeCodeEngine::new(PathBuf::from("claude"), None);
        let oc = OpenCodeEngine::new(cfg);

        struct Case<'a> {
            name: &'a str,
            engine: &'a dyn Engine,
            log: &'a str,
            exit_code: Option<i32>,
            expected_status: JobStatus,
            expected_response: Option<&'a str>,
            expected_error: Option<&'a str>,
            expected_todos: usize,
            expected_usage_in: Option<u64>,
            expected_log_kinds: &'a [LogKind],
        }

        let cases = [
            Case {
                name: "antigravity_normal_and_non_ascii",
                engine: &agy,
                log: concat!(
                    r#"{"event":"init"}"#,
                    "\n",
                    r#"{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"Grüße 日本語"}}"#,
                    "\n",
                    r#"{"event":"result","result":{"status":"SUCCESS","response":"Fertig ✓","usage":{"input_tokens":12,"output_tokens":7}}}"#
                ),
                exit_code: Some(0),
                expected_status: JobStatus::Done,
                expected_response: Some("Fertig ✓"),
                expected_error: None,
                expected_todos: 0,
                expected_usage_in: Some(12),
                expected_log_kinds: &[LogKind::Status, LogKind::Assistant, LogKind::Final],
            },
            Case {
                name: "antigravity_tool_todo_and_broken_line",
                engine: &agy,
                log: concat!(
                    r#"{"event":"step_update","step_update":{"step_type":"tool","tool_name":"todo_write","state":"ACTIVE","tool_info":{"parameters":{"todos":[{"content":"a","status":"done"}]}}}}"#,
                    "\n",
                    "not json at all\n",
                    r#"{"event":"result","result":{"status":"FAILED","response":"partial"}}"#
                ),
                exit_code: Some(1),
                expected_status: JobStatus::Failed,
                expected_response: Some("partial"),
                expected_error: None,
                expected_todos: 1,
                expected_usage_in: None,
                expected_log_kinds: &[LogKind::ToolCall, LogKind::Raw, LogKind::ProviderError],
            },
            Case {
                name: "claude_tool_rate_limit_compaction_and_quota",
                engine: &claude,
                log: concat!(
                    r#"{"type":"system","subtype":"compact_boundary","compactMetadata":{"preTokens":100}}"#,
                    "\n",
                    r#"{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"TodoWrite","input":{"todos":[{"content":"step 1","status":"in_progress"}]}}]}}"#,
                    "\n",
                    r#"{"type":"rate_limit_event","status":"rejected"}"#,
                    "\n",
                    r#"{"type":"result","is_error":true,"subtype":"error_during_execution","result":"429 Too Many Requests"}"#
                ),
                exit_code: Some(1),
                expected_status: JobStatus::Failed,
                expected_response: Some("429 Too Many Requests"),
                expected_error: None,
                expected_todos: 1,
                expected_usage_in: None,
                expected_log_kinds: &[
                    LogKind::Status,
                    LogKind::ToolCall,
                    LogKind::Quota,
                    LogKind::Quota,
                ],
            },
            Case {
                name: "opencode_retry_second_attempt_and_usage",
                engine: &oc,
                log: concat!(
                    r#"{"type":"error","error":{"data":{"message":"first attempt failed"}}}"#,
                    "\n",
                    "==================== RETRY AT 2026-12-28T00:00:00Z ====================\n",
                    r#"{"type":"step_start"}"#,
                    "\n",
                    r#"{"type":"text","part":{"text":"ok résumé"}}"#,
                    "\n",
                    r#"{"type":"step_finish","part":{"reason":"stop","tokens":{"input":40,"output":10},"cost":0.01}}"#
                ),
                exit_code: Some(0),
                expected_status: JobStatus::Done,
                expected_response: Some("ok résumé"),
                expected_error: None,
                expected_todos: 0,
                expected_usage_in: Some(40),
                expected_log_kinds: &[
                    LogKind::ProviderError,
                    LogKind::Banner,
                    LogKind::Status,
                    LogKind::Assistant,
                    LogKind::Status,
                ],
            },
            Case {
                name: "opencode_last_error_empty_returns_none",
                engine: &oc,
                log: concat!(
                    r#"{"type":"error","error":{"data":{"message":"older error"}}}"#,
                    "\n",
                    r#"{"type":"error","error":{"data":{"message":""}}}"#
                ),
                exit_code: Some(1),
                expected_status: JobStatus::Failed,
                expected_response: None,
                expected_error: None,
                expected_todos: 0,
                expected_usage_in: None,
                expected_log_kinds: &[LogKind::ProviderError, LogKind::ProviderError],
            },
        ];

        for c in &cases {
            let lines: Vec<&str> = c.log.lines().collect();
            let entries = c.engine.parse_stream(&lines, "job-tbl");
            let kinds: Vec<LogKind> = entries.iter().map(|e| e.kind).collect();
            assert_eq!(kinds, c.expected_log_kinds, "case {} log kinds", c.name);
            assert_eq!(
                c.engine.classify_status(c.exit_code, c.log),
                c.expected_status,
                "case {} status",
                c.name
            );
            assert_eq!(
                c.engine.extract_response(c.log).as_deref(),
                c.expected_response,
                "case {} response",
                c.name
            );
            if c.expected_error.is_some() || c.name.contains("opencode") {
                assert_eq!(
                    c.engine.extract_error(c.log).as_deref(),
                    c.expected_error,
                    "case {} error",
                    c.name
                );
            }
            assert_eq!(
                c.engine.extract_todos(c.log).len(),
                c.expected_todos,
                "case {} todos",
                c.name
            );
            assert_eq!(
                c.engine.extract_usage(c.log).map(|u| u.input_tokens),
                c.expected_usage_in,
                "case {} usage",
                c.name
            );
        }

        // Antigravity events_of parity checks: tool step -> Todo only, failed
        // result with response -> MessageDelta + Failed, legacy top-level status -> no event.
        let agy_tool = crate::engine::antigravity::parse_antigravity_events(
            r#"{"event":"step_update","step_update":{"step_type":"tool","tool_name":"todo_write","state":"ACTIVE","tool_info":{"parameters":{"todos":[{"content":"x","status":"pending"}]}}}}"#,
            None,
        );
        let agy_tool_evs = to_engine_events(&agy_tool);
        assert_eq!(agy_tool_evs.len(), 1);
        assert!(matches!(agy_tool_evs[0], EngineEvent::Todo(_)));

        let agy_fail = crate::engine::antigravity::parse_antigravity_events(
            r#"{"event":"result","result":{"status":"FAILED","response":"bye"}}"#,
            None,
        );
        assert_eq!(
            to_engine_events(&agy_fail),
            vec![
                EngineEvent::MessageDelta {
                    role: Role::Assistant,
                    text: "bye".to_string(),
                },
                EngineEvent::Done {
                    status: RunStatus::Failed,
                },
            ]
        );

        let agy_legacy = crate::engine::antigravity::parse_antigravity_events(
            r#"{"status":"SUCCESS","response":"legacy"}"#,
            None,
        );
        assert!(to_engine_events(&agy_legacy).is_empty());
    }
}
