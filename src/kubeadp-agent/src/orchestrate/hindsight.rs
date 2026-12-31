// Copyright Contributors to the kubeadp project

//! Orchestrator session Hindsight wiring:
//! - Startup queue flush after crash/restart
//! - Per-turn user-text recording (deduplicated) + queued retain
//! - Compaction and session-end drain

use anyhow::Result;
use chrono::Utc;
use std::path::Path;

use crate::core::hindsight::resolve_turn_sync_enabled;
use crate::core::hindsight_queue::{
    record_memory_bank, DrainReport, HindsightRetainQueue, HttpRetainExecutor,
};
use crate::core::hindsight_session::HindsightSessionState;

/// Flushes any unsent retain items left in `<state_root>/hindsight/retain_queue.json`
/// after a crash or restart.
pub fn flush_retain_queue_on_startup(
    state_root: &Path,
    url: Option<&str>,
    api_key: Option<&str>,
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
    queue.drain_with_limit(&exec, Utc::now())
}

/// Records a user turn in a long-running session:
/// - Honours `resolve_turn_sync_enabled`
/// - Records the real user text into the open segment, deduplicated per turn
///   via `turn_key` (repeated pre-model-call hooks record a turn only once)
/// - Advances the turn cursor
///
/// Sessions never recall Hindsight memory by themselves; this only records
/// the real user text so the end-of-turn save can pair it with the assistant
/// answer. Messages from other agents are not user text and are never recorded
/// as such by the caller.
#[allow(clippy::too_many_arguments)]
pub fn on_session_turn_start(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_turn_sync: Option<bool>,
    turn_key: Option<&str>,
    query: &str,
) -> Result<()> {
    if !resolve_turn_sync_enabled(hindsight_enabled, agent_turn_sync, session_turn_sync) {
        return Ok(());
    }

    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    if let Some(key) = turn_key {
        if sess.last_user_turn_key.as_deref() == Some(key) {
            return Ok(());
        }
        sess.last_user_turn_key = Some(key.to_string());
    }
    // A previous turn that was interrupted (the user stopped it before an
    // answer, so no end hook fired) is saved now as a turn of its own, before
    // the new turn is recorded. The flush is a no-op when the open segment
    // holds no uncompleted user turn, so a normally-completed turn is not
    // duplicated and this stays exactly-once across start / end / suspension.
    let _ = sess.flush_unsaved_open_turn(state_root)?;
    sess.record_turn_text(query, "", state_root)?;
    sess.advance_turn(state_root)?;
    Ok(())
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
    on_session_turn_end_once(
        state_root,
        session_id,
        bank,
        hindsight_enabled,
        agent_turn_sync,
        session_turn_sync,
        None,
        assistant_text,
        url,
        api_key,
    )
}

/// Records the final assistant answer for a session turn and enqueues the open
/// segment when due, without performing any blocking HTTP drain. Returns `true`
/// when a segment was enqueued and the caller should drain the retain queue.
#[allow(clippy::too_many_arguments)]
pub fn on_session_turn_end_enqueue(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_turn_sync: Option<bool>,
    turn_key: Option<&str>,
    assistant_text: &str,
) -> Result<bool> {
    if !resolve_turn_sync_enabled(hindsight_enabled, agent_turn_sync, session_turn_sync) {
        return Ok(false);
    }
    record_turn_end(state_root, session_id, bank, turn_key, assistant_text, true)
}

/// Records the final assistant answer of a turn. With `save_due` the open
/// segment is queued when its save is due; without it the text waits for the
/// end of the session. Returns `true` when a segment was queued.
pub fn record_turn_end(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    turn_key: Option<&str>,
    assistant_text: &str,
    save_due: bool,
) -> Result<bool> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    if let Some(key) = turn_key {
        if sess.last_saved_turn_key.as_deref() == Some(key) {
            return Ok(false);
        }
        if sess.last_user_turn_key.as_deref() != Some(key) {
            return Ok(false);
        }
        sess.last_saved_turn_key = Some(key.to_string());
    }
    sess.record_turn_text("", assistant_text, state_root)?;
    if save_due && sess.segment_due(Utc::now(), false) {
        let mut queue = HindsightRetainQueue::load(state_root)?;
        let saved = sess.enqueue_current_segment(state_root, &mut queue, bank)?;
        if saved {
            record_memory_bank(state_root, bank);
            return Ok(true);
        }
    } else if turn_key.is_some() || !save_due {
        sess.save(state_root)?;
    }
    Ok(false)
}

