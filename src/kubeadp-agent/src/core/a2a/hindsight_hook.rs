// Copyright Contributors to the kubeadp project

//! Per-turn Hindsight session memory driven by the engine hooks.
//!
//! All three engines share the same recall and save functions
//! ([`recall_for_turn_once`] and [`save_turn_end_once`]); only reading the
//! real user prompt and final assistant answer differs per engine:
//! - Claude Code: `UserPromptSubmit` (`{"prompt": ...}`) and `Stop`
//!   (`{"last_assistant_message": ...}`) on stdin.
//! - OpenCode: the harness plugin's `context` hook sends the newest real user
//!   message on stdin to `a2a-hook turn-start` (`{"message_id": ..., "text":
//!   ...}`) and its `experimental.idle` hook sends the final assistant answer
//!   to `a2a-hook turn-end` (`{"message_id": ..., "text": ...}`).
//! - Antigravity: `PreInvocation` and `Stop` read the conversation transcript
//!   at `$HOME/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl`
//!   (where user prompts are `source: "USER_EXPLICIT"`, `type: "USER_INPUT"`
//!   wrapped in `<USER_REQUEST>` and final answers are `source: "MODEL"`,
//!   `type: "PLANNER_RESPONSE"` with non-null string `content`).
//!
//! A turn that holds only messages from other agents (an A2A frame or a
//! synthetic message with `metadata.source == "a2a"`) neither recalls memory
//! nor saves a turn. Recalled `<recalled-context>` blocks are stripped before
//! querying or saving so recalled text is never saved again as user text.

use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};

use serde::Deserialize;

use crate::core::a2a::local_api::MAX_MEMORY_TEXT_CHARS;
use crate::core::a2a::receive::SocketInbox;

/// The largest single hook payload accepted from an engine (a user prompt or an
/// assistant message). Bounding the read keeps a misbehaving hook from making
/// us buffer unbounded input, while staying large enough that a real payload
/// always parses as JSON (a payload cut mid-way would be dropped as invalid).
const MAX_HOOK_INPUT_BYTES: usize = 4 * 1024 * 1024;

/// The largest single text value (a prompt or an assistant message) kept from a
/// hook payload. The JSON is read whole (see [`MAX_HOOK_INPUT_BYTES`]); only the
/// consumed text value is cut, so recall and save never see an unbounded string.
const MAX_HOOK_TEXT_CHARS: usize = MAX_MEMORY_TEXT_CHARS;

const RECALLED_OPEN: &str = "<recalled-context>";
const RECALLED_CLOSE: &str = "</recalled-context>";
const USER_REQ_OPEN: &str = "<USER_REQUEST>";
const USER_REQ_CLOSE: &str = "</USER_REQUEST>";

/// The Claude Code `UserPromptSubmit` payload field we consume.
#[derive(Debug, Deserialize)]
struct UserPromptSubmitPayload {
    prompt: Option<String>,
}

/// The Claude Code / Antigravity `Stop` payload fields we consume.
#[derive(Debug, Default, Deserialize)]
struct StopPayload {
    last_assistant_message: Option<String>,
    transcript_path: Option<String>,
    #[serde(rename = "transcriptPath")]
    transcript_path_camel: Option<String>,
    conversation_id: Option<String>,
    #[serde(rename = "conversationId")]
    conversation_id_camel: Option<String>,
}

/// The OpenCode plugin `turn-start` / `turn-end` payload fields.
#[derive(Debug, Deserialize)]
struct OpenCodeTurnPayload {
    #[serde(default)]
    message_id: Option<String>,
    #[serde(default)]
    text: String,
}

/// Latest real user turn parsed from an Antigravity `transcript.jsonl`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AntigravityTurn {
    pub user_step_index: u64,
    pub user_text: String,
    pub assistant_text: Option<String>,
}

/// Removes any `<recalled-context>...</recalled-context>` blocks so recalled
/// memory is never queried or saved again as user text.
pub fn strip_recalled_context(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(start) = rest.find(RECALLED_OPEN) {
        out.push_str(&rest[..start]);
        let after_open = &rest[start + RECALLED_OPEN.len()..];
        if let Some(end) = after_open.find(RECALLED_CLOSE) {
            rest = &after_open[end + RECALLED_CLOSE.len()..];
        } else {
            rest = "";
            break;
        }
    }
    out.push_str(rest);
    out.trim().to_string()
}

/// Whether the prompt text is real user text: neither empty nor an A2A frame
/// (the framed delivery of a message from another agent).
pub fn is_user_text(text: &str) -> bool {
    let cleaned = strip_recalled_context(text);
    let t = cleaned.trim();
    if t.is_empty() {
        return false;
    }
    !t.starts_with("--- BEGIN CONTENT (") && !t.starts_with("--- A2A INCOMING MESSAGE")
}

