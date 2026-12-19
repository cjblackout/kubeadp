// Copyright Contributors to the kubeadp project

//! Orchestrator session Hindsight wiring:
//! - Startup queue flush after crash/restart
//! - Per-turn recall (deduplicated) + queued retain
//! - Compaction, revert, fork, and session-end drain

use anyhow::Result;
use chrono::Utc;
use std::path::Path;

use crate::core::hindsight::{execute_recall, parse_recall_items, resolve_turn_sync_enabled};
use crate::core::hindsight_queue::{CliRetainExecutor, DrainReport, HindsightRetainQueue};
use crate::core::hindsight_session::{CliDocumentDeleter, HindsightSessionState, RevertReport};

/// Checks whether per-turn Hindsight sync is supported on the given engine.
/// Only Claude Code (`claude-code` / `claude`) currently exposes a per-turn `UserPromptSubmit`
/// hook for interactive sessions; OpenCode and Antigravity report unsupported.
pub fn check_engine_turn_sync_support(engine: &str) -> Result<(), String> {
    match crate::core::normalize_engine(engine) {
        "claude-code" => Ok(()),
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
    hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<DrainReport> {
    let mut queue = HindsightRetainQueue::load(state_root)?;
    if queue.items.is_empty() {
        return Ok(DrainReport::default());
    }
    let exec = CliRetainExecutor {
        hindsight_path,
        url,
        api_key,
        profile,
        config: None,
        job_proxy: None,
    };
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
    finding: &str,
    context: &str,
    tag: Option<&str>,
    hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<Option<String>> {
    if !resolve_turn_sync_enabled(hindsight_enabled, agent_turn_sync, session_turn_sync) {
        return Ok(None);
    }

    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let recalled_block = match execute_recall(
        hindsight_path,
        bank,
        query,
        tag,
        url,
        api_key,
        profile,
        None,
        None,
    ) {
        Ok(json_output) => {
            let items = parse_recall_items(&json_output);
            sess.format_new_recall_block(&items)
        }
        Err(_) => None,
    };

    let turn = sess.advance_turn(state_root)?;
    let mut queue = HindsightRetainQueue::load(state_root)?;
    queue.enqueue_turn(session_id, turn, bank, tag, finding, context)?;

    let exec = CliRetainExecutor {
        hindsight_path,
        url,
        api_key,
        profile,
        config: None,
        job_proxy: None,
    };
    let _ = queue.drain_with_limit(&exec, Utc::now())?;
    Ok(recalled_block)
}

/// Clears injected memory IDs on session compaction.
pub fn on_session_compaction(state_root: &Path, session_id: &str, bank: &str) -> Result<()> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    sess.on_compaction(state_root)
}

/// Reverts a session to `target_turn`, deleting reverted documents and removing unsent items.
#[allow(clippy::too_many_arguments)]
pub fn on_session_revert(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    target_turn: u64,
    hindsight_path: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
    profile: Option<&str>,
) -> Result<RevertReport> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let mut queue = HindsightRetainQueue::load(state_root)?;
    let deleter = CliDocumentDeleter {
        hindsight_path,
        url,
        api_key,
        profile,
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
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use tempfile::TempDir;

    #[test]
    fn test_orchestrate_hindsight_lifecycle_with_fake_cli() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let log_file = dir.path().join("cli.log");
        let fake_cli = dir.path().join("hindsight");

        let script = format!(
            "#!/bin/sh\necho \"$@\" >> \"{}\"\nif echo \"$@\" | grep -q \"memory recall\"; then\n  echo '{{\"results\":[{{\"id\":\"m1\",\"text\":\"Remembered fact\"}}]}}'\nfi\nexit 0\n",
            log_file.display()
        );
        fs::write(&fake_cli, script).unwrap();
        fs::set_permissions(&fake_cli, fs::Permissions::from_mode(0o755)).unwrap();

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
            &fake_cli,
            None,
            None,
            None,
        )
        .unwrap();
        assert!(off.is_none());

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
            &fake_cli,
            None,
            None,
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
            &fake_cli,
            None,
            None,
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
            &fake_cli,
            None,
            None,
            None,
        )
        .unwrap();
        assert!(t3.unwrap().contains("Remembered fact"));

        // Fork at turn 3.
        let child = on_session_fork(&state_root, "s1", "s1-fork", "bank-a").unwrap();
        assert_eq!(child.current_turn, 3);

        // Revert s1 to turn 2.
        let rev =
            on_session_revert(&state_root, "s1", "bank-a", 2, &fake_cli, None, None, None).unwrap();
        assert_eq!(rev.deleted_documents, 2);

        // Session end drain.
        let end = on_session_end(&state_root, &fake_cli, None, None, None).unwrap();
        assert_eq!(end.remaining, 0);
    }
}