/// Shared save entry point for interactive session hooks across all engines.
/// When `turn_key` is `Some(k)`, skips saving if this turn was already saved
/// (`last_saved_turn_key == Some(k)`) or if no real user turn was recorded for
/// it (`last_user_turn_key != Some(k)`).
#[allow(clippy::too_many_arguments)]
pub fn on_session_turn_end_once(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_turn_sync: Option<bool>,
    turn_key: Option<&str>,
    assistant_text: &str,
    url: Option<&str>,
    api_key: Option<&str>,
) -> Result<()> {
    let enqueued = on_session_turn_end_enqueue(
        state_root,
        session_id,
        bank,
        hindsight_enabled,
        agent_turn_sync,
        session_turn_sync,
        turn_key,
        assistant_text,
    )?;
    if enqueued {
        let _ = flush_retain_queue_on_startup(state_root, url, api_key);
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

/// Finishes a session: saves any still-open interrupted turn as a turn of its
/// own (exactly once) and then drains any remaining queued retain items.
pub fn on_session_end(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    url: Option<&str>,
    api_key: Option<&str>,
) -> Result<DrainReport> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    let _ = sess.flush_unsaved_open_turn(state_root)?;
    flush_retain_queue_on_startup(state_root, url, api_key)
}

/// Disk-only finalisation for a session that is ending (stopped, deleted,
/// suspended, or SIGTERM within the grace period). Saves any still-open
/// interrupted turn into the on-disk retain queue WITHOUT touching the network,
/// so a memory service that does not answer never delays the stop. The queued
/// item is sent at the next start (or by the detached HTTP flush). With
/// `save_all` the completed turns that were not queued yet are saved too; the
/// segment stays open, so a resumed session replaces the document.
pub fn on_session_end_save_open(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    save_all: bool,
) -> Result<()> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    sess.flush_unsaved_open_turn(state_root)?;
    if save_all && sess.unsaved {
        let mut queue = HindsightRetainQueue::load(state_root)?;
        if sess.enqueue_current_segment(state_root, &mut queue, bank)? {
            record_memory_bank(state_root, bank);
        }
    }
    Ok(())
}

