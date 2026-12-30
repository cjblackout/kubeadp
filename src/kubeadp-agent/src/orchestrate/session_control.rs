//! Shared per-session control handles so the sessions REST API can pause,
//! resume and restart a supervised session without writing to its PTY.
//!
//! The supervisor's main loop creates one [`SessionControl`] per configured
//! session and hands the live thread its `paused` flag. `main.rs`'s heartbeat
//! loop consumes `restart` and `running` to respawn a session thread after a
//! stop or crash, and the `/api/v1/sessions` handlers manipulate the same
//! flags. Deliberately tiny and lock-free on the hot paths: only the registry
//! map itself is behind a mutex.

use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use crate::orchestrate::config::SessionConfig;
use crate::orchestrate::pty::PtyInput;

/// Maximum concurrent terminal attachments per session.
pub const MAX_ATTACHMENTS_PER_SESSION: usize = 4;
/// Maximum queued bytes per slow terminal subscriber before disconnecting it.
pub const MAX_SUBSCRIBER_QUEUE_BYTES: usize = 1024 * 1024;

/// Bounded per-subscriber receiver for live PTY output.
pub struct PtySubscriberRx {
    rx: tokio::sync::mpsc::Receiver<Vec<u8>>,
    queued_bytes: Arc<AtomicUsize>,
}

impl PtySubscriberRx {
    /// Receives the next redacted PTY output chunk, or `None` if disconnected.
    pub async fn recv(&mut self) -> Option<Vec<u8>> {
        let chunk = self.rx.recv().await?;
        self.queued_bytes.fetch_sub(chunk.len(), Ordering::Relaxed);
        Some(chunk)
    }
}

struct PtySubscriber {
    tx: tokio::sync::mpsc::Sender<Vec<u8>>,
    queued_bytes: Arc<AtomicUsize>,
}

/// Non-blocking fan-out broadcaster for live PTY output.
#[derive(Default)]
pub struct PtyBroadcaster {
    subscribers: Mutex<Vec<PtySubscriber>>,
    redactor: Mutex<crate::core::redact::Redactor>,
}

impl PtyBroadcaster {
    /// Subscribes to live redacted PTY output.
    pub fn subscribe(&self) -> PtySubscriberRx {
        let (tx, rx) = tokio::sync::mpsc::channel(256);
        let queued_bytes = Arc::new(AtomicUsize::new(0));
        let mut subs = self.subscribers.lock().unwrap_or_else(|e| e.into_inner());
        subs.push(PtySubscriber {
            tx,
            queued_bytes: Arc::clone(&queued_bytes),
        });
        PtySubscriberRx { rx, queued_bytes }
    }

    /// Broadcasts raw PTY bytes to all active subscribers after secret redaction.
    /// Redaction is incremental, so a secret split across PTY reads is still
    /// masked; only bytes that can no longer grow into a secret are forwarded.
    /// Call [`PtyBroadcaster::flush`] at the end of the stream.
    /// Slow subscribers that fall more than `MAX_SUBSCRIBER_QUEUE_BYTES` behind
    /// are dropped without blocking the caller.
    pub fn broadcast(&self, raw: &[u8]) {
        if raw.is_empty() {
            return;
        }
        let redacted = {
            let mut redactor = self.redactor.lock().unwrap_or_else(|e| e.into_inner());
            redactor.feed(raw)
        };
        self.send_to_subscribers(&redacted);
    }

    /// Forwards any bytes the redactor is still holding to all active
    /// subscribers. Call once at the end of the PTY stream.
    pub fn flush(&self) {
        let tail = {
            let mut redactor = self.redactor.lock().unwrap_or_else(|e| e.into_inner());
            redactor.finish()
        };
        self.send_to_subscribers(&tail);
    }

