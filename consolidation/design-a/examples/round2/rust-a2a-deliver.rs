//! Design A Round 2 — Unified A2A Backend, Sink & Delivery Router (`run::a2a`).
//!
//! Replaces BOTH:
//!   - `src/kubeadp-agent/src/worker/a2a.rs`      (1,109 prod lines)
//!   - `src/kubeadp-agent/src/orchestrate/a2a.rs` (  857 prod lines)
//!   Total replaced: 1,966 prod lines (incl. the `AgentRuns` glue layer that
//!   only existed because jobs and sessions were separate structs).
//!
//! Every public type, function, error mapping, race guard, security check, and
//! engine-specific branch from both old files is preserved below. Helper stubs
//! appear only for symbols owned by other modules that stay (`core::a2a::*`,
//! `core::commands::*`, `core::git::*`, `orchestrate::sessions_api::*`).

use std::collections::{HashMap, HashSet, VecDeque};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use a2a::{A2AError as SdkA2AError, Artifact, Part, TaskState};
use axum::extract::State;
use axum::response::{IntoResponse, Response};
use axum::{Json, Router};

use crate::core::a2a::deliver_message::DeliverMessage;
use crate::core::a2a::delivery::{
    clear_expiry, consult_wake_gate, read_expiry, record_wake,
    sender_task_state as map_sender_task_state, ApplyOutcome, LadderConfig, LadderStep,
    LadderWatchers, SenderTaskState, WakeDecision, WAKE_LINE,
};
use crate::core::a2a::inbox::{inbox_dir_for, now_unix, runs_with_uninjected, sweep_retention, Inbox, QueuedMessage};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::sink::{ladder_pass as shared_ladder_pass, AgentSink};
use crate::core::a2a::{
    a2a_rate_limited, advertised_url, map_job_status, pod_name, role_description, role_skills,
    A2AError, A2aModel, A2aTask, DeliveryMeta, MessageSink, TaskBackend, ROLE_ORCHESTRATOR,
    ROLE_WORKER,
};
use crate::core::commands;
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobMetadata, JobStatus};
use crate::daemon::Hosts;
use crate::engine::capability::InjectChannel;
use crate::engine::EngineRegistry;
use crate::orchestrate::session_control::{set_paused, SessionControlRegistry};
use crate::orchestrate::sessions_api::{self, DeliverOutcome, SessionsApiState};
use crate::orchestrate::state::{SessionState, SessionStatus, SupervisorState};

const SEEN_CACHE_CAP: usize = 4096;
const MAX_SLOTS: usize = 16384;
const DIFF_CACHE_TTL: Duration = Duration::from_secs(30);

/// Distinguishes the two outer views of ONE RUN.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RunKind {
    /// One prompt and an end (`Job` CR).
    OneShot,
    /// Terminal and no end (`AgentSession` CR).
    Interactive,
}

impl RunKind {
    fn from_wire(kind: &str) -> Option<Self> {
        match kind {
            "job" => Some(Self::OneShot),
            "session" => Some(Self::Interactive),
            _ => None,
        }
    }

    fn allowed(self, hosts: Hosts) -> bool {
        match self {
            Self::OneShot => hosts.jobs,
            Self::Interactive => hosts.sessions,
        }
    }
}

/// Optional session supervisor state attached when `hosts.sessions` is true.
pub struct SessionHost {
    pub supervisor_state: Arc<Mutex<SupervisorState>>,
    pub controls: SessionControlRegistry,
    pub api_state: Arc<SessionsApiState>,
}

/// Shared runtime handle for ONE RUN A2A task/message operations.
pub struct RunA2A {
    pub config: Arc<Config>,
    pub hosts: Hosts,
    pub inbox_root: PathBuf,
    pub ladder: LadderConfig,
    pub sessions: Option<SessionHost>,
    diff_cache: Mutex<HashMap<String, (Instant, String)>>,
    slots: Mutex<HashMap<String, Arc<RunSlot>>>,
    slot_order: Mutex<VecDeque<String>>,
    seen: Mutex<VecDeque<String>>,
    interrupt_pending: Mutex<HashSet<String>>,
    ladders: LadderWatchers,
    test_ladder_disabled: AtomicBool,
}

