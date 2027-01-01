// Copyright Contributors to the kubeadp project

//! Durable, rate-limited, secret-redacted retain queue for Hindsight.
//!
//! Phase 1:
//! - Documents keyed per session turn (`<session_id>:turn:<turn_index>`) so resends replace.
//! - Unsent turns are persisted under `<state_root>/hindsight/retain_queue.json` and
//!   retried after a crash or restart.
//! - `<recalled-context>...</recalled-context>` blocks are stripped before retain.
//! - Common secret patterns are redacted before retain.
//! - Rate-limit aware batching respects the 10 requests/minute backend limit.

use anyhow::{Context, Result};
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, VecDeque};
use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::{Duration as StdDuration, Instant};

use crate::core::config::Config;
use crate::core::hindsight::{execute_retain_with_doc_id, HindsightApiError};
use crate::core::job::{JobMetadata, JobStatus};

/// Maximum number of per-job / per-session entries kept in `memory_status.json`.
pub const MAX_MEMORY_STATUS_ENTRIES: usize = 512;

/// Backend rate limit: maximum retain requests per 60-second window.
pub const MAX_RETAIN_REQUESTS_PER_MINUTE: usize = 10;

/// Deterministic 64-bit FNV-1a hash for content-based idempotency without extra crates.
pub fn fnv1a_64(data: &[u8]) -> u64 {
    let mut hash: u64 = 0xcbf29ce484222325;
    for &b in data {
        hash ^= b as u64;
        hash = hash.wrapping_mul(0x100000001b3);
    }
    hash
}

/// Canonical document ID for a session turn so resends replace the same document.
pub fn turn_document_id(session_id: &str, turn_index: u64) -> String {
    format!("{}:turn:{}", session_id, turn_index)
}

/// Deterministic document ID derived from session ID, byte offset, and content hash,
/// so even if the state directory is lost, re-sending produces the same document ID.
pub fn deterministic_turn_document_id(session_id: &str, offset: usize, content: &str) -> String {
    format!(
        "{}:turn:{}:{:016x}",
        session_id,
        offset,
        fnv1a_64(content.as_bytes())
    )
}

/// Advisory lockfile guard around read-modify-write operations on Hindsight state.
pub struct FileLock {
    lock_path: PathBuf,
}

impl FileLock {
    pub fn acquire(target_path: &Path) -> Result<Self> {
        if let Some(parent) = target_path.parent() {
            fs::create_dir_all(parent)?;
        }
        let lock_path = PathBuf::from(format!("{}.lock", target_path.display()));
        let deadline = Instant::now() + StdDuration::from_secs(2);
        loop {
            match OpenOptions::new()
                .write(true)
                .create_new(true)
                .open(&lock_path)
            {
                Ok(mut f) => {
                    let _ = writeln!(f, "{}", std::process::id());
                    return Ok(Self { lock_path });
                }
                Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => {
                    if Instant::now() >= deadline {
                        // Break stale lock after timeout so a crashed process never deadlocks.
                        let _ = fs::remove_file(&lock_path);
                    } else {
                        std::thread::sleep(StdDuration::from_millis(10));
                    }
                }
                Err(e) => {
                    return Err(e).with_context(|| {
                        format!("Failed to acquire lock {}", lock_path.display())
                    });
                }
            }
        }
    }
}

impl Drop for FileLock {
    fn drop(&mut self) {
        let _ = fs::remove_file(&self.lock_path);
    }
}

/// Atomically writes `data` to `path`: write temp file -> fsync file -> rename -> fsync dir.
pub fn atomic_write_durable(path: &Path, data: &[u8]) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .with_context(|| format!("Failed to create directory {}", parent.display()))?;
    }
    let tmp_path = path.with_extension("json.tmp");
    {
        let mut f = File::create(&tmp_path)
            .with_context(|| format!("Failed to create temp file {}", tmp_path.display()))?;
        f.write_all(data)
            .with_context(|| format!("Failed to write temp file {}", tmp_path.display()))?;
        f.sync_all()
            .with_context(|| format!("Failed to fsync temp file {}", tmp_path.display()))?;
    }
    fs::rename(&tmp_path, path).with_context(|| {
        format!(
            "Failed to rename {} to {}",
            tmp_path.display(),
            path.display()
        )
    })?;
    if let Some(parent) = path.parent() {
        if let Ok(dir) = File::open(parent) {
            let _ = dir.sync_all();
        }
    }
    Ok(())
}

/// Quarantines a corrupt or truncated state/queue file instead of crashing or resetting silently.
pub fn quarantine_corrupt_file(path: &Path) {
    let ts = Utc::now().timestamp();
    let quarantine_path = PathBuf::from(format!("{}.corrupt.{}", path.display(), ts));
    match fs::rename(path, &quarantine_path) {
        Ok(()) => tracing::warn!(
            component = "hindsight",
            path = %path.display(),
            quarantine = %quarantine_path.display(),
            error = "corrupt file quarantined",
            action = "degraded",
            "quarantined corrupt file"
        ),
        Err(e) => tracing::warn!(
            component = "hindsight",
            path = %path.display(),
            error = %e,
            action = "degraded",
            "failed to quarantine corrupt file"
        ),
    }
}

/// Strips all `<recalled-context>...</recalled-context>` blocks from text before retain.
pub fn strip_all_recalled_blocks(text: &str) -> String {
    let mut result = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(start) = rest.find("<recalled-context>") {
        result.push_str(&rest[..start]);
        let after_open = &rest[start + "<recalled-context>".len()..];
        if let Some(end) = after_open.find("</recalled-context>") {
            rest = after_open[end + "</recalled-context>".len()..].trim_start_matches('\n');
        } else {
            // Unclosed tag: keep remainder as-is to avoid data loss.
            result.push_str(&rest[start..]);
            rest = "";
            break;
        }
    }
    result.push_str(rest);
    result.trim().to_string()
}

/// Redacts common secret patterns from text before sending to Hindsight.
///
/// Delegates to the unified byte-level redactor ([`crate::core::redact`]) so
/// memory and terminal output apply the same rules.
pub fn redact_secrets(text: &str) -> String {
    String::from_utf8_lossy(&crate::core::redact::redact_secrets(text.as_bytes())).into_owned()
}

