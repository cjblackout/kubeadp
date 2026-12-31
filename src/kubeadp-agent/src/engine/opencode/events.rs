//! opencode JSON-event stream parser.
//!
//! `opencode run --format json` emits one NDJSON event per line. This module
//! parses those lines into the engine-neutral [`crate::engine::run::EngineEvent`]
//! surface (verified live against opencode 1.19.4 in-cluster).
//!
//! A `synthetic` message (an A2A delivery stored as its own `type:"synthetic"`
//! message, never a user message) is surfaced as its own
//! [`EngineEvent::Synthetic`] kind carrying its `description`.
//!
//! Only the pure parts (line parse) are implemented here and unit tested; the
//! engine reads the job's log file and maps each line through this parser.

use crate::engine::derive::{self, parse_json_object_line, parse_todo_array, ParsedEvent};
use crate::engine::logs::{extract_ts, has_quota_marker, value_text};
use crate::engine::run::{EngineEvent, JobUsage};

/// Parses one opencode NDJSON (or plain control) line into canonical
/// [`ParsedEvent`]s. When `job_id` is `Some`, non-JSON and unrecognized JSON
/// lines produce control-plane events for the job log stream.
pub fn parse_opencode_events(line: &str, job_id: Option<&str>) -> Vec<ParsedEvent> {
    let trimmed = line.trim();
    let value = match parse_json_object_line(line, job_id) {
        Ok(v) => v,
        Err(fallback) => return fallback,
    };
    let obj = value
        .as_object()
        .expect("parse_json_object_line returns object");
    let ts = extract_ts(&value);
    let ev_type = obj.get("type").and_then(|t| t.as_str()).unwrap_or("");
    let mut events = Vec::new();
    match ev_type {
        "step_start" | "step_finish" => {
            let part = obj.get("part");
            let reason = part
                .and_then(|p| p.get("reason"))
                .and_then(|r| r.as_str())
                .unwrap_or(ev_type)
                .to_string();
            let is_start = ev_type == "step_start";
            let is_stop = !is_start && reason == "stop";
            events.push(ParsedEvent::Step {
                ts,
                status: Some(ev_type.to_string()),
                reason,
                step: None,
                is_start,
                is_stop,
            });
            if !is_start {
                if let Some(part) = part {
                    let tokens = part.get("tokens");
                    let input_tokens = tokens
                        .and_then(|t| t.get("input"))
                        .and_then(|v| v.as_u64())
                        .unwrap_or(0);
                    let output_tokens = tokens
                        .and_then(|t| t.get("output"))
                        .and_then(|v| v.as_u64())
                        .unwrap_or(0);
                    let reasoning_tokens = tokens
                        .and_then(|t| t.get("reasoning"))
                        .and_then(|v| v.as_u64());
                    let cache_tokens = tokens.and_then(|t| t.get("cache")).map(|cache| {
                        let read = cache.get("read").and_then(|v| v.as_u64()).unwrap_or(0);
                        let write = cache.get("write").and_then(|v| v.as_u64()).unwrap_or(0);
                        read.saturating_add(write)
                    });
                    let cost = part.get("cost").and_then(|v| v.as_f64());
                    events.push(ParsedEvent::Usage {
                        usage: JobUsage {
                            input_tokens,
                            output_tokens,
                            reasoning_tokens,
                            cache_tokens,
                            cost,
                        },
                    });
                }
            }
        }
        "text" => {
            let text = obj
                .get("part")
                .and_then(|p| p.get("text"))
                .or_else(|| obj.get("text"))
                .and_then(|t| t.as_str())
                .unwrap_or("")
                .to_string();
            events.push(ParsedEvent::AssistantText {
                ts,
                text,
                step: None,
            });
        }
        "reasoning" => {
            let text = obj
                .get("part")
                .and_then(|p| p.get("text"))
                .or_else(|| obj.get("text"))
                .and_then(|t| t.as_str())
                .unwrap_or("")
                .to_string();
            events.push(ParsedEvent::Reasoning {
                ts,
                text,
                step: None,
            });
        }
        "tool_use" => {
            let part = obj.get("part").unwrap_or(&value);
            let tool = part
                .get("tool")
                .or_else(|| part.get("name"))
                .and_then(|v| v.as_str())
                .map(ToString::to_string);
            let state = part.get("state").unwrap_or(part);
            let status = state
                .get("status")
                .and_then(|v| v.as_str())
                .map(ToString::to_string);
            let input = state.get("input").cloned();
            let step = part
                .get("callID")
                .or_else(|| part.get("id"))
                .and_then(|v| v.as_str())
                .map(ToString::to_string);
            let is_result = status.as_deref() == Some("completed")
                || status.as_deref() == Some("error")
                || state.get("output").is_some();
            if is_result {
                let output = state
                    .get("output")
                    .or_else(|| state.get("error"))
                    .map(value_text)
                    .unwrap_or_default();
                events.push(ParsedEvent::ToolResult {
                    ts,
                    name: tool.clone(),
                    output,
                    input: input.clone(),
                    is_error: status.as_deref() == Some("error"),
                    status,
                    step,
                    emit_event: true,
                });
            } else {
                let text = input
                    .as_ref()
                    .map(|v| v.to_string())
                    .unwrap_or_else(|| trimmed.to_string());
                events.push(ParsedEvent::ToolCall {
                    ts,
                    name: tool.clone(),
                    text,
                    input: input.clone(),
                    status,
                    step,
                    emit_event: true,
                });
            }
            if tool.as_deref() == Some("todowrite") {
                if let Some(arr) = input
                    .as_ref()
                    .and_then(|i| i.get("todos"))
                    .and_then(|t| t.as_array())
                {
                    events.push(ParsedEvent::Todo {
                        items: parse_todo_array(arr),
                    });
                }
            }
        }
        "synthetic" => {
            let description = synthetic_description(&value);
            events.push(ParsedEvent::Synthetic { description });
        }
        "error" => {
            // Quota detection may inspect the raw message, but the
            // control-plane entry carries a fixed label plus a safe
            // numeric code, never message content.
            let raw_msg = obj
                .get("error")
                .and_then(|e| {
                    e.get("data")
                        .and_then(|d| d.get("message"))
                        .or_else(|| e.get("message"))
                })
                .map(value_text)
                .unwrap_or_default();
            let quota = has_quota_marker(&raw_msg) || has_quota_marker(trimmed);
            let code = obj
                .get("error")
                .and_then(|e| e.get("data"))
                .and_then(|d| d.get("statusCode").or_else(|| d.get("code")))
                .and_then(|c| {
                    c.as_u64()
                        .or_else(|| c.as_f64().map(|f| f as u64))
                        .or_else(|| c.as_str().and_then(|s| s.parse::<u64>().ok()))
                });
            let label = if quota {
                "Quota error"
            } else {
                "Provider error"
            };
            let log_text = match code {
                Some(c) => format!("{label} (code {c})"),
                None => label.to_string(),
            };
            events.push(ParsedEvent::Error {
                ts,
                message: raw_msg,
                response: None,
                log_text,
                status: None,
                quota,
                default_event_msg: Some("opencode error"),
                emit_event: true,
            });
        }
        _ => {
            if job_id.is_some() {
                events.push(ParsedEvent::Unrecognized {
                    ts,
                    event: Some(ev_type.to_string()),
                });
            }
        }
    }
    events
}

