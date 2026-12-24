// Copyright Contributors to the kubeadp project

//! Per-turn Hindsight session memory driven by the engine hooks.
//!
//! Claude Code invokes each hook with the event as its only argument and hands
//! the payload as a JSON object on stdin (`UserPromptSubmit: {"prompt": ...}`
//! and `Stop: {"last_assistant_message": ..., "transcript_path": ...}`). This
//! module reads that payload without blocking on a terminal or a closed pipe,
//! feeds the real user text into the Hindsight recall/save path, and returns
//! the JSON the hook should print back into the model's context.
//!
//! A prompt that holds only messages from other agents (an A2A frame, which the
//! harness routes through the engine context) is not user text: it neither
//! recalls memory nor is it saved as a user turn.

use std::io::Read;
use std::path::Path;

use serde::Deserialize;

use crate::orchestrate::hindsight::{on_session_turn, on_session_turn_end};

/// The largest single hook payload accepted from an engine (a user prompt or an
/// assistant message). Bounding the read keeps a misbehaving hook from making
/// us buffer unbounded input, while staying large enough that a real payload
/// always parses as JSON (a payload cut mid-way would be dropped as invalid).
const MAX_HOOK_INPUT_BYTES: usize = 4 * 1024 * 1024;

/// The largest single text value (a prompt or an assistant message) kept from a
/// hook payload. The JSON is read whole (see [`MAX_HOOK_INPUT_BYTES`]); only the
/// consumed text value is cut, so recall and save never see an unbounded string.
const MAX_HOOK_TEXT_CHARS: usize = 64 * 1024;

/// The `UserPromptSubmit` payload field we consume.
#[derive(Debug, Deserialize)]
struct UserPromptSubmitPayload {
    prompt: Option<String>,
}

/// The `Stop` payload fields we consume.
#[derive(Debug, Deserialize)]
struct StopPayload {
    last_assistant_message: Option<String>,
}

/// Whether the prompt text is real user text: neither empty nor an A2A frame
/// (the framed delivery of a message from another agent).
fn is_user_text(text: &str) -> bool {
    let t = text.trim();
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

/// Where the memory of the running session goes, from its environment.
struct SessionEnv {
    bank: String,
    state_root: String,
    session_id: String,
    url: Option<String>,
    api_key: Option<String>,
}

impl SessionEnv {
    /// `None` when the session has no bank or no state directory.
    fn from_env() -> Option<Self> {
        Some(Self {
            bank: std::env::var("AGENT_RUN_HINDSIGHT_BANK").ok()?,
            state_root: std::env::var("AGENT_RUN_STATE_ROOT").ok()?,
            session_id: std::env::var("AGENT_RUN_JOB_ID")
                .or_else(|_| std::env::var("KUBEADP_SESSION_NAME"))
                .unwrap_or_else(|_| "session".to_string()),
            url: std::env::var("AGENT_RUN_HINDSIGHT_URL").ok(),
            api_key: std::env::var("AGENT_RUN_HINDSIGHT_API_KEY").ok(),
        })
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

/// Handles the Claude Code `UserPromptSubmit` hook. Reads the real user prompt
/// from the given reader, recalls Hindsight memory for it and returns the
/// `hookSpecificOutput` JSON to print (or None when nothing should be printed).
pub fn handle_user_prompt_submit<R: Read>(reader: R) -> Option<serde_json::Value> {
    if !turn_sync_enabled() {
        return None;
    }
    let payload = read_payload(reader)?;
    let parsed: UserPromptSubmitPayload = serde_json::from_str(&payload).ok()?;
    let mut prompt = parsed.prompt.unwrap_or_default();
    prompt = prompt.chars().take(MAX_HOOK_TEXT_CHARS).collect();
    if !is_user_text(&prompt) {
        return None;
    }
    let env = SessionEnv::from_env()?;
    match on_session_turn(
        Path::new(&env.state_root),
        &env.session_id,
        &env.bank,
        true,
        Some(true),
        Some(true),
        &prompt,
        None,
        env.url.as_deref(),
        env.api_key.as_deref(),
    ) {
        Ok(Some(recalled)) => Some(serde_json::json!({
            "hookSpecificOutput": {
                "hookEventName": "UserPromptSubmit",
                "additionalContext": recalled,
            }
        })),
        _ => None,
    }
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
    let mut assistant = parsed.last_assistant_message.unwrap_or_default();
    assistant = assistant.chars().take(MAX_HOOK_TEXT_CHARS).collect();
    if assistant.trim().is_empty() {
        return;
    }
    let Some(env) = SessionEnv::from_env() else {
        return;
    };
    let _ = on_session_turn_end(
        Path::new(&env.state_root),
        &env.session_id,
        &env.bank,
        true,
        Some(true),
        Some(true),
        &assistant,
        env.url.as_deref(),
        env.api_key.as_deref(),
    );
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::TempDir;

    use crate::core::a2a::testenv;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};

    #[test]
    fn user_prompt_submit_uses_real_prompt_from_stdin() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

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

        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("AGENT_RUN_HINDSIGHT_BANK", Some("bank-a")),
            ("AGENT_RUN_HINDSIGHT_URL", Some(&url)),
            ("AGENT_RUN_HINDSIGHT_API_KEY", Some("test-key")),
            ("AGENT_RUN_STATE_ROOT", Some(state_root.to_str().unwrap())),
            ("AGENT_RUN_JOB_ID", Some("hook-sess")),
        ];

        let out = {
            let _guard = testenv::Guard::set(&env);
            handle_user_prompt_submit(r#"{"prompt":"the user typed this"}"#.as_bytes())
        };
        let out = out.expect("recall returned hook output");
        assert!(
            out.to_string().contains("Hooked memory"),
            "recalled memory must reach the hook output, got: {out}"
        );
        // The real prompt text was used for the recall query.
        let reqs = mock.recorded();
        let recall = reqs
            .iter()
            .find(|r| r.path.ends_with("/memories/recall"))
            .expect("recall request recorded");
        assert!(
            recall.body.contains("the user typed this"),
            "recall must carry the real prompt text, got: {}",
            recall.body
        );
    }

    #[test]
    fn a2a_only_prompt_triggers_no_recall() {
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories/recall",
            MockResponse::with(
                200,
                r#"{"results":[{"id":"m-hook","text":"Hooked memory"}]}"#,
            ),
        );
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let env = [
            ("AGENT_RUN_HINDSIGHT_TURN_SYNC", Some("1")),
            ("AGENT_RUN_HINDSIGHT_BANK", Some("bank-a")),
            ("AGENT_RUN_HINDSIGHT_URL", Some(&url)),
            ("AGENT_RUN_HINDSIGHT_API_KEY", Some("test-key")),
            ("AGENT_RUN_STATE_ROOT", Some(state_root.to_str().unwrap())),
            ("AGENT_RUN_JOB_ID", Some("hook-sess")),
        ];

        let out = {
            let _guard = testenv::Guard::set(&env);
            handle_user_prompt_submit(
                r#"{"prompt":"--- A2A INCOMING MESSAGE (abc) ---\ncontent"}"#.as_bytes(),
            )
        };
        assert!(
            out.is_none(),
            "an A2A-only prompt must not recall memory, got: {out:?}"
        );
        assert!(
            mock.recorded().is_empty(),
            "no recall for an A2A-only prompt"
        );
    }
}
