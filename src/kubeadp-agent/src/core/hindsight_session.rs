// Copyright Contributors to the kubeadp project

//! Per-session Hindsight state: turn cursor, injected memory IDs, compaction,
//! revert, and fork handling (Phases 2 & 3).

use anyhow::Result;
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::{Path, PathBuf};

use crate::core::config::Config;
use crate::core::hindsight::{execute_delete_document, RecallItem};
use crate::core::hindsight_queue::{
    atomic_write_durable, quarantine_corrupt_file, turn_document_id, FileLock, HindsightRetainQueue,
};

/// Abstraction over Hindsight document delete for testing.
pub trait DocumentDeleter {
    fn delete(&self, bank: &str, document_id: &str) -> Result<()>;
}

/// Deleter that sends a document delete request over the Hindsight HTTP API.
pub struct HttpDocumentDeleter<'a> {
    pub url: Option<&'a str>,
    pub api_key: Option<&'a str>,
    pub config: Option<&'a Config>,
    pub job_proxy: Option<&'a str>,
}

impl<'a> DocumentDeleter for HttpDocumentDeleter<'a> {
    fn delete(&self, bank: &str, document_id: &str) -> Result<()> {
        execute_delete_document(
            bank,
            document_id,
            self.url,
            self.api_key,
            self.config,
            self.job_proxy,
        )
    }
}

/// Summary of a revert operation.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct RevertReport {
    pub deleted_documents: usize,
    pub removed_from_queue: usize,
    pub errors: Vec<String>,
}

/// The largest the open memory segment may grow before it is rolled (closed
/// and a fresh segment opened). Bounds a long session's in-memory transcript.
pub const MAX_SEGMENT_CONTENT_BYTES: usize = 64 * 1024;

/// Per-session Hindsight tracking state persisted under `<state_root>/hindsight/sessions/<id>.json`.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct HindsightSessionState {
    pub session_id: String,
    pub bank: String,
    pub current_turn: u64,
    #[serde(default)]
    pub retained_log_offset: usize,
    #[serde(default)]
    pub quarantined: bool,
    #[serde(default)]
    pub injected_memory_ids: Vec<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub parent_session_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub forked_from_turn: Option<u64>,
    /// The currently open memory segment (document id suffix). Starts at 1.
    #[serde(default)]
    pub segment: u64,
    /// Accumulated real user + assistant text of the open segment.
    #[serde(default)]
    pub segment_content: String,
    /// When the open segment was last persisted (throttles saves to 10 min).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_retain_at: Option<DateTime<Utc>>,
    /// Identifier of the last user turn recalled for this session (deduplicates
    /// repeated pre-model-call hooks within the same turn).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_user_turn_key: Option<String>,
    /// Identifier of the last user turn whose final assistant answer was saved.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_saved_turn_key: Option<String>,
    /// Whether the open segment currently ends with a user turn that has not
    /// yet been completed with an assistant answer (i.e. the turn was
    /// interrupted, so no end hook will come). Drives the interrupted-turn
    /// save at the start of the next turn, at suspension and at session end.
    #[serde(default)]
    pub unsaved_open_turn: bool,
    /// Whether the open segment holds text that was not queued for saving yet.
    #[serde(default)]
    pub unsaved: bool,
    /// Tag of every saved document (`spec.hindsight.tag`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tag: Option<String>,
}

impl HindsightSessionState {
    /// Returns the state file path for a session under `state_root`.
    pub fn state_path(state_root: &Path, session_id: &str) -> PathBuf {
        state_root
            .join("hindsight")
            .join("sessions")
            .join(format!("{}.json", session_id))
    }