/// A queued retain item for a single session turn.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct RetainQueueItem {
    pub id: String,
    pub session_id: String,
    pub turn_index: u64,
    pub bank: String,
    pub tag: Option<String>,
    /// Additional memory tags (project, agent, "job", "failed", ...) sent on the
    /// retained memory. `#[serde(default)]` keeps items queued by older versions loadable.
    #[serde(default)]
    pub tags: Vec<String>,
    pub finding: String,
    pub context: String,
    pub created_at: DateTime<Utc>,
    pub attempts: u32,
    pub last_error: Option<String>,
}

/// A retain item the server permanently refused (4xx, excluding 408/429). It is
/// taken out of the active queue with its reason recorded, so it neither blocks
/// the remaining items nor is retried.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct AsideItem {
    pub id: String,
    pub reason: String,
    pub at: DateTime<Utc>,
}

/// Summary of a queue drain pass.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct DrainReport {
    pub sent: usize,
    pub failed: usize,
    pub rate_limited: usize,
    pub remaining: usize,
    /// Number of items set aside this pass because the server refused them with a
    /// permanent 4xx (except 408/429).
    pub aside: usize,
}

/// Abstraction over Hindsight memory retain execution for testing.
pub trait RetainExecutor {
    fn retain(&self, item: &RetainQueueItem) -> Result<()>;
}

/// Executor that sends an async retain request over the Hindsight HTTP API.
pub struct HttpRetainExecutor<'a> {
    pub url: Option<&'a str>,
    pub api_key: Option<&'a str>,
    pub config: Option<&'a Config>,
    pub job_proxy: Option<&'a str>,
}

impl<'a> RetainExecutor for HttpRetainExecutor<'a> {
    fn retain(&self, item: &RetainQueueItem) -> Result<()> {
        let tags = if !item.tags.is_empty() {
            item.tags.clone()
        } else {
            item.tag.clone().into_iter().collect::<Vec<_>>()
        };
        execute_retain_with_doc_id(
            &item.bank,
            &item.finding,
            &item.context,
            Some(&item.id),
            tags,
            self.url,
            self.api_key,
            self.config,
            self.job_proxy,
        )
    }
}

/// Durable, rate-limit aware retain queue stored under `<state_root>/hindsight/retain_queue.json`.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct HindsightRetainQueue {
    #[serde(skip)]
    path: PathBuf,
    pub items: Vec<RetainQueueItem>,
    /// Timestamps of recent successful/attempted requests within the last 60s.
    #[serde(default)]
    pub recent_requests: VecDeque<DateTime<Utc>>,
    /// Items the server permanently refused with a 4xx status (except 408/429),
    /// set aside with their reason so they no longer block the queue or get retried.
    #[serde(default)]
    pub aside: Vec<AsideItem>,
}

impl HindsightRetainQueue {
    /// Returns the queue file path under `state_root`.
    pub fn queue_path(state_root: &Path) -> PathBuf {
        state_root.join("hindsight").join("retain_queue.json")
    }

    /// Loads the queue from `<state_root>/hindsight/retain_queue.json`, or creates an empty one.
    /// Quarantines corrupt/truncated files instead of crashing.
    pub fn load(state_root: &Path) -> Result<Self> {
        let path = Self::queue_path(state_root);
        let _lock = FileLock::acquire(&path)?;
        Ok(Self::read(path))
    }