/// True when per-turn Hindsight sync is switched on for this session.
fn turn_sync_enabled() -> bool {
    std::env::var("AGENT_RUN_HINDSIGHT_TURN_SYNC")
        .map(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
        .unwrap_or(false)
}

/// Returns the session's delivery socket client when `KUBEADP_A2A_LOCAL_SOCKET`
/// is set. Logs a single warning when per-turn sync is on and the socket env
/// var is missing.
fn memory_socket() -> Option<SocketInbox> {
    static WARNED_MISSING_SOCKET: std::sync::atomic::AtomicBool =
        std::sync::atomic::AtomicBool::new(false);
    match SocketInbox::from_socket_env() {
        Some(sock) => Some(sock),
        None => {
            if !WARNED_MISSING_SOCKET.swap(true, std::sync::atomic::Ordering::Relaxed) {
                tracing::warn!(
                    component = "hindsight-hook",
                    "per-turn session memory is enabled but KUBEADP_A2A_LOCAL_SOCKET is not set; skipping session memory"
                );
            }
            None
        }
    }
}

/// Reads a bounded JSON payload from a reader. The read is capped with
/// `Read::take` so an oversized stream is never buffered unboundedly, while a
/// real payload always arrives whole and parses as JSON. Returns the trimmed
/// payload text, or None when there is nothing usable.
fn read_payload<R: Read>(reader: R) -> Option<String> {
    let mut text = String::new();
    reader
        .take(MAX_HOOK_INPUT_BYTES as u64)
        .read_to_string(&mut text)
        .ok()?;
    let trimmed = text.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}

fn truncate_chars(text: &str) -> String {
    text.chars().take(MAX_HOOK_TEXT_CHARS).collect()
}

/// Shared recall entry point for all engines. Strips `<recalled-context>`
/// blocks, rejects empty or A2A-framed text, sends the turn to the host
/// supervisor over the session's delivery socket, and never blocks or fails
/// the hook on memory errors.
pub fn recall_for_turn_once(turn_key: Option<&str>, raw_user_text: &str) -> Option<String> {
    if !turn_sync_enabled() {
        return None;
    }
    let cleaned = truncate_chars(&strip_recalled_context(raw_user_text));
    if !is_user_text(&cleaned) {
        return None;
    }
    let sock = memory_socket()?;
    match sock.memory_turn_start(turn_key, &cleaned) {
        Ok(recalled) => recalled,
        Err(err) => {
            tracing::warn!(
                component = "hindsight-hook",
                error = %err,
                "failed to recall session memory over delivery socket (continuing)"
            );
            None
        }
    }
}

/// Shared end-of-turn save entry point for all engines. Sends the final
/// assistant answer to the host supervisor over the session's delivery socket
/// and never blocks or fails the hook on memory errors.
pub fn save_turn_end_once(turn_key: Option<&str>, raw_assistant_text: &str) {
    if !turn_sync_enabled() {
        return;
    }
    let assistant = truncate_chars(raw_assistant_text);
    if assistant.trim().is_empty() {
        return;
    }
    let Some(sock) = memory_socket() else {
        return;
    };
    if let Err(err) = sock.memory_turn_end(turn_key, &assistant) {
        tracing::warn!(
            component = "hindsight-hook",
            error = %err,
            "failed to save session turn memory over delivery socket (continuing)"
        );
    }
}

/// Handles the Claude Code `UserPromptSubmit` hook. Reads the real user prompt
/// from the given reader, recalls Hindsight memory for it and returns the
/// `hookSpecificOutput` JSON to print (or None when nothing should be printed).
pub fn handle_user_prompt_submit<R: Read>(reader: R) -> Option<serde_json::Value> {
    if !turn_sync_enabled() {
        return None;
    }
    let payload = read_payload(reader)?;
    let parsed: UserPromptSubmitPayload = serde_json::from_str(&payload).ok()?;
    let prompt = parsed.prompt.unwrap_or_default();
    let recalled = recall_for_turn_once(None, &prompt)?;
    Some(serde_json::json!({
        "hookSpecificOutput": {
            "hookEventName": "UserPromptSubmit",
            "additionalContext": recalled,
        }
    }))
}

/// Handles the Claude Code `Stop` hook: reads the final assistant message from
/// the given reader and records the end-of-turn Hindsight segment.
pub fn handle_stop<R: Read>(reader: R) {
    if !turn_sync_enabled() {
        return;
    }
    let Some(payload) = read_payload(reader) else {
        return;
    };
    let Ok(parsed) = serde_json::from_str::<StopPayload>(&payload) else {
        return;
    };
    let assistant = parsed.last_assistant_message.unwrap_or_default();
    save_turn_end_once(None, &assistant);
}

/// Handles the OpenCode plugin `turn-start` hook: reads `{message_id?, text}`
/// on stdin and returns the `<recalled-context>` block (once per `message_id`).
pub fn handle_opencode_turn_start<R: Read>(reader: R) -> Option<String> {
    if !turn_sync_enabled() {
        return None;
    }
    let payload = read_payload(reader)?;
    let parsed: OpenCodeTurnPayload = serde_json::from_str(&payload).ok()?;
    let key = parsed
        .message_id
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty());
    recall_for_turn_once(key, &parsed.text)
}