    fn send_to_subscribers(&self, chunk: &[u8]) {
        if chunk.is_empty() {
            return;
        }
        let mut subs = self.subscribers.lock().unwrap_or_else(|e| e.into_inner());
        if subs.is_empty() {
            return;
        }
        let len = chunk.len();
        subs.retain(|sub| {
            let cur = sub.queued_bytes.load(Ordering::Relaxed);
            if cur.saturating_add(len) > MAX_SUBSCRIBER_QUEUE_BYTES {
                return false;
            }
            match sub.tx.try_send(chunk.to_vec()) {
                Ok(()) => {
                    sub.queued_bytes.fetch_add(len, Ordering::Relaxed);
                    true
                }
                Err(_) => false,
            }
        });
    }
}

/// Origin of a supervised session configuration.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum SessionSource {
    /// Defined in the supervisor's static configuration file (or generated workspaces).
    File,
    /// Applied dynamically via the sessions API and persisted in `applied_sessions`.
    Api,
}

impl SessionSource {
    pub fn as_str(self) -> &'static str {
        match self {
            SessionSource::File => "file",
            SessionSource::Api => "api",
        }
    }
}

/// Live control handles for one supervised session.
pub struct SessionControl {
    /// The configuration used to (re)spawn this session's thread.
    pub config: SessionConfig,
    /// Origin of this session (`file` or `api`).
    pub source: SessionSource,
    /// Canonical SHA-256 hex digest of the applied config (updated by a live
    /// remote-control switch).
    pub config_hash: Mutex<String>,
    /// Pauses the currently running supervision thread (if any). Set by
    /// `stop`; cleared by `start`. Swapped for a fresh flag on respawn.
    pub paused: Arc<AtomicBool>,
    /// Per-session shutdown flag set when removing or hot-replacing this session.
    /// Cancels any pending restart backoff and terminates the supervision thread.
    pub stop_requested: Arc<AtomicBool>,
    /// Set when the session thread is running (cleared by the heartbeat loop
    /// once the handle is observed finished).
    pub running: Arc<AtomicBool>,
    /// Set by the API to ask the heartbeat loop to respawn the session.
    pub restart: Arc<AtomicBool>,
    /// Set while an asynchronous restart request is draining the old thread
    /// and arming the respawn. Prevents concurrent restart requests.
    pub restarting: Arc<AtomicBool>,
    /// Slot for the live child PTY master, filled by the session thread while
    /// a child is spawned and drained before it closes the fd. The sessions
    /// API writes messages into it; a stale slot left behind by a dead thread
    /// is reclaimed on the next respawn.
    pub pty_input: Arc<Mutex<PtyInput>>,
    /// Anchor tracking the child's start ticks (`/proc/<pid>/stat` start time).
    /// Used during graceful shutdown and restarts to verify identity before signaling.
    pub child_start_tracker: Arc<AtomicU64>,
    /// Broadcast fan-out for live PTY output to attached terminal viewers.
    pub pty_broadcaster: Arc<PtyBroadcaster>,
    /// Number of active terminal attachments on this session (max 4).
    pub attach_count: Arc<AtomicUsize>,
    /// Whether an active `rw` terminal attachment holds the writer slot.
    pub rw_attached: Arc<AtomicBool>,
    /// Notifier woken whenever the session's lifecycle state changes.
    pub state_notify: Arc<tokio::sync::Notify>,
    /// Shared slot for the session config the supervision thread reads at the
    /// start of every iteration. A live remote-control switch updates it in
    /// place so the next engine spawn picks up the new setting without
    /// restarting the session thread.
    pub config_slot: Arc<Mutex<SessionConfig>>,
    /// Set by a live remote-control switch; the running session thread
    /// consumes it, sends the engine's remote-control command (or restarts
    /// only the engine process after a timeout) and clears it.
    pub rc_switch: Arc<AtomicBool>,
}

impl SessionControl {
    pub fn new(config: SessionConfig) -> Self {
        Self::with_source(config, SessionSource::File)
    }