    /// Reads the queue file; the caller holds the file lock.
    fn read(path: PathBuf) -> Self {
        let empty = |path| Self {
            path,
            ..Self::default()
        };
        if !path.exists() {
            return empty(path);
        }
        let raw = match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => {
                tracing::warn!(
                    component = "hindsight",
                    path = %path.display(),
                    error = %e,
                    action = "degraded",
                    "failed to read retain queue"
                );
                quarantine_corrupt_file(&path);
                return empty(path);
            }
        };
        match serde_json::from_str::<Self>(&raw) {
            Ok(mut queue) => {
                queue.path = path;
                queue
            }
            Err(e) => {
                tracing::warn!(
                    component = "hindsight",
                    path = %path.display(),
                    error = %e,
                    action = "degraded",
                    "corrupt retain queue"
                );
                quarantine_corrupt_file(&path);
                empty(path)
            }
        }
    }

    /// Changes the queue on disk and takes over the result. The file is read
    /// again and written under one lock: jobs and sessions share the queue, so
    /// writing back the copy in memory would drop what others queued meanwhile.
    fn update<T>(&mut self, change: impl FnOnce(&mut Self) -> T) -> Result<T> {
        let _lock = FileLock::acquire(&self.path)?;
        let mut current = Self::read(self.path.clone());
        let result = change(&mut current);
        let data = serde_json::to_string_pretty(&current)?;
        atomic_write_durable(&self.path, data.as_bytes())?;
        *self = current;
        Ok(result)
    }

    /// Queues `item`; an item with the same document id is replaced.
    fn upsert(&mut self, item: RetainQueueItem) -> Result<()> {
        self.update(
            |queue| match queue.items.iter_mut().find(|i| i.id == item.id) {
                Some(existing) => *existing = item,
                None => queue.items.push(item),
            },
        )
    }

    /// Enqueues a turn for retain with an explicit or canonical document ID.
    #[allow(clippy::too_many_arguments)]
    pub fn enqueue_turn_with_doc_id(
        &mut self,
        session_id: &str,
        turn_index: u64,
        doc_id: &str,
        bank: &str,
        tag: Option<&str>,
        finding: &str,
        context: &str,
    ) -> Result<()> {
        let clean_finding = redact_secrets(&strip_all_recalled_blocks(finding));
        let clean_context = redact_secrets(&strip_all_recalled_blocks(context));
        self.upsert(RetainQueueItem {
            id: doc_id.to_string(),
            session_id: session_id.to_string(),
            turn_index,
            bank: bank.to_string(),
            tag: tag.map(|s| s.to_string()),
            tags: Vec::new(),
            finding: clean_finding,
            context: clean_context,
            created_at: Utc::now(),
            attempts: 0,
            last_error: None,
        })
    }

    /// Enqueues one retained document (a finished job) with a set of memory tags.
    /// document_id is unique per job so a retry replaces the previous document.
    pub fn enqueue_document_with_tags(
        &mut self,
        doc_id: &str,
        bank: &str,
        tags: Vec<String>,
        finding: &str,
        context: &str,
    ) -> Result<()> {
        self.enqueue_session_document(doc_id, doc_id, bank, tags, finding, context)
    }

    /// Enqueues a document of a session. The outcome of its save is reported
    /// under the session, whatever the document is called.
    pub fn enqueue_session_document(
        &mut self,
        session_id: &str,
        doc_id: &str,
        bank: &str,
        tags: Vec<String>,
        finding: &str,
        context: &str,
    ) -> Result<()> {
        let clean_finding = redact_secrets(&strip_all_recalled_blocks(finding));
        let clean_context = redact_secrets(&strip_all_recalled_blocks(context));
        self.upsert(RetainQueueItem {
            id: doc_id.to_string(),
            session_id: session_id.to_string(),
            turn_index: 0,
            bank: bank.to_string(),
            tag: None,
            tags,
            finding: clean_finding,
            context: clean_context,
            created_at: Utc::now(),
            attempts: 0,
            last_error: None,
        })
    }

    /// Enqueues a turn for retain, stripping recalled blocks and redacting secrets.
    /// If an item with the same `(session_id, turn_index)` already exists, it is replaced.
    pub fn enqueue_turn(
        &mut self,
        session_id: &str,
        turn_index: u64,
        bank: &str,
        tag: Option<&str>,
        finding: &str,
        context: &str,
    ) -> Result<()> {
        let id = turn_document_id(session_id, turn_index);
        self.enqueue_turn_with_doc_id(session_id, turn_index, &id, bank, tag, finding, context)
    }

    /// Removes queued items for a session at or after `from_turn` (used on revert).
    pub fn remove_from_turn(&mut self, session_id: &str, from_turn: u64) -> Result<usize> {
        self.update(|queue| {
            let before = queue.items.len();
            queue
                .items
                .retain(|item| !(item.session_id == session_id && item.turn_index >= from_turn));
            before - queue.items.len()
        })
    }

    /// Prunes request timestamps older than 60 seconds.
    fn prune_window(&mut self, now: DateTime<Utc>) {
        let cutoff = now - Duration::seconds(60);
        while let Some(&front) = self.recent_requests.front() {
            if front < cutoff {
                self.recent_requests.pop_front();
            } else {
                break;
            }
        }
    }

    /// Rebuilds the text of items queued by older versions (a job document whose
    /// `session_id` equals its own id, i.e. not a session-turn id) from the stored
    /// job where the job still exists. Items whose job is gone or that already carry
    /// text are sent as-is. Returns the number of items rebuilt.
    pub fn migrate_old_items(&mut self, state_root: &Path) -> Result<usize> {
        if self.items.iter().all(|item| item.session_id != item.id) {
            return Ok(0);
        }
        self.update(|queue| queue.rebuild_old_items(state_root))
    }

    fn rebuild_old_items(&mut self, state_root: &Path) -> usize {
        let mut rebuilt = 0;
        for item in self.items.iter_mut() {
            if item.session_id != item.id {
                // A session-turn id or otherwise-shaped id — leave it as-is.
                continue;
            }
            let Ok(job) = JobMetadata::load(state_root, &item.id) else {
                continue;
            };
            let Some(status) = job.status.as_ref() else {
                continue;
            };
            if !matches!(status, JobStatus::Done | JobStatus::Failed) {
                continue;
            }
            let (content, context, tags) = crate::core::hindsight::build_job_retain_document(
                &job.job_id,
                &job.project,
                &job.prompt,
                crate::core::hindsight::job_follow_up(&job).as_deref(),
                "",
                status,
                &job.branch,
                &[],
                "",
                "",
                job.engine.as_deref().unwrap_or(""),
            );
            item.finding = redact_secrets(&strip_all_recalled_blocks(&content));
            item.context = context;
            item.tags = tags;
            item.last_error = None;
            rebuilt += 1;
        }
        rebuilt
    }

    /// Sends the queued items, as many as the limit of 10 requests a minute
    /// allows. The queue is not locked during a request; the outcome of each one
    /// is written at once.
    pub fn drain_with_limit(
        &mut self,
        executor: &dyn RetainExecutor,
        now: DateTime<Utc>,
    ) -> Result<DrainReport> {
        self.prune_window(now);
        let mut report = DrainReport::default();
        let mut entry_updates: Vec<EntryUpdate> = Vec::new();
        let pending: Vec<String> = self.items.iter().map(|item| item.id.clone()).collect();

        for (idx, id) in pending.iter().enumerate() {
            if self.recent_requests.len() >= MAX_RETAIN_REQUESTS_PER_MINUTE {
                report.rate_limited = pending.len() - idx;
                break;
            }
            // Sent or removed by someone else since the last request.
            let Some(item) = self.items.iter().find(|i| &i.id == id).cloned() else {
                continue;
            };

            let error = executor.retain(&item).err();
            // A 4xx other than 408 and 429 is permanent: the item is set aside with
            // its reason, so that it does not block the queue and is not retried.
            let refused = error
                .as_ref()
                .and_then(|e| e.downcast_ref::<HindsightApiError>())
                .filter(|api| (400..=499).contains(&api.status) && !matches!(api.status, 408 | 429))
                .map(|api| format!("HTTP {}: {}", api.status, api.message));
            let error = refused.clone().or_else(|| error.map(|e| e.to_string()));
            match (&error, &refused) {
                (None, _) => report.sent += 1,
                (_, Some(_)) => report.aside += 1,
                _ => report.failed += 1,
            }
            entry_updates.push(EntryUpdate {
                key: item.session_id.clone(),
                bank: item.bank.clone(),
                saved_at: error.is_none().then_some(now),
                error: error.clone(),
            });

            self.update(|queue| {
                queue.prune_window(now);
                queue.recent_requests.push_back(now);
                if error.is_none() {
                    // An older refusal never overrides this successful save.
                    queue.aside.retain(|a| a.id != item.id);
                }
                // A document replaced during the request stays queued.
                let position = queue
                    .items
                    .iter()
                    .position(|i| i.id == item.id && i.created_at == item.created_at);
                if let Some(position) = position {
                    if error.is_none() || refused.is_some() {
                        queue.items.remove(position);
                    } else {
                        queue.items[position].attempts += 1;
                        queue.items[position].last_error = error;
                    }
                }
                if let Some(reason) = refused {
                    queue.aside.push(AsideItem {
                        id: item.id,
                        reason,
                        at: now,
                    });
                }
            })?;
        }

        report.remaining = self.items.len();
        self.update_memory_status(report.sent > 0, &entry_updates);
        Ok(report)
    }

    /// Persists the runtime memory status (waiting documents, last successful
    /// save, last error, and per-job/per-session entries) under the queue lock
    /// so concurrent writers (job runners and the flush loop) never lose updates.
    fn update_memory_status(&self, saved: bool, entry_updates: &[EntryUpdate]) {
        let Some(state_root) = self.path.parent().and_then(|p| p.parent()) else {
            return;
        };
        let waiting = self.items.len();
        let fallback_err = self
            .items
            .last()
            .and_then(|i| i.last_error.clone())
            .or_else(|| self.aside.last().map(|a| a.reason.clone()));
        let now = Utc::now();
        modify_memory_status(state_root, |status| {
            status.waiting = waiting;
            if saved {
                status.last_success_at = Some(now);
                status.last_error = None;
            } else {
                status.last_error = fallback_err;
            }
            for u in entry_updates {
                let entry = status.entries.entry(u.key.clone()).or_default();
                entry.bank = Some(u.bank.clone());
                entry.updated_at = Some(u.saved_at.unwrap_or(now));
                if let Some(ts) = u.saved_at {
                    entry.last_success_at = Some(ts);
                    entry.last_error = None;
                } else if let Some(msg) = &u.error {
                    entry.last_error = Some(msg.clone());
                }
            }
            cap_memory_entries(&mut status.entries, MAX_MEMORY_STATUS_ENTRIES);
        });
    }
}

