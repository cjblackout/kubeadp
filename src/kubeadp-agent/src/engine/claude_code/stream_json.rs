//! Headless stream-json driver (design E2).
//!
//! Claude Code's headless job mode speaks newline-delimited JSON over stdio:
//! `claude -p --input-format stream-json --output-format stream-json`. This
//! module builds the argv, renders a user message request and parses the
//! NDJSON output stream into the engine-neutral [`crate::engine::run::RunStatus`]
//! / [`crate::engine::EngineEvent`] surface.
//!
//! Only the pure parts (argv, render, parse) are implemented here and unit
//! tested; the engine spans the actual child process in [`crate::engine::claude_code`].

/// The claude transport modes this driver knows.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StreamJsonMode {
    /// Normal (non-interactive) run.
    Normal,
    /// `--permission-mode plan`: plan-only turn.
    Plan,
}

/// Arguments for building a stream-json claude invocation.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct StreamJsonArgs {
    /// The claude binary path.
    pub binary: crate::engine::run::EngineId,
    /// The run's worktree (cwd for the child).
    pub workdir: std::path::PathBuf,
    /// The harness session id (used for `--resume` and transcript lookup).
    pub session_id: Option<crate::engine::run::ContextId>,
    /// The `--resume` target (a harness session to continue). Kept separate
    /// from `session_id` so a resume invocation can build an argv with exactly
    /// one `--resume` flag without repurposing the fresh-run fields.
    pub resume: Option<crate::engine::run::ContextId>,
    /// The job mode, default `Normal`; `Plan` maps to `--permission-mode plan`.
    pub mode: StreamJsonMode,
    /// Whether `--dangerously-skip-permissions` is passed (jobs default on).
    pub dangerous: bool,
}

impl StreamJsonArgs {
    /// Builds the claude argv.
    ///
    /// Layout:
    /// `<binary> [--dangerously-skip-permissions] [-p] --input-format
    /// stream-json --output-format stream-json --verbose
    /// [--permission-mode plan] [--resume <session_id|resume>]`
    ///
    /// The real `claude` CLI has no `--mode` flag (it exits with
    /// `error: unknown option '--mode'`): the job mode maps onto
    /// `--permission-mode`, which `Plan` sets to `plan` and `Normal` omits
    /// entirely (a `--dangerously-skip-permissions` run is auto-approved).
    /// `--verbose` is mandatory for `-p --output-format stream-json`.
    pub fn argv(&self) -> Vec<String> {
        let mut argv = vec![self.binary.clone()];
        if self.dangerous {
            argv.push("--dangerously-skip-permissions".to_string());
        }
        argv.push("-p".to_string());
        argv.push("--input-format".to_string());
        argv.push("stream-json".to_string());
        argv.push("--output-format".to_string());
        argv.push("stream-json".to_string());
        argv.push("--verbose".to_string());
        if self.mode == StreamJsonMode::Plan {
            argv.push("--permission-mode".to_string());
            argv.push("plan".to_string());
        }
        if let Some(ref session_id) = self.session_id {
            argv.push("--resume".to_string());
            argv.push(session_id.clone());
        }
        if let Some(ref resume_id) = self.resume {
            argv.push("--resume".to_string());
            argv.push(resume_id.clone());
        }
        argv
    }
}

/// Renders a single user message as one NDJSON request line for the stream
/// input format (the `user` type with a text content part, matching the
/// transcript line shape).
pub fn render_text_request(text: &str) -> String {
    let request = serde_json::json!({
        "type": "user",
        "message": {
            "role": "user",
            "content": [{ "type": "text", "text": text }]
        }
    });
    serde_json::to_string(&request).expect("static request shape serialises")
}

