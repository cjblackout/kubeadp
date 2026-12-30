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

/// Structured authentication outcome extracted from one line of a Claude Code
/// main-conversation transcript (`~/.claude/projects/<slug>/<session>.jsonl`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TranscriptAuthEvent {
    /// A structured API authentication failure (`isApiErrorMessage: true` with
    /// `authentication_failed` / `authentication_error` / `invalid_api_key` or
    /// HTTP status `401`).
    AuthError,
    /// A real non-error assistant answer, ending any prior signed-out state.
    Success,
}

/// Parses one JSONL line of a Claude Code transcript for structured
/// authentication events.
///
/// Only top-level entries of the main conversation (`isSidechain != true`) are
/// inspected. Text from users, normal assistant answers, tools, or sidechains
/// never triggers [`TranscriptAuthEvent::AuthError`].
pub fn parse_transcript_auth_event(line: &str) -> Option<TranscriptAuthEvent> {
    let trimmed = line.trim();
    if trimmed.is_empty() || !trimmed.starts_with('{') {
        return None;
    }
    let value: serde_json::Value = serde_json::from_str(trimmed).ok()?;
    if value.get("isSidechain").and_then(|v| v.as_bool()) == Some(true) {
        return None;
    }
    if value.get("type").and_then(|v| v.as_str()) != Some("assistant") {
        return None;
    }
    let is_api_error = value
        .get("isApiErrorMessage")
        .and_then(|v| v.as_bool())
        .unwrap_or(false);
    if is_api_error {
        let error_kind = value
            .get("error")
            .and_then(|v| v.as_str())
            .map(|s| s.to_ascii_lowercase());
        if matches!(
            error_kind.as_deref(),
            Some("authentication_failed" | "authentication_error" | "invalid_api_key")
        ) {
            return Some(TranscriptAuthEvent::AuthError);
        }
        let status = value
            .get("status")
            .or_else(|| value.get("statusCode"))
            .or_else(|| value.get("message").and_then(|m| m.get("status")))
            .and_then(|v| v.as_u64());
        if status == Some(401) {
            return Some(TranscriptAuthEvent::AuthError);
        }
        if let Some(parts) = value
            .get("message")
            .and_then(|m| m.get("content"))
            .and_then(|c| c.as_array())
        {
            for part in parts {
                if let Some(text) = part.get("text").and_then(|t| t.as_str()) {
                    let lower = text.trim_start().to_ascii_lowercase();
                    if lower.starts_with("failed to authenticate")
                        || lower.starts_with("api error: 401")
                        || lower.starts_with("invalid bearer token")
                        || lower.starts_with("oauth token has expired")
                    {
                        return Some(TranscriptAuthEvent::AuthError);
                    }
                }
            }
        }
        return None;
    }

    // A non-error assistant message with content ends a prior signed-out state.
    let has_content = value
        .get("message")
        .and_then(|m| m.get("content"))
        .and_then(|c| c.as_array())
        .is_some_and(|a| !a.is_empty());
    if has_content {
        return Some(TranscriptAuthEvent::Success);
    }
    None
}

/// A structured API error recorded in a Claude Code main transcript
/// (`isApiErrorMessage: true`): the engine's error kind and the HTTP status,
/// either of which may be absent. Used to classify an exit from a reliable
/// source instead of from free terminal text.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct TranscriptApiError {
    /// The engine's `error` kind, lowercased (`rate_limit`, `invalid_api_key`, ...).
    pub error_kind: Option<String>,
    /// The HTTP status (`status`, `statusCode` or `message.status`).
    pub status: Option<u64>,
}

/// Parses one transcript line into the API error it records. `None` for every
/// other line and for sidechains, as in [`parse_transcript_auth_event`].
pub fn parse_transcript_api_error(line: &str) -> Option<TranscriptApiError> {
    let value: serde_json::Value = serde_json::from_str(line.trim()).ok()?;
    if value.get("isSidechain").and_then(|v| v.as_bool()) == Some(true)
        || value.get("type").and_then(|v| v.as_str()) != Some("assistant")
        || value.get("isApiErrorMessage").and_then(|v| v.as_bool()) != Some(true)
    {
        return None;
    }
    Some(TranscriptApiError {
        error_kind: value
            .get("error")
            .and_then(|v| v.as_str())
            .map(|s| s.to_ascii_lowercase()),
        status: value
            .get("status")
            .or_else(|| value.get("statusCode"))
            .or_else(|| value.get("message").and_then(|m| m.get("status")))
            .and_then(|v| v.as_u64()),
    })
}

/// Incremental reader that watches newly appended complete lines of a Claude
/// Code transcript starting at the process start offset so pre-existing entries
/// are never re-evaluated.
#[derive(Debug, Clone)]
pub struct TranscriptAuthTracker {
    offset: u64,
    partial: Vec<u8>,
    pub auth_error: bool,
    /// The API error the conversation stands at; an answer after it clears it.
    pub api_error: Option<TranscriptApiError>,
}