struct EntryUpdate {
    key: String,
    bank: String,
    saved_at: Option<DateTime<Utc>>,
    error: Option<String>,
}

/// Per-job or per-session outcome of the last Hindsight memory save attempt.
#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryEntryStatus {
    /// The bank targeted by the last save attempt for this job or session.
    pub bank: Option<String>,
    /// When the last save for this job or session succeeded.
    pub last_success_at: Option<DateTime<Utc>>,
    /// The most recent save error for this job or session, if any.
    pub last_error: Option<String>,
    /// Last update timestamp used for bounded eviction.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub updated_at: Option<DateTime<Utc>>,
}

/// Runtime memory status of the worker's Hindsight integration, surfaced so the
/// operator and dashboard can see whether saves are succeeding and how many
/// documents are waiting behind a rate limit or an error.
#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryStatus {
    /// The bank the worker last targeted for a save.
    pub bank: Option<String>,
    /// Number of documents waiting to be sent (queued items only; set-aside
    /// permanent 4xx items are failed, not waiting).
    pub waiting: usize,
    /// When the last document save succeeded.
    pub last_success_at: Option<DateTime<Utc>>,
    /// The most recent save error, if any.
    pub last_error: Option<String>,
    /// Per-job / per-session save outcomes keyed by `session_id` (job id for jobs).
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub entries: BTreeMap<String, MemoryEntryStatus>,
}

impl MemoryStatus {
    /// Returns true when no bank, waiting count, save timestamp, or error is recorded.
    pub fn is_empty(&self) -> bool {
        self.bank.is_none()
            && self.waiting == 0
            && self.last_success_at.is_none()
            && self.last_error.is_none()
    }

    /// Derived save lifecycle state for the API: `"waiting"`, `"saved"`,
    /// `"failed"`, or `None` when nothing has been recorded yet.
    pub fn save_state(&self) -> Option<&'static str> {
        if self.waiting > 0 {
            Some("waiting")
        } else if self.last_success_at.is_some() && self.last_error.is_none() {
            Some("saved")
        } else if self.last_error.is_some() {
            Some("failed")
        } else {
            None
        }
    }

    /// Serializes the public API representation (`bank`, `waiting`, `last_success_at`, `last_error`, `state`).
    pub fn to_api_json(&self) -> serde_json::Value {
        let mut obj = serde_json::json!({
            "bank": self.bank,
            "waiting": self.waiting,
            "last_success_at": self.last_success_at.map(|t| t.to_rfc3339()),
            "last_error": self.last_error,
        });
        if let Some(state) = self.save_state() {
            obj["state"] = serde_json::json!(state);
        }
        obj
    }
}

/// Read-only in-memory snapshot of `memory_status.json` and `retain_queue.json`,
/// loaded once per request so list endpoints never re-read the files per item.
#[derive(Debug, Clone, Default)]
pub struct MemoryStatusSnapshot {
    status: MemoryStatus,
    queue: Option<HindsightRetainQueue>,
}

impl MemoryStatusSnapshot {
    /// Loads both status files once without creating directories or lock files.
    pub fn load(state_root: &Path) -> Self {
        let status: MemoryStatus = std::fs::read(memory_status_path(state_root))
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default();
        let queue = load_queue_readonly(state_root);
        Self { status, queue }
    }

