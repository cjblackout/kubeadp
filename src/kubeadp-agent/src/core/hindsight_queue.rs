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
use std::collections::VecDeque;
use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::{Duration as StdDuration, Instant};

use crate::core::config::Config;
use crate::core::hindsight::{execute_retain_with_doc_id, HindsightApiError};
use crate::core::job::{JobMetadata, JobStatus};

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
        Ok(()) => eprintln!(
            "[hindsight warning] Quarantined corrupt file {} -> {}",
            path.display(),
            quarantine_path.display()
        ),
        Err(e) => eprintln!(
            "[hindsight warning] Failed to quarantine corrupt file {}: {}",
            path.display(),
            e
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
pub fn redact_secrets(text: &str) -> String {
    let mut out = redact_pem_blocks(text);
    out = redact_bearer_tokens(&out);
    out = redact_prefixed_tokens(&out);
    out = redact_env_assignments(&out);
    out
}

fn redact_pem_blocks(text: &str) -> String {
    let mut result = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(start) = rest.find("-----BEGIN ") {
        if let Some(header_end) = rest[start..].find("PRIVATE KEY-----") {
            let after_header = start + header_end + "PRIVATE KEY-----".len();
            if let Some(end_rel) = rest[after_header..].find("-----END ") {
                let end_abs = after_header + end_rel + "-----END ".len();
                if let Some(tail_rel) = rest[end_abs..].find("-----") {
                    let after_end = end_abs + tail_rel + "-----".len();
                    result.push_str(&rest[..start]);
                    result.push_str("[REDACTED_PRIVATE_KEY]");
                    rest = &rest[after_end..];
                    continue;
                }
            }
        }
        result.push_str(&rest[..start + 11]);
        rest = &rest[start + 11..];
    }
    result.push_str(rest);
    result
}

fn redact_bearer_tokens(text: &str) -> String {
    let mut result = String::with_capacity(text.len());
    let mut rest = text;
    while let Some(pos) = rest.find("Bearer ") {
        result.push_str(&rest[..pos + "Bearer ".len()]);
        let after = &rest[pos + "Bearer ".len()..];
        let token_len = after
            .find(|c: char| c.is_whitespace() || c == '"' || c == '\'' || c == ',' || c == ';')
            .unwrap_or(after.len());
        if token_len >= 8 {
            result.push_str("[REDACTED]");
            rest = &after[token_len..];
        } else {
            rest = after;
        }
    }
    result.push_str(rest);
    result
}

fn is_token_char(c: char) -> bool {
    c.is_ascii_alphanumeric() || c == '_' || c == '-'
}

fn redact_prefixed_tokens(text: &str) -> String {
    let prefixes = [
        ("github_pat_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("ghp_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("gho_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("ghu_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("ghs_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("ghr_", "[REDACTED_GITHUB_TOKEN]", 16usize),
        ("sk-", "[REDACTED_API_KEY]", 20usize),
        ("AKIA", "[REDACTED_AWS_KEY]", 16usize),
    ];

    let mut current = text.to_string();
    for (prefix, replacement, min_tail_len) in prefixes {
        let mut next = String::with_capacity(current.len());
        let mut rest = current.as_str();
        while let Some(pos) = rest.find(prefix) {
            let before_ok = pos == 0
                || !rest[..pos]
                    .chars()
                    .next_back()
                    .map(is_token_char)
                    .unwrap_or(false);
            let after = &rest[pos + prefix.len()..];
            let tail_len = after
                .char_indices()
                .take_while(|(_, c)| is_token_char(*c))
                .last()
                .map(|(i, c)| i + c.len_utf8())
                .unwrap_or(0);
            if before_ok && tail_len >= min_tail_len {
                next.push_str(&rest[..pos]);
                next.push_str(replacement);
                rest = &after[tail_len..];
            } else {
                next.push_str(&rest[..pos + prefix.len()]);
                rest = after;
            }
        }
        next.push_str(rest);
        current = next;
    }
    current
}

fn redact_env_assignments(text: &str) -> String {
    let sensitive_keys = [
        "HINDSIGHT_API_KEY=",
        "API_KEY=",
        "ACCESS_TOKEN=",
        "AUTH_TOKEN=",
        "SECRET_KEY=",
        "PASSWORD=",
        "TOKEN=",
        "SECRET=",
    ];
    let mut current = text.to_string();
    for key in sensitive_keys {
        let mut next = String::with_capacity(current.len());
        let mut rest = current.as_str();
        while let Some(pos) = rest.find(key) {
            let after = &rest[pos + key.len()..];
            let val_len = after
                .find(|c: char| c.is_whitespace() || c == '"' || c == '\'')
                .unwrap_or(after.len());
            next.push_str(&rest[..pos + key.len()]);
            if val_len > 0 {
                next.push_str("[REDACTED]");
                rest = &after[val_len..];
            } else {
                rest = after;
            }
        }
        next.push_str(rest);
        current = next;
    }
    current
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
        if !path.exists() {
            return Ok(Self {
                path,
                items: Vec::new(),
                recent_requests: VecDeque::new(),
                aside: Vec::new(),
            });
        }
        let raw = match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => {
                eprintln!(
                    "[hindsight warning] Failed to read retain queue {}: {}",
                    path.display(),
                    e
                );
                quarantine_corrupt_file(&path);
                return Ok(Self {
                    path,
                    items: Vec::new(),
                    recent_requests: VecDeque::new(),
                    aside: Vec::new(),
                });
            }
        };
        match serde_json::from_str::<Self>(&raw) {
            Ok(mut queue) => {
                queue.path = path;
                Ok(queue)
            }
            Err(e) => {
                eprintln!(
                    "[hindsight warning] Corrupt retain queue {}: {}",
                    path.display(),
                    e
                );
                quarantine_corrupt_file(&path);
                Ok(Self {
                    path,
                    items: Vec::new(),
                    recent_requests: VecDeque::new(),
                    aside: Vec::new(),
                })
            }
        }
    }

    /// Atomically and durably persists the queue to disk under a file lock.
    pub fn save(&self) -> Result<()> {
        let _lock = FileLock::acquire(&self.path)?;
        let data = serde_json::to_string_pretty(self)?;
        atomic_write_durable(&self.path, data.as_bytes())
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
        let new_item = RetainQueueItem {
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
        };

        if let Some(existing) = self.items.iter_mut().find(|item| item.id == doc_id) {
            *existing = new_item;
        } else {
            self.items.push(new_item);
        }
        self.save()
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
        let clean_finding = redact_secrets(&strip_all_recalled_blocks(finding));
        let clean_context = redact_secrets(&strip_all_recalled_blocks(context));
        let new_item = RetainQueueItem {
            id: doc_id.to_string(),
            session_id: doc_id.to_string(),
            turn_index: 0,
            bank: bank.to_string(),
            tag: None,
            tags,
            finding: clean_finding,
            context: clean_context,
            created_at: Utc::now(),
            attempts: 0,
            last_error: None,
        };

        if let Some(existing) = self.items.iter_mut().find(|item| item.id == doc_id) {
            *existing = new_item;
        } else {
            self.items.push(new_item);
        }
        self.save()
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
        let before = self.items.len();
        self.items
            .retain(|item| !(item.session_id == session_id && item.turn_index >= from_turn));
        let removed = before - self.items.len();
        if removed > 0 {
            self.save()?;
        }
        Ok(removed)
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
        if rebuilt > 0 {
            self.save()?;
        }
        Ok(rebuilt)
    }

    /// Drains as many queued items as allowed by the 10 requests/minute rate limit.
    pub fn drain_with_limit(
        &mut self,
        executor: &dyn RetainExecutor,
        now: DateTime<Utc>,
    ) -> Result<DrainReport> {
        self.prune_window(now);
        let mut report = DrainReport::default();
        let mut idx = 0;

        while idx < self.items.len() {
            if self.recent_requests.len() >= MAX_RETAIN_REQUESTS_PER_MINUTE {
                report.rate_limited = self.items.len() - idx;
                break;
            }

            let item = self.items[idx].clone();
            self.recent_requests.push_back(now);

            match executor.retain(&item) {
                Ok(()) => {
                    self.items.remove(idx);
                    report.sent += 1;
                }
                Err(e) => {
                    if let Some(api) = e.downcast_ref::<HindsightApiError>() {
                        let status = api.status;
                        if (400..=499).contains(&status) && status != 408 && status != 429 {
                            // Permanent client error: set the item aside with its reason so it
                            // does not block the rest of the queue and is not retried.
                            self.aside.push(AsideItem {
                                id: item.id.clone(),
                                reason: format!("HTTP {status}: {}", api.message),
                                at: now,
                            });
                            self.items.remove(idx);
                            report.aside += 1;
                            continue;
                        }
                    }
                    self.items[idx].attempts += 1;
                    self.items[idx].last_error = Some(e.to_string());
                    report.failed += 1;
                    idx += 1;
                }
            }
        }

        report.remaining = self.items.len();
        self.save()?;
        self.update_memory_status(report.sent > 0);
        Ok(report)
    }

    /// Persists the runtime memory status (waiting documents, last successful
    /// save, last error) so the operator and dashboard can observe whether
    /// saves are succeeding.
    fn update_memory_status(&self, saved: bool) {
        let path = self.path.with_file_name("memory_status.json");
        let mut status: MemoryStatus = std::fs::read(&path)
            .ok()
            .and_then(|b| serde_json::from_slice(&b).ok())
            .unwrap_or_default();
        status.waiting = self.items.len() + self.aside.len();
        if saved {
            status.last_success_at = Some(Utc::now());
            status.last_error = None;
        } else {
            status.last_error = self
                .aside
                .last()
                .map(|a| a.reason.clone())
                .or_else(|| self.items.last().and_then(|i| i.last_error.clone()));
        }
        if let Some(parent) = path.parent() {
            let _ = std::fs::create_dir_all(parent);
        }
        let _ = atomic_write_durable(&path, &serde_json::to_vec(&status).unwrap_or_default());
    }
}

/// Runtime memory status of the worker's Hindsight integration, surfaced so the
/// operator and dashboard can see whether saves are succeeding and how many
/// documents are waiting behind a rate limit or an error.
#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct MemoryStatus {
    /// The bank the worker last targeted for a save.
    pub bank: Option<String>,
    /// Number of documents waiting to be sent (queued plus set-aside rejects).
    pub waiting: usize,
    /// When the last document save succeeded.
    pub last_success_at: Option<DateTime<Utc>>,
    /// The most recent save error, if any.
    pub last_error: Option<String>,
}

fn memory_status_path(state_root: &Path) -> PathBuf {
    state_root.join("hindsight").join("memory_status.json")
}

/// Reads the runtime memory status, deriving the waiting count from the retain
/// queue. Never fails: a missing status file means "nothing reported yet".
pub fn memory_status(state_root: &Path) -> MemoryStatus {
    let mut status: MemoryStatus = std::fs::read(memory_status_path(state_root))
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .unwrap_or_default();
    if let Ok(queue) = HindsightRetainQueue::load(state_root) {
        status.waiting = queue.items.len() + queue.aside.len();
    }
    status
}

/// Records the bank a save targeted so `memory_status` can report it.
pub fn record_memory_bank(state_root: &Path, bank: &str) {
    let path = memory_status_path(state_root);
    let mut status: MemoryStatus = std::fs::read(&path)
        .ok()
        .and_then(|b| serde_json::from_slice(&b).ok())
        .unwrap_or_default();
    status.bank = Some(bank.to_string());
    if let Some(parent) = path.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    let _ = atomic_write_durable(&path, &serde_json::to_vec(&status).unwrap_or_default());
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
        assert!(out.contains("Bearer [REDACTED]"));
        assert!(out.contains("[REDACTED_GITHUB_TOKEN]"));
        assert!(out.contains("HINDSIGHT_API_KEY=[REDACTED]"));
        assert!(out.contains("[REDACTED_PRIVATE_KEY]"));
        assert!(!out.contains("abcdef12345678"));
        assert!(!out.contains("ghp_1234567890abcdef123456"));
        assert!(!out.contains("secret123"));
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
}