/// Per-run escalation serialization gate + interrupt storm timestamp.
struct RunSlot {
    gate: Arc<Mutex<()>>,
    last_interrupt: Mutex<Option<Instant>>,
}

impl RunSlot {
    fn new() -> Self {
        Self { gate: Arc::new(Mutex::new(())), last_interrupt: Mutex::new(None) }
    }
}

/// Maps session status + paused flag to A2A `TaskState` (public contract).
pub fn map_session_status(status: SessionStatus, paused: bool) -> TaskState {
    match status {
        SessionStatus::Starting | SessionStatus::Running | SessionStatus::Backoff => TaskState::Working,
        SessionStatus::Stopped if paused => TaskState::Canceled,
        SessionStatus::Stopped => TaskState::Completed,
        SessionStatus::Failed | SessionStatus::StartBlocked => TaskState::Failed,
    }
}

/// Builds the stable opencode synthetic message id (`msg_` + sanitized id).
fn sanitize_synthetic_id(message_id: &str) -> String {
    let cleaned: String = message_id
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || *c == '_' || *c == '-')
        .collect();
    if cleaned.is_empty() { "a2a".to_string() } else { cleaned }
}

impl RunA2A {
    pub fn new(config: Arc<Config>, hosts: Hosts, inbox_root: PathBuf, ladder: LadderConfig, sessions: Option<SessionHost>) -> Self {
        Self {
            config, hosts, inbox_root, ladder, sessions,
            diff_cache: Mutex::new(HashMap::new()),
            slots: Mutex::new(HashMap::new()),
            slot_order: Mutex::new(VecDeque::new()),
            seen: Mutex::new(VecDeque::new()),
            interrupt_pending: Mutex::new(HashSet::new()),
            ladders: LadderWatchers::new(),
            test_ladder_disabled: AtomicBool::new(false),
        }
    }

    /// Builds the agent card for whichever role(s) this pod hosts.
    pub fn card_model(&self, listen: &str) -> A2aModel {
        let role = if self.hosts.sessions { ROLE_ORCHESTRATOR } else { ROLE_WORKER };
        let mut skills = role_skills(role);
        if self.hosts.sessions && self.hosts.jobs {
            skills.extend(role_skills(ROLE_WORKER));
        }
        A2aModel {
            name: pod_name(role),
            description: role_description(role).to_string(),
            version: crate::build_version().to_string(),
            skills,
            url: advertised_url(&format!("http://{listen}")),
        }
    }

    #[cfg(test)]
    pub(crate) fn set_test_ladder_disabled(&self, disabled: bool) {
        self.test_ladder_disabled.store(disabled, Ordering::Relaxed);
    }

    /// Restart recovery: prune retention and restart ladder watchers for every
    /// run belonging to this host that still holds an uninjected message.
    pub fn recover_pending(self: &Arc<Self>) {
        sweep_retention(&self.inbox_root);
        for run in runs_with_uninjected(&self.inbox_root) {
            if self.run_kind(&run).is_some_and(|k| k.allowed(self.hosts)) {
                self.ensure_ladder(&run);
            }
        }
    }

