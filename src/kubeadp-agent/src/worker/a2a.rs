//! A2A (Agent-to-Agent) protocol task backend for agent-run-api.
//!
//! Exposes kubeadp-agent jobs as A2A tasks over the [`crate::core::a2a::TaskBackend`]
//! trait:
//! - An A2A Task corresponds to a job (id = job id; contextId = job id).
//! - State mapping converts `JobStatus` into `TaskState`:
//!   - `Running` -> `TaskState::Working`
//!   - `Done` -> `TaskState::Completed`
//!   - `Failed`, `Incomplete`, `QuotaExhausted` -> `TaskState::Failed`
//!   - `SelfTerminated`, `Killed` -> `TaskState::Canceled`
//!   - an inbound message queued in the run's inbox -> `TaskState::Submitted`
//!     (the sender's task state while the message waits; design §7.14)
//! - Artifacts: the job's final response text (if present), plus the git diff
//!   text (if available and cheap).
//! - `ListTasks`/`GetTask`/`CancelTask`: list, exact-id lookup, kill.
//!
//! Inbound delivery is the escalation ladder of design §7.14 (phase 2,
//! [`crate::core::a2a::delivery`]): the message is enqueued into the run's
//! durable inbox (queued -> sender task `submitted`), the hook channel
//! injects it at the next model-call boundary, and the ladder escalates to
//! `idle_turn` after `a2a_ack_secs` with the run idle and to the explicit
//! `interrupt` only for `interrupt: true` / past `a2a_force_secs`.

use std::collections::{HashMap, VecDeque};
use std::fs;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use crate::core::a2a::{
    a2a_rate_limited, map_job_status, A2AError, A2aTask, MessageSink, TaskBackend,
};
use crate::core::commands;
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobMetadata, JobStatus};
use crate::engine::EngineRegistry;
use a2a::{Artifact, Part, TaskState};
// The `MessageSink` trait (and its helpers) return the SDK's `a2a::A2AError`,
// a distinct type from the backend `A2AError` (string `code`) used above for
// the `TaskBackend` methods.
use crate::core::a2a::delivery::{
    consult_wake_gate, record_wake, sender_task_state as map_sender_task_state, ApplyOutcome,
    LadderConfig, LadderStep, SenderTaskState, WakeDecision, WAKE_LINE,
};
use crate::core::a2a::inbox::{Inbox, QueuedMessage};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::DeliveryMeta;
use crate::engine::capability::InjectChannel;
use a2a::A2AError as SdkA2AError;
use axum::extract::State;
use axum::response::{IntoResponse, Response};
use axum::{Json, Router};

/// Bound on the sink's global idempotency cache of delivered message ids.
const SEEN_CACHE_CAP: usize = 4096;
/// Upper bound on the number of distinct in-memory per-job escalation slots.
///
/// Each delivered job gets one `JobSlot`; a slot is never explicitly removed
/// once created (a job can idle for a long time and then receive a new
/// message), so without a bound the map would keep one entry per job the
/// worker ever spoke to. When a NEW job would exceed the bound, the oldest
/// slot is evicted: the evicted job's `JobSlot` is recreated from disk on its
/// next message (the gate is only in-process serialization on top of the
/// atomic store claim, so ephemeral eviction is safe). 16384 slots covers any
/// realistic in-process job churn and keeps the map bounded.
const MAX_SLOTS: usize = 16384;
/// How long a computed git diff stays cached for a job before it is recomputed.
///
/// Computing a worktree diff shells out to `git` (with `--untracked-files=all`
/// it scans every untracked file) which is comparatively expensive. The A2A
/// task view refreshes on every poll, so without a ceiling the diff would be
/// recomputed for every job on every poll -- including long-finished jobs
/// whose worktree never changes. Caching it bounds that to at most once per
/// interval per job.
const DIFF_CACHE_TTL: Duration = Duration::from_secs(30);

/// TaskBackend implementation that operates on agent-core's SQLite job store and worktrees.
pub struct JobTaskBackend {
    config: Arc<Config>,
    /// In-process cache of per-job git diffs (job id -> last computed text),
    /// used to avoid re-running `git` for every job on every `ListTasks` poll.
    /// Entries older than [`DIFF_CACHE_TTL`] are dropped.
    diff_cache: Mutex<HashMap<String, (Instant, String)>>,
}

impl JobTaskBackend {
    pub fn new(config: Arc<Config>) -> Self {
        Self {
            config,
            diff_cache: Mutex::new(HashMap::new()),
        }
    }

    /// Returns the job's git diff text for the A2A diff artifact, using the
    /// [`DIFF_CACHE_TTL`] cache to avoid re-running `git` on every poll.
    ///
    /// Without `may_recompute` (a finished job seen by a poll that did not ask
    /// for it) git never runs and only a fresh cached diff is returned.
    ///
    /// The worktree must exist and pass the gitdir-validator (an agent-owned
    /// .git pointer must resolve inside the project's repos roots); otherwise
    /// `None` is returned and nothing is cached, mirroring the prior check.
    fn cycle_job_diff(&self, meta: &JobMetadata, may_recompute: bool) -> Option<String> {
        let now = Instant::now();
        {
            let mut cache = self.diff_cache.lock().unwrap();
            cache.retain(|_, (cached_at, _)| now.duration_since(*cached_at) < DIFF_CACHE_TTL);
            if let Some((_, text)) = cache.get(&meta.job_id) {
                return Some(text.clone());
            }
        }
        if !may_recompute {
            return None;
        }

        let pointer_ok = if meta.external_worktree {
            true
        } else {
            crate::core::git::worktree_gitdir_in_expected_roots(
                &meta.worktree_path,
                &crate::core::git::expected_worktree_roots(&self.config, &meta.project),
            )
            .is_ok()
        };
        if !meta.worktree_path.exists() || !pointer_ok {
            return None;
        }

        let diff_text = commands::diff::job_diff_text(meta, &self.config.state_root)
            .map(|(text, _)| text)
            .unwrap_or_default();

        let mut cache = self.diff_cache.lock().unwrap();
        cache.insert(meta.job_id.clone(), (now, diff_text.clone()));
        Some(diff_text)
    }

    /// Converts a [`JobMetadata`] row into an [`A2aTask`] with state and artifacts.
    ///
    /// `requested` marks an explicit request for this job (a `GetTask` or a
    /// `CancelTask`), as opposed to a broadcast `ListTasks` poll. Only a
    /// requested or currently-running job refreshes its git diff; a finished
    /// job seen through a poll never re-runs git.
    /// Computes a job's A2A task state (and any inbox-expiry error reason)
    /// without reading the job log or refreshing its git diff.
    fn task_state_for_job(&self, meta: &JobMetadata) -> (JobStatus, TaskState, Option<String>) {
        let status = compute_status(meta, &self.config.state_root);
        let mut state = map_job_status(status);
        let mut error = None;

        // The ladder (design §7.14): queued == the sender's task is
        // `submitted`; a durable expiry marker fails the task.
        let inbox_dir =
            crate::core::a2a::inbox::inbox_dir_for(&self.config.state_root, &meta.job_id);
        let inbox = Inbox::new(&inbox_dir);
        let expiry = crate::core::a2a::delivery::read_expiry(&inbox_dir);
        match map_sender_task_state(inbox.pending_count(), expiry.as_ref()) {
            SenderTaskState::Submitted => state = TaskState::Submitted,
            SenderTaskState::Failed { reason } => {
                state = TaskState::Failed;
                error = Some(reason);
            }
            SenderTaskState::Working => {}
        }
        (status, state, error)
    }

    /// Converts a `JobMetadata` into an `A2aTask`. Only a `requested` or
    /// currently-running job refreshes its git diff; a finished job seen
    /// through a poll never re-runs git.
    fn job_to_task(&self, meta: &JobMetadata, requested: bool) -> A2aTask {
        let (status, state, error) = self.task_state_for_job(meta);
        self.job_to_task_with_state(meta, requested, status, state, error)
    }

    fn job_to_task_with_state(
        &self,
        meta: &JobMetadata,
        requested: bool,
        status: JobStatus,
        state: TaskState,
        mut error: Option<String>,
    ) -> A2aTask {
        let mut status_message = None;
        let mut artifacts_vec = Vec::new();

        // 1. Final response from job log (if any)
        let log_path = JobMetadata::log_path(&self.config.state_root, &meta.job_id);
        if let Ok(bytes) = fs::read(&log_path) {
            let log = String::from_utf8_lossy(&bytes);
            if let Some(resp) = EngineRegistry::job_response(&self.config, meta, &log) {
                if !resp.is_empty() {
                    status_message = Some(resp.clone());
                    artifacts_vec.push(Artifact {
                        artifact_id: format!("{}-result", meta.job_id),
                        name: Some("result.txt".to_string()),
                        description: Some("Job result text".to_string()),
                        parts: vec![Part::text(resp)],
                        metadata: None,
                        extensions: None,
                    });
                }
            }
        }

        // Error message for failed/terminal states (an inbox expiry reason
        // already occupies the error slot).
        if (status == JobStatus::Failed
            || status == JobStatus::Incomplete
            || status == JobStatus::QuotaExhausted)
            && error.is_none()
        {
            error = Some(format!("Job ended with status: {status}"));
        }

        // 2. Git diff artifact if the job is active (computing a diff for a
        // long-finished job whose worktree no longer changes adds constant
        // load for no new information). For finished jobs the cached diff
        // text (if any) is still attached, but git is never re-run.
        // Refuse to compute a diff from a worktree kubeadp-agent owns whose .git
        // pointer does not resolve inside the project's repos root / workspace
        // checkout (a tampered/stale pointer could redirect the diff into an
        // attacker-controlled repo); on refusal the task is returned without
        // the diff artifact rather than failing. External (--from-worktree)
        // worktrees are user-supplied and are not validated against our roots.
        let status_is_running = status == JobStatus::Running;
        let cycle_diff = self.cycle_job_diff(meta, status_is_running || requested);
        if let Some(diff_text) = cycle_diff {
            if !diff_text.is_empty() {
                artifacts_vec.push(Artifact {
                    artifact_id: format!("{}-diff", meta.job_id),
                    name: Some("changes.diff".to_string()),
                    description: Some("Worktree git diff".to_string()),
                    parts: vec![Part::text(diff_text)],
                    metadata: None,
                    extensions: None,
                });
            }
        }

        let artifacts = if artifacts_vec.is_empty() {
            None
        } else {
            Some(artifacts_vec)
        };

        A2aTask {
            id: meta.job_id.clone(),
            context_id: Some(meta.job_id.clone()),
            state,
            status_message,
            error,
            artifacts,
        }
    }
}

impl TaskBackend for JobTaskBackend {
    fn get_task(&self, task_id: &str) -> Result<A2aTask, A2AError> {
        let meta = JobMetadata::load(&self.config.state_root, task_id)
            .map_err(|_| A2AError::task_not_found(task_id))?;
        Ok(self.job_to_task(&meta, true))
    }

    fn list_tasks(
        &self,
        context_id: Option<&str>,
        state_filter: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let all_jobs = list_jobs(&self.config.state_root, None)
            .map_err(|e| A2AError::internal(format!("failed to list jobs: {e}")))?;

        let mut tasks = Vec::new();
        for meta in all_jobs {
            if let Some(ctx) = context_id {
                // context_id matches job_id
                if meta.job_id != ctx {
                    continue;
                }
            }
            let (status, state, error) = self.task_state_for_job(&meta);
            if let Some(target_state) = state_filter {
                if &state != target_state {
                    continue;
                }
            }
            tasks.push(self.job_to_task_with_state(&meta, false, status, state, error));
        }

        Ok(tasks)
    }

    fn cancel_task(&self, task_id: &str) -> Result<A2aTask, A2AError> {
        // (M4) CancelTask / task-id lookup: use an EXACT job-id match
        let meta = JobMetadata::load(&self.config.state_root, task_id)
            .map_err(|_| A2AError::task_not_found(task_id))?;
        let status = compute_status(&meta, &self.config.state_root);

        // A job that is already terminal cannot be canceled
        if status.is_terminal() {
            return Err(A2AError::task_not_cancelable(task_id));
        }

        // Run kill command using exact job id (never resolving prefixes)
        let _ = commands::kill::run_exact(&self.config, &meta.job_id)
            .map_err(|e| A2AError::internal(format!("failed to kill job {task_id}: {e}")))?;

        // Re-read task state after kill
        let fresh_meta = JobMetadata::load(&self.config.state_root, &meta.job_id).unwrap_or(meta);
        Ok(self.job_to_task(&fresh_meta, true))
    }
}

/// Per-job state: a `gate` mutex serialising at most one resume at a time
/// and the `last_interrupt` timestamp (the per-job storm limit). The durable
/// per-run inbox replaced the in-memory coalesce buffer (design §7.14).
struct JobSlot {
    /// Serializes every in-process escalation for the job: the ladder
    /// watcher, the manual ladder pass, and the explicit interrupt share it,
    /// so two in-process passages of the ladder for the SAME job can never
    /// both claim an attempt for the same message. Cross-process safety comes
    /// from the atomic queue claim (`Inbox::claim_for_resume`).
    gate: Arc<Mutex<()>>,
    last_interrupt: Mutex<Option<Instant>>,
}

impl JobSlot {
    fn new() -> Self {
        Self {
            gate: Arc::new(Mutex::new(())),
            last_interrupt: Mutex::new(None),
        }
    }
}