/// Sets the tag of the documents a session saves.
pub fn set_session_tag(
    state_root: &Path,
    session_id: &str,
    bank: &str,
    tag: Option<&str>,
) -> Result<()> {
    let mut sess = HindsightSessionState::load(state_root, session_id, bank)?;
    if sess.tag.as_deref() != tag {
        sess.tag = tag.map(str::to_string);
        sess.save(state_root)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use tempfile::TempDir;

    #[test]
    fn test_orchestrate_hindsight_records_and_saves_without_recall() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        mock.add_rule(
            "DELETE",
            "/v1/default/banks/bank-a/documents/",
            MockResponse::with(200, "{}"),
        );

        // Disabled when resolve_turn_sync_enabled is false: no record, no save.
        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(false),
            None,
            None,
            "q",
        )
        .unwrap();
        assert!(mock.recorded().is_empty());

        // Turn 1: sessions never recall; on_session_turn_start only records
        // the real user text.
        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t1"),
            "real user question",
        )
        .unwrap();

        // Turn end 1: the assistant answer completes the open segment and it is
        // enqueued and drained as document s1:1.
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

        // Compaction operates on the recorded segment state.
        on_session_compaction(&state_root, "s1", "bank-a").unwrap();

        // Session end drain (the over-suspend/end close already saved the open
        // segment, so the flush here is a no-op).
        let end =
            on_session_end(&state_root, "s1", "bank-a", Some(&url), Some("test-key")).unwrap();
        assert_eq!(end.remaining, 0);

        // The mock must never receive a recall request, and the recorded segment
        // must be saved exactly once with both the user text and assistant text.
        let reqs = mock.recorded();
        assert!(
            !reqs.iter().any(|r| r.path.ends_with("/memories/recall")),
            "sessions must never recall: {reqs:?}"
        );
        let retains: Vec<_> = reqs
            .iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert!(
            retains.iter().any(|r| r.body.contains("s1:1")),
            "the recorded segment must be saved as s1:1"
        );
        assert!(retains
            .iter()
            .any(|r| r.body.contains("real user question")));
        assert!(retains
            .iter()
            .any(|r| r.body.contains("assistant answer one")));
    }

    #[test]
    fn interrupted_turn_saved_at_next_turn_start() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        // An interrupted first turn: only its user text is recorded, no end hook.
        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t1"),
            "interrupted user text",
        )
        .unwrap();
        assert_eq!(
            mock.recorded().len(),
            0,
            "recording alone must not retain yet"
        );

        // The next turn flushes the interrupted turn as a turn of its own.
        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t2"),
            "fresh new question",
        )
        .unwrap();

        // Drain the on-disk queue so the enqueued document is observable.
        flush_retain_queue_on_startup(&state_root, Some(&url), Some("test-key")).unwrap();
        let retains: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert_eq!(
            retains.len(),
            1,
            "interrupted turn must be saved exactly once, got {retains:?}"
        );
        assert!(
            retains[0].body.contains("interrupted user text"),
            "{retains:?}"
        );
        assert!(
            !retains[0].body.contains("fresh new question"),
            "the new turn must stay in the open segment, not be merged into the flush: {retains:?}"
        );

        // The fresh segment now holds the new turn only.
        let sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        assert!(sess.segment_content.contains("fresh new question"));
        assert!(!sess.segment_content.contains("interrupted user text"));
    }

    #[test]
    fn completed_turn_not_force_flushed_at_next_turn_start() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        // A turn that completes normally (record + save at end) must NOT be
        // split into its own document by the next turn start.
        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t1"),
            "normal question",
        )
        .unwrap();
        on_session_turn_end(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            "normal answer",
            Some(&url),
            Some("test-key"),
        )
        .unwrap();
        mock.clear();

        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t2"),
            "next question",
        )
        .unwrap();
        flush_retain_queue_on_startup(&state_root, Some(&url), Some("test-key")).unwrap();

        let retains: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        // The next turn start must not force-flush the already-completed turn;
        // the open segment keeps its text together with the new question.
        assert_eq!(
            retains.len(),
            0,
            "no premature save for a completed turn: {retains:?}"
        );
        let sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        assert!(sess.segment_content.contains("normal question"));
        assert!(sess.segment_content.contains("normal answer"));
        assert!(sess.segment_content.contains("next question"));
    }

    #[test]
    fn interrupted_turn_saved_at_suspension() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t1"),
            "text mid turn before suspension",
        )
        .unwrap();
        assert_eq!(mock.recorded().len(), 0);

        // Suspension closes the session memory: the still-open interrupted
        // turn is enqueued as a turn of its own.
        on_session_compaction(&state_root, "s1", "bank-a").unwrap();
        flush_retain_queue_on_startup(&state_root, Some(&url), Some("test-key")).unwrap();
        let retains: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert_eq!(
            retains.len(),
            1,
            "suspension must save the open turn exactly once, got {retains:?}"
        );
        assert!(retains[0].body.contains("text mid turn before suspension"));

        // The segment is closed and empty afterwards, so a second suspension
        // saves nothing new (exactly once).
        on_session_compaction(&state_root, "s1", "bank-a").unwrap();
        let sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        assert!(sess.segment_content.trim().is_empty());
        flush_retain_queue_on_startup(&state_root, Some(&url), Some("test-key")).unwrap();
        assert_eq!(
            mock.recorded()
                .into_iter()
                .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
                .count(),
            1,
            "the interrupted turn must not be saved twice"
        );
    }

    #[test]
    fn interrupted_turn_saved_at_session_end() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        on_session_turn_start(
            &state_root,
            "s1",
            "bank-a",
            true,
            Some(true),
            None,
            Some("t1"),
            "last words before end",
        )
        .unwrap();
        assert_eq!(mock.recorded().len(), 0);

        // End of session saves the still-open interrupted turn (and drains).
        on_session_end(&state_root, "s1", "bank-a", Some(&url), Some("test-key")).unwrap();
        let retains: Vec<_> = mock
            .recorded()
            .into_iter()
            .filter(|r| r.method == "POST" && r.path.ends_with("/memories"))
            .collect();
        assert_eq!(
            retains.len(),
            1,
            "session end must save the open turn exactly once, got {retains:?}"
        );
        assert!(retains[0].body.contains("last words before end"));
    }
}