    fn is_session(&self, name: &str) -> bool {
        let Some(sh) = &self.sessions else { return false; };
        sh.api_state.controls.contains_key(name)
            || sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner()).sessions.contains_key(name)
    }

    fn run_kind(&self, id: &str) -> Option<RunKind> {
        if self.hosts.sessions && self.is_session(id) {
            Some(RunKind::Interactive)
        } else if self.hosts.jobs {
            Some(RunKind::OneShot)
        } else {
            None
        }
    }

    fn inbox_dir(&self, run_id: &str) -> PathBuf {
        inbox_dir_for(&self.inbox_root, run_id)
    }

    fn inbox(&self, run_id: &str) -> Inbox {
        Inbox::with_ttl(self.inbox_dir(run_id), self.ladder.ttl_secs)
    }

    /// Shared inbox + expiry overlay onto any run's base `TaskState`.
    fn apply_inbox_state(&self, run_id: &str, base: TaskState, base_err: Option<String>) -> (TaskState, Option<String>) {
        let dir = self.inbox_dir(run_id);
        let inbox = Inbox::new(&dir);
        let expiry = read_expiry(&dir);
        match map_sender_task_state(inbox.pending_count(), expiry.as_ref()) {
            SenderTaskState::Submitted => (TaskState::Submitted, base_err),
            SenderTaskState::Failed { reason } => (TaskState::Failed, Some(reason)),
            SenderTaskState::Working => (base, base_err),
        }
    }

    /// Bounded FIFO slot map; never evicts a slot whose `Arc` is held elsewhere.
    fn slot(&self, run_id: &str) -> Arc<RunSlot> {
        let mut order = self.slot_order.lock().expect("slot_order lock poisoned");
        let mut map = self.slots.lock().expect("slots lock poisoned");
        if !map.contains_key(run_id) {
            let mut skipped = 0;
            while map.len() >= MAX_SLOTS && skipped < order.len() {
                let Some(oldest) = order.pop_front() else { break };
                if map.get(&oldest).is_some_and(|s| Arc::strong_count(s) > 1) {
                    order.push_back(oldest);
                    skipped += 1;
                } else {
                    map.remove(&oldest);
                }
            }
            order.push_back(run_id.to_string());
        }
        map.entry(run_id.to_string()).or_insert_with(|| Arc::new(RunSlot::new())).clone()
    }

    fn seen_key(run_id: &str, msg_id: &str) -> String { format!("{run_id}\u{0}{msg_id}") }
    fn is_seen(&self, run_id: &str, msg_id: &str) -> bool {
        let k = Self::seen_key(run_id, msg_id);
        self.seen.lock().expect("seen lock poisoned").iter().any(|s| *s == k)
    }
    fn mark_seen(&self, run_id: &str, msg_id: &str) {
        let k = Self::seen_key(run_id, msg_id);
        let mut seen = self.seen.lock().expect("seen lock poisoned");
        if seen.iter().any(|s| *s == k) { return; }
        seen.push_back(k);
        while seen.len() > SEEN_CACHE_CAP { seen.pop_front(); }
    }

    /// Cached git diff for one-shot runs with worktree `.git` pointer check.
    fn cached_job_diff(&self, meta: &JobMetadata, may_recompute: bool) -> Option<String> {
        let now = Instant::now();
        {
            let mut cache = self.diff_cache.lock().unwrap();
            cache.retain(|_, (at, _)| now.duration_since(*at) < DIFF_CACHE_TTL);
            if let Some((_, text)) = cache.get(&meta.job_id) { return Some(text.clone()); }
        }
        if !may_recompute { return None; }
        let pointer_ok = meta.external_worktree
            || crate::core::git::worktree_gitdir_in_expected_roots(
                &meta.worktree_path,
                &crate::core::git::expected_worktree_roots(&self.config, &meta.project),
            ).is_ok();
        if !meta.worktree_path.exists() || !pointer_ok { return None; }
        let text = commands::diff::job_diff_text(meta, &self.config.state_root).map(|(t, _)| t).unwrap_or_default();
        self.diff_cache.lock().unwrap().insert(meta.job_id.clone(), (now, text.clone()));
        Some(text)
    }

    fn job_to_task(&self, meta: &JobMetadata, requested: bool) -> A2aTask {
        let status = compute_status(meta, &self.config.state_root);
        let (state, mut error) = self.apply_inbox_state(&meta.job_id, map_job_status(status), None);
        let mut status_message = None;
        let mut artifacts = Vec::new();
        if let Ok(bytes) = fs::read(JobMetadata::log_path(&self.config.state_root, &meta.job_id)) {
            let log = String::from_utf8_lossy(&bytes);
            if let Some(resp) = EngineRegistry::job_response(&self.config, meta, &log).filter(|r| !r.is_empty()) {
                status_message = Some(resp.clone());
                artifacts.push(Artifact {
                    artifact_id: format!("{}-result", meta.job_id),
                    name: Some("result.txt".into()),
                    description: Some("Job result text".into()),
                    parts: vec![Part::text(resp)],
                    metadata: None, extensions: None,
                });
            }
        }
        if matches!(status, JobStatus::Failed | JobStatus::Incomplete | JobStatus::QuotaExhausted) && error.is_none() {
            error = Some(format!("Job ended with status: {status}"));
        }
        if let Some(diff) = self.cached_job_diff(meta, status == JobStatus::Running || requested).filter(|d| !d.is_empty()) {
            artifacts.push(Artifact {
                artifact_id: format!("{}-diff", meta.job_id),
                name: Some("changes.diff".into()),
                description: Some("Worktree git diff".into()),
                parts: vec![Part::text(diff)],
                metadata: None, extensions: None,
            });
        }
        A2aTask {
            id: meta.job_id.clone(),
            context_id: Some(meta.job_id.clone()),
            state, status_message, error,
            artifacts: if artifacts.is_empty() { None } else { Some(artifacts) },
        }
    }

    fn session_to_task(&self, sess: &SessionState) -> A2aTask {
        let paused = self.sessions.as_ref()
            .and_then(|sh| sh.controls.get(&sess.name))
            .is_some_and(|c| c.paused.load(Ordering::SeqCst));
        let base_err = (sess.status == SessionStatus::Failed).then(|| sess.last_exit_reason.clone()).flatten();
        let (state, error) = self.apply_inbox_state(&sess.name, map_session_status(sess.status, paused), base_err);
        A2aTask {
            id: sess.name.clone(),
            context_id: Some(sess.name.clone()),
            state,
            status_message: sess.last_health_result.clone().or_else(|| sess.last_exit_reason.clone()),
            error, artifacts: None,
        }
    }

    fn enqueue(&self, run_id: &str, sender: &str, text: &str, message_id: &str, meta: DeliveryMeta) -> Result<(), SdkA2AError> {
        let inbox = self.inbox(run_id);
        clear_expiry(inbox.dir());
        inbox.enqueue(QueuedMessage {
            message_id: message_id.to_string(),
            sender: sender.to_string(),
            hop: meta.hop,
            context_id: meta.context_id,
            task_id: meta.task_id,
            framed: text.to_string(),
            queued_at: now_unix(),
        }).map(|_| ()).map_err(|e| SdkA2AError::internal(format!("failed to enqueue the A2A message into the run inbox: {e}")))
    }

    fn check_interrupt_rate_limit(&self, slot: &RunSlot) -> Result<(), SdkA2AError> {
        let min_secs = self.config.a2a_interrupt_min_secs;
        if min_secs > 0 {
            if let Some(last) = *slot.last_interrupt.lock().expect("last_interrupt lock poisoned") {
                let since = last.elapsed().as_secs();
                if since < min_secs {
                    let retry_after = min_secs.saturating_sub(since).max(1);
                    return Err(a2a_rate_limited(format!("interrupt rate limit: this job was interrupted {since}s ago; retry in {retry_after}s")));
                }
            }
        }
        Ok(())
    }

    fn is_claude(meta: &JobMetadata) -> bool { meta.engine.as_deref() == Some("claude-code") }
    fn is_woken_by_hook(meta: &JobMetadata) -> bool { !matches!(meta.engine.as_deref(), Some("claude-code" | "opencode")) }

    fn resume_job_with(&self, meta: &JobMetadata, prompt: &str, synthetic: bool) -> Result<(), SdkA2AError> {
        use crate::core::args::RetryArgs;
        use crate::core::commands::retry;
        use std::io::Write;
        let is_running = compute_status(meta, &self.config.state_root) == JobStatus::Running;
        if let (true, Some(pid)) = (is_running, meta.pid) {
            commands::kill::terminate_process_to(
                &self.config, &meta.job_id, pid, meta.pid_start_time, Some(meta.retry_count),
                &mut |_stderr, line| {
                    let log_path = JobMetadata::log_path(&self.config.state_root, &meta.job_id);
                    if let Ok(mut f) = fs::OpenOptions::new().create(true).append(true).open(&log_path) {
                        let _ = f.write_all(format!("[a2a interrupt] {line}\n").as_bytes());
                    }
                },
            ).map_err(|e| SdkA2AError::internal(format!("failed to stop the running attempt before resuming job '{}': {e}", meta.job_id)))?;
        }
        if synthetic {
            crate::core::a2a_live::mark_synthetic_resume(&meta.job_id, meta.retry_count + 1);
        }
        if crate::core::run_creds::has_job_creds_expected(&self.config.state_root, &meta.job_id)
            && !crate::core::run_creds::has_job_creds(&meta.job_id)
        {
            return Err(SdkA2AError::internal("this job uses per-run credentials; retry the Job in kubeadp instead of sending an A2A follow-up"));
        }
        let args = RetryArgs { job_id: meta.job_id.clone(), prompt: Some(prompt.to_string()), ..Default::default() };
        retry::run(&self.config, &args).map_err(|e| SdkA2AError::invalid_params(format!("failed to resume job '{}': {e}", meta.job_id)))?;
        Ok(())
    }

    fn resume_job_for(&self, meta: &JobMetadata, claimed: &[QueuedMessage]) -> ApplyOutcome {
        if !Self::is_woken_by_hook(meta) {
            return match self.resume_job_with(meta, &join_framed(claimed), Self::is_claude(meta)) {
                Ok(()) => ApplyOutcome::Applied, Err(_) => ApplyOutcome::Held,
            };
        }
        let batch: Vec<String> = claimed.iter().map(|m| m.message_id.clone()).collect();
        let now = now_unix();
        if consult_wake_gate(&meta.job_id, &batch, now) == WakeDecision::Hold { return ApplyOutcome::Held; }
        record_wake(&meta.job_id, &batch, now);
        match self.resume_job_with(meta, WAKE_LINE, false) {
            Ok(()) => ApplyOutcome::HookAck, Err(_) => ApplyOutcome::Held,
        }
    }

    fn apply_job_idle_turn(&self, job_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let Ok(meta) = JobMetadata::resolve(&self.config.state_root, job_id) else { return ApplyOutcome::Held; };
        if compute_status(&meta, &self.config.state_root) != JobStatus::Running {
            return self.resume_job_for(&meta, claimed);
        }
        if !self.config.a2a_live_stdin { return ApplyOutcome::Held; }
        if let Some(ch) = crate::core::a2a_live::lookup(job_id) {
            if ch.is_alive_for(meta.pid, meta.pid_start_time) {
                if Self::is_claude(&meta) {
                    if ch.deliver_line(&join_framed(claimed), true).is_ok() { ch.touch(); return ApplyOutcome::Applied; }
                } else {
                    let batch: Vec<String> = claimed.iter().map(|m| m.message_id.clone()).collect();
                    let now = now_unix();
                    if consult_wake_gate(job_id, &batch, now) != WakeDecision::Wake { return ApplyOutcome::Held; }
                    if ch.deliver_line(WAKE_LINE, false).is_ok() { ch.touch(); record_wake(job_id, &batch, now); return ApplyOutcome::HookAck; }
                }
                crate::core::a2a_live::close_for(job_id);
            }
        }
        ApplyOutcome::Held
    }

    fn apply_session_idle_turn(&self, session: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let Some(sh) = &self.sessions else { return ApplyOutcome::Held; };
        let engine = sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner())
            .sessions.get(session).and_then(|s| s.engine.clone());
        match engine.as_deref() {
            Some("opencode") => {
                let all_ok = claimed.iter().all(|m| {
                    let id = format!("msg_{}", sanitize_synthetic_id(&m.message_id));
                    let desc = format!("A2A from {} (hop {})", m.sender, m.hop);
                    let md = serde_json::json!({"source": "a2a", "sender": m.sender, "message_id": m.message_id, "hop": m.hop});
                    matches!(sessions_api::deliver_synthetic_message(&sh.api_state, session, &m.sender, &id, &m.framed, &desc, &md, false), DeliverOutcome::Accepted { .. })
                });
                if all_ok { ApplyOutcome::Applied } else { ApplyOutcome::Held }
            }
            Some("claude-code") => ApplyOutcome::Held, // asyncRewake waiter drains the inbox
            _ => {
                let joined = join_framed(claimed);
                if matches!(sessions_api::deliver_message(&sh.api_state, session, &claimed[0].sender, &joined, false), DeliverOutcome::Accepted { .. }) {
                    ApplyOutcome::Applied
                } else { ApplyOutcome::Held }
            }
        }
    }

    fn escalate_job_interrupt(&self, job_id: &str) -> Result<(), SdkA2AError> {
        let slot = self.slot(job_id);
        let _gate = slot.gate.lock().expect("gate lock poisoned");
        self.check_interrupt_rate_limit(&slot)?;
        let meta = JobMetadata::resolve(&self.config.state_root, job_id).map_err(|_| SdkA2AError::task_not_found(job_id))?;
        let woken_by_hook = Self::is_woken_by_hook(&meta);
        let inbox = self.inbox(job_id);
        let claimed = inbox.claim_for_resume();
        if claimed.is_empty() { return Ok(()); }
        *slot.last_interrupt.lock().expect("last_interrupt lock poisoned") = Some(Instant::now());
        let joined = join_framed(&claimed);
        let prompt = if woken_by_hook { WAKE_LINE } else { joined.as_str() };
        let res = self.resume_job_with(&meta, prompt, Self::is_claude(&meta));
        if !woken_by_hook && res.is_ok() {
            for m in &claimed { inbox.mark_injected(&m.message_id, InjectChannel::Interrupt.as_str()); }
        } else {
            for m in &claimed { inbox.release_claim(&m.message_id); }
        }
        res
    }

    fn ladder_pass(&self, run_id: &str, kind: RunKind, interrupt: bool) -> LadderStep {
        let slot = self.slot(run_id);
        let _gate = slot.gate.lock().unwrap_or_else(|e| e.into_inner());
        shared_ladder_pass(&RunLadder { a2a: self, kind }, run_id, interrupt, now_unix())
    }

    fn ensure_ladder(self: &Arc<Self>, run_id: &str) {
        if self.test_ladder_disabled.load(Ordering::Relaxed) { return; }
        let Some(kind) = self.run_kind(run_id) else { return; };
        let me = Arc::clone(self);
        let me_idle = Arc::clone(self);
        let id = run_id.to_string();
        let idle_id = run_id.to_string();
        self.ladders.ensure(
            run_id,
            move || {
                let is_int = me.interrupt_pending.lock().unwrap_or_else(|e| e.into_inner()).contains(&id);
                let step = me.ladder_pass(&id, kind, is_int);
                if matches!(step, LadderStep::Interrupt | LadderStep::Injected) {
                    me.interrupt_pending.lock().unwrap_or_else(|e| e.into_inner()).remove(&id);
                }
                step
            },
            move || {
                let empty = Inbox::new(me_idle.inbox_dir(&idle_id)).uninjected_count() == 0;
                if empty { me_idle.interrupt_pending.lock().unwrap_or_else(|e| e.into_inner()).remove(&idle_id); }
                empty
            },
        );
    }
}