    pub fn with_source(config: SessionConfig, source: SessionSource) -> Self {
        let config_hash = config.config_hash().unwrap_or_default();
        let pty_broadcaster = Arc::new(PtyBroadcaster::default());
        let state_notify = Arc::new(tokio::sync::Notify::new());
        let mut pty_in = PtyInput::new(-1);
        pty_in.set_broadcaster(Arc::clone(&pty_broadcaster));
        pty_in.set_state_notify(Arc::clone(&state_notify));
        Self {
            config: config.clone(),
            source,
            config_hash: Mutex::new(config_hash),
            paused: Arc::new(AtomicBool::new(false)),
            stop_requested: Arc::new(AtomicBool::new(false)),
            running: Arc::new(AtomicBool::new(false)),
            restart: Arc::new(AtomicBool::new(false)),
            restarting: Arc::new(AtomicBool::new(false)),
            pty_input: Arc::new(Mutex::new(pty_in)),
            child_start_tracker: Arc::new(AtomicU64::new(0)),
            pty_broadcaster,
            attach_count: Arc::new(AtomicUsize::new(0)),
            rw_attached: Arc::new(AtomicBool::new(false)),
            state_notify,
            config_slot: Arc::new(Mutex::new(config.clone())),
            rc_switch: Arc::new(AtomicBool::new(false)),
        }
    }

    /// A fresh control for the next thread of the same session. It keeps the
    /// hash of the applied config: the slot also holds the paths of the engine
    /// programs, and a hash of those would make the next, unchanged apply
    /// replace and restart the session.
    pub fn respawned(&self) -> Self {
        let config = self
            .config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone();
        let fresh = Self::with_source(config, self.source);
        fresh
            .config_hash
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone_from(&self.config_hash.lock().unwrap_or_else(|e| e.into_inner()));
        fresh
    }

    /// Fans out raw PTY output to any attached terminal subscribers.
    pub fn broadcast_pty_output(&self, raw: &[u8]) {
        self.pty_broadcaster.broadcast(raw);
    }

    /// Wakes all attached terminal viewers so they emit a fresh state frame.
    pub fn notify_state_change(&self) {
        self.state_notify.notify_waiters();
    }
}

/// Registry of all supervised sessions, shared between the supervisor main
/// loop and the sessions API handlers.
#[derive(Clone, Default)]
pub struct SessionControlRegistry {
    inner: Arc<Mutex<HashMap<String, Arc<SessionControl>>>>,
}

impl SessionControlRegistry {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn insert(&self, control: Arc<SessionControl>) {
        let mut map = self.inner.lock().unwrap_or_else(|e| e.into_inner());
        map.insert(control.config.name.clone(), control);
    }

    pub fn get(&self, name: &str) -> Option<Arc<SessionControl>> {
        self.inner
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(name)
            .cloned()
    }

    pub fn remove(&self, name: &str) -> Option<Arc<SessionControl>> {
        self.inner
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remove(name)
    }

    pub fn contains_key(&self, name: &str) -> bool {
        self.inner
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .contains_key(name)
    }

    /// Iterates a snapshot of all controls.
    pub fn all(&self) -> Vec<Arc<SessionControl>> {
        self.inner
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .values()
            .cloned()
            .collect()
    }

    pub fn len(&self) -> usize {
        self.inner.lock().unwrap_or_else(|e| e.into_inner()).len()
    }

    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }
}

/// Sets a control's paused flag without touching any other field.
pub fn set_paused(control: &SessionControl, paused: bool) {
    control.paused.store(paused, Ordering::SeqCst);
}

