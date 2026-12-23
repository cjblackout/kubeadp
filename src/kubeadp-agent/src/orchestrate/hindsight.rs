// Copyright Contributors to the kubeadp project

//! Orchestrator session Hindsight wiring:
//! - Startup queue flush after crash/restart
//! - Per-turn recall (deduplicated) + queued retain
//! - Compaction, revert, fork, and session-end drain

use anyhow::Result;
use chrono::Utc;
use std::path::Path;

use crate::core::hindsight::{execute_recall, parse_recall_items, resolve_turn_sync_enabled};
use crate::core::hindsight_queue::{
    record_memory_bank, DrainReport, HindsightRetainQueue, HttpRetainExecutor,
};
use crate::core::hindsight_session::{HindsightSessionState, HttpDocumentDeleter, RevertReport};

/// Checks whether per-turn Hindsight sync is supported on the given engine.
/// Only Claude Code (`claude-code` / `claude`) currently exposes a per-turn `UserPromptSubmit`
/// hook for interactive sessions; Claude Code, OpenCode and Antigravity all
/// provide a per-turn hook.
pub fn check_engine_turn_sync_support(engine: &str) -> Result<(), String> {
    match crate::core::normalize_engine(engine).as_str() {
        "claude-code" | "opencode" | "antigravity" => Ok(()),
        other => Err(format!(
            "per-turn Hindsight sync is unsupported on engine '{}' (no interactive per-turn prompt hook)",
            other
        )),
    }
}