impl TranscriptAuthTracker {
    /// Creates a tracker positioned at the current end of `path` (`0` if absent).
    pub fn at_end(path: &Path) -> Self {
        let offset = std::fs::metadata(path).map(|m| m.len()).unwrap_or(0);
        Self {
            offset,
            partial: Vec::new(),
            auth_error: false,
            api_error: None,
        }
    }

    /// Reads any newly appended complete lines from `path` and updates
    /// [`Self::auth_error`]. Returns `true` when `auth_error` transitioned to
    /// `true` during this poll.
    pub fn poll(&mut self, path: &Path) -> bool {
        use std::io::{Read as _, Seek as _, SeekFrom};
        let Ok(meta) = std::fs::metadata(path) else {
            return false;
        };
        let len = meta.len();
        if len < self.offset {
            // File was truncated or replaced; start from the beginning.
            self.offset = 0;
            self.partial.clear();
        }
        if len == self.offset {
            return false;
        }
        let Ok(mut file) = std::fs::File::open(path) else {
            return false;
        };
        if file.seek(SeekFrom::Start(self.offset)).is_err() {
            return false;
        }
        // Cap each incremental read to 4 MiB so a huge burst stays bounded.
        let mut buf = Vec::new();
        let to_read = (len - self.offset).min(4 * 1024 * 1024);
        if file.take(to_read).read_to_end(&mut buf).is_err() {
            return false;
        }
        self.offset += buf.len() as u64;
        self.partial.extend_from_slice(&buf);

        let was_error = self.auth_error;
        while let Some(nl) = self.partial.iter().position(|&b| b == b'\n') {
            let line_bytes: Vec<u8> = self.partial.drain(..=nl).collect();
            let line = String::from_utf8_lossy(&line_bytes);
            if let Some(error) = parse_transcript_api_error(&line) {
                self.api_error = Some(error);
            }
            match parse_transcript_auth_event(&line) {
                Some(TranscriptAuthEvent::AuthError) => self.auth_error = true,
                Some(TranscriptAuthEvent::Success) => {
                    self.auth_error = false;
                    self.api_error = None;
                }
                None => {}
            }
        }
        !was_error && self.auth_error
    }

    /// Switches the tracker to a new transcript file and resets the read offset
    /// to `0` so the entire new conversation is scanned.
    pub fn switch_to(&mut self, path: &Path) -> bool {
        self.offset = 0;
        self.partial.clear();
        self.auth_error = false;
        self.api_error = None;
        self.poll(path)
    }
}

/// Two transcripts written within this time do not tell which one is active.
const SAME_TIME: std::time::Duration = std::time::Duration::from_secs(1);

/// Outcome of scanning a session's project folder for the active main
/// transcript written after process start (for example after `/clear` or a
/// fork).
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ActiveTranscript {
    /// Keep watching the current transcript file.
    Unchanged,
    /// Exactly one newer main transcript file was identified.
    Switched {
        path: std::path::PathBuf,
        session_id: String,
    },
    /// Two or more candidate transcript files changed at the same time; the
    /// active conversation cannot be determined with certainty.
    Ambiguous,
}

/// Verifies that a transcript file's `sessionId` JSON field (when present on
/// any of its first lines) matches `expected_stem`. Returns `false` if a line
/// reports a different session id.
fn file_session_id_matches(path: &Path, expected_stem: &str) -> bool {
    use std::io::{BufRead as _, BufReader};
    let Ok(file) = std::fs::File::open(path) else {
        return false;
    };
    for line in BufReader::new(file).lines().take(20).flatten() {
        let trimmed = line.trim();
        if !trimmed.starts_with('{') {
            continue;
        }
        if let Ok(val) = serde_json::from_str::<serde_json::Value>(trimmed) {
            if let Some(sid) = val.get("sessionId").and_then(|v| v.as_str()) {
                return sid.trim() == expected_stem;
            }
        }
    }
    true
}