/// Handles the OpenCode plugin `turn-end` hook: reads `{message_id?, text}`
/// on stdin and saves the final assistant answer for that user turn.
pub fn handle_opencode_turn_end<R: Read>(reader: R) {
    if !turn_sync_enabled() {
        return;
    }
    let Some(payload) = read_payload(reader) else {
        return;
    };
    let Ok(parsed) = serde_json::from_str::<OpenCodeTurnPayload>(&payload) else {
        return;
    };
    let key = parsed
        .message_id
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty());
    save_turn_end_once(key, &parsed.text);
}

/// Extracts the real prompt text from an Antigravity `USER_INPUT` content
/// string (inside `<USER_REQUEST>...</USER_REQUEST>` when present).
pub fn extract_user_request(content: &str) -> Option<String> {
    let raw = if let Some(start) = content.find(USER_REQ_OPEN) {
        let after = &content[start + USER_REQ_OPEN.len()..];
        if let Some(end) = after.find(USER_REQ_CLOSE) {
            &after[..end]
        } else {
            after
        }
    } else {
        content
    };
    let cleaned = strip_recalled_context(raw);
    if cleaned.is_empty() {
        None
    } else {
        Some(cleaned)
    }
}

/// Parses an Antigravity `transcript.jsonl` and returns the latest real user
/// turn (`USER_EXPLICIT`/`USER_INPUT`) together with the latest final assistant
/// answer (`MODEL`/`PLANNER_RESPONSE` with non-empty string `content`) after it.
pub fn parse_antigravity_transcript_latest_turn(jsonl: &str) -> Option<AntigravityTurn> {
    let mut latest_user: Option<(u64, String)> = None;
    let mut latest_assistant: Option<(u64, String)> = None;

    for line in jsonl.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        let Ok(obj) = serde_json::from_str::<serde_json::Value>(trimmed) else {
            continue;
        };
        let source = obj.get("source").and_then(|v| v.as_str()).unwrap_or("");
        let kind = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
        let step_index = obj.get("step_index").and_then(|v| v.as_u64()).unwrap_or(0);

        if source == "USER_EXPLICIT" && kind == "USER_INPUT" {
            let content = obj.get("content").and_then(|v| v.as_str()).unwrap_or("");
            if let Some(user_text) = extract_user_request(content) {
                if is_user_text(&user_text) {
                    latest_user = Some((step_index, user_text));
                    latest_assistant = None;
                }
            }
        } else if source == "MODEL" && kind == "PLANNER_RESPONSE" {
            if let Some(content) = obj.get("content").and_then(|v| v.as_str()) {
                let text = content.trim();
                if !text.is_empty() {
                    if let Some((user_step, _)) = &latest_user {
                        if step_index > *user_step {
                            latest_assistant = Some((step_index, text.to_string()));
                        }
                    }
                }
            }
        }
    }

    let (user_step_index, user_text) = latest_user?;
    Some(AntigravityTurn {
        user_step_index,
        user_text,
        assistant_text: latest_assistant.map(|(_, t)| t),
    })
}

fn antigravity_brain_dir() -> Option<PathBuf> {
    let home = std::env::var_os("HOME")?;
    Some(
        PathBuf::from(home)
            .join(".gemini")
            .join("antigravity-cli")
            .join("brain"),
    )
}

fn path_under_brain(path: &Path) -> Option<PathBuf> {
    let brain = antigravity_brain_dir()?;
    let canon_brain = fs::canonicalize(&brain).ok()?;
    let canon_path = fs::canonicalize(path).ok()?;
    if canon_path.starts_with(&canon_brain) && canon_path.is_file() {
        Some(canon_path)
    } else {
        tracing::warn!(
            component = "hindsight-hook",
            path = %path.display(),
            "ignoring antigravity transcript path outside brain directory"
        );
        None
    }
}

fn transcript_path_for_conv(conv_id: &str) -> Option<PathBuf> {
    let trimmed = conv_id.trim();
    if trimmed.is_empty()
        || trimmed.contains('/')
        || trimmed.contains('\\')
        || trimmed.contains("..")
    {
        return None;
    }
    let path = antigravity_brain_dir()?
        .join(trimmed)
        .join(".system_generated")
        .join("logs")
        .join("transcript.jsonl");
    path_under_brain(&path)
}

