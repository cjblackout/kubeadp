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

use crate::engine::run::{EngineEvent, Role, RunStatus};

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

/// One parsed stream-json output line.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StreamMessage {
    /// An `assistant` output message with text content.
    Assistant { text: String },
    /// A `user` output message with text content.
    User { text: String },
    /// A tool call from the assistant.
    ToolCall {
        name: String,
        input: serde_json::Value,
    },
    /// The run finished successfully (`event: result` / `result`).
    Done,
    /// The harness reported an error on this line.
    Error { message: String },
    /// A compaction boundary (`system` `subtype:"compact_boundary"`): the
    /// program has just compacted the conversation. This is the engine's
    /// own confirmation that a compaction happened. The token counts are
    /// read from `compact_metadata.pre_tokens`/`post_tokens` and
    /// `compactMetadata.preTokens`/`postTokens` when present.
    CompactBoundary {
        tokens_before: Option<u64>,
        tokens_after: Option<u64>,
    },
    /// A compaction outcome report (`system` `subtype:"status"` carrying a
    /// `compact_result`): the program reports whether `/compact` succeeded or
    /// failed, with the reason in `compact_error` on failure. `result` is
    /// `Some("success")` / `Some("failed")`.
    CompactStatus {
        result: Option<String>,
        error: Option<String>,
    },
    /// A line this parser does not model (system messages, etc.).
    Ignored,
}

/// Parses one NDJSON output line into a [`StreamMessage`].
///
/// Handled shapes (per the stream-json contract): `assistant` / `user`
/// messages with a text content part, `tool_use` parts inside assistant
/// messages, `result` (success) and `result_is_error=true` / `system`
/// `subtype:"error"` (failure). Unknown lines parse to `Ignored`.
pub fn parse_stream_json_line(line: &str) -> Result<StreamMessage, String> {
    let value: serde_json::Value =
        serde_json::from_str(line).map_err(|e| format!("invalid stream-json line: {e}"))?;
    let Some(ty) = value.get("type").and_then(|v| v.as_str()) else {
        return Ok(StreamMessage::Ignored);
    };

    if ty == "result" {
        if value.get("subtype").and_then(|v| v.as_str()) == Some("error")
            || value.get("is_error") == Some(&serde_json::Value::Bool(true))
        {
            // Defect 2 (S1): the live error shape carries the reason in
            // the `result` field ({"type":"result","subtype":"error",
            // "is_error":true,"result":"Failed to authenticate: ..."}) with no
            // `error` field at all; surface `result` first so the error text
            // is not lost.
            let message = value
                .get("result")
                .and_then(|v| v.as_str())
                .filter(|s| !s.trim().is_empty())
                .or_else(|| value.get("error").and_then(|v| v.as_str()))
                .unwrap_or("stream-json result error")
                .to_string();
            return Ok(StreamMessage::Error { message });
        }
        return Ok(StreamMessage::Done);
    }

    if ty == "system" {
        if value.get("subtype").and_then(|v| v.as_str()) == Some("error") {
            let message = value
                .get("message")
                .and_then(|v| v.as_str())
                .unwrap_or("stream-json system error")
                .to_string();
            return Ok(StreamMessage::Error { message });
        }
        // A compaction boundary confirms the program compacted the
        // conversation (the engine's own evidence of a `/compact`).
        if value.get("subtype").and_then(|v| v.as_str()) == Some("compact_boundary") {
            // The token counts travel in two spellings across versions:
            // `compact_metadata.pre_tokens`/`post_tokens` (snake_case) and
            // `compactMetadata.preTokens`/`postTokens` (camelCase). Read both;
            // leave them empty when the program does not report them.
            let before = compact_token(&value, "compact_metadata", "pre_tokens")
                .or_else(|| compact_token(&value, "compactMetadata", "preTokens"));
            let after = compact_token(&value, "compact_metadata", "post_tokens")
                .or_else(|| compact_token(&value, "compactMetadata", "postTokens"));
            return Ok(StreamMessage::CompactBoundary {
                tokens_before: before,
                tokens_after: after,
            });
        }
        // A compaction outcome report: `compact_result` is `"success"` or
        // `"failed"`; a failure may carry a `compact_error` reason. A bare
        // progress status (e.g. `status:"compacting"`) without `compact_result`
        // is ignored.
        if value.get("subtype").and_then(|v| v.as_str()) == Some("status") {
            if let Some(result) = value.get("compact_result").and_then(|v| v.as_str()) {
                let error = value
                    .get("compact_error")
                    .and_then(|v| v.as_str())
                    .map(|s| s.to_string());
                return Ok(StreamMessage::CompactStatus {
                    result: Some(result.to_string()),
                    error,
                });
            }
            return Ok(StreamMessage::Ignored);
        }
        return Ok(StreamMessage::Ignored);
    }

    if ty != "assistant" && ty != "user" {
        // `stream_event` progress lines and anything else are not surfaced.
        return Ok(StreamMessage::Ignored);
    }

    let Some(message) = value.get("message") else {
        return Ok(StreamMessage::Ignored);
    };
    let Some(content) = message.get("content") else {
        return Ok(StreamMessage::Ignored);
    };
    let Some(parts) = content.as_array() else {
        return Ok(StreamMessage::Ignored);
    };

    let mut last: Option<StreamMessage> = None;
    for part in parts {
        let Some(obj) = part.as_object() else {
            continue;
        };
        match obj.get("type").and_then(|v| v.as_str()) {
            Some("text") => {
                last = Some(if ty == "assistant" {
                    StreamMessage::Assistant {
                        text: obj
                            .get("text")
                            .and_then(|v| v.as_str())
                            .unwrap_or_default()
                            .to_string(),
                    }
                } else {
                    StreamMessage::User {
                        text: obj
                            .get("text")
                            .and_then(|v| v.as_str())
                            .unwrap_or_default()
                            .to_string(),
                    }
                });
            }
            Some("tool_use") => {
                let name = obj
                    .get("name")
                    .and_then(|v| v.as_str())
                    .unwrap_or_default()
                    .to_string();
                let input = obj
                    .get("input")
                    .cloned()
                    .unwrap_or_else(|| serde_json::Value::Object(serde_json::Map::new()));
                last = Some(StreamMessage::ToolCall { name, input });
            }
            _ => {}
        }
    }

    Ok(last.unwrap_or(StreamMessage::Ignored))
}