/// A2A `SendMessage` sink for the worker: the message is enqueued into the
/// job's durable inbox and delivered by the escalation ladder (design §7.14,
/// phase 2). The hook channel injects at the next model-call boundary; the
/// watcher (one per job) escalates to `idle_turn` past `a2a_ack_secs` with
/// the run idle (a RUNNING live-mode job over its stdin pipe, the §7.11 live
/// path; a finished job is resumed) and to `interrupt` only for
/// `interrupt: true` / past `a2a_force_secs` (0 = never). An operator-KILLED
/// job is never woken; unknown / cleaned / discarded jobs answer
/// `TASK_NOT_FOUND`. At most one resume in flight per job; a repeated
/// message id is applied at most once.
pub struct JobMessageSink {
    config: Arc<Config>,
    slots: Mutex<HashMap<String, Arc<JobSlot>>>,
    /// First-appearance order of the tracked job slots (FIFO eviction).
    slot_order: Mutex<VecDeque<String>>,
    seen: Mutex<VecDeque<String>>,
    /// The ladder watchers (one per job).
    ladders: crate::core::a2a::delivery::LadderWatchers,
    /// Test-only seam: when set, `deliver_with_meta` does NOT start the
    /// background ladder watcher, so a test drives every escalation through
    /// the explicit [`JobMessageSink::ladder_pass`] entry point it calls
    /// itself. This removes the wall-clock race where the background watcher
    /// (one pass per second) would resume or expire the queued message before
    /// a test whose thread is slow on a loaded runner. It is always present
    /// but defaults to `false`, and the only writer
    /// ([`set_test_ladder_disabled`]) is `#[cfg(test)]`-gated, so production
    /// can never flip it and the delivered behaviour is unchanged.
    test_ladder_disabled: std::sync::atomic::AtomicBool,
}

impl JobMessageSink {
    pub fn new(config: Arc<Config>) -> Self {
        Self {
            config,
            slots: Mutex::new(HashMap::new()),
            slot_order: Mutex::new(VecDeque::new()),
            seen: Mutex::new(VecDeque::new()),
            ladders: crate::core::a2a::delivery::LadderWatchers::new(),
            test_ladder_disabled: std::sync::atomic::AtomicBool::new(false),
        }
    }

    /// Test-only: stop `deliver_with_meta` from starting the background
    /// ladder watcher for this sink (see [`test_ladder_disabled`]). Tests call
    /// it before delivering so the queued message is escalated only by the
    /// explicit [`JobMessageSink::ladder_pass`] the test drives.
    #[cfg(test)]
    pub(crate) fn set_test_ladder_disabled(&self, disabled: bool) {
        self.test_ladder_disabled
            .store(disabled, std::sync::atomic::Ordering::Relaxed);
    }

    /// Restart recovery: the ladder watchers are in-memory threads, so the
    /// messages that were queued when the previous process ended have no
    /// watcher. Starts one for every run that still holds an uninjected
    /// message (it escalates or expires them exactly like a fresh delivery)
    /// and prunes the acknowledged rows past their retention. Called once
    /// when the worker builds the sink.
    pub fn recover_pending(&self) {
        self.recover_pending_where(|_| true);
    }

    /// [`Self::recover_pending`] for the runs that `is_job` accepts.
    pub fn recover_pending_where(&self, is_job: impl Fn(&str) -> bool) {
        crate::core::a2a::inbox::sweep_retention(&self.config.state_root);
        for run in crate::core::a2a::inbox::runs_with_uninjected(&self.config.state_root) {
            if is_job(&run) {
                self.ensure_ladder(&run);
            }
        }
    }

    /// The per-job slot, creating it on first use; the job's own `gate`
    /// (acquired by the caller) serialises a resume for that job. The map is
    /// bounded by [`MAX_SLOTS`]; the oldest slot is evicted when a new job
    /// would exceed the bound and is transparently recreated on its next
    /// message.
    fn slot(&self, task_id: &str) -> Arc<JobSlot> {
        let mut order = self.slot_order.lock().expect("slot_order lock poisoned");
        let mut map = self.slots.lock().expect("slots lock poisoned");
        if !map.contains_key(task_id) {
            if map.len() >= MAX_SLOTS {
                // Never evict a slot while another thread holds an `Arc` to it
                // (e.g. an active ladder or locked gate), or a second gate
                // could be created for the same job.
                let mut skipped = 0usize;
                while map.len() >= MAX_SLOTS && skipped < order.len() {
                    if let Some(oldest) = order.pop_front() {
                        let held = map
                            .get(&oldest)
                            .is_some_and(|slot| Arc::strong_count(slot) > 1);
                        if held {
                            order.push_back(oldest);
                            skipped += 1;
                        } else {
                            map.remove(&oldest);
                        }
                    } else {
                        break;
                    }
                }
            }
            order.push_back(task_id.to_string());
        }
        map.entry(task_id.to_string())
            .or_insert_with(|| Arc::new(JobSlot::new()))
            .clone()
    }

    /// The idempotency key of a delivery: the message id SCOPED to the
    /// addressed job. An id seen for one job must not suppress the same id
    /// addressed to another job.
    fn seen_key(task_id: &str, message_id: &str) -> String {
        format!("{task_id}\u{0}{message_id}")
    }

    /// True when this (job, message id) was already ACCEPTED (idempotency).
    fn is_seen(&self, task_id: &str, message_id: &str) -> bool {
        let key = Self::seen_key(task_id, message_id);
        let seen = self.seen.lock().expect("seen lock poisoned");
        seen.iter().any(|id| *id == key)
    }

    /// Records an accepted (job, message id). Called only AFTER the message
    /// was stored: a delivery that was rejected (unknown or killed job, a
    /// failed enqueue) must stay retryable under the same message id instead
    /// of turning the sender's retry into a silent no-op success.
    fn mark_seen(&self, task_id: &str, message_id: &str) {
        let key = Self::seen_key(task_id, message_id);
        let mut seen = self.seen.lock().expect("seen lock poisoned");
        if seen.iter().any(|id| *id == key) {
            return;
        }
        seen.push_back(key);
        while seen.len() > SEEN_CACHE_CAP {
            seen.pop_front();
        }
    }

    /// The run's inbox for a job (the ladder's queue and dedupe store). The
    /// configured TTL is the one the enqueue-time prune applies, so it can
    /// never disagree with the TTL the ladder expires messages at.
    fn inbox(&self, task_id: &str) -> Inbox {
        Inbox::with_ttl(
            crate::core::a2a::inbox::inbox_dir_for(&self.config.state_root, task_id),
            self.config.a2a_inbox_ttl_secs,
        )
    }

    /// Enqueues `text` into the job's durable inbox (a fresh delivery
    /// supersedes an earlier expiry).
    fn enqueue(
        &self,
        task_id: &str,
        sender: &str,
        text: &str,
        message_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let inbox = self.inbox(task_id);
        crate::core::a2a::delivery::clear_expiry(inbox.dir());
        inbox
            .enqueue(QueuedMessage {
                message_id: message_id.to_string(),
                sender: sender.to_string(),
                hop: meta.hop,
                context_id: meta.context_id.clone(),
                task_id: meta.task_id.clone(),
                framed: text.to_string(),
                queued_at: crate::core::a2a::inbox::now_unix(),
            })
            .map(|_| ())
            .map_err(|e| {
                SdkA2AError::internal(format!(
                    "failed to enqueue the A2A message into the run inbox: {e}"
                ))
            })
    }

    /// Ensures the ladder watcher is running for the job (it exits when the
    /// run has no uninjected message left). The watcher drives the SAME
    /// `ladder_pass` entry point as the manual/escalation path under the
    /// job's gate, so every in-process escalation of one job is serialized
    /// and there is exactly one code path through the ladder.
    fn ensure_ladder(&self, task_id: &str) {
        let config = Arc::clone(&self.config);
        let job_id = task_id.to_string();
        let slot = self.slot(task_id);
        let idle_dir = crate::core::a2a::inbox::inbox_dir_for(&self.config.state_root, task_id);
        self.ladders.ensure(
            task_id,
            move || Self::ladder_pass(&config, &slot, &job_id, false),
            move || Inbox::new(&idle_dir).uninjected_count() == 0,
        );
    }

    /// Like [`ensure_ladder`] but honouring the test-only seam: when
    /// `test_ladder_disabled` is set (only ever by tests, via
    /// [`set_test_ladder_disabled`]), the background watcher is NOT started
    /// and the test drives the ladder pass itself. Production never sets the
    /// flag, so it always starts the watcher here.
    fn ensure_ladder_for_delivery(&self, task_id: &str) {
        if self
            .test_ladder_disabled
            .load(std::sync::atomic::Ordering::Relaxed)
        {
            return;
        }
        self.ensure_ladder(task_id);
    }

    /// The ladder configuration for this worker.
    fn ladder_config(config: &Config) -> LadderConfig {
        LadderConfig {
            ack_secs: config.a2a_ack_secs,
            force_secs: config.a2a_force_secs,
            ttl_secs: config.a2a_inbox_ttl_secs,
        }
    }

    /// Whether the `idle_turn` step is available (the run is idle at a turn
    /// boundary): a finished job is idle; a RUNNING opencode job is idle
    /// (its private `opencode serve` child stores the message in the
    /// conversation, the serve-backed idle turn, like the orchestrator's
    /// opencode sessions); any other RUNNING job only with a live stdin
    /// channel (the §7.11 live path, off unless the idle turn needs it).
    fn idle_turn_available(config: &Config, job_id: &str) -> bool {
        match JobMetadata::resolve(&config.state_root, job_id) {
            Ok(meta) => {
                if compute_status(&meta, &config.state_root) != JobStatus::Running {
                    return true;
                }
                if Self::is_opencode(&meta) {
                    return true;
                }
                config.a2a_live_stdin && crate::core::a2a_live::lookup(job_id).is_some()
            }
            Err(_) => false,
        }
    }

    /// Whether the job's engine is Claude Code: its A2A messages are marked
    /// synthetic, never a user prompt.
    fn is_claude(meta: &JobMetadata) -> bool {
        meta.engine.as_deref() == Some("claude-code")
    }

    /// Whether the job's engine is Antigravity (also the default without an
    /// engine id): it is woken with [`WAKE_LINE`] and its `pre-invocation` hook
    /// collects the message. The other engines get the message in the resume.
    fn is_woken_by_hook(meta: &JobMetadata) -> bool {
        !matches!(meta.engine.as_deref(), Some("claude-code" | "opencode"))
    }

    /// Whether the job's engine is OpenCode: its running turn has a private
    /// `opencode serve` child that stores A2A messages in the job's
    /// conversation (the serve-backed idle turn).
    fn is_opencode(meta: &JobMetadata) -> bool {
        meta.engine.as_deref() == Some("opencode")
    }

    /// The serve-backed idle turn for a RUNNING opencode job: store every
    /// claimed message in the job's conversation through its private
    /// `opencode serve` child, oldest first, all-or-nothing. The synthetic id
    /// is stable per A2A message id (a 409 for the same id counts as
    /// delivered, so a repeated delivery is not added twice); the text is the
    /// framed text, unchanged; the metadata records the A2A source and
    /// identity. Any failure is `Held` (the shared ladder releases the claim;
    /// the next pass retries).
    fn store_via_serve(meta: &JobMetadata, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let Some(pid) = meta.pid else {
            return ApplyOutcome::Held;
        };
        let messages = claimed
            .iter()
            .map(|m| {
                (
                    format!(
                        "msg_{}",
                        crate::core::a2a::inject::sanitize_synthetic_id(&m.message_id)
                    ),
                    m.framed.clone(),
                    format!("A2A from {} (hop {})", m.sender, m.hop),
                    serde_json::json!({
                        "source": "a2a",
                        "sender": m.sender,
                        "message_id": m.message_id,
                        "hop": m.hop,
                    }),
                )
            })
            .collect::<Vec<_>>();
        let stored = crate::engine::opencode::serve::job_conversation(
            pid as i32,
            meta.conversation_id.as_deref(),
        )
        .and_then(|conversation| {
            crate::engine::opencode::serve::store_messages(&conversation, &messages)
        });
        match stored {
            Ok(()) => ApplyOutcome::Applied,
            Err(_) => ApplyOutcome::Held,
        }
    }

    /// Resumes the job for the `claimed` messages (stopping a running attempt).
    /// For an engine that is woken by its hook the wake gate bounds the
    /// attempts: a hook that never collects the message must not restart the
    /// job again and again.
    fn resume_for(config: &Config, meta: &JobMetadata, claimed: &[QueuedMessage]) -> ApplyOutcome {
        if !Self::is_woken_by_hook(meta) {
            let joined = join_framed(claimed);
            return match Self::resume_with(config, meta, &joined, Self::is_claude(meta)) {
                Ok(()) => ApplyOutcome::Applied,
                Err(_) => ApplyOutcome::Held,
            };
        }
        let batch: Vec<String> = claimed.iter().map(|m| m.message_id.clone()).collect();
        let now = crate::core::a2a::inbox::now_unix();
        if consult_wake_gate(&meta.job_id, &batch, now) == WakeDecision::Hold {
            return ApplyOutcome::Held;
        }
        // Counted also when it fails: a job that cannot start is not retried
        // without end.
        record_wake(&meta.job_id, &batch, now);
        match Self::resume_with(config, meta, WAKE_LINE, false) {
            Ok(()) => ApplyOutcome::HookAck,
            Err(_) => ApplyOutcome::Held,
        }
    }

