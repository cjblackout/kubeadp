//! Transcript parser (design E2).
//!
//! Claude Code writes one newline-delimited JSON (jsonl) entry per turn to
//! `~/.claude/projects/<cwd-slug>/<session-id>.jsonl` (probe 398). This
//! module parses that file into the engine-neutral [`crate::engine::EngineEvent`]
//! surface the trait's `events()` returns.
//!
//! The parser is deliberately tolerant so a transcript claude keeps appending
//! to stays readable: lines it does not recognise (system entries, unknown
//! `type` values, messages without our known content parts) are skipped, a
//! malformed last line is skipped (it may still be being written and is
//! re-read once complete), and a malformed line in the middle is skipped with
//! a warning instead of failing the whole read.
//!
//! Line mapping (see [`parse_transcript_line`]):
//! - `type = "user"` / `"assistant"` with a `message` object -> one
//!   [`EngineEvent::MessageDelta`] per text part, one [`EngineEvent::ToolCall`]
//!   per `tool_use` part; a `tool_result` part is surfaced as a
//!   [`EngineEvent::MessageDelta`] with [`crate::engine::run::Role::Tool`].
//! - anything else -> skipped (tolerated).

use crate::engine::run::{EngineEvent, Role};
use std::path::Path;

/// A single parsed transcript entry, the decoded subset this module knows
/// about. Unknown entries are represented as `None` from
/// [`parse_transcript_line`]; [`parse_transcript`] filters them.
#[derive(Debug, Clone, PartialEq)]
pub enum TranscriptEntry {
    /// A message with text and/or tool parts, in file turn order.
    Message {
        session: String,
        role: Role,
        /// The message's own uuid; `None` when the line has none.
        uuid: Option<String>,
        /// The part index within the message (0-based, text + tool parts).
        part: usize,
        /// The part text: the text of a `text` part, the name of a
        /// `tool_use` part, or the result of a `tool_result` part.
        text: String,
        /// The JSON input of a `tool_use` part; `None` for other parts.
        tool_input: Option<serde_json::Value>,
    },
    /// A compaction boundary (`system` `subtype:"compact_boundary"`): the
    /// program compacted the conversation. Carries the token counts it
    /// reported (both spellings read; `None` when absent).
    Compaction {
        tokens_before: Option<u64>,
        tokens_after: Option<u64>,
    },
}