/// Renders a SYNTHETIC user message as one NDJSON request line: the `user`
/// type with a STRING content and `isSynthetic: true`, which Claude Code
/// stores as "[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT]" instead of a
/// real user message. This is the shape in which A2A messages reach a claude
/// job's stream input (a message from another agent is never a user prompt);
/// real user prompts keep [`render_text_request`]. It works between turns,
/// during a turn, and as the first line of a resumed session.
pub fn render_synthetic_request(text: &str) -> String {
    let request = serde_json::json!({
        "type": "user",
        "message": {
            "role": "user",
            "content": text
        },
        "parent_tool_use_id": null,
        "isSynthetic": true
    });
    serde_json::to_string(&request).expect("static request shape serialises")
}

/// Builds the spawn argv (`[launcher args..., <binary> <argv>]`) that mirrors
/// `core::runner::build_command`'s sandbox wrapping: production wraps the
/// claude command in `kubeadp-agent sandbox-exec --policy <file> -- <claude> ...`,
/// the `test-hooks` build passes the plain claude command through
/// ([`crate::sandbox::testhook::sandbox_passthrough`]) so hermetic unit tests
/// can drive a fake claude without a working sandbox runtime.
pub fn launch_argv(
    prog: &std::path::Path,
    args: &[String],
    policy_path: &std::path::Path,
) -> Vec<String> {
    let passthrough = {
        #[cfg(feature = "test-hooks")]
        {
            crate::sandbox::testhook::sandbox_passthrough()
        }
        #[cfg(not(feature = "test-hooks"))]
        {
            false
        }
    };
    if passthrough {
        let mut v = vec![prog.to_string_lossy().to_string()];
        v.extend_from_slice(args);
        v
    } else {
        let mut v = vec![crate::sandbox::find_launcher_exe()
            .to_string_lossy()
            .to_string()];
        v.push("sandbox-exec".to_string());
        v.push("--policy".to_string());
        v.push(policy_path.to_string_lossy().to_string());
        // The session itself may be running with the same policy.
        v.push(crate::sandbox::cli::HELPER_FLAG.to_string());
        v.push("--".to_string());
        v.push(prog.to_string_lossy().to_string());
        v.extend_from_slice(args);
        v
    }
}

pub fn parse_result_session_id(line: &str) -> Option<String> {
    let value: serde_json::Value = serde_json::from_str(line).ok()?;
    value
        .get("session_id")
        .and_then(|v| v.as_str())
        .map(|s| s.to_string())
}

/// Maps the parsed [`StreamMessage`] stream to events, skipping `Ignored`.
/// Reads a numeric token count from a nested object in the boundary line,
/// e.g. `compactMetadata.preTokens` (camel) or `compact_metadata.pre_tokens`
/// (snake). Returns `None` when the object or the key is absent or not a
/// positive integer.
fn compact_token(value: &serde_json::Value, obj: &str, key: &str) -> Option<u64> {
    value.get(obj)?.get(key).and_then(|v| v.as_u64())
}