/// Extracts the session id from a rendered stream-json message, when present
/// (the harness echoes `session_id` on some assistant/result lines).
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

/// Maps a parsed stream message to engine events.
pub fn stream_events(messages: &[StreamMessage]) -> Vec<EngineEvent> {
    let mut events = Vec::new();
    for message in messages {
        match message {
            StreamMessage::Assistant { text } => {
                events.push(EngineEvent::MessageDelta {
                    role: Role::Assistant,
                    text: text.clone(),
                });
            }
            StreamMessage::User { text } => {
                events.push(EngineEvent::MessageDelta {
                    role: Role::User,
                    text: text.clone(),
                });
            }
            StreamMessage::ToolCall { name, input } => {
                events.push(EngineEvent::ToolCall {
                    name: name.clone(),
                    input: input.clone(),
                });
            }
            StreamMessage::Done => {
                events.push(EngineEvent::Done {
                    status: RunStatus::Done,
                });
            }
            StreamMessage::Error { message } => {
                events.push(EngineEvent::Error {
                    message: message.clone(),
                });
            }
            StreamMessage::CompactBoundary {
                tokens_before,
                tokens_after,
            } => {
                events.push(EngineEvent::Compaction {
                    tokens_before: *tokens_before,
                    tokens_after: *tokens_after,
                });
            }
            // A compaction outcome report is only meaningful to the compaction
            // probe (read_compact_stream reads it straight from the message);
            // it contributes no public event.
            StreamMessage::CompactStatus { .. } => {}
            StreamMessage::Ignored => {}
        }
    }
    events
}

#[cfg(test)]
mod tests {
    use super::*;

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
        assert_eq!(
            parse_stream_json_line(&assistant_text("hi")).unwrap(),
            StreamMessage::Assistant {
                text: "hi".to_string()
            }
        );
        assert_eq!(
            parse_stream_json_line(r#"{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}"#)
                .unwrap(),
            StreamMessage::User {
                text: "hello".to_string()
            }
        );
    }

    #[test]
    fn parses_tool_call_part() {
        match parse_stream_json_line(&assistant_with_tool()).unwrap() {
            StreamMessage::ToolCall { name, input } => {
                assert_eq!(name, "Read");
                assert_eq!(input["file_path"], "/w/README.md");
            }
            other => panic!("expected tool call, got {other:?}"),
        }
    }