/// Returns whether the control currently asks for a fresh thread.
pub fn take_restart(control: &SessionControl) -> bool {
    control.restart.swap(false, Ordering::SeqCst)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sample_config(name: &str) -> SessionConfig {
        SessionConfig {
            name: name.to_string(),
            workdir: std::path::PathBuf::from("/tmp"),
            session_id: format!("session-{name}"),
            claude_code_binary: std::path::PathBuf::from("/bin/true"),
            claude_args: vec![],
            antigravity_binary: std::path::PathBuf::from("antigravity"),
            env: Default::default(),
            session_file: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 1.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 1.0,
            pty_eof_grace_secs: 1.0,
            kill_wait_secs: 2.0,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 1.0,
            max_backoff_secs: 10.0,
            healthy_run_secs: 30.0,
            max_crashes: 3,
            crash_window_secs: 60.0,
            prefix_output: true,
            transcript_path: None,
            failed_cooldown_secs: 1.0,
            backoff_window_secs: 60.0,
            resume_fail_quarantine_after: 3,
            resume_fail_uptime_secs: 60.0,
            repository: None,
        }
    }

    #[test]
    fn test_registry_insert_get_all() {
        let reg = SessionControlRegistry::new();
        let c = Arc::new(SessionControl::new(sample_config("a")));
        reg.insert(c.clone());
        assert_eq!(reg.len(), 1);
        assert!(reg.get("a").is_some());
        assert!(reg.get("missing").is_none());
        assert_eq!(reg.all().len(), 1);
    }

    #[test]
    fn test_pause_and_restart_flags() {
        let c = SessionControl::new(sample_config("a"));
        assert!(!c.paused.load(Ordering::SeqCst));
        set_paused(&c, true);
        assert!(c.paused.load(Ordering::SeqCst));
        c.restart.store(true, Ordering::SeqCst);
        assert!(take_restart(&c));
        assert!(!take_restart(&c));
    }

    #[test]
    fn test_registry_is_empty() {
        assert!(SessionControlRegistry::new().is_empty());
    }

    #[tokio::test]
    async fn test_broadcast_redacts_secrets_split_across_chunks() {
        let b = PtyBroadcaster::default();
        let mut rx = b.subscribe();
        b.broadcast(b"token ghp_");
        b.broadcast(b"1234567890abcdef rest");
        let mut got = Vec::new();
        for _ in 0..2 {
            match tokio::time::timeout(std::time::Duration::from_millis(200), rx.recv()).await {
                Ok(Some(c)) => got.extend_from_slice(&c),
                other => panic!("expected a chunk, got {other:?}"),
            }
        }
        assert!(
            tokio::time::timeout(std::time::Duration::from_millis(100), rx.recv())
                .await
                .is_err(),
            "no further chunks expected"
        );
        let text = String::from_utf8(got).expect("utf-8");
        assert_eq!(text, "token ghp_**************** rest");
    }

    #[tokio::test]
    async fn test_broadcast_flush_drains_held_tail() {
        let b = PtyBroadcaster::default();
        let mut rx = b.subscribe();
        b.broadcast(b"key=sk-");
        b.broadcast(b"abcdef1234567890ab");
        b.flush();
        let mut got = Vec::new();
        for _ in 0..2 {
            match tokio::time::timeout(std::time::Duration::from_millis(200), rx.recv()).await {
                Ok(Some(c)) => got.extend_from_slice(&c),
                other => panic!("expected a chunk, got {other:?}"),
            }
        }
        let text = String::from_utf8(got).expect("utf-8");
        assert_eq!(text, "key=sk-abcdef1234567890ab");
    }

    #[test]
    fn a_respawned_control_keeps_the_hash_of_the_applied_config() {
        let applied = SessionControl::with_source(sample_config("a"), SessionSource::Api);
        let hash = applied.config_hash.lock().unwrap().clone();
        applied.config_slot.lock().unwrap().claude_code_binary =
            std::path::PathBuf::from("/opt/claude");
        let fresh = applied.respawned();
        assert_eq!(*fresh.config_hash.lock().unwrap(), hash);
        assert_eq!(fresh.source, SessionSource::Api);
        assert_eq!(
            fresh.config.claude_code_binary,
            std::path::PathBuf::from("/opt/claude")
        );
    }
}