/// Parses one Claude Code stream-json (or plain control) line into canonical
/// [`crate::engine::derive::ParsedEvent`]s.
pub(crate) fn parse_claude_events(
    line: &str,
    job_id: Option<&str>,
) -> Vec<crate::engine::derive::ParsedEvent> {
    use crate::engine::derive::{parse_json_object_line, parse_todo_array, ParsedEvent};
    use crate::engine::logs::{
        extract_ts, has_quota_marker, value_text, LogKind, LogLevel, LogPlane,
    };
    let trimmed = line.trim();
    let val = match parse_json_object_line(line, job_id) {
        Ok(v) => v,
        Err(fallback) => return fallback,
    };
    let obj = val
        .as_object()
        .expect("parse_json_object_line returns object");
    let ts = extract_ts(&val);
    let ev_type = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
    let push_top_level_todos = |out: &mut Vec<ParsedEvent>| {
        if let Some(arr) = obj.get("content").and_then(|c| c.as_array()) {
            for block in arr {
                if block.get("type").and_then(|v| v.as_str()) == Some("tool_use")
                    && block.get("name").and_then(|v| v.as_str()) == Some("TodoWrite")
                {
                    if let Some(todos) = block
                        .get("input")
                        .and_then(|i| i.get("todos"))
                        .and_then(|t| t.as_array())
                    {
                        out.push(ParsedEvent::Todo {
                            items: parse_todo_array(todos),
                        });
                    }
                }
            }
        }
    };
    match ev_type {
        "system" => {
            let subtype = obj.get("subtype").and_then(|v| v.as_str()).unwrap_or("");
            if subtype == "compact_boundary" {
                let tokens_before = compact_token(&val, "compact_metadata", "pre_tokens")
                    .or_else(|| compact_token(&val, "compactMetadata", "preTokens"));
                let tokens_after = compact_token(&val, "compact_metadata", "post_tokens")
                    .or_else(|| compact_token(&val, "compactMetadata", "postTokens"));
                return vec![
                    ParsedEvent::Notice {
                        ts,
                        plane: LogPlane::Data,
                        kind: LogKind::Status,
                        level: LogLevel::Info,
                        text: subtype.to_string(),
                        status: Some(subtype.to_string()),
                    },
                    ParsedEvent::CompactBoundary {
                        tokens_before,
                        tokens_after,
                    },
                ];
            }
            if subtype == "status" {
                let result = obj
                    .get("compact_result")
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let error = obj
                    .get("compact_error")
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let mut out = vec![ParsedEvent::Notice {
                    ts,
                    plane: LogPlane::Data,
                    kind: LogKind::Status,
                    level: LogLevel::Info,
                    text: subtype.to_string(),
                    status: Some(subtype.to_string()),
                }];
                if result.is_some() || error.is_some() {
                    out.push(ParsedEvent::CompactStatus { result, error });
                }
                return out;
            }
            if matches!(subtype, "api_retry" | "rate_limit_event") {
                let status = obj
                    .get("status")
                    .or_else(|| obj.get("rate_limit_info").and_then(|r| r.get("status")))
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let rejected = status
                    .as_deref()
                    .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
                if rejected || subtype == "api_retry" {
                    let kind = if has_quota_marker(trimmed) || subtype == "rate_limit_event" {
                        LogKind::Quota
                    } else {
                        LogKind::ProviderError
                    };
                    let level = if rejected {
                        LogLevel::Error
                    } else {
                        LogLevel::Warn
                    };
                    let text = if subtype == "rate_limit_event" {
                        "Rate limit event"
                    } else {
                        "API retry"
                    };
                    return vec![ParsedEvent::Notice {
                        ts,
                        plane: LogPlane::Control,
                        kind,
                        level,
                        text: text.to_string(),
                        status,
                    }];
                }
            }
            vec![ParsedEvent::Notice {
                ts,
                plane: LogPlane::Data,
                kind: LogKind::Status,
                level: LogLevel::Info,
                text: subtype.to_string(),
                status: Some(subtype.to_string()),
            }]
        }
        "rate_limit_event" => {
            let status = obj
                .get("status")
                .or_else(|| obj.get("rate_limit_info").and_then(|r| r.get("status")))
                .and_then(|v| v.as_str())
                .map(ToString::to_string);
            let rejected = status
                .as_deref()
                .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
            let (plane, kind, level, text) = if rejected {
                (
                    LogPlane::Control,
                    LogKind::Quota,
                    LogLevel::Error,
                    "Rate limit event",
                )
            } else {
                (LogPlane::Data, LogKind::Status, LogLevel::Debug, trimmed)
            };
            vec![ParsedEvent::Notice {
                ts,
                plane,
                kind,
                level,
                text: text.to_string(),
                status,
            }]
        }
        "assistant" | "user" => {
            let content = obj.get("message").and_then(|m| m.get("content"));
            let Some(blocks) = content.and_then(|c| c.as_array()) else {
                let text = content.map(value_text).unwrap_or_default();
                let mut out = if ev_type == "user" {
                    vec![ParsedEvent::Prompt { ts, text }]
                } else {
                    vec![ParsedEvent::AssistantText {
                        ts,
                        text,
                        step: None,
                    }]
                };
                push_top_level_todos(&mut out);
                return out;
            };
            let mut out = Vec::new();
            for block in blocks {
                let field = |name: &str| block.get(name).and_then(|v| v.as_str());
                match field("type") {
                    Some("text") => {
                        if let Some(t) = field("text") {
                            if ev_type == "user" {
                                out.push(ParsedEvent::Prompt {
                                    ts: ts.clone(),
                                    text: t.to_string(),
                                });
                            } else {
                                out.push(ParsedEvent::AssistantText {
                                    ts: ts.clone(),
                                    text: t.to_string(),
                                    step: None,
                                });
                            }
                        }
                    }
                    Some("thinking") => {
                        if let Some(t) = field("thinking") {
                            out.push(ParsedEvent::Reasoning {
                                ts: ts.clone(),
                                text: t.to_string(),
                                step: None,
                            });
                        }
                    }
                    Some("tool_use") => {
                        let input = block.get("input").cloned();
                        let name = field("name").map(ToString::to_string);
                        let text = input.as_ref().map(value_text).unwrap_or_default();
                        out.push(ParsedEvent::ToolCall {
                            ts: ts.clone(),
                            name: name.clone(),
                            text,
                            input: input.clone(),
                            status: None,
                            step: field("id").map(ToString::to_string),
                            emit_event: true,
                        });
                        if name.as_deref() == Some("TodoWrite") {
                            if let Some(arr) = input
                                .as_ref()
                                .and_then(|i| i.get("todos"))
                                .and_then(|t| t.as_array())
                            {
                                out.push(ParsedEvent::Todo {
                                    items: parse_todo_array(arr),
                                });
                            }
                        }
                    }
                    Some("tool_result") => {
                        let failed = block.get("is_error").and_then(|v| v.as_bool()) == Some(true);
                        let output = match block.get("content") {
                            Some(serde_json::Value::Array(parts)) => parts
                                .iter()
                                .filter_map(|p| p.get("text").and_then(|v| v.as_str()))
                                .collect::<Vec<_>>()
                                .join("\n"),
                            Some(other) => value_text(other),
                            None => String::new(),
                        };
                        out.push(ParsedEvent::ToolResult {
                            ts: ts.clone(),
                            name: None,
                            output,
                            input: None,
                            status: Some(if failed { "error" } else { "ok" }.to_string()),
                            is_error: failed,
                            step: field("tool_use_id").map(ToString::to_string),
                            emit_event: false,
                        });
                    }
                    _ => {}
                }
            }
            out
        }
        "result" => {
            let is_err = obj.get("is_error").and_then(|v| v.as_bool()) == Some(true);
            let subtype = obj.get("subtype").and_then(|v| v.as_str()).unwrap_or("");
            let mut out = if is_err || subtype.starts_with("error") {
                vec![ParsedEvent::Error {
                    ts,
                    message: obj
                        .get("error")
                        .or_else(|| obj.get("result"))
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                        .to_string(),
                    response: None,
                    log_text: "Run ended with an error".to_string(),
                    status: Some(subtype.to_string()),
                    quota: has_quota_marker(trimmed),
                    default_event_msg: Some("claude result error"),
                    emit_event: true,
                }]
            } else {
                let text = obj
                    .get("result")
                    .and_then(|v| v.as_str())
                    .unwrap_or(trimmed)
                    .to_string();
                vec![ParsedEvent::Completed {
                    ts,
                    response: None,
                    log_text: text,
                    status: Some(subtype.to_string()),
                    done_ok: true,
                    emit_event: true,
                }]
            };
            if let Some(usage) = val.get("usage") {
                let cache = usage
                    .get("cache_creation_input_tokens")
                    .and_then(|v| v.as_u64())
                    .unwrap_or(0)
                    .saturating_add(
                        usage
                            .get("cache_read_input_tokens")
                            .and_then(|v| v.as_u64())
                            .unwrap_or(0),
                    );
                out.push(ParsedEvent::Usage {
                    usage: crate::engine::run::JobUsage {
                        input_tokens: usage
                            .get("input_tokens")
                            .and_then(|v| v.as_u64())
                            .unwrap_or(0),
                        output_tokens: usage
                            .get("output_tokens")
                            .and_then(|v| v.as_u64())
                            .unwrap_or(0),
                        reasoning_tokens: None,
                        cache_tokens: Some(cache),
                        cost: val
                            .get("total_cost_usd")
                            .and_then(|v| v.as_f64())
                            .or_else(|| usage.get("cost").and_then(|v| v.as_f64())),
                    },
                });
            }
            out
        }
        "error" => {
            let msg = obj
                .get("error")
                .and_then(|e| e.get("message").or(Some(e)))
                .or_else(|| obj.get("message"))
                .and_then(|v| v.as_str())
                .unwrap_or("claude error")
                .to_string();
            vec![ParsedEvent::Error {
                ts,
                message: msg,
                response: None,
                log_text: "Provider error".to_string(),
                status: None,
                quota: has_quota_marker(trimmed),
                default_event_msg: Some("claude error"),
                emit_event: true,
            }]
        }
        _ => {
            let mut out = Vec::new();
            push_top_level_todos(&mut out);
            if job_id.is_some() {
                out.push(ParsedEvent::Unrecognized {
                    ts,
                    event: Some(ev_type.to_string()),
                });
            }
            out
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::run::{EngineEvent, Role, RunStatus};

    #[test]
    fn argv_default_job_shape() {
        let args = StreamJsonArgs {
            binary: "/usr/bin/claude".to_string(),
            workdir: std::path::PathBuf::from("/workspace/proj"),
            session_id: None,
            resume: None,
            mode: StreamJsonMode::Normal,
            dangerous: true,
        };
        let argv = args.argv();
        assert_eq!(argv[0], "/usr/bin/claude");
        assert!(argv.contains(&"--dangerously-skip-permissions".to_string()));
        assert!(argv.contains(&"-p".to_string()));
        // Normal mode carries NO `--permission-mode` flag (auto-approved via
        // `--dangerously-skip-permissions`) and, critically, never the antigravity
        // `--mode` flag the real claude CLI rejects.
        assert!(!argv.contains(&"--permission-mode".to_string()));
        assert!(!argv.contains(&"--mode".to_string()));
        let input_idx = argv.iter().position(|a| a == "--input-format").unwrap();
        assert_eq!(argv[input_idx + 1], "stream-json");
        let output_idx = argv.iter().position(|a| a == "--output-format").unwrap();
        assert_eq!(argv[output_idx + 1], "stream-json");
        // `--output-format stream-json` with `-p` requires `--verbose` on the
        // real claude CLI.
        assert!(argv.contains(&"--verbose".to_string()));
    }

    #[test]
    fn argv_resume_and_plan() {
        let args = StreamJsonArgs {
            binary: "claude-code".to_string(),
            workdir: std::path::PathBuf::from("/w"),
            session_id: Some("ctx-1".to_string()),
            resume: None,
            mode: StreamJsonMode::Plan,
            dangerous: false,
        };
        let argv = args.argv();
        let resume_idx = argv.iter().position(|a| a == "--resume").unwrap();
        assert_eq!(argv[resume_idx + 1], "ctx-1");
        // Plan mode is expressed as `--permission-mode plan` (the antigravity
        // `--mode` flag does not exist on the claude CLI).
        let mode_idx = argv.iter().position(|a| a == "--permission-mode").unwrap();
        assert_eq!(argv[mode_idx + 1], "plan");
        assert!(!argv.contains(&"--mode".to_string()));
        assert!(!argv.contains(&"--dangerously-skip-permissions".to_string()));
    }

    /// The real `claude` CLI rejects the antigravity-only `--mode` flag with
    /// `error: unknown option '--mode'`; a stream-json job argv must never
    /// contain it (the live finding that broke every claude job in S1).
    #[test]
    fn argv_never_carries_antigravity_mode_flag() {
        for mode in [StreamJsonMode::Normal, StreamJsonMode::Plan] {
            let args = StreamJsonArgs {
                binary: "claude-code".to_string(),
                workdir: std::path::PathBuf::from("/w"),
                session_id: Some("sid".to_string()),
                resume: Some("res".to_string()),
                mode,
                dangerous: true,
            };
            let argv = args.argv();
            assert!(
                !argv.iter().any(|a| a.starts_with("--mode")),
                "claude job argv must not carry the antigravity-only --mode flag: {argv:?}"
            );
        }
    }

    #[test]
    fn argv_resume_field_adds_resume_flag() {
        let args = StreamJsonArgs {
            binary: "claude-code".to_string(),
            workdir: std::path::PathBuf::from("/w"),
            session_id: None,
            resume: Some("res-1".to_string()),
            mode: StreamJsonMode::Normal,
            dangerous: false,
        };
        let argv = args.argv();
        let resume_idx = argv.iter().position(|a| a == "--resume").unwrap();
        assert_eq!(argv[resume_idx + 1], "res-1");
        assert!(argv.iter().filter(|a| a.as_str() == "--resume").count() == 1);
    }

    #[test]
    fn render_text_request_is_user_jsonl() {
        let line = render_text_request("hello");
        let value: serde_json::Value = serde_json::from_str(&line).unwrap();
        assert_eq!(value["type"], "user");
        assert_eq!(value["message"]["role"], "user");
        assert_eq!(value["message"]["content"][0]["text"], "hello");
    }

    #[test]
    fn render_synthetic_request_is_a_marked_user_jsonl() {
        // The synthetic line is the shape Claude Code stores as
        // "[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT]": a user message
        // whose content is a STRING (not an array of parts) and which carries
        // isSynthetic:true and a null parent_tool_use_id.
        let line = render_synthetic_request("hello");
        let value: serde_json::Value = serde_json::from_str(&line).unwrap();
        assert_eq!(value["type"], "user");
        assert_eq!(value["message"]["role"], "user");
        // content is a plain string, not an array of text parts.
        assert_eq!(value["message"]["content"], "hello");
        assert_eq!(value["isSynthetic"], serde_json::json!(true));
        assert!(value["parent_tool_use_id"].is_null());
        // The normal user line is NOT marked synthetic: its content is an
        // array and it has no isSynthetic field.
        let user = render_text_request("hello");
        let uv: serde_json::Value = serde_json::from_str(&user).unwrap();
        assert!(uv["message"]["content"].is_array());
        assert!(uv.get("isSynthetic").is_none());
    }

    fn assistant_text(text: &str) -> String {
        format!(
            r#"{{"type":"assistant","message":{{"role":"assistant","content":[{{"type":"text","text":"{text}"}}]}},"session_id":"sid-9"}}"#
        )
    }

    fn assistant_with_tool() -> String {
        r#"{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"listing"},{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/w/README.md"}}]}}"#
            .to_string()
    }

    #[test]
    fn parses_assistant_and_user_text() {
        let a = crate::engine::derive::to_engine_events(&parse_claude_events(
            &assistant_text("hello"),
            None,
        ));
        assert_eq!(
            a,
            vec![EngineEvent::MessageDelta {
                role: Role::Assistant,
                text: "hello".into()
            }]
        );
        let u = parse_claude_events(
            r#"{"type":"user","message":{"content":[{"type":"text","text":"hi"}]}}"#,
            None,
        );
        assert!(
            matches!(u.first(), Some(crate::engine::derive::ParsedEvent::Prompt { text, .. }) if text == "hi")
        );
    }

    #[test]
    fn parses_tool_call_part() {
        let evs = crate::engine::derive::to_engine_events(&parse_claude_events(
            &assistant_with_tool(),
            None,
        ));
        assert!(evs
            .iter()
            .any(|e| matches!(e, EngineEvent::ToolCall { name, .. } if name == "Read")));
    }

    #[test]
    fn parses_result_and_error() {
        let ok = crate::engine::derive::to_engine_events(&parse_claude_events(
            r#"{"type":"result","subtype":"success","session_id":"s1"}"#,
            None,
        ));
        assert_eq!(
            ok,
            vec![EngineEvent::Done {
                status: RunStatus::Done
            }]
        );
        let err = crate::engine::derive::to_engine_events(&parse_claude_events(
            r#"{"type":"result","subtype":"error","is_error":true,"error":"boom"}"#,
            None,
        ));
        assert!(matches!(err.first(), Some(EngineEvent::Error { message }) if message == "boom"));
    }

    #[test]
    fn ignores_progress_and_unknown() {
        assert!(
            crate::engine::derive::to_engine_events(&parse_claude_events(
                r#"{"type":"progress"}"#,
                None
            ))
            .is_empty()
        );
        assert!(
            crate::engine::derive::to_engine_events(&parse_claude_events("   ", None)).is_empty()
        );
    }

    #[test]
    fn extracts_result_session_id() {
        assert_eq!(
            parse_result_session_id(r#"{"type":"result","session_id":"sess-42"}"#).as_deref(),
            Some("sess-42")
        );
        assert_eq!(parse_result_session_id(r#"{"type":"assistant"}"#), None);
    }

    #[test]
    fn stream_events_preserve_order() {
        let log = format!(
            "{}\n{}\n{}\n",
            assistant_text("step 1"),
            assistant_with_tool(),
            r#"{"type":"result","subtype":"success"}"#
        );
        let parsed = crate::engine::derive::parse_log(&log, |l| parse_claude_events(l, None));
        let evs = crate::engine::derive::to_engine_events(&parsed);
        assert!(matches!(evs[0], EngineEvent::MessageDelta { .. }));
        assert!(matches!(evs[1], EngineEvent::MessageDelta { .. }));
        assert!(matches!(evs[2], EngineEvent::ToolCall { .. }));
        assert!(matches!(
            evs[3],
            EngineEvent::Done {
                status: RunStatus::Done
            }
        ));
    }

    #[test]
    fn compact_boundary_parses_both_token_spellings() {
        let a = parse_claude_events(
            r#"{"type":"system","subtype":"compact_boundary","compact_metadata":{"pre_tokens":100,"post_tokens":40}}"#,
            None,
        );
        assert!(a.iter().any(|e| matches!(
            e,
            crate::engine::derive::ParsedEvent::CompactBoundary {
                tokens_before: Some(100),
                tokens_after: Some(40)
            }
        )));
        let b = parse_claude_events(
            r#"{"type":"system","subtype":"compact_boundary","compactMetadata":{"preTokens":200,"postTokens":80}}"#,
            None,
        );
        assert!(b.iter().any(|e| matches!(
            e,
            crate::engine::derive::ParsedEvent::CompactBoundary {
                tokens_before: Some(200),
                tokens_after: Some(80)
            }
        )));
    }

    #[test]
    fn compact_boundary_maps_to_compaction_event() {
        let evs = crate::engine::derive::to_engine_events(&parse_claude_events(
            r#"{"type":"system","subtype":"compact_boundary","compact_metadata":{"pre_tokens":100,"post_tokens":40}}"#,
            None,
        ));
        assert_eq!(
            evs,
            vec![EngineEvent::Compaction {
                tokens_before: Some(100),
                tokens_after: Some(40)
            }]
        );
    }

    #[test]
    fn compact_status_parses_success_failure_and_bare_progress() {
        let ok = parse_claude_events(
            r#"{"type":"system","subtype":"status","compact_result":"success"}"#,
            None,
        );
        assert!(ok.iter().any(|e| matches!(e, crate::engine::derive::ParsedEvent::CompactStatus { result: Some(r), error: None } if r == "success")));
        let fail = parse_claude_events(
            r#"{"type":"system","subtype":"status","compact_error":"too few"}"#,
            None,
        );
        assert!(fail.iter().any(|e| matches!(e, crate::engine::derive::ParsedEvent::CompactStatus { result: None, error: Some(e) } if e == "too few")));
        let bare = parse_claude_events(r#"{"type":"system","subtype":"status"}"#, None);
        assert!(!bare
            .iter()
            .any(|e| matches!(e, crate::engine::derive::ParsedEvent::CompactStatus { .. })));
    }
}