/// Flushes any unsent retain items left in `<state_root>/hindsight/retain_queue.json`
/// after a crash or restart.
pub fn flush_retain_queue_on_startup(
    state_root: &Path,
    _hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<DrainReport> {
    let mut queue = HindsightRetainQueue::load(state_root)?;
    if queue.items.is_empty() {
        return Ok(DrainReport::default());
    }
    let exec = HttpRetainExecutor {
        url,
        api_key,
        config: None,
        job_proxy: None,
    };
    let _ = profile;
    queue.drain_with_limit(&exec, Utc::now())
}

/// Handles a user turn in a long-running session:
/// - Honours `resolve_turn_sync_enabled`
/// - Recalls only new memories (deduplicated per session)
/// - Advances turn cursor and enqueues the turn for retain
#[allow(clippy::too_many_arguments)]
pub fn on_session_turn(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_turn_sync: Option<bool>,
    query: &str,
    _finding: &str,
    _context: &str,
    tag: Option<&str>,
    _hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<Option<String>> {
    let _ = (profile, _hindsight_path);
    if !resolve_turn_sync_enabled(hindsight_enabled, agent_turn_sync, session_turn_sync) {
        return Ok(None);
    }

    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let recalled_block = match execute_recall(bank, query, tag, url, api_key, None, None) {
        Ok(json_output) => {
            let items = parse_recall_items(&json_output);
            sess.format_new_recall_block(&items)
        }
        Err(_) => None,
    };
    // Record the real user text into the open segment so the end-of-turn save
    // can pair it with the assistant answer. (Messages from other agents are
    // not user text and are never recorded as such by the caller.)
    sess.record_turn_text(query, "");
    sess.advance_turn(state_root)?;
    Ok(recalled_block)
}

/// End-of-turn memory record. Appends the final assistant text to the open
/// segment (the user text was recorded at turn start) and, when the 10-minute
/// window has elapsed, enqueues the segment document (`<session>:<segment>`,
/// replacing the open segment so a rewritten answer does not multiply
/// documents) and drains the retain queue. When the segment holds only the
/// recorded user text and no assistant answer yet, the segment is left open and
/// nothing is enqueued.
#[allow(clippy::too_many_arguments)]
pub fn on_session_turn_end(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_turn_sync: Option<bool>,
    assistant_text: &str,
    url: Option<&str>,
    api_key: Option<&str>,
) -> Result<()> {
    if !resolve_turn_sync_enabled(hindsight_enabled, agent_turn_sync, session_turn_sync) {
        return Ok(());
    }
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    sess.record_turn_text("", assistant_text);
    if sess.segment_due(Utc::now(), false) {
        let mut queue = HindsightRetainQueue::load(state_root)?;
        let saved = sess.enqueue_current_segment(state_root, &mut queue, bank)?;
        if saved {
            record_memory_bank(state_root, bank);
            let exec = HttpRetainExecutor {
                url,
                api_key,
                config: None,
                job_proxy: None,
            };
            let _ = queue.drain_with_limit(&exec, Utc::now());
        }
    }
    Ok(())
}

/// Clears injected memory IDs on session compaction and closes the open segment
/// (saving whatever the user and assistant exchanged so far under a stable
/// `<session>:<segment>` document id). The queued document is flushed by the
/// periodic retain-queue drain.
pub fn on_session_compaction(state_root: &Path, session_id: &str, bank: &str) -> Result<()> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let mut queue = HindsightRetainQueue::load(state_root)?;
    let _ = sess.enqueue_current_segment(state_root, &mut queue, bank)?;
    record_memory_bank(state_root, bank);
    sess.on_compaction(state_root)?;
    sess.close_segment(state_root)?;
    Ok(())
}

/// Reverts a session to `target_turn`, deleting reverted documents and removing unsent items.
#[allow(clippy::too_many_arguments)]
pub fn on_session_revert(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    target_turn: u64,
    _hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<RevertReport> {
    let _ = (profile, _hindsight_path);
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let mut queue = HindsightRetainQueue::load(state_root)?;
    let deleter = HttpDocumentDeleter {
        url,
        api_key,
        config: None,
        job_proxy: None,
    };
    sess.revert_to_turn(state_root, target_turn, &mut queue, &deleter)
}

/// Forks a session's memory scope to `child_session_id` at the parent's current cursor.
pub fn on_session_fork(
    state_root: &Path,
    parent_session_id: &str,
    child_session_id: &str,
    bank: &str,
) -> Result<HindsightSessionState> {
    let parent = HindsightSessionState::load(state_root, parent_session_id, bank)?;
    parent.fork_to(state_root, child_session_id)
}

/// Drains any remaining queued retain items at session end.
pub fn on_session_end(
    state_root: &Path,
    hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<DrainReport> {
    flush_retain_queue_on_startup(state_root, hindsight_path, url, api_key, profile)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use tempfile::TempDir;

    #[test]
    fn test_orchestrate_hindsight_lifecycle_over_http() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        // Retain rule first; recall rule (a longer prefix) later wins for the
        // recall path because the mock matches rules from the newest backward.
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories/recall",
            MockResponse::with(200, r#"{"results":[{"id":"m1","text":"Remembered fact"}]}"#),
        );
        mock.add_rule(
            "DELETE",
            "/v1/default/banks/bank-a/documents/",
            MockResponse::with(200, "{}"),
        );

        let dummy_cli = dir.path().join("hindsight");

        // Disabled when resolve_turn_sync_enabled is false.
        let off = on_session_turn(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(false),
            None,
            "q",
            "f",
            "c",
            None,
            &dummy_cli,
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert!(off.is_none());

        // Turn end 1: records the real assistant text and enqueues+drains the
        // open segment (document id s1:1).
        on_session_turn_end(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            "assistant answer one",
            Some(&url),
            Some("test-key"),
        )
        .unwrap();

        // Turn 1: recalls m1 and enqueues+drains retain.
        let t1 = on_session_turn(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            "q",
            "f1",
            "c1",
            None,
            &dummy_cli,
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert!(t1.unwrap().contains("Remembered fact"));

        // Turn 2: m1 is already injected, so None is returned.
        let t2 = on_session_turn(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            "q",
            "f2",
            "c2",
            None,
            &dummy_cli,
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert!(t2.is_none());

        // Compaction clears injected IDs, so turn 3 recalls m1 again.
        on_session_compaction(&state_root, "s1", "bank-a").unwrap();
        let t3 = on_session_turn(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            "q",
            "f3",
            "c3",
            None,
            &dummy_cli,
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert!(t3.unwrap().contains("Remembered fact"));

        // Fork at turn 3.
        let child = on_session_fork(&state_root, "s1", "s1-fork", "bank-a").unwrap();
        assert_eq!(child.current_turn, 3);

        // Revert s1 to turn 2 (two DELETE requests).
        let rev = on_session_revert(
            &state_root,
            "s1",
            "bank-a",
            2,
            &dummy_cli,
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert_eq!(rev.deleted_documents, 2);

        // Session end drain.
        let end =
            on_session_end(&state_root, &dummy_cli, Some(&url), Some("test-key"), None).unwrap();
        assert_eq!(end.remaining, 0);

        // The mock received recalls and retains with the expected document ids.
        let reqs = mock.recorded();
        assert!(
            reqs.iter()
                .filter(|r| r.path.ends_with("/memories/recall"))
                .count()
                >= 3
        );
        assert!(reqs
            .iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .any(|r| r.body.contains("s1:1")));
        // The real assistant text reached the retain body (segment doc).
        assert!(reqs
            .iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .any(|r| r.body.contains("assistant answer one")));
    }
}