    /// Applies the `idle_turn` step: a RUNNING opencode job gets the message
    /// stored in its conversation via its private serve child; a RUNNING
    /// live-channel job gets the message over the pipe; a finished job is
    /// resumed (no kill). Returns [`ApplyOutcome`]: the message is an A2A
    /// message, never a user prompt.
    ///
    /// - OpenCode: the framed message is stored in the job's conversation by
    ///   the private `opencode serve` child (all-or-nothing) -> `Applied`
    ///   (the ladder acks), or `Held` when the serve is not reachable yet.
    /// - Claude Code: the framed message is handed to the run (the marked
    ///   `isSynthetic` user line over the live pipe, or the synthetic resume as
    ///   the first line of the next turn) -> `Applied` (the ladder acks).
    /// - Antigravity: the run gets ONE content-free wake line (`WAKE_LINE`) per
    ///   idle period -- on the live pipe, or as the first line of a resume --
    ///   and the framed message itself is claimed and acknowledged by the
    ///   `pre-invocation` hook of the woken turn. The ladder therefore writes
    ///   only the wake line and does NOT ack (`HookAck`, the claim is released
    ///   so the hook can claim it); the re-wake gate bounds the retries when
    ///   the hook did not collect the message.
    /// - `Held`: the run could not take the message (no live channel, the
    ///   re-wake gate is in cooldown / exhausted); it stays queued.
    fn apply_idle_turn(config: &Config, job_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let joined = join_framed(claimed);
        let batch: Vec<String> = claimed.iter().map(|m| m.message_id.clone()).collect();
        let now = crate::core::a2a::inbox::now_unix();
        match JobMetadata::resolve(&config.state_root, job_id) {
            Ok(meta) => {
                let claude = Self::is_claude(&meta);
                let running = compute_status(&meta, &config.state_root) == JobStatus::Running;
                if !running {
                    return Self::resume_for(config, &meta, claimed);
                }
                // A RUNNING opencode job has no live stdin channel: its
                // private serve child stores the messages in the conversation
                // (steered into the running turn at its next model step, or
                // starting the next one).
                if Self::is_opencode(&meta) {
                    return Self::store_via_serve(&meta, claimed);
                }
                if !config.a2a_live_stdin {
                    return ApplyOutcome::Held;
                }
                if let Some(channel) = crate::core::a2a_live::lookup(job_id) {
                    if channel.is_alive_for(meta.pid, meta.pid_start_time) {
                        if claude {
                            // The framed message goes over the pipe as the
                            // marked synthetic user line.
                            if channel.deliver_line(&joined, true).is_ok() {
                                channel.touch();
                                return ApplyOutcome::Applied;
                            }
                        } else if consult_wake_gate(job_id, &batch, now) == WakeDecision::Wake {
                            // ONE content-free wake line per idle period (even
                            // for several messages); the framed message is
                            // claimed and acknowledged by the `pre-invocation`
                            // hook of the woken turn. The gate bounds the
                            // re-wakes when it did not collect the message.
                            if channel.deliver_line(WAKE_LINE, false).is_ok() {
                                channel.touch();
                                record_wake(job_id, &batch, now);
                                return ApplyOutcome::HookAck;
                            }
                        } else {
                            // Cooldown / wake budget exhausted: the message
                            // stays queued for the next pass (or the TTL).
                            return ApplyOutcome::Held;
                        }
                        crate::core::a2a_live::close_for(job_id);
                    }
                }
                ApplyOutcome::Held
            }
            Err(_) => ApplyOutcome::Held,
        }
    }

    /// One ladder pass for the job (`idle_turn`/`interrupt` escalation),
    /// serialized against every other in-process ladder pass for the SAME job
    /// by the job's gate mutex (the pre-resolved [`JobSlot`], created once per
    /// job when the sink first touches it). The gate is what makes a manual
    /// [`JobMessageSink::ladder_pass`] and the background watcher
    /// ([`ensure_ladder`]) mutually exclusive for one job within this process;
    /// the atomic store claim ([`Inbox::claim_for_resume`], see
    /// [`JobMessageSink::ladder_pass_impl`]) is what makes the resume claim
    /// win exactly once even across processes/channels.
    ///
    /// The production entry point of the escalation ladder: the background
    /// watcher drives it for every job, so the production path and the tests
    /// exercise the SAME function (a `ladder_pass` with `interrupt = true`
    /// exercises the interrupt branch of the shared ladder, e.g. the force
    /// timeout; the explicit `interrupt: true` send still shortcuts through
    /// [`JobMessageSink::escalate_interrupt`]).
    fn ladder_pass(config: &Config, slot: &JobSlot, job_id: &str, interrupt: bool) -> LadderStep {
        let _gate = slot.gate.lock().unwrap_or_else(|e| e.into_inner());
        Self::ladder_pass_impl(config, job_id, interrupt)
    }

    /// One ladder pass for the job: computes the step for the oldest pending
    /// message and applies it; the caller re-polls on a non-terminal step.
    ///
    /// The resume (the `idle_turn`/`interrupt` escalation) is claimed
    /// ATOMICALLY in the store: [`Inbox::claim_for_resume`] marks the pending
    /// rows `claimed_at` in one transaction and returns only the messages
    /// THIS caller won. The winner alone resumes the job and acknowledges
    /// the claimed messages; a loser (another ladder pass, the hook channel,
    /// or the sandboxed HTTP receive side) gets an empty claim and steps
    /// `Injected` without touching the job. Without the claim two concurrent
    /// ladder passes for the same job would both read the same pending
    /// message and both resume it, claiming TWO attempts for ONE message.
    /// The caller also holds the per-job gate (see [`ensure_ladder`]) so
    /// in-process passages are serialized on top.
    fn ladder_pass_impl(config: &Config, job_id: &str, interrupt: bool) -> LadderStep {
        // Stream-3 C3: the SAME ladder state machine the orchestrator's
        // SessionMessageSink runs, over the same InboxStore surface
        // (core/a2a/sink.rs). The adapter supplies the §7.11 idle test/the
        // idle_turn and the interrupt application exactly as the pre-C3
        // ladder did, so no behaviour moves.
        crate::core::a2a::sink::ladder_pass(
            &JobLadder { config },
            job_id,
            interrupt,
            crate::core::a2a::inbox::now_unix(),
        )
    }

    /// Resume the job's conversation with `prompt` as the next turn. For a
    /// RUNNING job the current `antigravity` attempt is stopped cleanly first (the
    /// retry follow-up path refuses `Running` jobs); a finished job is resumed
    /// directly. The resume goes through `retry::run` with a follow-up prompt,
    /// which continues the SAME conversation (conversation_id) with the new
    /// turn -- it never marks the job user-killed or failed.
    ///
    /// `synthetic` marks the resume as A2A-origin (Claude Code only): the resume's
    /// first line must reach the engine as a synthetic (non-user) line, never a
    /// user prompt. The marker is recorded here (the count the monitor's re-read
    /// row will carry after `retry::run` bumps the attempt) and consumed by the
    /// monitor when it builds the resume turn.
    fn resume_with(
        config: &Config,
        meta: &JobMetadata,
        prompt: &str,
        synthetic: bool,
    ) -> Result<(), SdkA2AError> {
        use crate::core::args::RetryArgs;
        use crate::core::commands::retry;
        use std::io::Write;

        // A running job must be stopped before the follow-up retry can claim a
        // new attempt (`retry::run` refuses `Running`). Stop it the same way an
        // operator kill does -- clean SIGTERM to the process group, grace, then
        // SIGKILL -- but WITHOUT the kill bookkeeping: this is an interrupt for
        // a message, not a user kill, and the job is about to be resumed. The
        // kill command would also mark the row `killed`, which we must not do,
        // so terminate the process directly via the shared mechanism. The old
        // monitor thread that reaps the stopped child writes its final status
        // guarded by `retry_count`; `retry::run` bumps `retry_count` before it
        // launches, so that stale save is a no-op and cannot mark the job killed.
        let status = compute_status(meta, &config.state_root);
        let is_running = status == JobStatus::Running;
        if let (true, Some(pid)) = (is_running, meta.pid) {
            if let Err(e) = crate::core::commands::kill::terminate_process_to(
                config,
                &meta.job_id,
                pid,
                meta.pid_start_time,
                Some(meta.retry_count),
                &mut |_stderr, line| {
                    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
                    if let Ok(mut f) = std::fs::OpenOptions::new()
                        .create(true)
                        .append(true)
                        .open(&log_path)
                    {
                        let _ = f.write_all(format!("[a2a interrupt] {line}\n").as_bytes());
                    }
                },
            ) {
                return Err(SdkA2AError::internal(format!(
                    "failed to stop the running attempt before resuming job '{}': {e}",
                    meta.job_id
                )));
            }
        }

        // Resume the same conversation with the framed message as a follow-up
        // turn. `retry::run` re-reads the row, recovers the conversation id if
        // the row lost it, bumps the attempt, and launches antigravity continuing the
        // prior conversation with `prompt` as the new prompt.
        //
        // A Claude Code resume whose prompt is an A2A message is marked
        // synthetic BEFORE the retry is launched: `retry::run` bumps the attempt
        // (retry_count + 1) and the monitor re-reads the row, so the marker is
        // recorded for the count that re-read row will carry.
        if synthetic {
            crate::core::a2a_live::mark_synthetic_resume(&meta.job_id, meta.retry_count + 1);
        }
        if crate::core::run_creds::has_job_creds_expected(&config.state_root, &meta.job_id)
            && !crate::core::run_creds::has_job_creds(&meta.job_id)
        {
            return Err(SdkA2AError::internal(
                "this job uses per-run credentials; retry the Job in kubeadp instead of sending an A2A follow-up",
            ));
        }
        let args = RetryArgs {
            model: None,
            job_id: meta.job_id.clone(),
            prompt: Some(prompt.to_string()),
            // A job whose turn was interrupted is resumed as-is: its context
            // is preserved for the new turn and never compacted on the resume.
            compact_before_retry: if status == JobStatus::Interrupted {
                Some(crate::core::args::CompactFlag::Off)
            } else {
                None
            },
            ..Default::default()
        };
        let _out = retry::run(config, &args).map_err(|e| {
            SdkA2AError::invalid_params(format!("failed to resume job '{}': {e}", meta.job_id))
        })?;
        // A launched resume prints the new PID; the A2A response returns the
        // task state and the caller observes progress via GetTask.
        Ok(())
    }

    /// Checks whether the per-job interrupt storm limit (`a2a_interrupt_min_secs`,
    /// 0 = off) currently rejects an explicit `interrupt: true` request, under
    /// `last_interrupt` lock.
    fn check_interrupt_rate_limit(&self, job: &JobSlot) -> Result<(), SdkA2AError> {
        let min_secs = self.config.a2a_interrupt_min_secs;
        if min_secs > 0 {
            let last = *job
                .last_interrupt
                .lock()
                .expect("last_interrupt lock poisoned");
            if let Some(last) = last {
                let since = last.elapsed().as_secs();
                if since < min_secs {
                    let retry_after = min_secs.saturating_sub(since).max(1);
                    return Err(a2a_rate_limited(format!(
                        "interrupt rate limit: this job was interrupted {since}s ago; retry in {retry_after}s",
                    )));
                }
            }
        }
        Ok(())
    }

    /// The explicit `interrupt` escalation (design §7.14, last resort): the
    /// kill-and-resume of §7.11. Applies the per-job storm limit
    /// (`a2a_interrupt_min_secs`, 0 = off), then resumes with the pending
    /// messages -- claimed ATOMICALLY so only one concurrent interrupt (or
    /// ladder pass) resumes for the same message. Runs under the job's gate.
    ///
    /// The resume prompt depends on the engine: Claude Code resumes with the
    /// joined framed messages as the synthetic line and the ladder marks them
    /// injected through the `interrupt` channel (`Applied`); Antigravity
    /// resumes with the content-free wake line and does NOT mark them
    /// injected -- the framed message is claimed and acknowledged by the
    /// `pre-invocation` hook of the woken turn, so the claim is released to
    /// stay pending for that hook (`HookAck`).
    fn escalate_interrupt(&self, task_id: &str) -> Result<(), SdkA2AError> {
        let job = self.slot(task_id);
        let gate = job.gate.lock().expect("gate lock poisoned");
        if let Err(err) = self.check_interrupt_rate_limit(&job) {
            drop(gate);
            return Err(err);
        }
        let meta = JobMetadata::resolve(&self.config.state_root, task_id)
            .map_err(|_| SdkA2AError::task_not_found(task_id))?;
        let woken_by_hook = Self::is_woken_by_hook(&meta);
        let inbox = self.inbox(task_id);
        let claimed = inbox.claim_for_resume();
        if claimed.is_empty() {
            drop(gate);
            return Ok(());
        }
        *job.last_interrupt
            .lock()
            .expect("last_interrupt lock poisoned") = Some(Instant::now());
        let joined = join_framed(&claimed);
        let prompt = if woken_by_hook {
            WAKE_LINE
        } else {
            joined.as_str()
        };
        let result = Self::resume_with(&self.config, &meta, prompt, Self::is_claude(&meta));
        if !woken_by_hook && result.is_ok() {
            for msg in &claimed {
                inbox.mark_injected(&msg.message_id, InjectChannel::Interrupt.as_str());
            }
        } else {
            // The resume failed: hand the claim back. Antigravity:
            // the wake line was written, the framed message stays pending for
            // the `pre-invocation` hook of the woken turn (release the claim
            // so it can claim it).
            for msg in &claimed {
                inbox.release_claim(&msg.message_id);
            }
        }
        drop(gate);
        result
    }
}

