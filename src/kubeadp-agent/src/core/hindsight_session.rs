// Copyright Contributors to the kubeadp project

//! Per-session Hindsight state: turn cursor, injected memory IDs, compaction,
//! revert, and fork handling (Phases 2 & 3).

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::{Path, PathBuf};

use crate::core::config::Config;
use crate::core::hindsight::{execute_delete_document, RecallItem};
use crate::core::hindsight_queue::{turn_document_id, HindsightRetainQueue};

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
    pub fn load(state_root: &Path, session_id: &str, bank: &str) -> Result<Self> {
        let path = Self::state_path(state_root, session_id);
        if !path.exists() {
            return Ok(Self {
                session_id: session_id.to_string(),
                bank: bank.to_string(),
                current_turn: 0,
                injected_memory_ids: Vec::new(),
                parent_session_id: None,
                forked_from_turn: None,
            });
        }
        let raw = fs::read_to_string(&path)
            .with_context(|| format!("Failed to read session state at {}", path.display()))?;
        let state: Self = serde_json::from_str(&raw)
            .with_context(|| format!("Failed to parse session state at {}", path.display()))?;
        Ok(state)
    }

    /// Atomically persists session state to disk.
    pub fn save(&self, state_root: &Path) -> Result<()> {
        let path = Self::state_path(state_root, &self.session_id);
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).with_context(|| {
                format!(
                    "Failed to create hindsight session dir {}",
                    parent.display()
                )
            })?;
        }
        let tmp_path = path.with_extension("json.tmp");
        let data = serde_json::to_string_pretty(self)?;
        fs::write(&tmp_path, data)
            .with_context(|| format!("Failed to write session state {}", tmp_path.display()))?;
        fs::rename(&tmp_path, &path)
            .with_context(|| format!("Failed to rename session state to {}", path.display()))?;
        Ok(())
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
    pub fn format_new_recall_block(&mut self, items: &[RecallItem]) -> Option<String> {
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
            Some(format!("<recalled-context>\n{}\n</recalled-context>", body))
        }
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