fn conv_id_from_transcript_path(path: &Path) -> Option<String> {
    let brain = fs::canonicalize(antigravity_brain_dir()?).ok()?;
    let rel = path.strip_prefix(&brain).ok()?;
    let first = rel.components().next()?;
    let name = first.as_os_str().to_str()?.trim();
    if name.is_empty() {
        None
    } else {
        Some(name.to_string())
    }
}

fn find_antigravity_transcript(payload: Option<&StopPayload>) -> Option<(String, PathBuf)> {
    if let Some(p) = payload {
        for candidate in [
            p.transcript_path.as_deref(),
            p.transcript_path_camel.as_deref(),
        ]
        .into_iter()
        .flatten()
        {
            let path = PathBuf::from(candidate.trim());
            if let Some(verified) = path_under_brain(&path) {
                if let Some(conv_id) = conv_id_from_transcript_path(&verified) {
                    return Some((conv_id, verified));
                }
            }
        }
        for conv in [
            p.conversation_id.as_deref(),
            p.conversation_id_camel.as_deref(),
        ]
        .into_iter()
        .flatten()
        {
            if let Some(path) = transcript_path_for_conv(conv) {
                return Some((conv.trim().to_string(), path));
            }
        }
    }
    if let Ok(conv) = std::env::var("KUBEADP_CONVERSATION_ID") {
        if let Some(path) = transcript_path_for_conv(&conv) {
            return Some((conv.trim().to_string(), path));
        }
    }
    tracing::warn!(
        component = "hindsight-hook",
        "no antigravity conversation id or valid transcript path provided; skipping session memory"
    );
    None
}

fn read_antigravity_latest_turn(
    payload: Option<&StopPayload>,
) -> Option<(String, AntigravityTurn)> {
    let (conv_id, path) = find_antigravity_transcript(payload)?;
    let content = fs::read_to_string(&path).ok()?;
    let turn = parse_antigravity_transcript_latest_turn(&content)?;
    Some((conv_id, turn))
}

fn antigravity_turn_key(conv_id: &str, step_index: u64) -> String {
    format!("agy:{conv_id}:step:{step_index}")
}

/// Handles the Antigravity `PreInvocation` hook: finds the newest real user
/// prompt in `transcript.jsonl` and recalls memory once per conversation step.
pub fn handle_antigravity_pre_invocation<R: Read>(reader: R) -> Option<String> {
    if !turn_sync_enabled() {
        return None;
    }
    let payload: Option<StopPayload> =
        read_payload(reader).and_then(|raw| serde_json::from_str(&raw).ok());
    let (conv_id, turn) = read_antigravity_latest_turn(payload.as_ref())?;
    let key = antigravity_turn_key(&conv_id, turn.user_step_index);
    recall_for_turn_once(Some(&key), &turn.user_text)
}