/// Parses one jsonl line into [`TranscriptEntry`] values or tolerates it.
///
/// Returns `Ok(Vec::new())` (not an error) for lines this parser does not
/// model: unknown `type`, missing `message`, non-object message, a `message`
/// without content parts, or no matching content-part types. A line that is
/// not JSON, or whose `message.content` array holds a non-object element, is
/// a hard error so a corrupt transcript is not silently misread.
pub fn parse_transcript_line(line: &str) -> Result<Vec<TranscriptEntry>, String> {
    let value: serde_json::Value =
        serde_json::from_str(line).map_err(|e| format!("invalid jsonl line: {e}"))?;
    let Some(ty) = value.get("type").and_then(|v| v.as_str()) else {
        return Ok(Vec::new());
    };
    // A compaction boundary system line records a past compaction in the
    // transcript. Surface it as an entry so a session can detect an earlier
    // compaction (and the token counts it reported).
    if ty == "system" {
        if value.get("subtype").and_then(|v| v.as_str()) == Some("compact_boundary") {
            let before = compact_token(&value, "compact_metadata", "pre_tokens")
                .or_else(|| compact_token(&value, "compactMetadata", "preTokens"));
            let after = compact_token(&value, "compact_metadata", "post_tokens")
                .or_else(|| compact_token(&value, "compactMetadata", "postTokens"));
            return Ok(vec![TranscriptEntry::Compaction {
                tokens_before: before,
                tokens_after: after,
            }]);
        }
        return Ok(Vec::new());
    }
    if ty != "user" && ty != "assistant" {
        return Ok(Vec::new());
    }
    let Some(message) = value.get("message") else {
        return Ok(Vec::new());
    };
    let Some(content) = message.get("content") else {
        return Ok(Vec::new());
    };
    let Some(role) = message
        .get("role")
        .and_then(|v| v.as_str())
        .and_then(message_role)
    else {
        return Ok(Vec::new());
    };
    let session = value
        .get("sessionId")
        .and_then(|v| v.as_str())
        .unwrap_or_default()
        .to_string();
    let uuid = value
        .get("uuid")
        .and_then(|v| v.as_str())
        .map(|s| s.to_string());

    let Some(parts) = content.as_array() else {
        return Ok(Vec::new());
    };

    let mut out = Vec::new();
    for (idx, part) in parts.iter().enumerate() {
        let Some(obj) = part.as_object() else {
            return Err(format!(
                "transcript message content element {idx} is not an object"
            ));
        };
        match obj.get("type").and_then(|v| v.as_str()) {
            Some("text") => {
                let text = obj
                    .get("text")
                    .and_then(|v| v.as_str())
                    .unwrap_or_default()
                    .to_string();
                out.push(TranscriptEntry::Message {
                    text,
                    tool_input: None,
                    role,
                    uuid: uuid.clone(),
                    session: session.clone(),
                    part: idx,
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
                out.push(TranscriptEntry::Message {
                    text: name,
                    tool_input: Some(input),
                    role,
                    uuid: uuid.clone(),
                    session: session.clone(),
                    part: idx,
                });
            }
            Some("tool_result") => {
                let text = obj
                    .get("content")
                    .and_then(|v| v.as_str())
                    .unwrap_or_default()
                    .to_string();
                out.push(TranscriptEntry::Message {
                    text,
                    tool_input: None,
                    role: Role::Tool,
                    uuid: uuid.clone(),
                    session: session.clone(),
                    part: idx,
                });
            }
            _ => {}
        }
    }
    Ok(out)
}

/// Maps a claude message `role` string to the engine-neutral [`Role`].
fn message_role(role: &str) -> Option<Role> {
    match role {
        "user" => Some(Role::User),
        "assistant" => Some(Role::Assistant),
        _ => None,
    }
}

/// Parses whole transcript content into engine events, skipping tolerated
/// entries. A malformed last line is skipped (claude may still be appending
/// it; the next read parses it once the line is complete) and a malformed
/// line in the middle is skipped with a warning. The returned events carry no
/// Reads a numeric token count from a nested object in a compaction line,
/// e.g. `compactMetadata.preTokens` (camel) or `compact_metadata.pre_tokens`
/// (snake). Returns `None` when the object or key is absent or not numeric.
fn compact_token(value: &serde_json::Value, obj: &str, key: &str) -> Option<u64> {
    value.get(obj)?.get(key)?.as_u64()
}

/// cursor semantics themselves; the caller assigns those (see
/// [`crate::engine::claude_code`]).
pub fn parse_transcript(content: &str) -> Result<Vec<EngineEvent>, String> {
    let mut events = Vec::new();
    let lines: Vec<&str> = content.lines().map(|l| l.trim()).collect();
    for (i, line) in lines.iter().enumerate() {
        if line.is_empty() {
            continue;
        }
        match parse_transcript_line(line) {
            Ok(entries) => {
                for entry in entries {
                    match entry {
                        TranscriptEntry::Compaction {
                            tokens_before,
                            tokens_after,
                        } => events.push(EngineEvent::Compaction {
                            tokens_before,
                            tokens_after,
                        }),
                        TranscriptEntry::Message {
                            text,
                            tool_input,
                            role,
                            ..
                        } => match tool_input {
                            Some(input) => events.push(EngineEvent::ToolCall { name: text, input }),
                            None => events.push(EngineEvent::MessageDelta { role, text }),
                        },
                    }
                }
            }
            Err(err) => {
                if i + 1 == lines.len() {
                    // The last line may still be being appended; skip it and
                    // re-read it on the next poll once it is complete.
                    continue;
                }
                tracing::warn!(component = "engine", engine = "claude-code", line = i + 1, error = %err, action = "ignored", "skipping malformed transcript line");
            }
        }
    }
    Ok(events)
}

/// Reads a transcript file and parses it; a missing file is an empty event
/// list (a session that has not produced a transcript yet), any other read
/// error is surfaced as a message. Malformed lines are handled by
/// [`parse_transcript`].
pub fn read_transcript(path: &Path) -> Result<Vec<EngineEvent>, String> {
    let content = match std::fs::read_to_string(path) {
        Ok(c) => c,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => {
            return Err(format!(
                "failed to read transcript '{}': {e}",
                path.display()
            ))
        }
    };
    parse_transcript(&content)
}

/// Locates a session's transcript file under a claude config directory.
///
/// Mirrors the resolution in `orchestrate::config::resolve_session_file`:
/// `~/.claude/projects/<cwd-slug>/<session-id>.jsonl`. The transcript is
/// keyed by the *canonical* workdir, so a session started in a symlinked
/// workdir still finds its file.
pub fn transcript_path(claude_dir: &Path, session_id: &str, workdir: &Path) -> std::path::PathBuf {
    let slug = crate::orchestrate::config::derive_project_slug(workdir);
    claude_dir
        .join("projects")
        .join(slug)
        .join(format!("{session_id}.jsonl"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::run::Role;

    fn line_user(text: &str) -> String {
        format!(
            r#"{{"parentUuid":null,"isSidechain":false,"userType":"external","cwd":"/workspace/proj","sessionId":"s1","version":"2.2.0","type":"user","message":{{"role":"user","content":[{{"type":"text","text":"{text}"}}]}},"uuid":"u1","timestamp":"2026-01-01T00:00:00.000Z"}}"#
        )
    }

    fn line_assistant_tool() -> String {
        r#"{"parentUuid":"u1","isSidechain":false,"cwd":"/workspace/proj","sessionId":"s1","version":"2.2.0","type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"I will list files."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/workspace/proj/README.md"}}]},"uuid":"u2","timestamp":"2026-01-01T00:00:01.000Z"}"#
            .to_string()
    }

    fn line_tool_result() -> String {
        r##"{"parentUuid":"u2","isSidechain":false,"toolUseResult":true,"cwd":"/workspace/proj","sessionId":"s1","version":"2.2.0","type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"# proj\n"}]},"uuid":"u3","timestamp":"2026-01-01T00:00:02.000Z"}"##
            .to_string()
    }

    #[test]
    fn parses_user_text_line() {
        let entries = parse_transcript_line(&line_user("hello")).unwrap();
        assert_eq!(entries.len(), 1);
        match &entries[0] {
            TranscriptEntry::Message {
                session,
                role,
                text,
                tool_input,
                ..
            } => {
                assert_eq!(session, "s1");
                assert_eq!(*role, Role::User);
                assert_eq!(text, "hello");
                assert!(tool_input.is_none());
            }
            _ => unreachable!("unexpected transcript entry in test"),
        }
    }

    #[test]
    fn parses_assistant_text_and_tool_call() {
        let entries = parse_transcript_line(&line_assistant_tool()).unwrap();
        assert_eq!(entries.len(), 2);
        match &entries[0] {
            TranscriptEntry::Message {
                role,
                text,
                tool_input,
                ..
            } => {
                assert_eq!(*role, Role::Assistant);
                assert_eq!(text, "I will list files.");
                assert!(tool_input.is_none());
            }
            _ => unreachable!("unexpected transcript entry in test"),
        }
        match &entries[1] {
            TranscriptEntry::Message {
                role,
                text,
                tool_input,
                ..
            } => {
                assert_eq!(*role, Role::Assistant);
                assert_eq!(text, "Read");
                let input = tool_input.as_ref().expect("a tool call keeps its input");
                assert!(input.to_string().contains("README.md"));
            }
            _ => unreachable!("unexpected transcript entry in test"),
        }
    }

    #[test]
    fn parses_tool_result_as_tool_role() {
        let entries = parse_transcript_line(&line_tool_result()).unwrap();
        assert_eq!(entries.len(), 1);
        match &entries[0] {
            TranscriptEntry::Message {
                role,
                text,
                tool_input,
                ..
            } => {
                assert_eq!(*role, Role::Tool);
                assert_eq!(text, "# proj\n");
                assert!(tool_input.is_none());
            }
            _ => unreachable!("unexpected transcript entry in test"),
        }
    }

    #[test]
    fn tolerates_unknown_and_system_lines() {
        let system = r#"{"type":"system","subtype":"init","cwd":"/workspace/proj","sessionId":"s1","version":"2.2.0","message":{},"timestamp":"2026-01-01T00:00:00.000Z"}"#;
        assert_eq!(parse_transcript_line(system).unwrap(), Vec::new());
        assert!(parse_transcript_line("not json").is_err());
        assert_eq!(parse_transcript_line("42").unwrap(), Vec::new());
    }

    #[test]
    fn parse_transcript_aggregates_in_order() {
        let content = format!(
            "{}\n{}\n{}\n",
            line_user("hi"),
            line_assistant_tool(),
            line_tool_result()
        );
        let events = parse_transcript(&content).unwrap();
        assert_eq!(events.len(), 4);
        assert!(matches!(
            events[0],
            EngineEvent::MessageDelta {
                role: Role::User,
                ..
            }
        ));
        assert!(matches!(
            events[1],
            EngineEvent::MessageDelta {
                role: Role::Assistant,
                ..
            }
        ));
        match &events[2] {
            EngineEvent::ToolCall { name, input } => {
                assert_eq!(name, "Read");
                assert!(input.to_string().contains("README.md"));
            }
            other => panic!("a tool_use part must surface as a ToolCall, got {other:?}"),
        }
        assert!(matches!(
            events[3],
            EngineEvent::MessageDelta {
                role: Role::Tool,
                ..
            }
        ));
    }

    #[test]
    fn a_tool_call_keeps_its_name_and_input() {
        let content = format!("{}\n", line_assistant_tool());
        let events = parse_transcript(&content).unwrap();
        // The text part and the tool call are distinct events; the tool call
        // is not collapsed into a todo item.
        assert_eq!(events.len(), 2);
        assert!(matches!(
            events[0],
            EngineEvent::MessageDelta {
                role: Role::Assistant,
                ..
            }
        ));
        assert!(
            !matches!(events[1], EngineEvent::Todo(_)),
            "a tool call must not surface as a todo item"
        );
        match &events[1] {
            EngineEvent::ToolCall { name, input } => {
                assert_eq!(name, "Read");
                assert_eq!(
                    input["file_path"],
                    serde_json::Value::String("/workspace/proj/README.md".to_string())
                );
            }
            other => panic!("expected a ToolCall, got {other:?}"),
        }
    }

    #[test]
    fn a_half_written_last_line_is_skipped_until_complete() {
        let complete = line_user("hi");
        // The transcript as read while claude is still writing the second
        // line: the last line is truncated JSON.
        let partial = line_assistant_tool();
        let half = &partial[..partial.len() / 2];
        let content = format!("{complete}\n{half}");
        let events =
            parse_transcript(&content).expect("a half-written last line must not fail the read");
        assert_eq!(events.len(), 1, "only the complete line is parsed");
        // Once claude has finished the line, the same read parses it.
        let content = format!("{complete}\n{partial}\n");
        let events = parse_transcript(&content).unwrap();
        assert_eq!(events.len(), 3);
    }

    #[test]
    fn a_malformed_middle_line_is_skipped_not_fatal() {
        let content = format!(
            "{}\nnot json at all\n{}\n",
            line_user("hi"),
            line_tool_result()
        );
        let events =
            parse_transcript(&content).expect("a corrupt middle line must not fail the read");
        assert_eq!(
            events.len(),
            2,
            "the lines around the corrupt one still parse"
        );
        assert!(matches!(
            events[0],
            EngineEvent::MessageDelta {
                role: Role::User,
                ..
            }
        ));
        assert!(matches!(
            events[1],
            EngineEvent::MessageDelta {
                role: Role::Tool,
                ..
            }
        ));
    }

    #[test]
    fn read_transcript_missing_file_is_empty() {
        let events = read_transcript(Path::new("/nonexistent/transcript.jsonl")).unwrap();
        assert!(events.is_empty());
    }

    #[test]
    fn transcript_path_matches_session_resolution() {
        use std::path::PathBuf;
        let path = transcript_path(
            Path::new("/home/agent/.claude"),
            "sess-1",
            Path::new("/workspace/proj"),
        );
        assert_eq!(
            path,
            PathBuf::from("/home/agent/.claude/projects/-workspace-proj/sess-1.jsonl")
        );
    }

    /// A past compaction shows up in a session transcript as a `system`
    /// `compact_boundary` line; parsing it yields a single
    /// [`EngineEvent::Compaction`] with both token spellings honoured.
    #[test]
    fn parse_transcript_surfaces_past_compaction() {
        let content = r#"{"type":"system","subtype":"compact_boundary","compactMetadata":{"preTokens":900,"postTokens":40}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"after"}]}}
"#;
        let events = parse_transcript(content).unwrap();
        assert!(matches!(
            events.as_slice(),
            [
                EngineEvent::Compaction {
                    tokens_before: Some(900),
                    tokens_after: Some(40),
                },
                EngineEvent::MessageDelta { .. },
            ]
        ));
    }

    /// When a compaction reports no token counts, the event carries empty
    /// counts rather than failing to parse.
    #[test]
    fn parse_transcript_compaction_without_tokens_is_empty_counts() {
        let content = r#"{"type":"system","subtype":"compact_boundary"}
"#;
        let events = parse_transcript(content).unwrap();
        assert!(matches!(
            events.as_slice(),
            [EngineEvent::Compaction {
                tokens_before: None,
                tokens_after: None,
            }]
        ));
    }
}