impl MessageSink for JobMessageSink {
    fn deliver_with_meta(
        &self,
        task_id: &str,
        sender: &str,
        text: &str,
        message_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        // Idempotency: a repeated A2A message id is a no-op success; the
        // durable inbox is the dedupe store.
        if self.is_seen(task_id, message_id) {
            return Ok(());
        }

        let meta_job = match JobMetadata::resolve(&self.config.state_root, task_id) {
            Ok(m) => m,
            Err(_) => return Err(SdkA2AError::task_not_found(task_id)),
        };

        if meta_job.status == Some(JobStatus::Killed) {
            return Err(SdkA2AError::invalid_params(format!(
                "job '{}' was killed by the operator and cannot be resumed with a message",
                task_id
            )));
        }

        if !meta_job.worktree_path.exists() {
            return Err(SdkA2AError::task_not_found(task_id));
        }

        // The explicit last resort (interrupt: true, trusted metadata): the
        // storm limit applies before the enqueue, then escalate immediately.
        if meta.interrupt {
            let job = self.slot(task_id);
            self.check_interrupt_rate_limit(&job)?;
            self.enqueue(task_id, sender, text, message_id, meta)?;
            self.mark_seen(task_id, message_id);
            let result = self.escalate_interrupt(task_id);
            if result.is_err() {
                // The interrupt did not apply (concurrent storm limit, failed resume)
                // but the message IS queued: it must not sit unwatched, so
                // the ladder delivers it at the next boundary / idle turn.
                self.ensure_ladder_for_delivery(task_id);
            }
            return result;
        }

        // The default path: enqueue into the durable inbox -- the hooks
        // inject at the next boundary and the ladder escalates.
        self.enqueue(task_id, sender, text, message_id, meta)?;
        self.mark_seen(task_id, message_id);
        self.ensure_ladder_for_delivery(task_id);
        Ok(())
    }
}

/// The worker's [`crate::core::a2a::sink::AgentSink`] adapter (stream-3 C3):
/// this is what the SHARED ladder ([`crate::core::a2a::sink::ladder_pass`])
/// drives for the worker role, replacing the old in-worker ladder
/// `ladder_pass_impl`. Every hook delegates to the SAME logic the pre-C3
/// ladder used, so no behaviour moves: the ladder configuration, the §7.11
/// idle test, the `idle_turn` (never a kill) and the `interrupt` (the
/// kill-and-resume via [`JobMessageSink::resume_with`]) all keep their exact
/// semantics; the sink also resolves undeliverability (a killed or vanished
/// job must never be woken).
struct JobLadder<'a> {
    config: &'a Config,
}

impl crate::core::a2a::sink::AgentSink for JobLadder<'_> {
    fn ladder_config(&self) -> LadderConfig {
        JobMessageSink::ladder_config(self.config)
    }

    fn inbox_dir(&self, run_id: &str) -> std::path::PathBuf {
        crate::core::a2a::inbox::inbox_dir_for(&self.config.state_root, run_id)
    }

    fn undeliverable(&self, run_id: &str) -> Option<String> {
        match JobMetadata::resolve(&self.config.state_root, run_id) {
            Ok(meta) if meta.status == Some(JobStatus::Killed) => Some(format!(
                "A2A message not delivered: job '{run_id}' was killed by the operator"
            )),
            Ok(_) => None,
            Err(_) => Some(format!(
                "A2A message not delivered: job '{run_id}' no longer exists"
            )),
        }
    }

    fn is_idle(&self, run_id: &str) -> bool {
        JobMessageSink::idle_turn_available(self.config, run_id)
    }

    fn apply_idle_turn(&self, run_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        JobMessageSink::apply_idle_turn(self.config, run_id, claimed)
    }

    /// The `interrupt` step: a kill-and-resume that carries the wake into the
    /// next turn. Claude Code resumes with the framed message as the synthetic
    /// line (`Applied`, the ladder acks); Antigravity resumes with the
    /// content-free wake line and does NOT ack (`HookAck`), because the framed
    /// message is claimed and acknowledged by the `pre-invocation` hook of the
    /// woken turn -- an interrupt always wakes, so it is not bounded by the
    /// re-wake gate.
    fn apply_interrupt(&self, run_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        match JobMetadata::resolve(&self.config.state_root, run_id) {
            Ok(meta) => JobMessageSink::resume_for(self.config, &meta, claimed),
            Err(_) => ApplyOutcome::Held,
        }
    }
}

// ---------------------------------------------------------------------------
// Server-routed delivery endpoint (`POST /api/v1/a2a/deliver`, feature
// `a2a.deliver`).
//
// The kubeadp server is the central authority for A2A (SPEC: server-routed
// messaging): a run sends a message to its OWN agent over the
// delivery socket; the host authenticates to the server with the agent's own
// credential and POSTs it to `/api/v1/a2a/v1/messages`; the server stamps the
// verified sender, applies the A2A policy, records the audit row and
// DELIVERS to the receiving agent by POSTing to THAT agent's worker API at
// `/api/v1/a2a/deliver` with the receiving agent's credential.
//
// This endpoint is the receiving side of that flow on the worker API: the
// server's delivery carries the message body plus the SERVER-STAMPED sender
// (never trusted from the wire). The agent daemon enqueues the message into
// the addressed job's durable inbox with exactly the same sink path the
// mesh/ingress ingest uses ([`MessageSink::deliver_with_meta`]), so a
// server-routed message and a mesh message land in the same inbox and follow
// the same escalation ladder (SPEC §7.14).
//
// Auth: this route sits behind the worker API's bearer layer (the SAME
// operator token that guards `/api/v1`), so it is reachable only by a caller
// holding the receiving agent's own credential -- the kubeadp server, which
// holds per-agent credentials. See the mount site in `worker/entry.rs`.
// ---------------------------------------------------------------------------

/// `POST /api/v1/a2a/deliver` handler: enqueues a server-routed message into
/// the addressed job's inbox with the server-stamped sender. The body is the
/// shared [`crate::core::a2a::deliver_message::DeliverMessage`] wire contract.
/// Answers:
/// - `200 {"delivered": true, "delivery": "queued"|"injected"}` on success
///   (idempotent for a repeated id),
/// - `404 unknown_target` when the addressed kind is not a job on this worker
///   (a worker has no sessions), or the job does not exist,
/// - `503 target_unreachable` for ANY other failure inside the sink (an
///   internal failure is never reported as a 400).
pub async fn deliver(
    State(sink): State<Arc<JobMessageSink>>,
    Json(req): Json<crate::core::a2a::deliver_message::DeliverMessage>,
) -> Response {
    // A worker has no sessions: a `to.kind == "session"` (or anything other
    // than a job) is an unknown target, never a 400.
    if req.to.kind != "job" {
        return (
            axum::http::StatusCode::NOT_FOUND,
            axum::Json(serde_json::json!({
                "code": "unknown_target",
                "message": format!("no such job (kind '{}' is not served by a worker)", req.to.kind),
            })),
        )
            .into_response();
    }

    let task_id = &req.to.name;
    let sender = req.from.address();
    let meta = crate::core::a2a::DeliveryMeta {
        hop: req.hop,
        interrupt: false,
        ..Default::default()
    };
    // `MessageSink::deliver_with_meta` returns the SDK's `a2a::A2AError`
    // (`SdkA2AError`), whose `code` is the standard A2A numeric error code
    // (e.g. `a2a::error_code::TASK_NOT_FOUND`). Map the terminal
    // `taskNotFound` to a stable `404 unknown_target` for the kubeadp server;
    // any OTHER failure inside the sink is an internal failure and answers
    // `503 target_unreachable` (the review requires never 400 for a failure
    // inside the agent).
    match sink.deliver_with_meta(task_id, &sender, &req.framed(), &req.message_id, meta) {
        Ok(()) => {
            // The worker's `deliver_with_meta` (default path, no interrupt)
            // always ENQUEUES into the job's durable inbox and lets the hook
            // or escalation ladder deliver it at the next boundary, so the
            // delivery is reported as `queued` (mirroring the mesh `send`:
            // a fresh inbound message in the inbox maps the task to
            // `submitted`/queued, never synchronously injected).
            (
                axum::http::StatusCode::OK,
                axum::Json(serde_json::json!({ "delivered": true, "delivery": "queued" })),
            )
                .into_response()
        }
        Err(e) if e.code == a2a::error_code::TASK_NOT_FOUND => (
            axum::http::StatusCode::NOT_FOUND,
            axum::Json(serde_json::json!({
                "code": "unknown_target",
                "message": "no such job",
            })),
        )
            .into_response(),
        Err(e) => (
            axum::http::StatusCode::SERVICE_UNAVAILABLE,
            axum::Json(serde_json::json!({
                "code": "target_unreachable",
                "message": e.message,
            })),
        )
            .into_response(),
    }
}