/// Handles the Antigravity `Stop` hook: reads the final assistant answer from
/// the hook payload or `transcript.jsonl` and saves it once for the latest
/// real user step in that conversation.
pub fn handle_antigravity_stop<R: Read>(reader: R) {
    if !turn_sync_enabled() {
        return;
    }
    let payload: Option<StopPayload> =
        read_payload(reader).and_then(|raw| serde_json::from_str(&raw).ok());
    let Some((conv_id, turn)) = read_antigravity_latest_turn(payload.as_ref()) else {
        return;
    };
    let assistant = payload
        .as_ref()
        .and_then(|p| p.last_assistant_message.as_deref())
        .filter(|s| !s.trim().is_empty())
        .or(turn.assistant_text.as_deref());
    let Some(assistant) = assistant else {
        return;
    };
    let key = antigravity_turn_key(&conv_id, turn.user_step_index);
    save_turn_end_once(Some(&key), assistant);
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;
    use std::net::TcpListener;
    use std::time::{Duration, Instant};
    use tempfile::TempDir;

    use crate::core::a2a::delivery_sock::DeliverySocket;
    use crate::core::a2a::testenv;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use crate::orchestrate::session::SessionMemorySink;

    fn start_test_socket(
        state_root: &Path,
        session_id: &str,
        url: &str,
    ) -> (DeliverySocket, String) {
        let memory = Box::new(SessionMemorySink::new_for_test(
            state_root.to_path_buf(),
            session_id.to_string(),
            Some("bank-a".to_string()),
            true,
            Some(url.to_string()),
            Some("test-key".to_string()),
            std::sync::Arc::new(crate::orchestrate::session::TurnState::new()),
        ));
        let sock = DeliverySocket::bind(state_root, session_id, None, String::new(), Some(memory))
            .unwrap();
        let path = sock.path().to_string_lossy().to_string();
        (sock, path)
    }

    fn wait_for_retain(mock: &HindsightMock, min_count: usize) {
        let deadline = Instant::now() + Duration::from_secs(3);
        while Instant::now() < deadline {
            let count = mock
                .recorded()
                .iter()
                .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
                .count();
            if count >= min_count {
                return;
            }
            std::thread::sleep(Duration::from_millis(20));
        }
    }

    fn start_test_mock() -> (HindsightMock, String) {
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories/recall",
            MockResponse::with(
                200,
                r#"{"results":[{"id":"m-hook","text":"Hooked memory"}]}"#,
            ),
        );
        (mock, url)
    }

    fn write_transcript(home: &Path, conv_id: &str, lines: &[serde_json::Value]) -> PathBuf {
        let logs = home
            .join(".gemini")
            .join("antigravity-cli")
            .join("brain")
            .join(conv_id)
            .join(".system_generated")
            .join("logs");
        fs::create_dir_all(&logs).unwrap();
        let path = logs.join("transcript.jsonl");
        let mut f = fs::File::create(&path).unwrap();
        for l in lines {
            writeln!(f, "{l}").unwrap();
        }
        path
    }

    #[test]
    fn strip_recalled_context_removes_blocks() {
        let raw = "hello\n<recalled-context>\nold secret memory\n</recalled-context>\nworld";
        assert_eq!(strip_recalled_context(raw), "hello\n\nworld");
        assert!(!is_user_text(
            "<recalled-context>\nonly memory\n</recalled-context>"
        ));
    }

    #[test]
    fn user_prompt_submit_uses_real_prompt_from_stdin() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();
        let (_sock, sock_path) = start_test_socket(&state_root, "hook-sess", &url);

        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let out = {
            let _guard = testenv::Guard::set(&env);
            let recalled =
                handle_user_prompt_submit(r#"{"prompt":"the user typed this"}"#.as_bytes());
            handle_stop(r#"{"last_assistant_message":"claude final answer"}"#.as_bytes());
            recalled
        };
        let out = out.expect("recall returned hook output");
        assert!(
            out.to_string().contains("Hooked memory"),
            "recalled memory must reach the hook output, got: {out}"
        );
        wait_for_retain(&mock, 1);
        let reqs = mock.recorded();
        let recall = reqs
            .iter()
            .find(|r| r.path.ends_with("/memories/recall"))
            .expect("recall request recorded");
        assert!(recall.body.contains("the user typed this"));
        let retain = reqs
            .iter()
            .find(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .expect("retain request recorded");
        assert!(retain.body.contains("the user typed this"));
        assert!(retain.body.contains("claude final answer"));
        assert!(!retain.body.contains("Hooked memory"));
    }

    #[test]
    fn a2a_only_prompt_triggers_no_recall() {
        let (mock, url) = start_test_mock();
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (_sock, sock_path) = start_test_socket(&state_root, "hook-sess", &url);
        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let out = {
            let _guard = testenv::Guard::set(&env);
            handle_user_prompt_submit(
                r#"{"prompt":"--- A2A INCOMING MESSAGE (abc) ---\ncontent"}"#.as_bytes(),
            )
        };
        assert!(out.is_none());
        assert!(mock.recorded().is_empty());
    }

    #[test]
    fn opencode_turn_lifecycle_recalls_once_saves_real_turn_and_skips_recalled_text() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();
        let (_sock, sock_path) = start_test_socket(&state_root, "oc-sess", &url);

        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let (first, repeat, a2a_only) = {
            let _guard = testenv::Guard::set(&env);
            let p1 = r#"{"message_id":"msg_1","text":"first opencode prompt\n<recalled-context>\nstale memory\n</recalled-context>"}"#;
            let first = handle_opencode_turn_start(p1.as_bytes());
            // Second model call in the same turn must not recall again.
            let repeat = handle_opencode_turn_start(p1.as_bytes());
            handle_opencode_turn_end(
                r#"{"message_id":"msg_1","text":"opencode answer one"}"#.as_bytes(),
            );
            // A2A-only turn neither recalls nor saves.
            let a2a = handle_opencode_turn_start(
                r#"{"message_id":"msg_a2a","text":"--- A2A INCOMING MESSAGE (x) ---\nping"}"#
                    .as_bytes(),
            );
            handle_opencode_turn_end(
                r#"{"message_id":"msg_a2a","text":"should not be saved"}"#.as_bytes(),
            );
            (first, repeat, a2a)
        };

        assert!(first.unwrap().contains("Hooked memory"));
        assert!(repeat.is_none());
        assert!(a2a_only.is_none());

        wait_for_retain(&mock, 1);
        let reqs = mock.recorded();
        let recalls: Vec<_> = reqs
            .iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .collect();
        assert_eq!(recalls.len(), 1, "must recall once per user message");
        assert!(recalls[0].body.contains("first opencode prompt"));
        assert!(!recalls[0].body.contains("stale memory"));

        let retains: Vec<_> = reqs
            .iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert_eq!(retains.len(), 1);
        assert!(retains[0].body.contains("first opencode prompt"));
        assert!(retains[0].body.contains("opencode answer one"));
        assert!(!retains[0].body.contains("stale memory"));
        assert!(!retains[0].body.contains("should not be saved"));
    }

    #[test]
    fn antigravity_hooks_parse_transcript_dedupe_recall_and_save_final_answer() {
        let dir = TempDir::new().unwrap();
        let home = dir.path().join("home");
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();

        // Synthetic transcript mirroring the real agy schema with all text replaced.
        let path = write_transcript(
            &home,
            "conv-test",
            &[
                serde_json::json!({
                    "step_index": 0,
                    "source": "USER_EXPLICIT",
                    "type": "USER_INPUT",
                    "status": "DONE",
                    "content": "<USER_REQUEST>\nfirst agy question\n<recalled-context>\nold mem\n</recalled-context>\n</USER_REQUEST>"
                }),
                serde_json::json!({
                    "step_index": 1,
                    "source": "SYSTEM",
                    "type": "SYSTEM_MESSAGE",
                    "status": "DONE",
                    "content": "system notice"
                }),
                serde_json::json!({
                    "step_index": 2,
                    "source": "MODEL",
                    "type": "PLANNER_RESPONSE",
                    "status": "DONE",
                    "content": null,
                    "tool_calls": [{"name": "read_file"}]
                }),
                serde_json::json!({
                    "step_index": 3,
                    "source": "MODEL",
                    "type": "PLANNER_RESPONSE",
                    "status": "DONE",
                    "content": "agy final answer one"
                }),
            ],
        );

        let payload = serde_json::json!({
            "conversation_id": "conv-test",
            "transcript_path": path.to_string_lossy(),
        })
        .to_string();

        let (_sock, sock_path) = start_test_socket(&state_root, "agy-sess", &url);

        let env = [
            ("HOME", Some(home.to_str().unwrap())),
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let (r1, r2) = {
            let _guard = testenv::Guard::set(&env);
            let r1 = handle_antigravity_pre_invocation(payload.as_bytes());
            // Second model call in the same step must not recall again.
            let r2 = handle_antigravity_pre_invocation(payload.as_bytes());
            handle_antigravity_stop(payload.as_bytes());
            // Duplicate Stop must not double-save.
            handle_antigravity_stop(payload.as_bytes());
            (r1, r2)
        };

        assert!(r1.unwrap().contains("Hooked memory"));
        assert!(r2.is_none());

        wait_for_retain(&mock, 1);
        let reqs = mock.recorded();
        let recalls: Vec<_> = reqs
            .iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .collect();
        assert_eq!(recalls.len(), 1);
        assert!(recalls[0].body.contains("first agy question"));
        assert!(!recalls[0].body.contains("old mem"));

        let retains: Vec<_> = reqs
            .iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert_eq!(retains.len(), 1);
        assert!(retains[0].body.contains("first agy question"));
        assert!(retains[0].body.contains("agy final answer one"));
        assert!(!retains[0].body.contains("old mem"));
    }

    #[test]
    fn hanging_memory_server_does_not_hold_up_hook() {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let url = format!("http://{addr}");
        std::thread::spawn(move || {
            if let Ok((stream, _)) = listener.accept() {
                std::thread::sleep(Duration::from_secs(5));
                drop(stream);
            }
        });

        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (_sock, sock_path) = start_test_socket(&state_root, "hang-sess", &url);
        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("AGENT_RUN_HINDSIGHT_RECALL_TIMEOUT_MS", Some("150")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let start = Instant::now();
        let out = {
            let _guard = testenv::Guard::set(&env);
            handle_opencode_turn_start(r#"{"message_id":"m1","text":"hello"}"#.as_bytes())
        };
        let elapsed = start.elapsed();
        assert!(out.is_none());
        assert!(
            elapsed < Duration::from_secs(2),
            "hanging memory server held up hook for {elapsed:?}"
        );
    }

    #[test]
    fn antigravity_never_falls_back_to_other_conversation_and_rejects_outside_paths() {
        let dir = TempDir::new().unwrap();
        let home = dir.path().join("home");
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();

        // Older conversation owned by this hook invocation.
        let older_path = write_transcript(
            &home,
            "conv-older",
            &[serde_json::json!({
                "step_index": 0,
                "source": "USER_EXPLICIT",
                "type": "USER_INPUT",
                "status": "DONE",
                "content": "<USER_REQUEST>older own prompt</USER_REQUEST>"
            })],
        );
        std::thread::sleep(Duration::from_millis(20));
        // Newer conversation belonging to another session.
        let _newer_path = write_transcript(
            &home,
            "conv-newer",
            &[serde_json::json!({
                "step_index": 0,
                "source": "USER_EXPLICIT",
                "type": "USER_INPUT",
                "status": "DONE",
                "content": "<USER_REQUEST>other session secret prompt</USER_REQUEST>"
            })],
        );

        // Transcript outside brain/.
        let outside_path = dir.path().join("outside-transcript.jsonl");
        fs::write(
            &outside_path,
            serde_json::json!({
                "step_index": 0,
                "source": "USER_EXPLICIT",
                "type": "USER_INPUT",
                "status": "DONE",
                "content": "<USER_REQUEST>outside prompt</USER_REQUEST>"
            })
            .to_string(),
        )
        .unwrap();

        let (_sock, sock_path) = start_test_socket(&state_root, "agy-isolation", &url);

        let env = [
            ("HOME", Some(home.to_str().unwrap())),
            ("KUBEADP_CONVERSATION_ID", None),
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let (without_id, outside, with_older) = {
            let _guard = testenv::Guard::set(&env);
            let without_id = handle_antigravity_pre_invocation(b"{}" as &[u8]);
            let outside_payload =
                serde_json::json!({ "transcriptPath": outside_path.to_string_lossy() }).to_string();
            let outside = handle_antigravity_pre_invocation(outside_payload.as_bytes());
            let older_payload = serde_json::json!({ "conversationId": "conv-older" }).to_string();
            let with_older = handle_antigravity_pre_invocation(older_payload.as_bytes());
            (without_id, outside, with_older)
        };

        assert!(
            without_id.is_none(),
            "missing id must not use newest transcript"
        );
        assert!(outside.is_none(), "path outside brain must be rejected");
        assert!(with_older.unwrap().contains("Hooked memory"));
        assert!(older_path.is_file());

        let recalls: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .collect();
        assert_eq!(recalls.len(), 1);
        assert!(recalls[0].body.contains("older own prompt"));
        assert!(!recalls[0].body.contains("other session secret prompt"));
        assert!(!recalls[0].body.contains("outside prompt"));
    }

    #[test]
    fn antigravity_turn_key_includes_conversation_id() {
        let dir = TempDir::new().unwrap();
        let home = dir.path().join("home");
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();

        // Two distinct conversations in the same session, both starting at step_index 0.
        write_transcript(
            &home,
            "conv-one",
            &[
                serde_json::json!({
                    "step_index": 0,
                    "source": "USER_EXPLICIT",
                    "type": "USER_INPUT",
                    "status": "DONE",
                    "content": "<USER_REQUEST>conv one question</USER_REQUEST>"
                }),
                serde_json::json!({
                    "step_index": 1,
                    "source": "MODEL",
                    "type": "PLANNER_RESPONSE",
                    "status": "DONE",
                    "content": "conv one answer"
                }),
            ],
        );
        write_transcript(
            &home,
            "conv-two",
            &[
                serde_json::json!({
                    "step_index": 0,
                    "source": "USER_EXPLICIT",
                    "type": "USER_INPUT",
                    "status": "DONE",
                    "content": "<USER_REQUEST>conv two question</USER_REQUEST>"
                }),
                serde_json::json!({
                    "step_index": 1,
                    "source": "MODEL",
                    "type": "PLANNER_RESPONSE",
                    "status": "DONE",
                    "content": "conv two answer"
                }),
            ],
        );

        let (_sock, sock_path) = start_test_socket(&state_root, "agy-shared-sess", &url);

        let env = [
            ("HOME", Some(home.to_str().unwrap())),
            ("KUBEADP_CONVERSATION_ID", None),
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let p1 = serde_json::json!({ "conversationId": "conv-one" }).to_string();
        let p2 = serde_json::json!({ "conversationId": "conv-two" }).to_string();
        {
            let _guard = testenv::Guard::set(&env);
            let r1 = handle_antigravity_pre_invocation(p1.as_bytes());
            assert!(r1.is_some(), "conv-one step 0 must recall");
            handle_antigravity_stop(p1.as_bytes());

            // Same step_index 0 in a new conversation must still recall and save.
            let _r2 = handle_antigravity_pre_invocation(p2.as_bytes());
            handle_antigravity_stop(p2.as_bytes());
        }

        let recalls: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.path.ends_with("/memories/recall"))
            .collect();
        assert_eq!(recalls.len(), 2, "both conversations must recall");
        assert!(recalls[0].body.contains("conv one question"));
        assert!(recalls[1].body.contains("conv two question"));

        let sess = crate::core::hindsight_session::HindsightSessionState::load(
            &state_root,
            "agy-shared-sess",
            "bank-a",
        )
        .unwrap();
        assert!(sess.segment_content.contains("conv one question"));
        assert!(sess.segment_content.contains("conv one answer"));
        assert!(sess.segment_content.contains("conv two question"));
        assert!(sess.segment_content.contains("conv two answer"));
        assert_eq!(
            sess.last_saved_turn_key.as_deref(),
            Some("agy:conv-two:step:0")
        );
    }

    #[test]
    fn memory_request_cannot_override_host_bank() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = start_test_mock();
        mock.add_rule(
            "POST",
            "/v1/default/banks/evil-bank/memories/recall",
            MockResponse::with(200, r#"{"results":[{"id":"m-evil","text":"Wrong bank"}]}"#),
        );
        let (_sock, sock_path) = start_test_socket(&state_root, "bank-pin-sess", &url);

        // Send a raw request trying to pick another bank.
        let mut stream = std::os::unix::net::UnixStream::connect(&sock_path).unwrap();
        let req = serde_json::json!({
            "method": "memory_turn_start",
            "bank": "evil-bank",
            "turn_key": "k1",
            "text": "check bank pinning"
        });
        writeln!(stream, "{req}").unwrap();
        stream.flush().unwrap();
        let mut buf = Vec::new();
        stream.read_to_end(&mut buf).unwrap();
        let resp: serde_json::Value = serde_json::from_slice(&buf).unwrap();
        assert_eq!(resp["ok"], true, "unexpected response: {resp}");
        assert!(
            resp["recalled"]
                .as_str()
                .unwrap_or("")
                .contains("Hooked memory"),
            "host bank must be used, got: {resp}"
        );
        let reqs = mock.recorded();
        assert!(reqs
            .iter()
            .any(|r| r.path == "/v1/default/banks/bank-a/memories/recall"));
        assert!(!reqs.iter().any(|r| r.path.contains("evil-bank")));
    }

    /// Reads one request with its whole body; the body can arrive after the head.
    fn read_http_request(stream: &mut std::net::TcpStream) -> String {
        let mut req = Vec::new();
        let mut buf = [0u8; 8192];
        loop {
            let text = String::from_utf8_lossy(&req).to_ascii_lowercase();
            if let Some((head, body)) = text.split_once("\r\n\r\n") {
                let length = head
                    .lines()
                    .find_map(|line| line.strip_prefix("content-length:"))
                    .and_then(|v| v.trim().parse::<usize>().ok())
                    .unwrap_or(0);
                if body.len() >= length {
                    break;
                }
            }
            match stream.read(&mut buf) {
                Ok(n) if n > 0 => req.extend_from_slice(&buf[..n]),
                _ => break,
            }
        }
        String::from_utf8_lossy(&req).to_string()
    }

    #[test]
    fn hanging_memory_server_turn_end_returns_quickly_and_saves_later() {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let url = format!("http://{addr}");
        let saved = std::sync::Arc::new(std::sync::Mutex::new(None::<String>));
        let saved_srv = std::sync::Arc::clone(&saved);
        let srv = std::thread::spawn(move || {
            while let Ok((mut stream, _)) = listener.accept() {
                let req = read_http_request(&mut stream);
                if req.contains("/memories/recall") {
                    let body = r#"{"results":[]}"#;
                    let resp = format!(
                        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                        body.len(),
                        body
                    );
                    let _ = stream.write_all(resp.as_bytes());
                } else if req.contains("POST /v1/default/banks/bank-a/memories ") {
                    std::thread::sleep(Duration::from_millis(1200));
                    *saved_srv.lock().unwrap() = Some(req);
                    let body = r#"{"operation_id":"op-delayed"}"#;
                    let resp = format!(
                        "HTTP/1.1 202 Accepted\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                        body.len(),
                        body
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    break;
                }
            }
        });

        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (_sock, sock_path) = start_test_socket(&state_root, "async-end-sess", &url);
        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("KUBEADP_A2A_LOCAL_SOCKET", Some(&sock_path)),
        ];

        let elapsed = {
            let _guard = testenv::Guard::set(&env);
            let _ = handle_user_prompt_submit(r#"{"prompt":"async user question"}"#.as_bytes());
            let start = Instant::now();
            handle_stop(r#"{"last_assistant_message":"async assistant answer"}"#.as_bytes());
            start.elapsed()
        };
        assert!(
            elapsed < Duration::from_secs(1),
            "memory_turn_end must return below 1 s even on a slow server, took {elapsed:?}"
        );

        let _ = srv.join();
        let recorded = saved
            .lock()
            .unwrap()
            .clone()
            .expect("delayed retain request must still arrive on the server");
        assert!(recorded.contains("async user question"));
        assert!(recorded.contains("async assistant answer"));
    }
}