struct RunLadder<'a> { a2a: &'a RunA2A, kind: RunKind }

impl AgentSink for RunLadder<'_> {
    fn ladder_config(&self) -> LadderConfig { self.a2a.ladder }
    fn inbox_dir(&self, run_id: &str) -> PathBuf { self.a2a.inbox_dir(run_id) }
    fn undeliverable(&self, run_id: &str) -> Option<String> {
        match self.kind {
            RunKind::OneShot => match JobMetadata::resolve(&self.a2a.config.state_root, run_id) {
                Ok(m) if m.status == Some(JobStatus::Killed) => Some(format!("A2A message not delivered: job '{run_id}' was killed by the operator")),
                Ok(_) => None,
                Err(_) => Some(format!("A2A message not delivered: job '{run_id}' no longer exists")),
            },
            RunKind::Interactive => (!self.a2a.is_session(run_id)).then(|| format!("A2A message not delivered: session '{run_id}' no longer exists")),
        }
    }
    fn is_idle(&self, run_id: &str) -> bool {
        match self.kind {
            RunKind::OneShot => match JobMetadata::resolve(&self.a2a.config.state_root, run_id) {
                Ok(m) => compute_status(&m, &self.a2a.config.state_root) != JobStatus::Running
                    || (self.a2a.config.a2a_live_stdin && crate::core::a2a_live::lookup(run_id).is_some()),
                Err(_) => false,
            },
            RunKind::Interactive => self.a2a.sessions.as_ref().is_some_and(|sh| {
                sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner())
                    .sessions.get(run_id).is_some_and(|s| s.status == SessionStatus::Running)
            }),
        }
    }
    fn apply_idle_turn(&self, run_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        match self.kind {
            RunKind::OneShot => self.a2a.apply_job_idle_turn(run_id, claimed),
            RunKind::Interactive => self.a2a.apply_session_idle_turn(run_id, claimed),
        }
    }
    fn apply_interrupt(&self, run_id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        match self.kind {
            RunKind::OneShot => JobMetadata::resolve(&self.a2a.config.state_root, run_id)
                .map(|m| self.a2a.resume_job_for(&m, claimed)).unwrap_or(ApplyOutcome::Held),
            RunKind::Interactive => self.a2a.apply_session_idle_turn(run_id, claimed),
        }
    }
    fn unclaimed_step(&self) -> LadderStep {
        match self.kind { RunKind::OneShot => LadderStep::Injected, RunKind::Interactive => LadderStep::Queued }
    }
}