    #[test]
    fn parses_result_and_error() {
        assert_eq!(
            parse_stream_json_line(
                r#"{"type":"result","subtype":"success","is_error":false,"result":"ok"}"#
            )
            .unwrap(),
            StreamMessage::Done
        );
        assert_eq!(
            parse_stream_json_line(
                r#"{"type":"result","subtype":"error","is_error":true,"error":"boom"}"#
            )
            .unwrap(),
            StreamMessage::Error {
                message: "boom".to_string()
            }
        );
        assert_eq!(
            parse_stream_json_line(r#"{"type":"system","subtype":"error","message":"failed"}"#)
                .unwrap(),
            StreamMessage::Error {
                message: "failed".to_string()
            }
        );
    }

    #[test]
    fn ignores_progress_and_unknown() {
        assert_eq!(
            parse_stream_json_line(r#"{"type":"stream_event","event":{"type":"progress"}}"#)
                .unwrap(),
            StreamMessage::Ignored
        );
        assert!(parse_stream_json_line("not json").is_err());
        assert_eq!(
            parse_stream_json_line("42").unwrap(),
            StreamMessage::Ignored
        );
    }

    #[test]
    fn extracts_result_session_id() {
        assert_eq!(
            parse_result_session_id(&assistant_text("hi")),
            Some("sid-9".to_string())
        );
        assert_eq!(parse_result_session_id("42"), None);
    }

    #[test]
    fn stream_events_preserve_order() {
        let messages = [
            parse_stream_json_line(&assistant_text("hi")).unwrap(),
            StreamMessage::Done,
        ];
        let events = stream_events(&messages);
        assert_eq!(events.len(), 2);
        assert!(matches!(
            events[0],
            EngineEvent::MessageDelta {
                role: Role::Assistant,
                ..
            }
        ));
        assert!(matches!(events[1], EngineEvent::Done { .. }));
    }

    /// A `system` `compact_boundary` line carries the token counts in two
    /// spellings across claude versions: `compact_metadata.pre_tokens`
    /// (snake_case) and `compactMetadata.preTokens` (camelCase). Both must be
    /// read; when absent the counts stay empty.
    #[test]
    fn compact_boundary_parses_both_token_spellings() {
        let snake = r#"{"type":"system","subtype":"compact_boundary","compact_metadata":{"pre_tokens":468547,"post_tokens":52482}}"#;
        let msg = parse_stream_json_line(snake).unwrap();
        assert!(matches!(
            msg,
            StreamMessage::CompactBoundary {
                tokens_before: Some(468547),
                tokens_after: Some(52482),
            }
        ));

        let camel = r#"{"type":"system","subtype":"compact_boundary","compactMetadata":{"preTokens":1200,"postTokens":30}}"#;
        let msg = parse_stream_json_line(camel).unwrap();
        assert!(matches!(
            msg,
            StreamMessage::CompactBoundary {
                tokens_before: Some(1200),
                tokens_after: Some(30),
            }
        ));

        // No counts reported -> both empty.
        let bare = r#"{"type":"system","subtype":"compact_boundary"}"#;
        let msg = parse_stream_json_line(bare).unwrap();
        assert!(matches!(
            msg,
            StreamMessage::CompactBoundary {
                tokens_before: None,
                tokens_after: None,
            }
        ));
    }

    /// The stream-json compaction boundary surfaces as an
    /// [`EngineEvent::Compaction`] so a consumer can both detect the
    /// compaction and recover the token counts it reported.
    #[test]
    fn compact_boundary_maps_to_compaction_event() {
        let line = r#"{"type":"system","subtype":"compact_boundary","compactMetadata":{"preTokens":5,"postTokens":1}}"#;
        let msg = parse_stream_json_line(line).unwrap();
        let events = stream_events(std::slice::from_ref(&msg));
        assert!(matches!(
            events.as_slice(),
            [EngineEvent::Compaction {
                tokens_before: Some(5),
                tokens_after: Some(1),
            }]
        ));
    }

    #[test]
    fn compact_status_parses_success_failure_and_bare_progress() {
        // A success report carries the result with no error.
        let line =
            r#"{"type":"system","subtype":"status","status":null,"compact_result":"success"}"#;
        let msg = parse_stream_json_line(line).unwrap();
        assert!(matches!(
            msg,
            StreamMessage::CompactStatus {
                result: Some(r),
                error: None,
            } if r == "success"
        ));
        // A failed report carries the reason as the error.
        let line = r#"{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"Not enough messages to compact."}"#;
        let msg = parse_stream_json_line(line).unwrap();
        assert!(matches!(
            msg,
            StreamMessage::CompactStatus {
                result: Some(r),
                error: Some(e),
            } if r == "failed" && e == "Not enough messages to compact."
        ));
        // A bare progress status without a compact_result is ignored.
        let line = r#"{"type":"system","subtype":"status","status":"compacting"}"#;
        let msg = parse_stream_json_line(line).unwrap();
        assert!(matches!(msg, StreamMessage::Ignored));
    }
}
