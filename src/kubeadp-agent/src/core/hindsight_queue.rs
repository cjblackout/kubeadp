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
use crate::core::hindsight::execute_retain_with_doc_id;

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
    pub finding: String,
    pub context: String,
    pub created_at: DateTime<Utc>,
    pub attempts: u32,
    pub last_error: Option<String>,
}

/// Summary of a queue drain pass.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct DrainReport {
    pub sent: usize,
    pub failed: usize,
    pub rate_limited: usize,
    pub remaining: usize,
}

/// Abstraction over `hindsight memory retain` execution for testing.
pub trait RetainExecutor {
    fn retain(&self, item: &RetainQueueItem) -> Result<()>;
}

/// Default executor that shells out to the `hindsight` CLI via `core::hindsight`.
pub struct CliRetainExecutor<'a> {
    pub hindsight_path: &'a Path,
    pub url: Option<&'a str>,
    pub api_key: Option<&'a str>,
    pub profile: Option<&'a str>,
    pub config: Option<&'a Config>,
    pub job_proxy: Option<&'a str>,
}

impl<'a> RetainExecutor for CliRetainExecutor<'a> {
    fn retain(&self, item: &RetainQueueItem) -> Result<()> {
        execute_retain_with_doc_id(
            self.hindsight_path,
            &item.bank,
            &item.finding,
            item.tag.as_deref(),
            &item.context,
            Some(&item.id),
            self.url,
            self.api_key,
            self.profile,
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
                    self.items[idx].attempts += 1;
                    self.items[idx].last_error = Some(e.to_string());
                    report.failed += 1;
                    idx += 1;
                }
            }
        }

        report.remaining = self.items.len();
        self.save()?;
        Ok(report)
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

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;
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
    fn test_durable_queue_idempotent_and_rate_limited_with_fake_cli() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let log_file = dir.path().join("fake_hindsight.log");
        let fake_cli = dir.path().join("hindsight");

        let script = format!(
            "#!/bin/sh\necho \"$@\" >> \"{}\"\nexit 0\n",
            log_file.display()
        );
        fs::write(&fake_cli, script).unwrap();
        fs::set_permissions(&fake_cli, fs::Permissions::from_mode(0o755)).unwrap();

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

        let exec = CliRetainExecutor {
            hindsight_path: &fake_cli,
            url: None,
            api_key: None,
            profile: None,
            config: None,
            job_proxy: None,
        };
        let now = Utc::now();
        let report = reloaded.drain_with_limit(&exec, now).unwrap();
        assert_eq!(report.sent, 10);
        assert_eq!(report.rate_limited, 2);
        assert_eq!(report.remaining, 2);

        let logged = fs::read_to_string(&log_file).unwrap();
        assert!(logged.contains("--document-id sess-1:turn:1"));
    }
}