impl TaskBackend for RunA2A {
    fn get_task(&self, task_id: &str) -> Result<A2aTask, A2AError> {
        match self.run_kind(task_id).ok_or_else(|| A2AError::task_not_found(task_id))? {
            RunKind::Interactive => {
                let sh = self.sessions.as_ref().ok_or_else(|| A2AError::task_not_found(task_id))?;
                let st = sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner());
                let sess = st.sessions.get(task_id).ok_or_else(|| A2AError::task_not_found(task_id))?;
                Ok(self.session_to_task(sess))
            }
            RunKind::OneShot => {
                let meta = JobMetadata::load(&self.config.state_root, task_id).map_err(|_| A2AError::task_not_found(task_id))?;
                Ok(self.job_to_task(&meta, true))
            }
        }
    }

    fn list_tasks(&self, context_id: Option<&str>, state_filter: Option<&TaskState>) -> Result<Vec<A2aTask>, A2AError> {
        let mut out = Vec::new();
        if let Some(sh) = self.sessions.as_ref().filter(|_| self.hosts.sessions) {
            let st = sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner());
            let mut s_tasks: Vec<_> = st.sessions.values().map(|s| self.session_to_task(s)).collect();
            s_tasks.sort_by(|a, b| a.id.cmp(&b.id));
            out.extend(s_tasks.into_iter().filter(|t| {
                context_id.is_none_or(|c| t.context_id.as_deref() == Some(c))
                    && state_filter.is_none_or(|sf| &t.state == sf)
            }));
        }
        if self.hosts.jobs {
            for meta in list_jobs(&self.config.state_root, None).map_err(|e| A2AError::internal(format!("failed to list jobs: {e}")))? {
                if context_id.is_some_and(|c| meta.job_id != c) { continue; }
                let task = self.job_to_task(&meta, false);
                if state_filter.is_some_and(|sf| &task.state != sf) { continue; }
                out.push(task);
            }
        }
        Ok(out)
    }

    fn cancel_task(&self, task_id: &str) -> Result<A2aTask, A2AError> {
        match self.run_kind(task_id).ok_or_else(|| A2AError::task_not_found(task_id))? {
            RunKind::Interactive => {
                let sh = self.sessions.as_ref().ok_or_else(|| A2AError::task_not_found(task_id))?;
                let ctrl = sh.controls.get(task_id).ok_or_else(|| A2AError::task_not_found(task_id))?;
                set_paused(&ctrl, true);
                let mut st = sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner());
                let sess = st.sessions.get_mut(task_id).ok_or_else(|| A2AError::task_not_found(task_id))?;
                if sess.status != SessionStatus::Failed { sess.status = SessionStatus::Stopped; }
                Ok(self.session_to_task(sess))
            }
            RunKind::OneShot => {
                let meta = JobMetadata::load(&self.config.state_root, task_id).map_err(|_| A2AError::task_not_found(task_id))?;
                if compute_status(&meta, &self.config.state_root).is_terminal() {
                    return Err(A2AError::task_not_cancelable(task_id));
                }
                commands::kill::run_exact(&self.config, &meta.job_id).map_err(|e| A2AError::internal(format!("failed to kill job {task_id}: {e}")))?;
                let fresh = JobMetadata::load(&self.config.state_root, &meta.job_id).unwrap_or(meta);
                Ok(self.job_to_task(&fresh, true))
            }
        }
    }
}