/// Scans only the direct children of `current`'s project directory (never
/// sub-agent subdirectories) for `*.jsonl` files started or modified at or
/// after `started_at`. A `previous` transcript counts again only when it was
/// written clearly later than the current one: the user went back to it.
pub fn discover_active_transcript(
    current: &Path,
    started_at: std::time::SystemTime,
    previous: &std::collections::HashSet<std::path::PathBuf>,
) -> ActiveTranscript {
    let Some(project_dir) = current.parent() else {
        return ActiveTranscript::Unchanged;
    };
    let Ok(entries) = std::fs::read_dir(project_dir) else {
        return ActiveTranscript::Unchanged;
    };
    let current_modified = std::fs::metadata(current).and_then(|m| m.modified()).ok();
    let mut new_cands: Vec<(std::path::PathBuf, String, std::time::SystemTime)> = Vec::new();
    for entry in entries.flatten() {
        let path = entry.path();
        if path == current {
            continue;
        }
        if path.extension().and_then(|e| e.to_str()) != Some("jsonl") {
            continue;
        }
        let Ok(meta) = entry.metadata() else {
            continue;
        };
        if !meta.is_file() {
            continue;
        }
        let Ok(modified) = meta.modified() else {
            continue;
        };
        if modified < started_at {
            continue;
        }
        if previous.contains(&path) && current_modified.is_some_and(|c| modified <= c + SAME_TIME) {
            continue;
        }
        let Some(stem) = path
            .file_stem()
            .and_then(|s| s.to_str())
            .filter(|s| !s.is_empty() && !s.contains('/') && !s.contains('\\'))
            .map(ToOwned::to_owned)
        else {
            continue;
        };
        if !file_session_id_matches(&path, &stem) {
            continue;
        }
        new_cands.push((path, stem, modified));
    }

    match new_cands.len() {
        0 => ActiveTranscript::Unchanged,
        1 => {
            let (path, session_id, _) = new_cands.remove(0);
            ActiveTranscript::Switched { path, session_id }
        }
        _ => {
            new_cands.sort_by_key(|c| std::cmp::Reverse(c.2));
            let gap = new_cands[0]
                .2
                .duration_since(new_cands[1].2)
                .unwrap_or_default();
            if gap <= SAME_TIME {
                ActiveTranscript::Ambiguous
            } else {
                let (path, session_id, _) = new_cands.remove(0);
                ActiveTranscript::Switched { path, session_id }
            }
        }
    }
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

    #[test]
    fn parse_transcript_auth_event_ignores_prose_tools_and_sidechains() {
        // User text mentioning auth errors must never match.
        let user = r#"{"type":"user","message":{"role":"user","content":[{"type":"text","text":"API Error: 401 authentication_failed OAuth token has expired"}]}}"#;
        assert_eq!(parse_transcript_auth_event(user), None);

        // Normal assistant answer quoting auth error text is a Success, not an error.
        let normal = r#"{"type":"assistant","isApiErrorMessage":false,"message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate: invalid_grant happens when expired"}]}}"#;
        assert_eq!(
            parse_transcript_auth_event(normal),
            Some(TranscriptAuthEvent::Success)
        );

        // Sidechain API error must be ignored.
        let sidechain = r#"{"type":"assistant","isSidechain":true,"isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate"}]}}"#;
        assert_eq!(parse_transcript_auth_event(sidechain), None);

        // Non-auth API error (e.g. rate limit) must be ignored.
        let rate_limit = r#"{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","status":429,"message":{"role":"assistant","content":[{"type":"text","text":"Rate limit exceeded"}]}}"#;
        assert_eq!(parse_transcript_auth_event(rate_limit), None);

        // Structured auth errors match.
        let err_kind = r#"{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Not signed in"}]}}"#;
        assert_eq!(
            parse_transcript_auth_event(err_kind),
            Some(TranscriptAuthEvent::AuthError)
        );
        let err_status = r#"{"type":"assistant","isApiErrorMessage":true,"status":401,"message":{"role":"assistant","content":[{"type":"text","text":"Unauthorized"}]}}"#;
        assert_eq!(
            parse_transcript_auth_event(err_status),
            Some(TranscriptAuthEvent::AuthError)
        );
        let err_text = r#"{"type":"assistant","isApiErrorMessage":true,"message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate. API Error: 401"}]}}"#;
        assert_eq!(
            parse_transcript_auth_event(err_text),
            Some(TranscriptAuthEvent::AuthError)
        );
    }

    #[test]
    fn tracker_keeps_the_api_error_the_run_ended_at() {
        use std::io::Write as _;
        let tmp = tempfile::tempdir().unwrap();
        let path = tmp.path().join("s.jsonl");
        let rate = r#"{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","status":429,"message":{"role":"assistant","content":[{"type":"text","text":"Rate limit exceeded"}]}}"#;
        let side = r#"{"type":"assistant","isSidechain":true,"isApiErrorMessage":true,"error":"overloaded_error","status":529}"#;
        let answer = r#"{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hello"}]}}"#;
        let mut f = std::fs::File::create(&path).unwrap();
        // An error of an earlier run says nothing about this one.
        writeln!(f, "{rate}").unwrap();
        let mut tracker = TranscriptAuthTracker::at_end(&path);
        tracker.poll(&path);
        assert_eq!(tracker.api_error, None);
        writeln!(f, "{side}").unwrap();
        tracker.poll(&path);
        assert_eq!(tracker.api_error, None);
        writeln!(f, "{rate}").unwrap();
        tracker.poll(&path);
        assert_eq!(
            tracker.api_error,
            Some(TranscriptApiError {
                error_kind: Some("rate_limit".to_string()),
                status: Some(429),
            })
        );
        // The conversation went on: the error is over.
        writeln!(f, "{answer}").unwrap();
        tracker.poll(&path);
        assert_eq!(tracker.api_error, None);
    }

    #[test]
    fn transcript_auth_tracker_ignores_old_entries_and_clears_on_success() {
        use std::io::Write as _;
        let tmp = tempfile::tempdir().unwrap();
        let path = tmp.path().join("s.jsonl");
        let err_line = r#"{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate"}]}}"#;
        let ok_line = r#"{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Hello"}]}}"#;

        // Pre-existing error before process start is ignored.
        std::fs::write(&path, format!("{err_line}\n")).unwrap();
        let mut tracker = TranscriptAuthTracker::at_end(&path);
        assert!(!tracker.poll(&path));
        assert!(!tracker.auth_error);

        // Appended error triggers auth_error.
        let mut f = std::fs::OpenOptions::new()
            .append(true)
            .open(&path)
            .unwrap();
        writeln!(f, "{err_line}").unwrap();
        assert!(tracker.poll(&path));
        assert!(tracker.auth_error);

        // Subsequent real assistant answer clears auth_error.
        writeln!(f, "{ok_line}").unwrap();
        assert!(!tracker.poll(&path));
        assert!(!tracker.auth_error);
    }

    #[test]
    fn discover_active_transcript_follows_clear_ignores_subagents_and_detects_ambiguity() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path();
        let started_at = std::time::SystemTime::now() - std::time::Duration::from_secs(2);
        let initial = dir.join("old-sid.jsonl");
        std::fs::write(
            &initial,
            "{\"type\":\"system\",\"sessionId\":\"old-sid\"}\n",
        )
        .unwrap();

        // Sub-agent transcript in a nested directory must be ignored.
        let sub_dir = dir.join("old-sid").join("subagents");
        std::fs::create_dir_all(&sub_dir).unwrap();
        std::fs::write(
            sub_dir.join("sub-sid.jsonl"),
            "{\"type\":\"assistant\",\"isApiErrorMessage\":true,\"error\":\"authentication_failed\",\"sessionId\":\"sub-sid\"}\n",
        )
        .unwrap();
        let empty = std::collections::HashSet::new();
        assert_eq!(
            discover_active_transcript(&initial, started_at, &empty),
            ActiveTranscript::Unchanged
        );

        // File with mismatched sessionId must be ignored.
        let mismatched = dir.join("wrong-name.jsonl");
        std::fs::write(
            &mismatched,
            "{\"type\":\"system\",\"sessionId\":\"other-sid\"}\n",
        )
        .unwrap();
        assert_eq!(
            discover_active_transcript(&initial, started_at, &empty),
            ActiveTranscript::Unchanged
        );
        std::fs::remove_file(&mismatched).unwrap();

        // Single new main transcript after /clear is selected.
        let cleared = dir.join("new-sid.jsonl");
        std::fs::write(
            &cleared,
            "{\"type\":\"assistant\",\"isApiErrorMessage\":true,\"error\":\"authentication_failed\",\"sessionId\":\"new-sid\"}\n",
        )
        .unwrap();
        assert_eq!(
            discover_active_transcript(&initial, started_at, &empty),
            ActiveTranscript::Switched {
                path: cleared.clone(),
                session_id: "new-sid".to_string(),
            }
        );

        // Switching the tracker reads the new file from offset 0.
        let mut tracker = TranscriptAuthTracker::at_end(&initial);
        assert!(tracker.switch_to(&cleared));
        assert!(tracker.auth_error);

        // Never ping-pong back to the previous transcript.
        let mut previous = std::collections::HashSet::new();
        previous.insert(initial.clone());
        assert_eq!(
            discover_active_transcript(&cleared, started_at, &previous),
            ActiveTranscript::Unchanged
        );

        // Back to the previous conversation: it is written again, later.
        std::fs::File::options()
            .write(true)
            .open(&initial)
            .unwrap()
            .set_modified(std::time::SystemTime::now() + std::time::Duration::from_secs(5))
            .unwrap();
        assert_eq!(
            discover_active_transcript(&cleared, started_at, &previous),
            ActiveTranscript::Switched {
                path: initial.clone(),
                session_id: "old-sid".to_string(),
            }
        );

        // Two candidates modified at the same time -> Ambiguous.
        let second = dir.join("fork-sid.jsonl");
        std::fs::write(
            &second,
            "{\"type\":\"system\",\"sessionId\":\"fork-sid\"}\n",
        )
        .unwrap();
        assert_eq!(
            discover_active_transcript(&initial, started_at, &empty),
            ActiveTranscript::Ambiguous
        );
    }
}