    /// Derives the memory status for one job or session from the cached snapshot.
    pub fn for_key(&self, key: &str, default_bank: Option<&str>) -> MemoryStatus {
        let entry = self.status.entries.get(key);

        let mut bank = entry
            .and_then(|e| e.bank.clone())
            .or_else(|| default_bank.map(|b| b.to_string()));
        let last_success_at = entry.and_then(|e| e.last_success_at);
        let mut last_error = entry.and_then(|e| e.last_error.clone());
        let mut waiting = 0usize;

        if let Some(queue) = &self.queue {
            let key_prefix = format!("{key}:");
            for item in &queue.items {
                if item.session_id == key || item.id == key {
                    waiting += 1;
                    if bank.is_none() && !item.bank.is_empty() {
                        bank = Some(item.bank.clone());
                    }
                    if let Some(err) = &item.last_error {
                        last_error = Some(err.clone());
                    }
                }
            }
            // Set-aside items (permanent 4xx) are failed, NOT waiting. Ignore
            // any aside record older than or equal to a later successful save.
            let mut latest_aside: Option<&AsideItem> = None;
            for aside in &queue.aside {
                if aside.id == key || aside.id.starts_with(&key_prefix) {
                    if let Some(saved_at) = last_success_at {
                        if aside.at <= saved_at {
                            continue;
                        }
                    }
                    if latest_aside.is_none_or(|prev| aside.at > prev.at) {
                        latest_aside = Some(aside);
                    }
                }
            }
            if waiting == 0 {
                if let Some(aside) = latest_aside {
                    last_error = Some(aside.reason.clone());
                }
            }
        }

        MemoryStatus {
            bank,
            waiting,
            last_success_at,
            last_error,
            entries: BTreeMap::new(),
        }
    }
}

fn memory_status_path(state_root: &Path) -> PathBuf {
    state_root.join("hindsight").join("memory_status.json")
}

/// Evicts the oldest entries when `entries.len()` exceeds `max`.
fn cap_memory_entries(entries: &mut BTreeMap<String, MemoryEntryStatus>, max: usize) {
    while entries.len() > max {
        let oldest = entries
            .iter()
            .min_by_key(|(k, v)| (v.updated_at.or(v.last_success_at), k.as_str()))
            .map(|(k, _)| k.clone());
        match oldest {
            Some(k) => {
                entries.remove(&k);
            }
            None => break,
        }
    }
}

/// Performs a read-modify-write on `memory_status.json` while holding the queue
/// lock so concurrent runners and the periodic flush loop never lose updates.
fn modify_memory_status(state_root: &Path, f: impl FnOnce(&mut MemoryStatus)) {
    let lock_target = HindsightRetainQueue::queue_path(state_root);
    let _lock = match FileLock::acquire(&lock_target) {
        Ok(lock) => lock,
        Err(e) => {
            tracing::warn!(
                component = "hindsight",
                error = %e,
                action = "ignored",
                "the memory status was not updated"
            );
            return;
        }
    };
    let path = memory_status_path(state_root);
    let mut status: MemoryStatus = std::fs::read(&path)
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .unwrap_or_default();
    f(&mut status);
    if let Some(parent) = path.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    let _ = atomic_write_durable(&path, &serde_json::to_vec(&status).unwrap_or_default());
}

/// Reads the retain queue without creating directories or lock files.
fn load_queue_readonly(state_root: &Path) -> Option<HindsightRetainQueue> {
    let path = HindsightRetainQueue::queue_path(state_root);
    let raw = std::fs::read_to_string(&path).ok()?;
    serde_json::from_str::<HindsightRetainQueue>(&raw).ok()
}

/// Reads the runtime memory status, deriving the waiting count from queued
/// items only (set-aside permanent 4xx items are failed, not waiting).
pub fn memory_status(state_root: &Path) -> MemoryStatus {
    let mut status: MemoryStatus = std::fs::read(memory_status_path(state_root))
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .unwrap_or_default();
    if let Some(queue) = load_queue_readonly(state_root) {
        status.waiting = queue.items.len();
    }
    status
}

/// Reads the runtime memory status for a single job or session (read-only: never
/// creates directories or lock files).
pub fn memory_status_for_key(
    state_root: &Path,
    key: &str,
    default_bank: Option<&str>,
) -> MemoryStatus {
    MemoryStatusSnapshot::load(state_root).for_key(key, default_bank)
}

/// Records the bank a save targeted so `memory_status` can report it.
pub fn record_memory_bank(state_root: &Path, bank: &str) {
    modify_memory_status(state_root, |status| {
        status.bank = Some(bank.to_string());
    });
}

/// Forgets the save outcome of a job or session (its status entry and its
/// set-aside items): before a retry, so that the earlier run does not look like
/// the result of the new one, and when the job is cleaned or the session is
/// deleted. Saves that still wait stay in the queue and are delivered.
pub fn forget_memory_outcome(state_root: &Path, key: &str) {
    let key_prefix = format!("{key}:");
    let queue_path = HindsightRetainQueue::queue_path(state_root);
    let Ok(_lock) = FileLock::acquire(&queue_path) else {
        return;
    };
    if let Some(mut queue) = load_queue_readonly(state_root) {
        let before = queue.aside.len();
        queue
            .aside
            .retain(|a| a.id != key && !a.id.starts_with(&key_prefix));
        if queue.aside.len() != before {
            if let Ok(data) = serde_json::to_string_pretty(&queue) {
                let _ = atomic_write_durable(&queue_path, data.as_bytes());
            }
        }
    }
    let path = memory_status_path(state_root);
    let status = std::fs::read(&path)
        .ok()
        .and_then(|b| serde_json::from_slice::<MemoryStatus>(&b).ok());
    if let Some(mut status) = status {
        if status.entries.remove(key).is_some() {
            let _ = atomic_write_durable(&path, &serde_json::to_vec(&status).unwrap_or_default());
        }
    }
}

/// Flushes pending retain queue items on shutdown/SIGTERM within a bounded timeout.
pub fn flush_retain_queue_bounded(
    state_root: &Path,
    executor: &dyn RetainExecutor,
    timeout: StdDuration,
) -> Result<DrainReport> {
    let deadline = Instant::now() + timeout;
    let mut queue = HindsightRetainQueue::load(state_root)?;
    let mut total = DrainReport::default();
    while !queue.items.is_empty() && Instant::now() < deadline {
        let report = queue.drain_with_limit(executor, Utc::now())?;
        total.sent += report.sent;
        total.failed += report.failed;
        total.rate_limited = report.rate_limited;
        total.remaining = report.remaining;
        if report.sent == 0 {
            break;
        }
    }
    Ok(total)
}