impl MessageSink for Arc<RunA2A> {
    fn deliver_with_meta(&self, task_id: &str, sender: &str, text: &str, message_id: &str, meta: DeliveryMeta) -> Result<(), SdkA2AError> {
        let kind = self.run_kind(task_id).ok_or_else(|| SdkA2AError::task_not_found(task_id))?;
        match kind {
            RunKind::OneShot => {
                if self.is_seen(task_id, message_id) { return Ok(()); }
                let m = JobMetadata::resolve(&self.config.state_root, task_id).map_err(|_| SdkA2AError::task_not_found(task_id))?;
                if m.status == Some(JobStatus::Killed) {
                    return Err(SdkA2AError::invalid_params(format!("job '{task_id}' was killed by the operator and cannot be resumed with a message")));
                }
                if !m.worktree_path.exists() { return Err(SdkA2AError::task_not_found(task_id)); }
                if meta.interrupt {
                    let slot = self.slot(task_id);
                    self.check_interrupt_rate_limit(&slot)?;
                    self.enqueue(task_id, sender, text, message_id, meta)?;
                    self.mark_seen(task_id, message_id);
                    let res = self.escalate_job_interrupt(task_id);
                    if res.is_err() { self.ensure_ladder(task_id); }
                    return res;
                }
                self.enqueue(task_id, sender, text, message_id, meta)?;
                self.mark_seen(task_id, message_id);
                self.ensure_ladder(task_id);
                Ok(())
            }
            RunKind::Interactive => {
                let sh = self.sessions.as_ref().ok_or_else(|| SdkA2AError::task_not_found(task_id))?;
                if !sh.supervisor_state.lock().unwrap_or_else(|e| e.into_inner()).sessions.contains_key(task_id) {
                    return Err(SdkA2AError::task_not_found(task_id));
                }
                if sh.api_state.message_limits.lock().unwrap_or_else(|e| e.into_inner()).record(task_id, sender, Instant::now()).is_some() {
                    return Err(SdkA2AError::invalid_params("session message budget exhausted"));
                }
                self.enqueue(task_id, sender, text, message_id, meta)?;
                if meta.interrupt {
                    self.interrupt_pending.lock().unwrap_or_else(|e| e.into_inner()).insert(task_id.to_string());
                    let step = self.ladder_pass(task_id, RunKind::Interactive, true);
                    let empty = Inbox::new(self.inbox_dir(task_id)).uninjected_count() == 0;
                    if matches!(step, LadderStep::Interrupt | LadderStep::Injected) || empty {
                        self.interrupt_pending.lock().unwrap_or_else(|e| e.into_inner()).remove(task_id);
                        if empty { return Ok(()); }
                    }
                }
                self.ensure_ladder(task_id);
                Ok(())
            }
        }
    }
}