/// Builds the server-routed delivery router. The caller merges this onto the
/// worker API AFTER the bearer layer so the route is guarded by the agent's
/// own credential (identical treatment to the A2A routes in `worker/entry.rs`).
pub fn deliver_router(sink: Arc<JobMessageSink>) -> Router {
    Router::new()
        .route("/api/v1/a2a/deliver", axum::routing::post(deliver))
        .with_state(sink)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::job::{open_state_db, JobStatus};
    use http_body_util::BodyExt;
    use tempfile::TempDir;

    fn test_config(dir: &TempDir) -> Config {
        Config {
            state_root: dir.path().to_path_buf(),
            workspace_root: dir.path().to_path_buf(),
            ..Default::default()
        }
    }

    fn create_test_job(config: &Config, id: &str, status: JobStatus) -> JobMetadata {
        let meta = JobMetadata {
            job_id: id.to_string(),
            project: "test-proj".to_string(),
            prompt: "test prompt".to_string(),
            resolved_prompt: "test prompt".to_string(),
            model: Some("test-model".to_string()),
            effort: None,
            sandbox: false,
            mode: "fast".to_string(),
            add_dirs: Vec::new(),
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: config.workspace_root.join(id),
            branch: format!("job/{id}"),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: match status {
                JobStatus::Done => Some(0),
                JobStatus::Running => None,
                _ => Some(1),
            },
            status: Some(status),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(&config.state_root).unwrap();

        let log_path = JobMetadata::log_path(&config.state_root, id);
        if let Some(parent) = log_path.parent() {
            let _ = fs::create_dir_all(parent);
        }
        if status == JobStatus::Done {
            let _ = fs::write(
                &log_path,
                r#"{"status":"SUCCESS","response":"Success result"}"#,
            );
        } else if status == JobStatus::Failed {
            let _ = fs::write(&log_path, r#"{"status":"ERROR","error":"Failed error"}"#);
        }

        meta
    }

    #[test]
    fn test_unknown_task_returns_not_found() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config);

        let err = backend.get_task("nonexistent").unwrap_err();
        assert_eq!(err.code, "taskNotFound");
    }

    #[test]
    fn test_state_mapping_and_get_task() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        create_test_job(&config, "job-done", JobStatus::Done);
        create_test_job(&config, "job-failed", JobStatus::Failed);
        create_test_job(&config, "job-killed", JobStatus::Killed);

        let t1 = backend.get_task("job-done").unwrap();
        assert_eq!(t1.id, "job-done");
        assert_eq!(t1.context_id.as_deref(), Some("job-done"));
        assert_eq!(t1.state, TaskState::Completed);

        let t2 = backend.get_task("job-failed").unwrap();
        assert_eq!(t2.state, TaskState::Failed);
        assert!(t2.error.is_some());

        let t3 = backend.get_task("job-killed").unwrap();
        assert_eq!(t3.state, TaskState::Canceled);
    }

    #[test]
    fn test_list_tasks_and_filtering() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        create_test_job(&config, "job1", JobStatus::Done);
        create_test_job(&config, "job2", JobStatus::Failed);

        let all = backend.list_tasks(None, None).unwrap();
        assert_eq!(all.len(), 2);

        let filtered_ctx = backend.list_tasks(Some("job1"), None).unwrap();
        assert_eq!(filtered_ctx.len(), 1);
        assert_eq!(filtered_ctx[0].id, "job1");

        let filtered_state = backend.list_tasks(None, Some(&TaskState::Failed)).unwrap();
        assert_eq!(filtered_state.len(), 1);
        assert_eq!(filtered_state[0].id, "job2");
    }

    #[test]
    fn test_cancel_terminal_task_returns_not_cancelable() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        create_test_job(&config, "term-job", JobStatus::Done);
        let err = backend.cancel_task("term-job").unwrap_err();
        assert_eq!(err.code, "taskNotCancelable");
    }

    #[test]
    fn test_artifacts_from_job_log() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        let meta = create_test_job(&config, "job-with-res", JobStatus::Done);
        let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
        fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        fs::write(
            &log_path,
            r#"{"status":"SUCCESS","response":"Found the bug in file.rs"}"#,
        )
        .unwrap();

        let task = backend.get_task("job-with-res").unwrap();
        assert_eq!(
            task.status_message.as_deref(),
            Some("Found the bug in file.rs")
        );
        let arts = task.artifacts.expect("artifacts should be present");
        assert_eq!(arts.len(), 1);
        assert_eq!(arts[0].name.as_deref(), Some("result.txt"));
        assert_eq!(arts[0].parts[0].as_text(), Some("Found the bug in file.rs"));
    }

    #[test]
    fn test_artifact_of_an_opencode_job() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        let mut meta = create_test_job(&config, "job-opencode", JobStatus::Done);
        meta.engine = Some("opencode".to_string());
        meta.save(&config.state_root).unwrap();
        let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
        fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        fs::write(
            &log_path,
            r#"{"type":"text","part":{"type":"text","text":"Found the bug"}}"#,
        )
        .unwrap();

        let task = backend.get_task("job-opencode").unwrap();
        assert_eq!(task.status_message.as_deref(), Some("Found the bug"));
        assert_eq!(task.artifacts.expect("result artifact").len(), 1);
    }

    #[test]
    fn test_diff_cache_skips_finished_jobs_and_refreshes_active() {
        use std::process::Command;

        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();

        // A self-contained git worktree (directory .git) passes the
        // gitdir validator without needing to point at a project repo.
        let repo_path = tmp.path().join("repo");
        std::fs::create_dir_all(&repo_path).unwrap();
        let run = |args: &[&str]| {
            let status = Command::new("git")
                .current_dir(&repo_path)
                .args(args)
                .status()
                .expect("execute git command");
            assert!(status.success());
        };
        run(&["init", "-b", "main"]);
        run(&["config", "user.name", "Test"]);
        run(&["config", "user.email", "test@test.com"]);
        std::fs::write(repo_path.join("tracked.txt"), "v1\n").unwrap();
        run(&["add", "tracked.txt"]);
        run(&["commit", "-m", "initial"]);
        // Dirty worktree: an untracked file so the diff is non-empty.
        std::fs::write(repo_path.join("untracked.txt"), "new\n").unwrap();

        // A finished job whose worktree is the repo, seen first through a
        // broadcast poll: it has never been diffed, so no git runs and no
        // diff artifact appears (avoiding constant load for finished jobs).
        let done = JobMetadata {
            job_id: "done-job".to_string(),
            project: "test-proj".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "fast".to_string(),
            add_dirs: Vec::new(),
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: repo_path.clone(),
            branch: "job/done-job".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        done.save(&config.state_root).unwrap();

        // The job's sandbox policy (written at job start): the diff's git
        // commands run in the job's sandbox, with the worktree as the job's
        // writable path.
        let log_dir = crate::core::job::JobMetadata::log_dir(&config.state_root);
        std::fs::create_dir_all(&log_dir).unwrap();
        let policy = crate::sandbox::SandboxPolicy::for_job(
            "done-job",
            &repo_path,
            None,
            None,
            Some(vec![]),
        );
        crate::sandbox::SandboxPolicy::write_policy_file(
            &policy,
            &crate::core::git::job_policy_path(&config.state_root, "done-job"),
        )
        .unwrap();
        // The diff runs through the job sandbox: the harness is not the agent
        // binary, so point the launcher at the built one.
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            crate::core::git::test_support::agent_binary_for_tests(),
        );

        let backend = JobTaskBackend::new(config.clone());

        // A broadcast poll (requested=false) of a finished job must NOT
        // compute a diff: nothing was cached, so no diff artifact.
        let listed = backend.list_tasks(None, None).unwrap();
        let listed_done = listed.iter().find(|t| t.id == "done-job").unwrap();
        assert_eq!(listed_done.artifacts, None);

        // An explicit get_task (requested=true) DOES compute and attach it.
        let fetched = backend.get_task("done-job").unwrap();
        let arts = fetched
            .artifacts
            .expect("explicit request must attach the diff");
        assert!(arts
            .iter()
            .any(|a| a.name.as_deref() == Some("changes.diff")));
    }

    #[tokio::test]
    async fn test_http_a2a_endpoints() {
        use crate::core::a2a::{a2a_router, A2aModel, AuthVerifier, WELL_KNOWN_AGENT_CARD_PATH};
        use axum::body::Body;
        use axum::http::{Request, StatusCode};
        use tower::ServiceExt;

        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        create_test_job(&config, "job-http-1", JobStatus::Done);

        let model = A2aModel {
            name: "kubeadp-agent-worker-http-1".to_string(),
            description: "Test".to_string(),
            version: "0.1.0".to_string(),
            skills: vec![],
            url: "http://localhost:8002".to_string(),
        };
        let backend = Arc::new(JobTaskBackend::new(config));
        let auth: AuthVerifier = Arc::new(|headers: &axum::http::HeaderMap| {
            headers
                .get(axum::http::header::AUTHORIZATION)
                .and_then(|v| v.to_str().ok())
                .is_some_and(|v| v == "Bearer http-token")
        });
        let app = a2a_router(model, backend, None, Some(auth));
        let bearer = |builder: axum::http::request::Builder| {
            builder.header("authorization", "Bearer http-token")
        };

        // 1. Agent card (public, no auth)
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .uri(WELL_KNOWN_AGENT_CARD_PATH)
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        let card: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(card["name"], "kubeadp-agent-worker-http-1");

        // 2. GET /tasks/job-http-1 (authenticated)
        let res = app
            .clone()
            .oneshot(
                bearer(Request::builder())
                    .uri("/tasks/job-http-1")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);

        // 3. GET /tasks/nonexistent (authenticated) -> 404
        let res = app
            .clone()
            .oneshot(
                bearer(Request::builder())
                    .uri("/tasks/nonexistent")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);

        // 4. POST /rpc, unauthenticated -> 401 (the auth layer runs before
        // routing, so an unauthenticated peer cannot probe which paths exist;
        // JSON-RPC /rpc is not mounted)
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/rpc")
                    .body(Body::from("{}"))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);

        // 5. POST /message:send with an empty body, UNAUTHENTICATED -> 401.
        // Authentication is checked before the body is parsed/validated, so
        // this answers 401 (not the body's "message must address a task or
        // context" 400).
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/message:send")
                    .header("content-type", "application/json")
                    .body(Body::from("{}"))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);

        // 6. POST /message:send with an empty body, AUTHENTICATED -> 400: the
        // message names no task/context (INVALID_PARAMS).
        let res = app
            .clone()
            .oneshot(
                bearer(Request::builder())
                    .method("POST")
                    .uri("/message:send")
                    .header("content-type", "application/json")
                    .body(Body::from("{}"))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn test_server_routed_deliver() {
        use axum::body::Body;
        use axum::http::{Request, StatusCode};
        use tower::ServiceExt;

        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        create_test_job(&config, "job-rcv", JobStatus::Running);
        // The sink refuses a job whose worktree is missing; create it.
        std::fs::create_dir_all(config.workspace_root.join("job-rcv")).unwrap();

        let sink = Arc::new(JobMessageSink::new(config));
        sink.set_test_ladder_disabled(true);
        let app = deliver_router(sink);

        // A server-stamped delivery to an existing running job enqueues and
        // answers delivered:true. The sender is trusted as stamped by the
        // server (from.kind/from.name), not derived by the client.
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/a2a/deliver")
                    .header("content-type", "application/json")
                    .body(Body::from(
                        r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"session","name":"s-1"},"to":{"namespace":"default","agent":"worker-a","kind":"job","name":"job-rcv"},"contextId":"ctx-1","text":"hello","hop":0}"#,
                    ))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        let body: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(body["delivered"], true);
        assert_eq!(body["delivery"], "queued");

        // The message landed in the job's inbox with the server-stamped
        // sender (the receive/inbox path reads it back).
        let inbox = crate::core::a2a::inbox::Inbox::new(crate::core::a2a::inbox::inbox_dir_for(
            tmp.path(),
            "job-rcv",
        ));
        let pending = inbox.pending();
        assert_eq!(pending.len(), 1);
        assert_eq!(pending[0].sender, "default/ag-1/session/s-1");
        assert!(pending[0].framed.starts_with(
            "--- A2A INCOMING MESSAGE (claimed sender: default/ag-1/session/s-1, hop: 0) ---\n"
        ));
        assert!(pending[0]
            .framed
            .contains(") ---\nhello\n--- END CONTENT ("));

        // A repeated message id is idempotent (single enqueue).
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/a2a/deliver")
                    .header("content-type", "application/json")
                    .body(Body::from(
                        r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"session","name":"s-1"},"to":{"namespace":"default","agent":"worker-a","kind":"job","name":"job-rcv"},"contextId":"ctx-1","text":"hello","hop":0}"#,
                    ))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let pending = inbox.pending();
        assert_eq!(pending.len(), 1);

        // An unknown job answers 404 unknown_target.
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/a2a/deliver")
                    .header("content-type", "application/json")
                    .body(Body::from(
                        r#"{"messageId":"m-miss","from":{"kind":"session","name":"s-1"},"to":{"kind":"job","name":"no-such-job"},"text":"hi","hop":0}"#,
                    ))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        let body: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(body["code"], "unknown_target");

        // A `to.kind == "session"` on a WORKER is an unknown target (a worker
        // has no sessions), never a 400.
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri("/api/v1/a2a/deliver")
                    .header("content-type", "application/json")
                    .body(Body::from(
                        r#"{"messageId":"m-sess","from":{"kind":"job","name":"job-1"},"to":{"kind":"session","name":"s-1"},"text":"hi","hop":0}"#,
                    ))
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        let body: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(body["code"], "unknown_target");
    }

    #[test]
    fn test_cancel_task_exact_match_only() {
        let tmp = TempDir::new().unwrap();
        let config = Arc::new(test_config(&tmp));
        open_state_db(&config.state_root).unwrap();
        let backend = JobTaskBackend::new(config.clone());

        // Create tasks whose IDs are prefixes of each other or contain % and _
        create_test_job(&config, "job-prefix", JobStatus::Done);
        create_test_job(&config, "job-prefix-extra", JobStatus::Done);
        create_test_job(&config, "job%1", JobStatus::Done);
        create_test_job(&config, "job_1", JobStatus::Done);

        // Cancel with prefix "job-pre" must NOT resolve "job-prefix" -> taskNotFound
        let err = backend.cancel_task("job-pre").unwrap_err();
        assert_eq!(err.code, "taskNotFound");

        // Cancel with prefix "job-prefix" matches "job-prefix" exactly, but NOT "job-prefix-extra"
        let err = backend.cancel_task("job-prefix").unwrap_err();
        assert_eq!(err.code, "taskNotCancelable"); // because it's JobStatus::Done

        // Cancel with "%" or "_" wildcard attempts must NOT match other jobs
        let err = backend.cancel_task("job%").unwrap_err();
        assert_eq!(err.code, "taskNotFound");

        let err = backend.cancel_task("job_").unwrap_err();
        assert_eq!(err.code, "taskNotFound");

        // Exact match for "job%1" finds the single job
        let err = backend.cancel_task("job%1").unwrap_err();
        assert_eq!(err.code, "taskNotCancelable");

        // Exact match for "job_1" finds the single job
        let err = backend.cancel_task("job_1").unwrap_err();
        assert_eq!(err.code, "taskNotCancelable");
    }

    // ---- JobMessageSink -------------------------------------------------

    const CONV: &str = "550e8400-e29b-41d4-a716-446655440000";

    /// A fake antigravity that records its argv (one arg per line) and its framed
    /// first stdin line, and prints a structured SUCCESS. The stdin capture
    /// is safe for jobs launched without a piped stdin (`head`/`cat` hit
    /// EOF immediately on a closed stdin).
    fn write_fake_antigravity(bin: &std::path::Path, worktree: &std::path::Path) {
        let script = format!(
            "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; head -n 1 > {stdin} 2>/dev/null; cat >/dev/null 2>&1; echo '{{\"status\":\"SUCCESS\",\"response\":\"ok\"}}'\n}}\n",
            argv = worktree.join("argv.txt").display(),
            stdin = worktree.join("stdin.txt").display(),
        );
        crate::core::spawn::write_executable_script(bin, &script).unwrap();
    }

    /// A fake claude that records its argv and its framed first stdin line and
    /// prints a structured SUCCESS. Same shape as the fake antigravity: the
    /// turn prompt travels as one physical NDJSON line, captured to
    /// `stdin.txt`.
    fn write_fake_claude(bin: &std::path::Path, worktree: &std::path::Path) {
        let script = format!(
            "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; head -n 1 > {stdin} 2>/dev/null; cat >/dev/null 2>&1; echo '{{\"status\":\"SUCCESS\",\"response\":\"ok\"}}'\n}}\n",
            argv = worktree.join("argv.txt").display(),
            stdin = worktree.join("stdin.txt").display(),
        );
        crate::core::spawn::write_executable_script(bin, &script).unwrap();
    }

    /// Decodes the framed first stdin line the fake antigravity recorded into
    /// `worktree/stdin.txt` (empty when the job was launched without a piped
    /// stdin) and returns its user message content. The turn prompt travels as
    /// a `{"event":"user","message":{"content":..}}` line, one physical line
    /// (embedded newlines JSON-escaped), so the content is compared after
    /// decoding, never as a raw argv element.
    fn framed_first_stdin_content(worktree: &std::path::Path) -> String {
        let raw = std::fs::read_to_string(worktree.join("stdin.txt")).unwrap_or_default();
        if raw.trim().is_empty() {
            return String::new();
        }
        let v: serde_json::Value =
            serde_json::from_str(raw.trim_end()).expect("the framed first stdin line must be JSON");
        assert_eq!(
            v["event"].as_str(),
            Some("user"),
            "the framed line must be a user event: {raw}"
        );
        v["message"]["content"]
            .as_str()
            .unwrap_or_default()
            .to_string()
    }

    /// Saves a DONE job (exit 0 + structured SUCCESS + a conversation id) whose
    /// worktree exists: the minimum a `JobMessageSink` resume can continue.
    fn save_resumable_done_job(
        temp: &TempDir,
        job_id: &str,
        min_secs: u64,
    ) -> (Config, std::path::PathBuf) {
        let state_root = temp.path().join("state");
        let worktree = temp.path().join("wt");
        let home = temp.path().join("home");
        let agy_cache = home.join(".gemini/antigravity-cli/cache");
        std::fs::create_dir_all(&worktree).unwrap();
        std::fs::create_dir_all(&agy_cache).unwrap();
        std::fs::write(
            agy_cache.join("onboarding.json"),
            r#"{"onboardingComplete":true}"#,
        )
        .unwrap();
        let config = Config {
            state_root: state_root.clone(),
            home,
            workspace_root: temp.path().join("ws"),
            repos_root: temp.path().join("ws").join(".agent-repos"),
            antigravity_path: temp.path().join("fake-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            a2a_interrupt_min_secs: min_secs,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: worktree.clone(),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: Some(CONV.to_string()),
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            finished_at: None,
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(&state_root).unwrap();
        let log_path = JobMetadata::log_path(&state_root, job_id);
        std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        std::fs::write(
            &log_path,
            "{\"status\":\"SUCCESS\",\"response\":\"done ok\"}\n",
        )
        .unwrap();
        (config, worktree)
    }

    #[test]
    fn sink_unknown_job_returns_task_not_found() {
        let temp = TempDir::new().unwrap();
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&config.state_root).unwrap();
        let sink = JobMessageSink::new(Arc::new(config));
        let err = sink
            .deliver_with_meta("nope", "sender", "hello", "msg-1", DeliveryMeta::default())
            .unwrap_err();
        assert_eq!(err.code, a2a::error_code::TASK_NOT_FOUND);
    }

    #[test]
    fn sink_killed_job_is_never_woken() {
        let temp = TempDir::new().unwrap();
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let state_root = temp.path().join("state");
        let config = Config {
            state_root: state_root.clone(),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();
        let meta = JobMetadata {
            job_id: "killed".to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: worktree,
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: Some(CONV.to_string()),
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(137),
            status: Some(JobStatus::Killed),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            finished_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(&state_root).unwrap();

        let sink = JobMessageSink::new(Arc::new(config));
        let err = sink
            .deliver_with_meta(
                "killed",
                "sender",
                "hello",
                "msg-1",
                DeliveryMeta::default(),
            )
            .unwrap_err();
        assert_eq!(err.code, a2a::error_code::INVALID_PARAMS);
        assert!(
            err.message.contains("killed"),
            "the refusal must name the killed state, got: {}",
            err.message
        );
    }

    #[test]
    fn sink_worktree_gone_returns_task_not_found() {
        let temp = TempDir::new().unwrap();
        let state_root = temp.path().join("state");
        let config = Config {
            state_root: state_root.clone(),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();
        // A job whose worktree directory does not exist (cleaned/discarded).
        let meta = JobMetadata {
            job_id: "ghost".to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: temp.path().join("does-not-exist"),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: Some(CONV.to_string()),
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            finished_at: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(&state_root).unwrap();

        let sink = JobMessageSink::new(Arc::new(config));
        let err = sink
            .deliver_with_meta("ghost", "sender", "hello", "msg-1", DeliveryMeta::default())
            .unwrap_err();
        assert_eq!(err.code, a2a::error_code::TASK_NOT_FOUND);
    }

    #[test]
    fn sink_rate_limits_second_interrupt_within_interval() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "ratelimit", 3600);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let sink = JobMessageSink::new(Arc::new(config));

        let interrupt = DeliveryMeta {
            hop: 1,
            interrupt: true,
            ..Default::default()
        };
        assert!(
            sink.deliver_with_meta("ratelimit", "sender", "first", "m1", interrupt.clone())
                .is_ok(),
            "the first interrupt must resume the job"
        );
        // A second interrupt within the configured interval is rate-limited
        // BEFORE enqueueing or consuming the message id, so the caller can
        // retry the same message id after the window expires.
        let err = sink
            .deliver_with_meta("ratelimit", "sender", "second", "m2", interrupt)
            .unwrap_err();
        assert_eq!(err.code, a2a::error_code::INVALID_PARAMS);
        assert!(
            err.message.contains("rate limit"),
            "the refusal must say it is rate-limited, got: {}",
            err.message
        );
        assert!(
            !sink.is_seen("ratelimit", "m2"),
            "a rate-limited interrupt must not consume the message id"
        );
        let pending = sink.inbox("ratelimit").pending();
        assert!(
            pending.iter().all(|m| m.message_id != "m2"),
            "a rate-limited interrupt must not enqueue before the storm limit check"
        );
    }

    #[test]
    fn sink_applies_a_message_id_only_once() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "idem", 0);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let state_root = config.state_root.clone();
        let sink = JobMessageSink::new(Arc::new(config));

        let plain = DeliveryMeta::default();
        assert!(sink
            .deliver_with_meta("idem", "sender", "hello", "m1", plain.clone())
            .is_ok());
        // The same A2A message id delivered again is a no-op (not re-queued).
        assert!(
            sink.deliver_with_meta("idem", "sender", "hello", "m1", plain)
                .is_ok(),
            "a duplicate message id must be accepted as a no-op"
        );
        // Exactly ONE message sits in the run's durable inbox (the dedupe
        // store) and nothing was resumed yet (the ladder escalates only past
        // the ack window).
        assert_eq!(sink.inbox("idem").pending().len(), 1);
        let after = JobMetadata::load(&state_root, "idem").unwrap();
        assert_eq!(
            after.retry_count, 0,
            "a plain delivery must not resume anything yet, retry_count = {}",
            after.retry_count
        );
    }

    #[test]
    fn sink_deliver_queues_and_the_ladder_resumes_done_job_at_the_idle_turn() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "e2e", 0);
        // A wide ack window (far larger than any test delay) so the message
        // only escalates once this test ages it past the window explicitly;
        // force_secs stays 0 (never kill).
        let config = Config {
            a2a_ack_secs: 300,
            ..config
        };
        let antigravity = config.antigravity_path.clone();
        write_fake_antigravity(&antigravity, &worktree);
        let state_root = config.state_root.clone();
        let sink = JobMessageSink::new(Arc::new(config));
        // Drive the ladder only through the explicit pass below: without this
        // the background watcher could resume the job on its own 1 s wall-clock
        // poll before this (possibly slow) test thread reaches the age/pass.
        sink.set_test_ladder_disabled(true);

        // Deliver: the message is queued (sender task submitted), nothing is
        // resumed yet.
        assert!(sink
            .deliver_with_meta(
                "e2e",
                "other-agent",
                "please fix the flake",
                "m1",
                DeliveryMeta::default()
            )
            .is_ok());
        assert_eq!(sink.inbox("e2e").pending().len(), 1);

        // Age past the ack window: the ladder escalates to the idle turn (the
        // job is done, so the next turn is a fresh resume) with the wake line;
        // the message waits for the hook. force_secs=0: never an interrupt.
        age_pending_message(&sink.inbox("e2e"), 301);
        let slot = JobSlot::new();
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "e2e", false),
            LadderStep::IdleTurn
        );
        assert_eq!(sink.inbox("e2e").pending().len(), 1);

        // The row moved to a new attempt with the wake line as the follow-up
        // prompt, and the conversation id is preserved (the same conversation
        // continues).
        let after = JobMetadata::load(&state_root, "e2e").unwrap();
        assert_eq!(after.retry_count, 1, "the resume must claim a new attempt");
        assert!(
            after
                .retry_prompt
                .as_deref()
                .is_some_and(|p| p.starts_with(WAKE_LINE) && !p.contains("fix the flake")),
            "the follow-up prompt is the wake line only, got: {:?}",
            after.retry_prompt
        );
        assert_eq!(
            after.conversation_id.as_deref(),
            Some(CONV),
            "the resume must continue the same conversation"
        );

        // The resumed turn actually ran: the fake antigravity received the wake line
        // as the first stdin line and its SUCCESS line lands in the log.
        let log_path = JobMetadata::log_path(&state_root, "e2e");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(20);
        loop {
            let content = framed_first_stdin_content(&worktree);
            let log = std::fs::read_to_string(&log_path).unwrap_or_default();
            if content.contains(WAKE_LINE) && log.contains("SUCCESS") {
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the resumed turn never reached antigravity / its SUCCESS line never landed"
            );
            std::thread::sleep(std::time::Duration::from_millis(100));
        }

        // The hook did not collect the message: the job is not resumed again
        // right away.
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "e2e", false),
            LadderStep::Queued
        );
        let after = JobMetadata::load(&state_root, "e2e").unwrap();
        assert_eq!(after.retry_count, 1, "no resume within the cooldown");
    }

    #[test]
    fn only_antigravity_is_woken_without_the_message() {
        let temp = TempDir::new().unwrap();
        let mut meta = create_test_job(&test_config(&temp), "woken", JobStatus::Done);
        for (engine, woken) in [
            (None, true),
            (Some("antigravity"), true),
            (Some("claude-code"), false),
            (Some("opencode"), false),
        ] {
            meta.engine = engine.map(str::to_string);
            assert_eq!(JobMessageSink::is_woken_by_hook(&meta), woken, "{engine:?}");
        }
    }

    #[test]
    fn the_ladder_resumes_a_done_claude_job_with_a_synthetic_line() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let temp = TempDir::new().unwrap();
        let (mut config, worktree) = save_resumable_done_job(&temp, "claude-e2e", 0);
        // The resume spawns the claude binary: point it at a fake.
        let claude_bin = temp.path().join("fake-claude");
        config.claude_code_path = claude_bin.clone();
        let config = Config {
            a2a_ack_secs: 300,
            ..config
        };
        write_fake_claude(&claude_bin, &worktree);
        // Mark the row as a Claude Code job so the resume renders the
        // isSynthetic line instead of the antigravity frame.
        let mut meta = JobMetadata::load(&config.state_root, "claude-e2e").unwrap();
        meta.engine = Some("claude-code".to_string());
        meta.save(&config.state_root).unwrap();
        let state_root = config.state_root.clone();
        let sink = JobMessageSink::new(Arc::new(config));
        sink.set_test_ladder_disabled(true);

        assert!(sink
            .deliver_with_meta(
                "claude-e2e",
                "other-agent",
                "please fix the flake",
                "m1",
                DeliveryMeta::default()
            )
            .is_ok());
        assert_eq!(sink.inbox("claude-e2e").pending().len(), 1);

        age_pending_message(&sink.inbox("claude-e2e"), 301);
        let slot = JobSlot::new();
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "claude-e2e", false),
            LadderStep::IdleTurn
        );
        assert!(sink.inbox("claude-e2e").pending().is_empty());

        // The resume claimed a new attempt carrying the message as the
        // follow-up prompt.
        let after = JobMetadata::load(&state_root, "claude-e2e").unwrap();
        assert_eq!(after.retry_count, 1, "the resume must claim a new attempt");
        assert!(
            after
                .retry_prompt
                .as_deref()
                .is_some_and(|p| p.contains("please fix the flake")),
            "the follow-up prompt must carry the delivered message, got: {:?}",
            after.retry_prompt
        );

        // The resumed turn ran the fake claude: the first stdin line is the
        // MARKED synthetic line (content string, isSynthetic true,
        // parent_tool_use_id null) carrying the message.
        let log_path = JobMetadata::log_path(&state_root, "claude-e2e");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(20);
        let raw = loop {
            let log = std::fs::read_to_string(&log_path).unwrap_or_default();
            let first = std::fs::read_to_string(worktree.join("stdin.txt")).unwrap_or_default();
            if log.contains("SUCCESS") && !first.trim().is_empty() {
                break first;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the resumed claude turn never reached the fake / its SUCCESS line never landed"
            );
            std::thread::sleep(std::time::Duration::from_millis(100));
        };
        let v: serde_json::Value =
            serde_json::from_str(raw.trim_end()).expect("the claude first stdin line is JSON");
        assert_eq!(v["type"], "user");
        assert!(
            v["message"]["content"]
                .as_str()
                .is_some_and(|c| c.contains("please fix the flake")),
            "the claude resume line carries the framed message as a string: {raw}"
        );
        assert_eq!(v["isSynthetic"], true);
        assert_eq!(v["parent_tool_use_id"], serde_json::Value::Null);
    }

    /// Ages every pending message past `seconds` (rewrites the stored
    /// `queued_at` in the run's shared state database).
    fn age_pending_message(inbox: &Inbox, seconds: u64) {
        let now = crate::core::a2a::inbox::now_unix();
        let (run_id,) = (inbox.run_id(),);
        let _ = inbox.with_conn(|conn| {
            conn.execute(
                "UPDATE a2a_message SET queued_at=?1 WHERE run_id=?2 AND fake=?3 AND injected_at IS NULL",
                rusqlite::params![now.saturating_sub(seconds), run_id, i64::from(inbox.fake())],
            )
            .map_err(|e| format!("failed to age the A2A messages: {e}"))?;
            Ok(())
        });
    }

    #[test]
    fn concurrent_ladder_passes_resume_exactly_once() {
        // Regression (the double-resume race): two concurrent ladder passes
        // for the SAME job and the SAME pending message must never BOTH claim
        // an attempt. The background watcher (`ensure_ladder`) and a manual
        // `ladder_pass` can both reach the idle turn; the atomic resume claim
        // (`Inbox::claim_for_resume`) plus the per-job gate must make exactly
        // one of them resume. Run it many times to shake out the ordering.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        for i in 0..20 {
            let temp = TempDir::new().unwrap();
            let job_id = format!("concur-{i}");
            let (config, worktree) = save_resumable_done_job(&temp, &job_id, 0);
            // A wide ack window (far larger than any test delay) so the message
            // only escalates once this test ages it past the window explicitly;
            // force_secs stays 0 (never kill).
            let config = Config {
                a2a_ack_secs: 300,
                ..config
            };
            write_fake_antigravity(&config.antigravity_path, &worktree);
            let state_root = config.state_root.clone();
            let sink = JobMessageSink::new(Arc::new(config));
            // Drive the ladder only through the two explicit passes below:
            // without this the background watcher could resume the job on its
            // own 1 s wall-clock poll and leave the two racing passes with
            // nothing to claim (0 pending) before they start.
            sink.set_test_ladder_disabled(true);
            let sink = Arc::new(sink);

            // Deliver the message and age it past the ack window: the idle
            // turn is the escalation that resumes the (now DONE) job.
            assert!(sink
                .deliver_with_meta(
                    &job_id,
                    "selma",
                    "please fix the concurrency flake",
                    "cm1",
                    DeliveryMeta::default(),
                )
                .is_ok());
            age_pending_message(&sink.inbox(&job_id), 301);
            assert_eq!(sink.inbox(&job_id).pending().len(), 1);

            // Two threads race the same ladder pass on the same message.
            // The slot is looked up once (as the sink does); the two races
            // share it exactly like the watcher and a manual pass in
            // production.
            let slot = sink.slot(&job_id);
            let config = Arc::clone(&sink.config);
            let config2 = Arc::clone(&sink.config);
            let j1 = job_id.clone();
            let j2 = job_id.clone();
            let s1 = Arc::clone(&slot);
            let s2 = Arc::clone(&slot);
            let t1 =
                std::thread::spawn(move || JobMessageSink::ladder_pass(&config, &s1, &j1, false));
            let t2 =
                std::thread::spawn(move || JobMessageSink::ladder_pass(&config2, &s2, &j2, false));
            let step1 = t1.join().unwrap();
            let step2 = t2.join().unwrap();
            // Exactly ONE resume must have claimed the new attempt, no matter
            // which pass won (the loser steps Injected without resuming).
            let after = JobMetadata::load(&state_root, &job_id).unwrap();
            assert_eq!(
                after.retry_count, 1,
                "iteration {i}: exactly one of the two concurrent passes must resume, got retry_count = {}, steps = {step1:?}/{step2:?}",
                after.retry_count,
            );
            assert!(
                after
                    .retry_prompt
                    .as_deref()
                    .is_some_and(|p| p.starts_with(WAKE_LINE)),
                "iteration {i}: the winner's resume carries the wake line, got: {:?}",
                after.retry_prompt
            );
            // The message stays queued and unclaimed for the hook of the woken
            // turn.
            assert_eq!(sink.inbox(&job_id).pending().len(), 1, "iteration {i}");
        }
    }

    #[test]
    fn ladder_expires_the_sender_task_after_the_ttl() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "expire", 0);
        // Wide ack window and a 1 h TTL (far larger than any test delay); the
        // test ages the message explicitly, so nothing depends on wall-clock
        // timing.
        let config = Config {
            a2a_ack_secs: 300,
            a2a_inbox_ttl_secs: 3600,
            ..config
        };
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let sink = JobMessageSink::new(Arc::new(config.clone()));
        // Drive the ladder only through the explicit passes below (no
        // background watcher racing this test thread).
        sink.set_test_ladder_disabled(true);

        // A BUSY (running) job: the idle turn is unavailable, force_secs is
        // 0 (never kill) -- queued until the TTL expires it.
        save_running_job(&config, "expire", &worktree);
        sink.deliver_with_meta(
            "expire",
            "sender",
            "busy member message",
            "m1",
            DeliveryMeta::default(),
        )
        .unwrap();
        // Inside the TTL (900 s < 3600 s): still queued.
        age_pending_message(&sink.inbox("expire"), 900);
        let slot = JobSlot::new();
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "expire", false),
            LadderStep::Queued,
            "busy run inside the ttl: queued"
        );
        // Past the TTL (3601 s >= 3600 s): the message expires.
        age_pending_message(&sink.inbox("expire"), 3601);
        assert!(matches!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "expire", false),
            LadderStep::Expired { .. }
        ));
    }

    #[test]
    fn rejected_delivery_stays_retryable_under_the_same_message_id() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "retry", 0);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let sink = JobMessageSink::new(Arc::new(config));
        let plain = DeliveryMeta::default();
        // The first attempt addresses a job that does not exist: rejected,
        // nothing stored.
        assert!(sink
            .deliver_with_meta("ghost", "sender", "hello", "m1", plain.clone())
            .is_err());
        // The rejected attempt must not be remembered as delivered, and the
        // idempotency key is scoped to the addressed job: the same message id
        // for a real job is stored, not answered as a silent no-op.
        sink.deliver_with_meta("retry", "sender", "hello", "m1", plain)
            .unwrap();
        assert_eq!(sink.inbox("retry").pending().len(), 1);
    }

    #[test]
    fn ladder_never_wakes_a_job_killed_after_the_enqueue() {
        let temp = TempDir::new().unwrap();
        // The default ack window (45 s) keeps the background watcher from
        // resuming the job before the kill below is recorded.
        let (config, worktree) = save_resumable_done_job(&temp, "latekill", 0);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let state_root = config.state_root.clone();
        let sink = JobMessageSink::new(Arc::new(config));
        sink.deliver_with_meta("latekill", "sender", "hello", "m1", DeliveryMeta::default())
            .unwrap();
        // The operator kills the job while the message is still queued.
        let mut meta = JobMetadata::load(&state_root, "latekill").unwrap();
        meta.status = Some(JobStatus::Killed);
        meta.save(&state_root).unwrap();
        age_pending_message(&sink.inbox("latekill"), 100);

        let slot = JobSlot::new();
        assert!(matches!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "latekill", false),
            LadderStep::Expired { .. }
        ));
        let after = JobMetadata::load(&state_root, "latekill").unwrap();
        assert_eq!(after.retry_count, 0, "a killed job must not be resumed");
        assert_eq!(sink.inbox("latekill").uninjected_count(), 0);
        let inbox_dir = crate::core::a2a::inbox::inbox_dir_for(&state_root, "latekill");
        assert!(crate::core::a2a::delivery::read_expiry(&inbox_dir).is_some());
    }

    #[test]
    fn an_expired_message_is_removed_and_does_not_block_the_next_one() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "unblock", 0);
        // Wide ack window and a 1 h TTL (far larger than any test delay); the
        // test ages the message explicitly, so nothing depends on wall-clock
        // timing.
        let config = Config {
            a2a_ack_secs: 300,
            a2a_inbox_ttl_secs: 3600,
            ..config
        };
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let sink = JobMessageSink::new(Arc::new(config.clone()));
        // Drive the ladder only through the explicit passes below (no
        // background watcher racing this test thread).
        sink.set_test_ladder_disabled(true);
        // A BUSY job: nothing is delivered, the message runs into the TTL.
        save_running_job(&config, "unblock", &worktree);
        let plain = DeliveryMeta::default();
        sink.deliver_with_meta("unblock", "sender", "first", "m1", plain.clone())
            .unwrap();
        // Past the TTL (3601 s >= 3600 s): the first message expires.
        age_pending_message(&sink.inbox("unblock"), 3601);
        let slot = JobSlot::new();
        assert!(matches!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "unblock", false),
            LadderStep::Expired { .. }
        ));
        // The expired row is gone: no hook / wait_message can still serve a
        // message whose sender was told it failed.
        assert_eq!(sink.inbox("unblock").uninjected_count(), 0);

        // A fresh message is handled on its own age, not expired behind m1.
        sink.deliver_with_meta("unblock", "sender", "second", "m2", plain)
            .unwrap();
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "unblock", false),
            LadderStep::Queued
        );
        assert_eq!(sink.inbox("unblock").pending().len(), 1);
    }

    #[test]
    fn recover_pending_starts_a_watcher_for_messages_queued_before_a_restart() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "recover", 0);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        save_running_job(&config, "recover", &worktree);
        // A message left in the durable inbox by the previous process.
        let dir = crate::core::a2a::inbox::inbox_dir_for(&config.state_root, "recover");
        Inbox::new(&dir)
            .enqueue(QueuedMessage {
                message_id: "m1".to_string(),
                sender: "sender".to_string(),
                hop: 0,
                context_id: None,
                task_id: None,
                framed: "left over".to_string(),
                queued_at: crate::core::a2a::inbox::now_unix(),
            })
            .unwrap();

        let sink = JobMessageSink::new(Arc::new(config));
        assert!(!sink.ladders.is_active("recover"));
        sink.recover_pending();
        assert!(
            sink.ladders.is_active("recover"),
            "a queued message must get a ladder watcher after a restart"
        );
    }

    // ---- Live stdin delivery ---------------------------------------------

    /// A fake antigravity that records its argv and reads NDJSON `user` messages from
    /// stdin, appending each delivered content line to `received.txt` (one per
    /// line), then prints a structured SUCCESS and exits. Used to verify the
    /// live fast path wrote directly into a RUNNING process.
    fn write_fake_antigravity_live(bin: &std::path::Path, worktree: &std::path::Path) {
        let script = format!(
            "#!/bin/sh\n\
             {{\n\
             \x20 printf '%s\\n' \"$@\" > {argv}\n\
             \x20 while IFS= read -r line; do\n\
             \x20\x20 printf '%s\\n' \"$line\" >> {received}\n\
             \x20 done\n\
             \x20 echo '{{\"status\":\"SUCCESS\",\"response\":\"ok\",\"conversation_id\":\"{conv}\"}}'\n\
             }}\n",
            argv = worktree.join("argv.txt").display(),
            received = worktree.join("received.txt").display(),
            conv = CONV,
        );
        crate::core::spawn::write_executable_script(bin, &script).unwrap();
    }

    /// Saves a RUNNING job row (live pid, matching start time via `this`
    /// process) whose worktree exists and whose antigravity path is already wired, so
    /// the live channel can be registered against it and `deliver` takes the
    /// fast path. The row's pid points at the CURRENT test process (alive), so
    /// `is_alive_for` and `compute_status == Running` both pass.
    fn save_running_job(config: &Config, job_id: &str, worktree: &std::path::Path) -> JobMetadata {
        let meta = JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: worktree.to_path_buf(),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: Some(CONV.to_string()),
            retry_count: 0,
            pid: Some(std::process::id()),
            // The test process's own start time, matching the channel.
            pid_start_time: crate::core::job::get_process_start_time(std::process::id()),
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            finished_at: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: Some(false),
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(&config.state_root).unwrap();
        let log_path = JobMetadata::log_path(&config.state_root, job_id);
        if let Some(parent) = log_path.parent() {
            let _ = fs::create_dir_all(parent);
        }
        let _ = fs::write(
            &log_path,
            "{\"status\":\"SUCCESS\",\"response\":\"live-ok\"}\n",
        );
        meta
    }

    /// Registers a live channel for `job_id` whose write end is fed to a
    /// `/bin/sh` reader that appends its stdin to `received.txt` in the
    /// worktree (so a delivery is observable), keyed by the SAME pid/start
    /// time the job row carries (the current test process, which is alive).
    /// Returns the reader child for cleanup.
    fn register_live_channel_for_test(
        config: &Config,
        job_id: &str,
        meta: &JobMetadata,
        worktree: &std::path::Path,
        frame: crate::core::a2a_live::LiveFrame,
    ) -> std::process::Child {
        let received = worktree.join("received.txt");
        let received_s = received.to_string_lossy().into_owned();
        let mut child = std::process::Command::new("/bin/sh")
            .arg("-c")
            .arg(format!("cat >> {received_s}"))
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null())
            .spawn()
            .expect("spawn reader");
        let stdin = child.stdin.take().expect("piped stdin");
        crate::core::a2a_live::register(
            job_id,
            std::process::id(),
            meta.pid_start_time,
            stdin,
            JobMetadata::log_path(&config.state_root, job_id),
            frame,
        );
        child
    }

    #[test]
    fn sink_live_delivery_writes_to_running_stdin() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        crate::core::a2a_live::with_isolated_live(|| {
            let temp = TempDir::new().unwrap();
            let state_root = temp.path().join("state");
            let worktree = temp.path().join("wt");
            std::fs::create_dir_all(&worktree).unwrap();
            crate::core::job::ensure_state_store(&state_root).unwrap();
            let config = Config {
                state_root: state_root.clone(),
                workspace_root: temp.path().join("ws"),
                repos_root: temp.path().join("ws").join(".agent-repos"),
                antigravity_path: temp.path().join("fake-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                a2a_interrupt_min_secs: 0,
                a2a_live_stdin: true,
                // A wide ack window (far larger than any test delay) so the
                // message only escalates once this test ages it explicitly.
                a2a_ack_secs: 300,
                ..Default::default()
            };
            let meta = save_running_job(&config, "livedel", &worktree);
            write_fake_antigravity_live(&config.antigravity_path, &worktree);
            let mut reader = register_live_channel_for_test(
                &config,
                "livedel",
                &meta,
                &worktree,
                crate::core::a2a_live::LiveFrame::Antigravity,
            );

            let sink = JobMessageSink::new(Arc::new(config));
            // Drive the ladder only through the explicit pass below: without
            // this the background watcher could write the stdin line on its
            // own 1 s wall-clock poll and leave the manual pass with
            // `Injected` instead of `IdleTurn`.
            sink.set_test_ladder_disabled(true);
            assert!(sink
                .deliver_with_meta(
                    "livedel",
                    "peer",
                    "please live-deliver",
                    "m1",
                    DeliveryMeta::default()
                )
                .is_ok());
            // Age past the ack window: the idle_turn step writes the stdin
            // line into the RUNNING process.
            age_pending_message(&sink.inbox("livedel"), 301);
            let slot = JobSlot::new();
            assert_eq!(
                JobMessageSink::ladder_pass(&sink.config, &slot, "livedel", false),
                LadderStep::IdleTurn
            );
            assert_eq!(sink.inbox("livedel").pending().len(), 1);
            // The running process received the wake line, not the message.
            let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
            loop {
                let content =
                    std::fs::read_to_string(worktree.join("received.txt")).unwrap_or_default();
                if content.contains(WAKE_LINE) {
                    break;
                }
                assert!(
                    std::time::Instant::now() < deadline,
                    "the live process never received the wake line; got: {content:?}"
                );
                std::thread::sleep(std::time::Duration::from_millis(50));
            }
            let content = std::fs::read_to_string(worktree.join("received.txt")).unwrap();
            for line in content.lines() {
                let v: serde_json::Value = serde_json::from_str(line).unwrap();
                assert_eq!(v["event"], "user");
            }
            assert!(!content.contains("please live-deliver"));
            // No resume was triggered: retry_count is unchanged.
            let after = JobMetadata::load(&state_root, "livedel").unwrap();
            assert_eq!(
                after.retry_count, 0,
                "the live stdin delivery must not claim a resume attempt"
            );
            // Idempotency still applies to a repeated message id.
            assert!(sink
                .deliver_with_meta("livedel", "peer", "dup", "m1", DeliveryMeta::default())
                .is_ok());
            let _ = reader.kill();
            let _ = reader.wait();
            crate::core::a2a_live::close_for("livedel");
        });
    }

    #[test]
    fn sink_idle_turn_is_serve_backed_for_a_running_opencode_job() {
        let temp = TempDir::new().unwrap();
        let state_root = temp.path().join("state");
        let worktree = temp.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        crate::core::job::ensure_state_store(&state_root).unwrap();
        let config = Config {
            state_root: state_root.clone(),
            workspace_root: temp.path().join("ws"),
            a2a_ack_secs: 300,
            ..Default::default()
        };
        // A job that computes as Running (pid = the test process) whose engine
        // is opencode: the idle turn is available through the job's private
        // `opencode serve` child, even without a live stdin channel.
        let mut meta = save_running_job(&config, "openc", &worktree);
        meta.engine = Some("opencode".to_string());
        meta.save(&state_root).unwrap();
        assert!(
            JobMessageSink::idle_turn_available(&config, "openc"),
            "a running opencode job is idle-eligible via its private serve"
        );

        let sink = JobMessageSink::new(Arc::new(config.clone()));
        sink.set_test_ladder_disabled(true);
        assert!(sink
            .deliver_with_meta("openc", "peer", "store me", "m1", DeliveryMeta::default())
            .is_ok());
        let claimed = sink.inbox("openc").pending();
        assert_eq!(claimed.len(), 1);
        // No live `opencode serve` child exists for the test process, so the
        // serve store is not reachable: the step is Held (the claim stays
        // queued and the next pass retries).
        assert_eq!(
            JobMessageSink::apply_idle_turn(&config, "openc", &claimed),
            ApplyOutcome::Held
        );
        assert_eq!(
            sink.inbox("openc").pending().len(),
            1,
            "Held keeps the claim queued"
        );
    }

    #[test]
    fn sink_live_delivery_writes_a_synthetic_line_for_a_claude_job() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        crate::core::a2a_live::with_isolated_live(|| {
            let temp = TempDir::new().unwrap();
            let state_root = temp.path().join("state");
            let worktree = temp.path().join("wt");
            std::fs::create_dir_all(&worktree).unwrap();
            crate::core::job::ensure_state_store(&state_root).unwrap();
            let config = Config {
                state_root: state_root.clone(),
                workspace_root: temp.path().join("ws"),
                repos_root: temp.path().join("ws").join(".agent-repos"),
                antigravity_path: temp.path().join("fake-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                a2a_interrupt_min_secs: 0,
                a2a_live_stdin: true,
                a2a_ack_secs: 300,
                ..Default::default()
            };
            let mut meta = save_running_job(&config, "livedel-claude", &worktree);
            // A Claude Code job: the live line is the isSynthetic user line, not
            // the antigravity event envelope.
            meta.engine = Some("claude-code".to_string());
            meta.save(&state_root).unwrap();
            let mut reader = register_live_channel_for_test(
                &config,
                "livedel-claude",
                &meta,
                &worktree,
                crate::core::a2a_live::LiveFrame::Claude,
            );

            let sink = JobMessageSink::new(Arc::new(config));
            sink.set_test_ladder_disabled(true);
            assert!(sink
                .deliver_with_meta(
                    "livedel-claude",
                    "peer",
                    "please live-deliver",
                    "m1",
                    DeliveryMeta::default()
                )
                .is_ok());
            age_pending_message(&sink.inbox("livedel-claude"), 301);
            let slot = JobSlot::new();
            assert_eq!(
                JobMessageSink::ladder_pass(&sink.config, &slot, "livedel-claude", false),
                LadderStep::IdleTurn
            );
            assert!(sink.inbox("livedel-claude").pending().is_empty());
            let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
            let content = loop {
                let c = std::fs::read_to_string(worktree.join("received.txt")).unwrap_or_default();
                if c.contains("please live-deliver") {
                    break c;
                }
                assert!(
                    std::time::Instant::now() < deadline,
                    "the live claude process never received the message; got: {c:?}"
                );
                std::thread::sleep(std::time::Duration::from_millis(50));
            };
            // The running claude process received the MARKED synthetic line:
            // content is a STRING (not the antigravity array), isSynthetic is
            // true, parent_tool_use_id is null.
            let line = content
                .lines()
                .find(|l| l.contains("please live-deliver"))
                .unwrap();
            let v: serde_json::Value = serde_json::from_str(line).unwrap();
            assert_eq!(v["type"], "user");
            assert_eq!(
                v["message"]["content"].as_str(),
                Some("please live-deliver"),
                "the claude live line carries the text as a plain string: {line}"
            );
            assert_eq!(v["isSynthetic"], true);
            assert_eq!(v["parent_tool_use_id"], serde_json::Value::Null);
            // No resume was triggered: the line went straight into the live
            // process.
            let after = JobMetadata::load(&state_root, "livedel-claude").unwrap();
            assert_eq!(after.retry_count, 0);
            let _ = reader.kill();
            let _ = reader.wait();
            crate::core::a2a_live::close_for("livedel-claude");
        });
    }

    #[test]
    fn sink_live_delivery_writes_a_wake_line_for_an_antigravity_job() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        crate::core::a2a_live::with_isolated_live(|| {
            let temp = TempDir::new().unwrap();
            let state_root = temp.path().join("state");
            let worktree = temp.path().join("wt");
            std::fs::create_dir_all(&worktree).unwrap();
            crate::core::job::ensure_state_store(&state_root).unwrap();
            let config = Config {
                state_root: state_root.clone(),
                workspace_root: temp.path().join("ws"),
                repos_root: temp.path().join("ws").join(".agent-repos"),
                antigravity_path: temp.path().join("fake-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                a2a_interrupt_min_secs: 0,
                a2a_live_stdin: true,
                a2a_ack_secs: 300,
                ..Default::default()
            };
            // engine None = antigravity.
            let meta = save_running_job(&config, "livedel-antigravity", &worktree);
            let mut reader = register_live_channel_for_test(
                &config,
                "livedel-antigravity",
                &meta,
                &worktree,
                crate::core::a2a_live::LiveFrame::Antigravity,
            );

            let sink = JobMessageSink::new(Arc::new(config));
            sink.set_test_ladder_disabled(true);
            assert!(sink
                .deliver_with_meta(
                    "livedel-antigravity",
                    "peer",
                    "please live-deliver",
                    "m1",
                    DeliveryMeta::default()
                )
                .is_ok());
            age_pending_message(&sink.inbox("livedel-antigravity"), 301);
            let slot = JobSlot::new();
            assert_eq!(
                JobMessageSink::ladder_pass(&sink.config, &slot, "livedel-antigravity", false),
                LadderStep::IdleTurn
            );
            // The running antigravity process receives the FIXED content-free
            // wake line (a plain user event), NOT the framed message: the
            // message itself is claimed and acknowledged by the PreInvocation
            // hook of the woken turn.
            let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
            let content = loop {
                let c = std::fs::read_to_string(worktree.join("received.txt")).unwrap_or_default();
                if c.contains("New agent messages are waiting") {
                    break c;
                }
                assert!(
                    std::time::Instant::now() < deadline,
                    "the live antigravity process never received the wake line; got: {c:?}"
                );
                std::thread::sleep(std::time::Duration::from_millis(50));
            };
            let line = content
                .lines()
                .find(|l| l.contains("New agent messages are waiting"))
                .unwrap();
            let v: serde_json::Value = serde_json::from_str(line).unwrap();
            assert_eq!(v["event"], "user");
            assert_eq!(
                v["message"]["content"].as_str(),
                Some(crate::core::a2a::delivery::WAKE_LINE),
                "the antigravity live line is the fixed wake line: {line}"
            );
            assert!(
                !content.contains("please live-deliver"),
                "the wake line carries NOTHING from the message: {content}"
            );
            // The framed message was NOT injected: it stays queued (the claim
            // was released for the PreInvocation hook of the woken turn).
            assert_eq!(
                sink.inbox("livedel-antigravity").uninjected_count(),
                1,
                "the message stays pending for the pre-invocation hook"
            );
            // No resume was triggered.
            let after = JobMetadata::load(&state_root, "livedel-antigravity").unwrap();
            assert_eq!(after.retry_count, 0);
            let _ = reader.kill();
            let _ = reader.wait();
            crate::core::a2a_live::close_for("livedel-antigravity");
        });
    }

    #[test]
    fn the_ladder_resumes_a_done_antigravity_job_with_a_wake_line() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "antigravity-e2e", 0);
        let config = Config {
            a2a_ack_secs: 300,
            ..config
        };
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let state_root = config.state_root.clone();
        let sink = JobMessageSink::new(Arc::new(config));
        sink.set_test_ladder_disabled(true);

        assert!(sink
            .deliver_with_meta(
                "antigravity-e2e",
                "other-agent",
                "please fix the flake",
                "m1",
                DeliveryMeta::default()
            )
            .is_ok());
        assert_eq!(sink.inbox("antigravity-e2e").pending().len(), 1);

        age_pending_message(&sink.inbox("antigravity-e2e"), 301);
        let slot = JobSlot::new();
        assert_eq!(
            JobMessageSink::ladder_pass(&sink.config, &slot, "antigravity-e2e", false),
            LadderStep::IdleTurn
        );

        // The resume claimed a new attempt, but its follow-up prompt is the
        // FIXED content-free wake line -- NOT the framed message. (The prompt
        // may carry a per-turn reference line, so match on the wake line's
        // presence and the framed message's absence, like the antigravity
        // resume test above.)
        let after = JobMetadata::load(&state_root, "antigravity-e2e").unwrap();
        assert_eq!(after.retry_count, 1, "the resume must claim a new attempt");
        assert!(
            after.retry_prompt.as_deref().is_some_and(|p| {
                p.contains(crate::core::a2a::delivery::WAKE_LINE)
                    && !p.contains("please fix the flake")
            }),
            "the follow-up prompt is the wake line, not the framed message: {:?}",
            after.retry_prompt
        );
        // The framed message was NOT injected: it stays queued for the
        // PreInvocation hook of the woken turn (the HookAck releases the
        // claim without marking injected).
        assert_eq!(
            sink.inbox("antigravity-e2e").uninjected_count(),
            1,
            "the message stays pending for the pre-invocation hook"
        );

        // The resumed turn ran the fake antigravity: its first stdin line is
        // the wake line (a plain antigravity user event).
        let log_path = JobMetadata::log_path(&state_root, "antigravity-e2e");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(20);
        let raw = loop {
            let log = std::fs::read_to_string(&log_path).unwrap_or_default();
            let first = std::fs::read_to_string(worktree.join("stdin.txt")).unwrap_or_default();
            if log.contains("SUCCESS") && !first.trim().is_empty() {
                break first;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the resumed antigravity turn never ran / its SUCCESS line never landed"
            );
            std::thread::sleep(std::time::Duration::from_millis(100));
        };
        let v: serde_json::Value =
            serde_json::from_str(raw.trim_end()).expect("the first stdin line is JSON");
        assert_eq!(v["event"], "user");
        let content = v["message"]["content"].as_str().unwrap();
        assert!(
            content.starts_with(WAKE_LINE) && !content.contains("fix the flake"),
            "the resume's first stdin line is the wake line: {raw}"
        );
    }

    #[test]
    fn slot_map_is_bounded_and_evicts_oldest_first() {
        let temp = TempDir::new().unwrap();
        let (config, worktree) = save_resumable_done_job(&temp, "slotbound", 0);
        write_fake_antigravity(&config.antigravity_path, &worktree);
        let sink = JobMessageSink::new(Arc::new(config));

        // Create slots for MAX_SLOTS + margin distinct jobs. `slot` is a
        // private helper; drive it through `deliver_with_meta` (it calls
        // `slot` at least for the `interrupt` and normal paths) -- but that
        // also enqueues durable messages. To keep it cheap, exercise the
        // sink's internal map directly through the recorded slot entries.
        for i in 0..(MAX_SLOTS + 50) {
            let job = format!("j{i}");
            sink.slot(&job);
        }

        let map = sink.slots.lock().unwrap();
        assert!(
            map.len() <= MAX_SLOTS,
            "slot map grew beyond the bound: {} > {}",
            map.len(),
            MAX_SLOTS
        );
        assert!(!map.contains_key("j0"), "oldest slot must be evicted first");
        assert!(
            map.contains_key(&format!("j{}", MAX_SLOTS + 49)),
            "the most recent slot must be retained"
        );
        // Re-creating an evicted job's slot works (gate recreated on demand).
        drop(map);
        let recreated = sink.slot("j0");
        assert!(recreated.gate.try_lock().is_ok());
    }

    #[test]
    fn test_enqueue_preserves_context_and_task_ids() {
        let dir = TempDir::new().unwrap();
        let config = test_config(&dir);
        let sink = JobMessageSink::new(Arc::new(config));
        let meta = DeliveryMeta {
            hop: 1,
            interrupt: false,
            context_id: Some("ctx-42".to_string()),
            task_id: Some("task-99".to_string()),
        };
        sink.enqueue("job1", "peer-a", "hello", "m-ctx", meta)
            .unwrap();
        let pending = sink.inbox("job1").pending();
        assert_eq!(pending.len(), 1);
        assert_eq!(pending[0].context_id.as_deref(), Some("ctx-42"));
        assert_eq!(pending[0].task_id.as_deref(), Some("task-99"));
    }

    #[test]
    fn test_slot_map_does_not_evict_held_slot() {
        let dir = TempDir::new().unwrap();
        let config = test_config(&dir);
        let sink = JobMessageSink::new(Arc::new(config));

        let held = sink.slot("held-job");
        for i in 0..(MAX_SLOTS + 10) {
            sink.slot(&format!("other-{i}"));
        }
        let same = sink.slot("held-job");
        assert!(
            Arc::ptr_eq(&held, &same),
            "a held slot must not be evicted while referenced"
        );
    }
}