/// Parses one opencode JSON-event line into zero or more [`EngineEvent`]s.
pub fn parse_opencode_line(line: &str) -> Vec<EngineEvent> {
    derive::to_engine_events(&parse_opencode_events(line, None))
}

/// Extracts the description of a `synthetic` event line, tolerating the
/// description living at the top level, in a `part` object, or in a `payload`
/// wrapper. Empty when none is present (still surfaced as its own kind).
fn synthetic_description(value: &serde_json::Value) -> String {
    // A top-level `description` string.
    if let Some(s) = value.get("description").and_then(|d| d.as_str()) {
        if !s.is_empty() {
            return s.to_string();
        }
    }
    // Or nested under a `part` / `payload` wrapper.
    for key in ["part", "payload"] {
        if let Some(s) = value
            .get(key)
            .and_then(|v| v.get("description"))
            .and_then(|d| d.as_str())
        {
            if !s.is_empty() {
                return s.to_string();
            }
        }
    }
    String::new()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::run::{Role, RunStatus};

    // Real opencode 1.19.4 `run --format json` event lines (captured live
    // in-cluster): every field the parser reads is present.
    const STEP_START: &str = r#"{"type":"step_start","timestamp":1795701212743,"sessionID":"ses_abc","part":{"id":"prt_1","messageID":"msg_1","sessionID":"ses_abc","snapshot":"ced","type":"step-start"}}"#;
    const TEXT: &str = r#"{"type":"text","timestamp":1795701215581,"sessionID":"ses_abc","part":{"id":"prt_2","messageID":"msg_2","sessionID":"ses_abc","type":"text","text":"Done.","time":{"start":1795701215496,"end":1795701215577}}}"#;
    const TOOL_USE: &str = r#"{"type":"tool_use","timestamp":1795701214372,"sessionID":"ses_abc","part":{"type":"tool","tool":"bash","callID":"chatcmpl-tool-1","state":{"status":"completed","input":{"command":"echo hi"},"output":"(no output)"},"id":"prt_3","sessionID":"ses_abc","messageID":"msg_2"}}"#;
    const STEP_FINISH_STOP: &str = r#"{"type":"step_finish","timestamp":1795701215750,"sessionID":"ses_abc","part":{"id":"prt_4","reason":"stop","snapshot":"ced","messageID":"msg_2","sessionID":"ses_abc","type":"step-finish","tokens":{"total":16259,"input":127,"output":4,"reasoning":0,"cache":{"write":0,"read":16128}},"cost":0}}"#;
    const STEP_FINISH_TOOL_CALLS: &str = r#"{"type":"step_finish","timestamp":1795701214648,"sessionID":"ses_abc","part":{"id":"prt_5","reason":"tool-calls","snapshot":"ced","messageID":"msg_2","sessionID":"ses_abc","type":"step-finish","tokens":{"total":17697,"input":1506,"output":63,"reasoning":0,"cache":{"write":0,"read":16128}},"cost":0}}"#;
    const ERROR: &str = r#"{"type":"error","timestamp":1795699024851,"sessionID":"ses_err","error":{"name":"UnknownError","data":{"message":"Unexpected server error. Check server logs for details.","ref":"err_1"}}}"#;
    // A synthetic line with a top-level description, and one with the
    // description nested in a `payload` wrapper (the stored shape carries it
    // flat; the API response wraps it in `payload`).
    const SYNTHETIC: &str = r#"{"type":"synthetic","timestamp":1797972229951,"sessionID":"ses_abc","id":"msg_aaa1","description":"A2A from peer-a (hop 1)","text":"IDLE-SYN-TEXT"}"#;
    const SYNTHETIC_PAYLOAD: &str = r#"{"type":"synthetic","timestamp":1,"sessionID":"ses_abc","payload":{"text":"X","description":"A2A from peer-b (hop 2)"}}"#;

    #[test]
    fn parses_full_lifecycle_into_typed_events() {
        let mut events = Vec::new();
        for line in [STEP_START, TEXT, TOOL_USE, STEP_FINISH_STOP] {
            events.extend(parse_opencode_line(line));
        }
        assert_eq!(events.len(), 4);
        assert!(matches!(events[0], EngineEvent::Status(RunStatus::Running)));
        assert!(matches!(
            &events[1],
            EngineEvent::MessageDelta {
                role: Role::Assistant,
                text,
            } if text == "Done."
        ));
        match &events[2] {
            EngineEvent::ToolCall { name, input } => {
                assert_eq!(name, "bash");
                assert_eq!(input["command"], "echo hi");
            }
            other => panic!("expected ToolCall, got {other:?}"),
        }
        assert!(matches!(events[3], EngineEvent::Done { .. }));
    }

    #[test]
    fn tool_call_step_does_not_finish_the_run() {
        // A `step_finish` with reason "tool-calls" is a mid-turn pause: the
        // harness continues with the tool result, so no Done is emitted.
        let events = parse_opencode_line(STEP_FINISH_TOOL_CALLS);
        assert!(
            events.is_empty(),
            "tool-calls finish must not end the run: {events:?}"
        );
    }

    #[test]
    fn error_emits_error_then_failed_done() {
        let events = parse_opencode_line(ERROR);
        assert_eq!(events.len(), 2);
        match &events[0] {
            EngineEvent::Error { message } => {
                assert!(message.contains("Unexpected server error"));
            }
            other => panic!("expected Error, got {other:?}"),
        }
        assert!(matches!(
            events[1],
            EngineEvent::Done {
                status: RunStatus::Failed
            }
        ));
    }

    #[test]
    fn synthetic_line_is_its_own_kind_with_description_not_a_user_message() {
        // A top-level description is carried through.
        let events = parse_opencode_line(SYNTHETIC);
        assert_eq!(events.len(), 1);
        match &events[0] {
            EngineEvent::Synthetic { description } => {
                assert_eq!(description, "A2A from peer-a (hop 1)");
            }
            other => panic!("expected Synthetic, got {other:?}"),
        }
        // It must never be surfaced as a user message.
        assert!(
            !events.iter().any(|e| matches!(
                e,
                EngineEvent::MessageDelta {
                    role: Role::User,
                    ..
                }
            )),
            "a synthetic line must not become a user message: {events:?}"
        );

        // A payload-wrapped description is carried through too.
        let events = parse_opencode_line(SYNTHETIC_PAYLOAD);
        assert_eq!(events.len(), 1);
        assert!(matches!(
            &events[0],
            EngineEvent::Synthetic { description } if description == "A2A from peer-b (hop 2)"
        ));

        // A synthetic line with no description is still its own kind.
        let events = parse_opencode_line(
            r#"{"type":"synthetic","timestamp":1,"sessionID":"s","id":"msg_x"}"#,
        );
        assert_eq!(events.len(), 1);
        assert!(matches!(
            &events[0],
            EngineEvent::Synthetic { description } if description.is_empty()
        ));
    }

    #[test]
    fn non_json_and_empty_lines_are_skipped() {
        assert!(parse_opencode_line("not json at all").is_empty());
        assert!(parse_opencode_line("   ").is_empty());
        assert!(parse_opencode_line("").is_empty());
        // A random-but-valid JSON object with no `type` is skipped.
        assert!(parse_opencode_line(r#"{"foo":42}"#).is_empty());
    }

    #[test]
    fn empty_text_part_is_not_surfaced() {
        let line =
            r#"{"type":"text","timestamp":1,"sessionID":"s","part":{"type":"text","text":""}}"#;
        assert!(parse_opencode_line(line).is_empty());
    }
}