/// Single `POST /api/v1/a2a/deliver` handler (replaces 3 separate handlers).
pub async fn deliver(State(a2a): State<Arc<RunA2A>>, Json(req): Json<DeliverMessage>) -> Response {
    let Some(kind) = RunKind::from_wire(&req.to.kind).filter(|k| k.allowed(a2a.hosts)) else {
        return (axum::http::StatusCode::NOT_FOUND, Json(serde_json::json!({
            "code": "unknown_target",
            "message": format!("no such target (kind '{}' is not served by this agent)", req.to.kind),
        }))).into_response();
    };
    let meta = DeliveryMeta { hop: req.hop, interrupt: false, ..Default::default() };
    let _ = kind;
    match MessageSink::deliver_with_meta(&a2a, &req.to.name, &req.from.address(), &req.framed(), &req.message_id, meta) {
        Ok(()) => (axum::http::StatusCode::OK, Json(serde_json::json!({ "delivered": true, "delivery": "queued" }))).into_response(),
        Err(e) if e.code == a2a::error_code::TASK_NOT_FOUND => (axum::http::StatusCode::NOT_FOUND, Json(serde_json::json!({ "code": "unknown_target", "message": "no such target" }))).into_response(),
        Err(e) => (axum::http::StatusCode::SERVICE_UNAVAILABLE, Json(serde_json::json!({ "code": "target_unreachable", "message": e.message }))).into_response(),
    }
}

/// Single delivery router for jobs-only, sessions-only, and dual-host agents.
pub fn deliver_router(a2a: Arc<RunA2A>) -> Router {
    Router::new().route("/api/v1/a2a/deliver", axum::routing::post(deliver)).with_state(a2a)
}