    /// Loads session state from disk, or initializes a fresh state if not found.
    /// Quarantines corrupt/truncated files and marks `quarantined = true` so old turns
    /// are never silently re-sent.
    pub fn load(state_root: &Path, session_id: &str, bank: &str) -> Result<Self> {
        let path = Self::state_path(state_root, session_id);
        let _lock = FileLock::acquire(&path)?;
        if !path.exists() {
            return Ok(Self {
                session_id: session_id.to_string(),
                bank: bank.to_string(),
                current_turn: 0,
                retained_log_offset: 0,
                quarantined: false,
                injected_memory_ids: Vec::new(),
                parent_session_id: None,
                forked_from_turn: None,
                segment: 1,
                segment_content: String::new(),
                last_retain_at: None,
                last_user_turn_key: None,
                last_saved_turn_key: None,
                unsaved_open_turn: false,
                unsaved: false,
                tag: None,
            });
        }
        let raw = match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => {
                tracing::warn!(
                    component = "hindsight",
                    path = %path.display(),
                    error = %e,
                    action = "degraded",
                    "failed to read session state"
                );
                quarantine_corrupt_file(&path);
                return Ok(Self {
                    session_id: session_id.to_string(),
                    bank: bank.to_string(),
                    current_turn: 0,
                    retained_log_offset: 0,
                    quarantined: true,
                    injected_memory_ids: Vec::new(),
                    parent_session_id: None,
                    forked_from_turn: None,
                    segment: 1,
                    segment_content: String::new(),
                    last_retain_at: None,
                    last_user_turn_key: None,
                    last_saved_turn_key: None,
                    unsaved_open_turn: false,
                    unsaved: false,
                    tag: None,
                });
            }
        };
        match serde_json::from_str::<Self>(&raw) {
            Ok(state) => Ok(state),
            Err(e) => {
                tracing::warn!(
                    component = "hindsight",
                    path = %path.display(),
                    error = %e,
                    action = "degraded",
                    "corrupt session state"
                );
                quarantine_corrupt_file(&path);
                Ok(Self {
                    session_id: session_id.to_string(),
                    bank: bank.to_string(),
                    current_turn: 0,
                    retained_log_offset: 0,
                    quarantined: true,
                    injected_memory_ids: Vec::new(),
                    parent_session_id: None,
                    forked_from_turn: None,
                    segment: 1,
                    segment_content: String::new(),
                    last_retain_at: None,
                    last_user_turn_key: None,
                    last_saved_turn_key: None,
                    unsaved_open_turn: false,
                    unsaved: false,
                    tag: None,
                })
            }
        }
    }

    /// Atomically and durably persists session state to disk under a file lock.
    pub fn save(&self, state_root: &Path) -> Result<()> {
        let path = Self::state_path(state_root, &self.session_id);
        let _lock = FileLock::acquire(&path)?;
        let data = serde_json::to_string_pretty(self)?;
        atomic_write_durable(&path, data.as_bytes())
    }

    /// Extracts the new transcript slice since `retained_log_offset`, verifying that
    /// the log was not truncated or rotated.
    /// Returns `None` if quarantined, truncated/rotated, or no new non-empty content exists.
    pub fn new_transcript_slice<'a>(
        &mut self,
        state_root: &Path,
        log_content: &'a str,
    ) -> Option<&'a str> {
        if self.quarantined {
            return None;
        }
        if log_content.len() < self.retained_log_offset {
            tracing::warn!(
                component = "hindsight",
                session = %self.session_id,
                len = log_content.len(),
                offset = self.retained_log_offset,
                error = "session log truncated",
                action = "ignored",
                "log truncated for session; skipping resend"
            );
            self.retained_log_offset = log_content.len();
            let _ = self.save(state_root);
            return None;
        }
        let slice = &log_content[self.retained_log_offset..];
        if slice.trim().is_empty() {
            None
        } else {
            Some(slice)
        }
    }

    /// Advances the turn cursor and persists.
    pub fn advance_turn(&mut self, state_root: &Path) -> Result<u64> {
        self.current_turn += 1;
        self.save(state_root)?;
        Ok(self.current_turn)
    }

    /// Filters recalled items to only those not yet injected in this session,
    /// recording newly injected IDs.
    pub fn filter_new_memories(&mut self, items: &[RecallItem]) -> Vec<RecallItem> {
        let mut fresh = Vec::new();
        for item in items {
            let key = item
                .id
                .clone()
                .unwrap_or_else(|| format!("text:{}", item.text));
            if !self.injected_memory_ids.contains(&key) {
                self.injected_memory_ids.push(key);
                fresh.push(item.clone());
            }
        }
        fresh
    }

    /// Formats a `<recalled-context>` block containing only newly recalled memories.
    /// Returns `None` if all recalled memories were already injected.
    /// Returns the joined text of newly recalled memories (without `<recalled-context>` wrapper),
    /// or `None` if all recalled memories were already injected.
    pub fn format_new_recall_text(&mut self, items: &[RecallItem]) -> Option<String> {
        let fresh = self.filter_new_memories(items);
        if fresh.is_empty() {
            return None;
        }
        let body = fresh
            .iter()
            .map(|i| i.text.trim())
            .filter(|t| !t.is_empty())
            .collect::<Vec<_>>()
            .join("\n\n");
        if body.is_empty() {
            None
        } else {
            Some(body)
        }
    }

    /// Clears the injected memory IDs on compaction so relevant memories can be re-injected.
    pub fn on_compaction(&mut self, state_root: &Path) -> Result<()> {
        self.injected_memory_ids.clear();
        self.save(state_root)
    }

    /// Appends a real user and/or assistant turn to the open segment. Empty
    /// texts are skipped; a turn with neither is ignored (A2A-only). When the
    /// open segment would grow past [`MAX_SEGMENT_CONTENT_BYTES`] the current
    /// segment is closed and a fresh one opened, so a long session never keeps
    /// one unbounded segment in memory.
    pub fn record_turn_text(
        &mut self,
        user_text: &str,
        assistant_text: &str,
        state_root: &Path,
    ) -> Result<()> {
        let user = user_text.trim();
        let assistant = assistant_text.trim();
        if user.is_empty() && assistant.is_empty() {
            return Ok(());
        }
        let mut addition = String::new();
        if !user.is_empty() {
            addition.push_str("user: ");
            addition.push_str(user);
            addition.push('\n');
        }
        if !assistant.is_empty() {
            addition.push_str("assistant: ");
            addition.push_str(assistant);
            addition.push('\n');
        }
        addition.push('\n');
        if !self.segment_content.is_empty()
            && self.segment_content.len() + addition.len() > MAX_SEGMENT_CONTENT_BYTES
        {
            self.roll_segment(state_root)?;
        }
        self.segment_content.push_str(&addition);
        self.unsaved = true;
        // Track whether the open segment now ends with an uncompleted user
        // turn (interrupted before an answer). A user-only recording sets it;
        // a completed assistant turn clears it, so a turn that is stopped
        // before its answer can be saved at a later trigger.
        self.unsaved_open_turn = !user.is_empty() && assistant.is_empty();
        Ok(())
    }

    /// Closes the open segment (persisting it for the periodic queue flush) and
    /// opens a fresh one, used when the open segment grows past the size cap.
    fn roll_segment(&mut self, state_root: &Path) -> Result<()> {
        if self.segment_content.trim().is_empty() {
            self.close_segment(state_root)?;
            return Ok(());
        }
        let mut queue = HindsightRetainQueue::load(state_root)?;
        let bank = self.bank.clone();
        self.enqueue_current_segment(state_root, &mut queue, &bank)?;
        self.close_segment(state_root)?;
        Ok(())
    }

    /// Document id of the open segment. Stable until the segment is closed, so
    /// re-saving replaces the open segment rather than multiplying documents.
    pub fn segment_document_id(&self) -> String {
        format!("{}:{}", self.session_id, self.segment)
    }

    /// Whether the open segment should be persisted now: forced at
    /// compaction/stop/end, otherwise throttled to once per 10 minutes.
    pub fn segment_due(&self, now: DateTime<Utc>, force: bool) -> bool {
        if self.segment_content.trim().is_empty() {
            return false;
        }
        if force {
            return true;
        }
        match self.last_retain_at {
            Some(t) => (now - t).num_minutes() >= 10,
            None => true,
        }
    }

    /// Enqueues (replacing) the open segment document and records the save time.
    /// Returns true when a document was enqueued.
    pub fn enqueue_current_segment(
        &mut self,
        state_root: &Path,
        queue: &mut HindsightRetainQueue,
        bank: &str,
    ) -> Result<bool> {
        if self.segment_content.trim().is_empty() {
            return Ok(false);
        }
        let doc_id = self.segment_document_id();
        let content = format!(
            "Session: {}\n\n{}",
            self.session_id,
            self.segment_content.trim()
        );
        let context = format!("session: {}\nbank: {}", self.session_id, bank);
        let tags = self.tag.clone().into_iter().collect();
        queue.enqueue_session_document(
            &self.session_id,
            &doc_id,
            bank,
            tags,
            &content,
            &context,
        )?;
        self.unsaved = false;
        self.last_retain_at = Some(Utc::now());
        self.save(state_root)?;
        Ok(true)
    }

    /// Closes the current segment and opens the next one (compaction/stop/end).
    pub fn close_segment(&mut self, state_root: &Path) -> Result<()> {
        self.segment += 1;
        self.segment_content.clear();
        self.unsaved_open_turn = false;
        self.unsaved = false;
        self.save(state_root)
    }

    /// Saves any still-open, uncompleted user turn as a turn of its own (exactly
    /// once) and opens a fresh segment. Used at the start of the next turn and
    /// at session suspension/end, so text spoken before an interrupt is never
    /// lost. Returns true when something was saved; no-op otherwise.
    pub fn flush_unsaved_open_turn(&mut self, state_root: &Path) -> Result<bool> {
        if !self.unsaved_open_turn {
            return Ok(false);
        }
        let mut queue = HindsightRetainQueue::load(state_root)?;
        let bank = self.bank.clone();
        let saved = self.enqueue_current_segment(state_root, &mut queue, &bank)?;
        self.close_segment(state_root)?;
        Ok(saved)
    }

    /// Reverts the session to `target_turn`, deleting documents for `target_turn..=current_turn`
    /// from Hindsight and removing any unsent items from the retain queue.
    pub fn revert_to_turn(
        &mut self,
        state_root: &Path,
        target_turn: u64,
        queue: &mut HindsightRetainQueue,
        deleter: &dyn DocumentDeleter,
    ) -> Result<RevertReport> {
        let mut report = RevertReport::default();
        if target_turn <= self.current_turn {
            for turn in target_turn..=self.current_turn {
                let doc_id = turn_document_id(&self.session_id, turn);
                match deleter.delete(&self.bank, &doc_id) {
                    Ok(()) => report.deleted_documents += 1,
                    Err(e) => report.errors.push(format!("{}: {}", doc_id, e)),
                }
            }
        }
        report.removed_from_queue = queue.remove_from_turn(&self.session_id, target_turn)?;
        self.current_turn = target_turn.saturating_sub(1);
        self.save(state_root)?;
        Ok(report)
    }

    /// Forks this session's memory scope to a new child session starting from the current cursor.
    pub fn fork_to(&self, state_root: &Path, child_session_id: &str) -> Result<Self> {
        let child = Self {
            session_id: child_session_id.to_string(),
            bank: self.bank.clone(),
            current_turn: self.current_turn,
            retained_log_offset: self.retained_log_offset,
            quarantined: self.quarantined,
            injected_memory_ids: self.injected_memory_ids.clone(),
            parent_session_id: Some(self.session_id.clone()),
            forked_from_turn: Some(self.current_turn),
            segment: self.segment,
            segment_content: self.segment_content.clone(),
            last_retain_at: self.last_retain_at,
            last_user_turn_key: self.last_user_turn_key.clone(),
            last_saved_turn_key: self.last_saved_turn_key.clone(),
            unsaved_open_turn: false,
            unsaved: self.unsaved,
            tag: self.tag.clone(),
        };
        child.save(state_root)?;
        Ok(child)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::TempDir;

    #[test]
    fn test_segment_model_replaces_open_segment_and_throttles() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let mut sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        assert_eq!(sess.segment, 1);

        // Record a real user + assistant turn.
        sess.record_turn_text("do the thing", "the final answer", &state_root)
            .unwrap();
        assert!(sess.segment_content.contains("user: do the thing"));
        assert!(sess.segment_content.contains("assistant: the final answer"));

        // Open segment is due (never saved).
        assert!(sess.segment_due(Utc::now(), false));

        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        let enqueued = sess
            .enqueue_current_segment(&state_root, &mut queue, "bank-a")
            .unwrap();
        assert!(enqueued);
        assert_eq!(queue.items.len(), 1);
        assert_eq!(queue.items[0].id, "s1:1");

        // A second save of the open segment replaces it (still one item, same id).
        sess.record_turn_text("follow up", "follow up answer", &state_root)
            .unwrap();
        let mut queue2 = HindsightRetainQueue::load(&state_root).unwrap();
        queue2.items[0].finding = "first content".to_string();
        // Re-enqueue with same doc id to prove replace-not-multiply.
        queue2
            .enqueue_document_with_tags("s1:1", "bank-a", Vec::new(), "second content", "ctx")
            .unwrap();
        assert_eq!(queue2.items.len(), 1);
        assert_eq!(queue2.items[0].id, "s1:1");
        assert_eq!(queue2.items[0].finding, "second content");

        // Closing advances to the next segment.
        sess.close_segment(&state_root).unwrap();
        assert_eq!(sess.segment, 2);
        assert!(sess.segment_content.is_empty());
    }

    #[test]
    fn test_per_turn_recall_dedup_and_compaction() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();

        let items = vec![
            RecallItem {
                id: Some("m1".to_string()),
                text: "First memory".to_string(),
            },
            RecallItem {
                id: Some("m2".to_string()),
                text: "Second memory".to_string(),
            },
        ];

        let block1 = sess.format_new_recall_text(&items).unwrap();
        assert!(block1.contains("First memory"));
        assert!(block1.contains("Second memory"));

        // Second turn with same memories yields None.
        assert!(sess.format_new_recall_text(&items).is_none());

        // Compaction clears injected IDs so they can be injected again.
        sess.on_compaction(&state_root).unwrap();
        let block2 = sess.format_new_recall_text(&items).unwrap();
        assert!(block2.contains("First memory"));
    }

    #[test]
    fn test_revert_and_fork_over_http() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "DELETE",
            "/v1/default/banks/bank-a/documents/",
            MockResponse::with(200, "{}"),
        );

        let mut sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        sess.advance_turn(&state_root).unwrap(); // 1
        sess.advance_turn(&state_root).unwrap(); // 2
        sess.advance_turn(&state_root).unwrap(); // 3

        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("s1", 3, "bank-a", None, "f3", "c3")
            .unwrap();

        let deleter = HttpDocumentDeleter {
            url: Some(&url),
            api_key: None,
            config: None,
            job_proxy: None,
        };
        let report = sess
            .revert_to_turn(&state_root, 2, &mut queue, &deleter)
            .unwrap();
        assert_eq!(report.deleted_documents, 2);
        assert_eq!(report.removed_from_queue, 1);
        assert_eq!(sess.current_turn, 1);

        // Two DELETE requests, one per reverted turn document (the doc id's ':'
        // is percent-encoded in the URL path).
        let reqs = mock.recorded();
        assert!(reqs
            .iter()
            .filter(|r| r.method == "DELETE")
            .any(|r| r.path.ends_with("s1%3Aturn%3A2")));
        assert!(reqs
            .iter()
            .filter(|r| r.method == "DELETE")
            .any(|r| r.path.ends_with("s1%3Aturn%3A3")));

        let child = sess.fork_to(&state_root, "s1-fork").unwrap();
        assert_eq!(child.current_turn, 1);
        assert_eq!(child.parent_session_id.as_deref(), Some("s1"));
        assert_eq!(child.forked_from_turn, Some(1));
    }
}