/// Loads the retain queue, rebuilds any legacy items left by older versions from
/// their stored job (where the job still exists), and drains as many items as the
/// 10-requests/minute rate limit allows. Used by the periodic background flush so
/// waiting items (for example those left over by a 5xx/429 response) are retried
/// even when no job or session ends.
pub fn drain_queued(state_root: &Path, executor: &dyn RetainExecutor) -> Result<DrainReport> {
    let mut queue = HindsightRetainQueue::load(state_root)?;
    let _ = queue.migrate_old_items(state_root)?;
    queue.drain_with_limit(executor, Utc::now())
}

#[cfg(test)]
mod tests {
    use super::*;
    use tempfile::TempDir;

    #[test]
    fn test_strip_all_recalled_blocks() {
        let input = "<recalled-context>\nold mem\n</recalled-context>\n\nHello\n<recalled-context>\nmore\n</recalled-context>\nWorld";
        assert_eq!(strip_all_recalled_blocks(input), "Hello\nWorld");
    }

    #[test]
    fn test_redact_secrets() {
        let input = "Authorization: Bearer abcdef12345678\ntoken=ghp_1234567890abcdef123456\nHINDSIGHT_API_KEY=secret123\n-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----";
        let out = redact_secrets(input);
        assert!(out.contains("Bearer **************"));
        assert!(out.contains("ghp_**********************"));
        assert!(out.contains("HINDSIGHT_API_KEY=*********"));
        assert!(out.contains("[REDACTED_PRIVATE_KEY]"));
        assert!(!out.contains("abcdef12345678"));
        assert!(!out.contains("ghp_1234567890abcdef123456"));
        assert!(!out.contains("secret123"));

        // The cut of an endless private key may fall inside a character.
        let open = format!("-----BEGIN PRIVATE KEY-----x{}", "é".repeat(20_000));
        assert!(redact_secrets(&open).contains("[REDACTED_PRIVATE_KEY]"));
    }

    #[test]
    fn test_durable_queue_idempotent_and_rate_limited_over_http() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        // Enqueue 12 turns; turn 1 is resent so it should replace in-place (12 total).
        for t in 1..=12 {
            queue
                .enqueue_turn("sess-1", t, "bank-a", Some("tag1"), "finding", "ctx")
                .unwrap();
        }
        queue
            .enqueue_turn(
                "sess-1",
                1,
                "bank-a",
                Some("tag1"),
                "updated finding",
                "ctx",
            )
            .unwrap();
        assert_eq!(queue.items.len(), 12);
        assert_eq!(queue.items[0].finding, "updated finding");

        // Reload from disk to verify durability.
        let mut reloaded = HindsightRetainQueue::load(&state_root).unwrap();
        assert_eq!(reloaded.items.len(), 12);

