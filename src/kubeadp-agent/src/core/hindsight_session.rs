// Copyright Contributors to the kubeadp project

//! Per-session Hindsight state: turn cursor, injected memory IDs, compaction,
//! revert, and fork handling (Phases 2 & 3).

use anyhow::Result;
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::{Path, PathBuf};

use crate::core::config::Config;
use crate::core::hindsight::{execute_delete_document, RecallItem};
use crate::core::hindsight_queue::{
    atomic_write_durable, fnv1a_64, quarantine_corrupt_file, turn_document_id, FileLock,
    HindsightRetainQueue,
};

/// Abstraction over `hindsight memory delete` for testing.
pub trait DocumentDeleter {
    fn delete(&self, bank: &str, document_id: &str) -> Result<()>;
}

/// Default deleter that shells out to `hindsight memory delete`.
pub struct CliDocumentDeleter<'a> {
    pub hindsight_path: &'a Path,
    pub url: Option<&'a str>,
    pub api_key: Option<&'a str>,
    pub profile: Option<&'a str>,
    pub config: Option<&'a Config>,
    pub job_proxy: Option<&'a str>,
}

impl<'a> DocumentDeleter for CliDocumentDeleter<'a> {
    fn delete(&self, bank: &str, document_id: &str) -> Result<()> {
        execute_delete_document(
            self.hindsight_path,
            bank,
            document_id,
            self.url,
            self.api_key,
            self.profile,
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

/// Per-session Hindsight tracking state persisted under `<state_root>/hindsight/sessions/<id>.json`.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct HindsightSessionState {
    pub session_id: String,
    pub bank: String,
    pub current_turn: u64,
    #[serde(default)]
    pub retained_log_offset: usize,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub retained_prefix_hash: Option<String>,
    #[serde(default)]
    pub quarantined: bool,
    #[serde(default)]
    pub injected_memory_ids: Vec<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub parent_session_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub forked_from_turn: Option<u64>,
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
                retained_prefix_hash: None,
                quarantined: false,
                injected_memory_ids: Vec::new(),
                parent_session_id: None,
                forked_from_turn: None,
            });
        }
        let raw = match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => {
                eprintln!(
                    "[hindsight warning] Failed to read session state {}: {}",
                    path.display(),
                    e
                );
                quarantine_corrupt_file(&path);
                return Ok(Self {
                    session_id: session_id.to_string(),
                    bank: bank.to_string(),
                    current_turn: 0,
                    retained_log_offset: 0,
                    retained_prefix_hash: None,
                    quarantined: true,
                    injected_memory_ids: Vec::new(),
                    parent_session_id: None,
                    forked_from_turn: None,
                });
            }
        };
        match serde_json::from_str::<Self>(&raw) {
            Ok(state) => Ok(state),
            Err(e) => {
                eprintln!(
                    "[hindsight warning] Corrupt session state {}: {}",
                    path.display(),
                    e
                );
                quarantine_corrupt_file(&path);
                Ok(Self {
                    session_id: session_id.to_string(),
                    bank: bank.to_string(),
                    current_turn: 0,
                    retained_log_offset: 0,
                    retained_prefix_hash: None,
                    quarantined: true,
                    injected_memory_ids: Vec::new(),
                    parent_session_id: None,
                    forked_from_turn: None,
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
    /// the log was not truncated or rotated (via `retained_prefix_hash`).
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
            eprintln!(
                "[hindsight warning] Log truncated for session '{}' (len={} < offset={}); skipping resend.",
                self.session_id,
                log_content.len(),
                self.retained_log_offset
            );
            self.retained_log_offset = log_content.len();
            self.retained_prefix_hash = Some(format!("{:016x}", fnv1a_64(log_content.as_bytes())));
            let _ = self.save(state_root);
            return None;
        }
        if let Some(ref expected_hash) = self.retained_prefix_hash {
            let actual_hash = format!(
                "{:016x}",
                fnv1a_64(&log_content.as_bytes()[..self.retained_log_offset])
            );
            if &actual_hash != expected_hash {
                eprintln!(
                    "[hindsight warning] Log content changed before offset for session '{}'; skipping resend.",
                    self.session_id
                );
                self.retained_log_offset = log_content.len();
                self.retained_prefix_hash =
                    Some(format!("{:016x}", fnv1a_64(log_content.as_bytes())));
                let _ = self.save(state_root);
                return None;
            }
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

    pub fn format_new_recall_block(&mut self, items: &[RecallItem]) -> Option<String> {
        self.format_new_recall_text(items)
            .map(|body| format!("<recalled-context>\n{}\n</recalled-context>", body))
    }

    /// Clears the injected memory IDs on compaction so relevant memories can be re-injected.
    pub fn on_compaction(&mut self, state_root: &Path) -> Result<()> {
        self.injected_memory_ids.clear();
        self.save(state_root)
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
            retained_prefix_hash: self.retained_prefix_hash.clone(),
            quarantined: self.quarantined,
            injected_memory_ids: self.injected_memory_ids.clone(),
            parent_session_id: Some(self.session_id.clone()),
            forked_from_turn: Some(self.current_turn),
        };
        child.save(state_root)?;
        Ok(child)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;
    use tempfile::TempDir;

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

        let block1 = sess.format_new_recall_block(&items).unwrap();
        assert!(block1.contains("First memory"));
        assert!(block1.contains("Second memory"));

        // Second turn with same memories yields None.
        assert!(sess.format_new_recall_block(&items).is_none());

        // Compaction clears injected IDs so they can be injected again.
        sess.on_compaction(&state_root).unwrap();
        let block2 = sess.format_new_recall_block(&items).unwrap();
        assert!(block2.contains("First memory"));
    }

    #[test]
    fn test_revert_and_fork_with_fake_cli() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let log_file = dir.path().join("delete.log");
        let fake_cli = dir.path().join("hindsight");
        let script = format!(
            "#!/bin/sh\necho \"$@\" >> \"{}\"\nexit 0\n",
            log_file.display()
        );
        fs::write(&fake_cli, script).unwrap();
        fs::set_permissions(&fake_cli, fs::Permissions::from_mode(0o755)).unwrap();

        let mut sess = HindsightSessionState::load(&state_root, "s1", "bank-a").unwrap();
        sess.advance_turn(&state_root).unwrap(); // 1
        sess.advance_turn(&state_root).unwrap(); // 2
        sess.advance_turn(&state_root).unwrap(); // 3

        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("s1", 3, "bank-a", None, "f3", "c3")
            .unwrap();

        let deleter = CliDocumentDeleter {
            hindsight_path: &fake_cli,
            url: None,
            api_key: None,
            profile: None,
            config: None,
            job_proxy: None,
        };
        let report = sess
            .revert_to_turn(&state_root, 2, &mut queue, &deleter)
            .unwrap();
        assert_eq!(report.deleted_documents, 2);
        assert_eq!(report.removed_from_queue, 1);
        assert_eq!(sess.current_turn, 1);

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
        sess.retained_prefix_hash = Some(format!("{:016x}", fnv1a_64(log1.as_bytes())));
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
}