#[cfg(test)]
mod hardening_tests {
    use super::*;
    use crate::core::hindsight_queue::deterministic_turn_document_id;
    use std::sync::Arc;
    use tempfile::TempDir;

    #[test]
    fn test_corrupt_session_and_queue_files_are_quarantined() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let sess_path = HindsightSessionState::state_path(&state_root, "s-corrupt");
        fs::create_dir_all(sess_path.parent().unwrap()).unwrap();
        fs::write(&sess_path, "{truncated json").unwrap();

        let sess = HindsightSessionState::load(&state_root, "s-corrupt", "bank-a").unwrap();
        assert!(sess.quarantined);
        assert!(!sess_path.exists());

        let q_path = HindsightRetainQueue::queue_path(&state_root);
        fs::write(&q_path, "{truncated queue").unwrap();
        let queue = HindsightRetainQueue::load(&state_root).unwrap();
        assert!(queue.items.is_empty());
        assert!(!q_path.exists());
    }

    #[test]
    fn test_truncated_log_does_not_resend() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut sess = HindsightSessionState::load(&state_root, "s-trunc", "bank-a").unwrap();
        let log1 = "line1\nline2\n";
        sess.retained_log_offset = log1.len();
        sess.save(&state_root).unwrap();

        // Log was truncated/rotated to shorter content
        assert!(sess.new_transcript_slice(&state_root, "short").is_none());
    }

    #[test]
    fn test_crash_between_enqueue_and_cursor_save_is_idempotent() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let doc_id = deterministic_turn_document_id("s-crash", 0, "turn1");

        // Enqueue durably, then simulate crash before cursor save
        let mut q1 = HindsightRetainQueue::load(&state_root).unwrap();
        q1.enqueue_turn_with_doc_id("s-crash", 1, &doc_id, "bank-a", None, "turn1", "ctx")
            .unwrap();

        // After restart, cursor is still 0, so it re-enqueues with the same doc_id (replaces)
        let mut q2 = HindsightRetainQueue::load(&state_root).unwrap();
        q2.enqueue_turn_with_doc_id("s-crash", 1, &doc_id, "bank-a", None, "turn1", "ctx")
            .unwrap();
        assert_eq!(q2.items.len(), 1);
        assert_eq!(q2.items[0].id, doc_id);
    }

    #[test]
    fn test_lost_state_produces_same_deterministic_doc_id() {
        let id1 = deterministic_turn_document_id("s-lost", 42, "hello world");
        let id2 = deterministic_turn_document_id("s-lost", 42, "hello world");
        assert_eq!(id1, id2);
    }

    #[test]
    fn test_concurrent_writers_do_not_corrupt_state() {
        let dir = TempDir::new().unwrap();
        let state_root = Arc::new(dir.path().join("state"));
        let mut handles = Vec::new();
        for i in 0..4 {
            let sr = Arc::clone(&state_root);
            handles.push(std::thread::spawn(move || {
                let mut sess = HindsightSessionState::load(&sr, "s-concurrent", "bank-a").unwrap();
                sess.current_turn += 1;
                sess.save(&sr).unwrap();
                let mut q = HindsightRetainQueue::load(&sr).unwrap();
                q.enqueue_turn("s-concurrent", i, "bank-a", None, "f", "c")
                    .unwrap();
            }));
        }
        for h in handles {
            h.join().unwrap();
        }
        let sess = HindsightSessionState::load(&state_root, "s-concurrent", "bank-a").unwrap();
        assert!(!sess.quarantined);
    }

    #[test]
    fn test_segment_rolls_when_content_exceeds_cap() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        assert_eq!(sess.segment, 1);

        // A first turn fits comfortably in the open segment.
        sess.record_turn_text("start", "reply", &state_root)
            .unwrap();
        assert_eq!(sess.segment, 1);

        // A turn large enough to push the open segment past the cap rolls it.
        let big = "x".repeat(MAX_SEGMENT_CONTENT_BYTES);
        sess.record_turn_text("", &big, &state_root).unwrap();

        // The open segment is the fresh one the large turn was written into.
        assert_eq!(sess.segment, 2);
        assert!(sess.segment_content.contains("assistant: "));
        assert!(sess.segment_content.contains(&big));

        // The rolled segment was enqueued for the periodic queue flush.
        let queue = HindsightRetainQueue::load(&state_root).unwrap();
        assert_eq!(queue.items.len(), 1);
        assert_eq!(queue.items[0].id, "s1:1");
        assert!(queue.items[0].finding.contains("user: start"));
    }
}