        let exec = HttpRetainExecutor {
            url: Some(&url),
            api_key: Some("test-key"),
            config: None,
            job_proxy: None,
        };
        let now = Utc::now();
        let report = reloaded.drain_with_limit(&exec, now).unwrap();
        assert_eq!(report.sent, 10);
        assert_eq!(report.rate_limited, 2);
        assert_eq!(report.remaining, 2);

        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 10);
        // Every request carries the document id and its own item payload.
        assert!(reqs.iter().any(|r| r.body.contains("sess-1:turn:1")));
        let first = serde_json::from_str::<serde_json::Value>(&reqs[0].body).unwrap();
        assert_eq!(first["async"], true);
        assert_eq!(first["items"][0]["content"], "updated finding");
        assert_eq!(first["items"][0]["tags"][0], "tag1");
    }

    /// Queues further documents while a request is under way.
    struct QueueDuringRequest<'a>(&'a Path);

    impl RetainExecutor for QueueDuringRequest<'_> {
        fn retain(&self, item: &RetainQueueItem) -> Result<()> {
            let mut other = HindsightRetainQueue::load(self.0)?;
            other.enqueue_turn("sess-b", 1, "bank-a", None, "from another run", "ctx")?;
            other.enqueue_turn_with_doc_id(
                &item.session_id,
                item.turn_index,
                &item.id,
                &item.bank,
                None,
                "newer text",
                "ctx",
            )
        }
    }

    #[test]
    fn drain_keeps_what_is_queued_during_a_request() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("sess-a", 1, "bank-a", None, "first text", "ctx")
            .unwrap();

        let report = queue
            .drain_with_limit(&QueueDuringRequest(&state_root), Utc::now())
            .unwrap();
        assert_eq!((report.sent, report.remaining), (1, 2));

        let stored = HindsightRetainQueue::load(&state_root).unwrap();
        let mut texts: Vec<&str> = stored.items.iter().map(|i| i.finding.as_str()).collect();
        texts.sort_unstable();
        assert_eq!(texts, ["from another run", "newer text"]);
    }

    #[test]
    fn test_drain_sets_aside_permanent_4xx() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(400, r#"{"error":"bad request"}"#),
        );

        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("sess-a", 1, "bank-a", Some("tag1"), "finding", "ctx")
            .unwrap();
        let exec = HttpRetainExecutor {
            url: Some(&url),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report = queue.drain_with_limit(&exec, Utc::now()).unwrap();
        assert_eq!(report.aside, 1);
        assert_eq!(report.sent, 0);
        assert!(
            queue.items.is_empty(),
            "permanent 4xx is removed from the live queue"
        );
        assert_eq!(queue.aside.len(), 1);
        assert!(
            queue.aside[0].reason.contains("400"),
            "reason should carry the status: {}",
            queue.aside[0].reason
        );

        // The aside is persisted so it is not retried on the next drain.
        let reloaded = HindsightRetainQueue::load(&state_root).unwrap();
        assert_eq!(reloaded.aside.len(), 1);
    }

    #[test]
    fn test_drain_keeps_429_and_5xx_for_retry() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        // 429: rate-limited, kept and retried later.
        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(429, r#"{}"#),
        );
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("sess-a", 1, "bank-a", Some("tag1"), "finding", "ctx")
            .unwrap();
        let exec = HttpRetainExecutor {
            url: Some(&url),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report = queue.drain_with_limit(&exec, Utc::now()).unwrap();
        assert_eq!(report.failed, 1);
        assert_eq!(report.aside, 0);
        assert_eq!(queue.items.len(), 1, "429 keeps the item for retry");
        assert!(queue.items[0].last_error.is_some());
        assert_eq!(queue.aside.len(), 0);

        // 5xx: transient, also kept (fresh state root so the 429 case above
        // does not leave its kept item behind in the same store).
        let dir5 = TempDir::new().unwrap();
        let state_root5 = dir5.path().join("state");
        let (mock5, url5) = HindsightMock::start();
        mock5.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(500, r#"{}"#),
        );
        let mut queue2 = HindsightRetainQueue::load(&state_root5).unwrap();
        queue2
            .enqueue_turn("sess-b", 1, "bank-a", Some("tag1"), "finding", "ctx")
            .unwrap();
        let exec5 = HttpRetainExecutor {
            url: Some(&url5),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report5 = queue2.drain_with_limit(&exec5, Utc::now()).unwrap();
        assert_eq!(report5.failed, 1);
        assert_eq!(report5.aside, 0);
        assert_eq!(queue2.items.len(), 1);
    }

    #[test]
    fn test_drain_queued_rebuilds_legacy_job_item() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        // Old-version queue entry whose document id equals a stored job id.
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn_with_doc_id(
                "job-9",
                1,
                "job-9",
                "bank-a",
                Some("tag-x"),
                "OLD FILLER",
                "OLDC",
            )
            .unwrap();
        assert_eq!(queue.items[0].session_id, "job-9");
        drop(queue);

        // Stored job with real text.
        let job = crate::core::job::JobMetadata {
            job_id: "job-9".to_string(),
            project: "proj".to_string(),
            prompt: "do the thing".to_string(),
            resolved_prompt: "do the thing".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: String::new(),
            add_dirs: Vec::new(),
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: std::path::PathBuf::from("/tmp/wt"),
            branch: "main".to_string(),
            base_ref: String::new(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: None,
            status: Some(crate::core::job::JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            sandbox_info: None,
            engine: Some("opencode".to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        job.save(&state_root).unwrap();

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        let exec = HttpRetainExecutor {
            url: Some(&url),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report = drain_queued(&state_root, &exec).unwrap();
        assert_eq!(report.sent, 1);
        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 1);
        let body = serde_json::from_str::<serde_json::Value>(&reqs[0].body).unwrap();
        assert_eq!(body["items"][0]["document_id"], "job-9");
        let content = body["items"][0]["content"].as_str().unwrap();
        assert!(
            content.contains("do the thing"),
            "content should be rebuilt from the stored job: {content}"
        );
        assert!(content.contains("Status:"));
    }

    #[test]
    fn test_memory_status_tracks_last_save_waiting_and_error() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        std::fs::create_dir_all(state_root.join("hindsight")).unwrap();
        record_memory_bank(&state_root, "bank-x");
        let mut status = memory_status(&state_root);
        assert_eq!(status.bank.as_deref(), Some("bank-x"));
        assert_eq!(status.waiting, 0);
        // A waiting item raises the waiting count.
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_turn("s1", 1, "bank-x", Some("tag"), "finding", "ctx")
            .unwrap();
        status = memory_status(&state_root);
        assert_eq!(status.waiting, 1);
        assert!(status.last_success_at.is_none());
        assert!(status.last_error.is_none());
    }

    #[test]
    fn test_memory_status_for_key_isolates_jobs_and_sessions() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        // Job A succeeds, Job B fails with 500, Session S1 waits on 400 aside.
        let (mock_ok, url_ok) = HindsightMock::start();
        mock_ok.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_document_with_tags("job-a", "bank-a", vec!["job".into()], "done", "ctx")
            .unwrap();
        let exec_ok = HttpRetainExecutor {
            url: Some(&url_ok),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report = queue.drain_with_limit(&exec_ok, Utc::now()).unwrap();
        assert_eq!(report.sent, 1);

        let (mock_err, url_err) = HindsightMock::start();
        mock_err.add_rule(
            "POST",
            "/v1/default/banks/bank-b/memories",
            MockResponse::with(500, r#"{"error":"boom"}"#),
        );
        queue
            .enqueue_document_with_tags("job-b", "bank-b", vec!["job".into()], "work", "ctx")
            .unwrap();
        let exec_err = HttpRetainExecutor {
            url: Some(&url_err),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let report = queue.drain_with_limit(&exec_err, Utc::now()).unwrap();
        assert_eq!(report.failed, 1);

        let st_a = memory_status_for_key(&state_root, "job-a", None);
        assert_eq!(st_a.bank.as_deref(), Some("bank-a"));
        assert_eq!(st_a.waiting, 0);
        assert!(st_a.last_success_at.is_some());
        assert!(st_a.last_error.is_none());

        let st_b = memory_status_for_key(&state_root, "job-b", None);
        assert_eq!(st_b.bank.as_deref(), Some("bank-b"));
        assert_eq!(st_b.waiting, 1);
        assert!(st_b.last_success_at.is_none());
        assert!(st_b.last_error.is_some());

        let st_c = memory_status_for_key(&state_root, "job-c", None);
        assert!(st_c.is_empty());

        // Session turn keyed by session id.
        queue
            .enqueue_turn("sess-1", 1, "bank-s", None, "turn text", "ctx")
            .unwrap();
        let st_s1 = memory_status_for_key(&state_root, "sess-1", None);
        assert_eq!(st_s1.bank.as_deref(), Some("bank-s"));
        assert_eq!(st_s1.waiting, 1);
        assert!(st_s1.last_success_at.is_none());
    }

    #[test]
    fn the_saves_of_a_session_are_reported_under_the_session() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        use crate::core::hindsight_session::HindsightSessionState;
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut session = HindsightSessionState::load(&state_root, "sess", "bank-a").unwrap();
        session
            .record_turn_text("question", "answer", &state_root)
            .unwrap();
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        assert!(session
            .enqueue_current_segment(&state_root, &mut queue, "bank-a")
            .unwrap());

        // Nothing listens on this port.
        let refused = HttpRetainExecutor {
            url: Some("http://127.0.0.1:9"),
            api_key: None,
            config: None,
            job_proxy: None,
        };
        let report = queue.drain_with_limit(&refused, Utc::now()).unwrap();
        assert_eq!(report.failed, 1);
        let status = memory_status_for_key(&state_root, "sess", None);
        assert_eq!(status.waiting, 1);
        assert!(status.last_error.is_some(), "{status:?}");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        let working = HttpRetainExecutor {
            url: Some(&url),
            api_key: None,
            config: None,
            job_proxy: None,
        };
        assert_eq!(
            queue.drain_with_limit(&working, Utc::now()).unwrap().sent,
            1
        );
        let status = memory_status_for_key(&state_root, "sess", None);
        assert_eq!(status.waiting, 0);
        assert!(status.last_error.is_none(), "{status:?}");
        assert!(status.last_success_at.is_some());
    }

    #[test]
    fn test_aside_not_waiting_and_later_success_clears_old_reason() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        // First attempt hits permanent 400 -> set aside (failed, NOT waiting).
        let (mock_400, url_400) = HindsightMock::start();
        mock_400.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(400, r#"{"error":"bad payload"}"#),
        );
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_document_with_tags("job-x", "bank-a", vec!["job".into()], "bad", "ctx")
            .unwrap();
        let exec_400 = HttpRetainExecutor {
            url: Some(&url_400),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let r1 = queue.drain_with_limit(&exec_400, Utc::now()).unwrap();
        assert_eq!(r1.aside, 1);

        let st_failed = memory_status_for_key(&state_root, "job-x", None);
        assert_eq!(
            st_failed.waiting, 0,
            "set-aside item must not count as waiting"
        );
        assert_eq!(st_failed.save_state(), Some("failed"));
        assert!(
            st_failed
                .last_error
                .as_deref()
                .unwrap_or("")
                .contains("400"),
            "expected 400 reason, got {:?}",
            st_failed.last_error
        );
        assert_eq!(memory_status(&state_root).waiting, 0);

        // Later retry succeeds for the same id -> old 400 reason must not override it.
        let (mock_ok, url_ok) = HindsightMock::start();
        mock_ok.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-2"}"#),
        );
        queue
            .enqueue_document_with_tags("job-x", "bank-a", vec!["job".into()], "fixed", "ctx")
            .unwrap();
        let exec_ok = HttpRetainExecutor {
            url: Some(&url_ok),
            api_key: Some("k"),
            config: None,
            job_proxy: None,
        };
        let r2 = queue
            .drain_with_limit(&exec_ok, Utc::now() + Duration::seconds(5))
            .unwrap();
        assert_eq!(r2.sent, 1);
        assert!(
            queue.aside.is_empty(),
            "stale aside should be removed on success"
        );

        let st_ok = memory_status_for_key(&state_root, "job-x", None);
        assert_eq!(st_ok.waiting, 0);
        assert_eq!(st_ok.save_state(), Some("saved"));
        assert!(st_ok.last_success_at.is_some());
        assert!(st_ok.last_error.is_none());
    }

    #[test]
    fn test_forget_memory_outcome_keeps_waiting_saves_and_cap() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let mut queue = HindsightRetainQueue::load(&state_root).unwrap();
        queue
            .enqueue_document_with_tags("job-r", "bank-a", vec!["job".into()], "x", "ctx")
            .unwrap();
        queue
            .update(|q| {
                q.aside.push(AsideItem {
                    id: "job-r".into(),
                    reason: "HTTP 400: old".into(),
                    at: Utc::now(),
                })
            })
            .unwrap();
        modify_memory_status(&state_root, |st| {
            st.entries.insert(
                "job-r".into(),
                MemoryEntryStatus {
                    bank: Some("bank-a".into()),
                    last_success_at: Some(Utc::now()),
                    last_error: None,
                    updated_at: Some(Utc::now()),
                },
            );
        });

        // The outcome is forgotten; the save that still waits is kept.
        forget_memory_outcome(&state_root, "job-r");
        let after_reset = MemoryStatusSnapshot::load(&state_root);
        assert!(!after_reset.status.entries.contains_key("job-r"));
        assert!(after_reset.queue.as_ref().unwrap().aside.is_empty());
        assert_eq!(after_reset.queue.as_ref().unwrap().items.len(), 1);

        // Cap evicts the oldest entries beyond MAX_MEMORY_STATUS_ENTRIES.
        let base = Utc::now();
        modify_memory_status(&state_root, |st| {
            for i in 0..(MAX_MEMORY_STATUS_ENTRIES + 25) {
                st.entries.insert(
                    format!("e-{i:04}"),
                    MemoryEntryStatus {
                        bank: Some("b".into()),
                        last_success_at: None,
                        last_error: None,
                        updated_at: Some(base + Duration::seconds(i as i64)),
                    },
                );
            }
            cap_memory_entries(&mut st.entries, MAX_MEMORY_STATUS_ENTRIES);
        });
        let capped = MemoryStatusSnapshot::load(&state_root);
        assert_eq!(capped.status.entries.len(), MAX_MEMORY_STATUS_ENTRIES);
        assert!(!capped.status.entries.contains_key("e-0000"));
        assert!(capped
            .status
            .entries
            .contains_key(&format!("e-{:04}", MAX_MEMORY_STATUS_ENTRIES + 24)));
    }

    #[test]
    fn test_parallel_memory_status_writers_lose_no_updates() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        std::fs::create_dir_all(state_root.join("hindsight")).unwrap();

        let threads = 8;
        // Every update is flushed to the disk while the others wait with a time
        // limit: few enough for a slow disk.
        let per_thread = 3;
        let mut handles = Vec::new();
        for t in 0..threads {
            let root = state_root.clone();
            handles.push(std::thread::spawn(move || {
                let now = Utc::now();
                for i in 0..per_thread {
                    let key = format!("t{t}-j{i}");
                    modify_memory_status(&root, |st| {
                        st.entries.insert(
                            key,
                            MemoryEntryStatus {
                                bank: Some("b".into()),
                                last_success_at: Some(now),
                                last_error: None,
                                updated_at: Some(now),
                            },
                        );
                    });
                }
            }));
        }
        for h in handles {
            h.join().unwrap();
        }
        let snap = MemoryStatusSnapshot::load(&state_root);
        assert_eq!(
            snap.status.entries.len(),
            threads * per_thread,
            "concurrent locked writers must not lose entries"
        );
    }
}
