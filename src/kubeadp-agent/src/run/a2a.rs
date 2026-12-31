//! Unified A2A task backend, message sink, and delivery router for runs.
//!
//! What differs between a job (`Job` CR) and a session (`AgentSession` CR)
//! lives in [`RunTarget`] with two implementations: [`JobTarget`] and
//! [`SessionTarget`].

use std::collections::{HashMap, HashSet, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};
use std::{fs, io::Write};

use a2a::{error_code, A2AError as SdkA2AError, Artifact, Part, TaskState};
use axum::extract::State;
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use axum::{Json, Router};

use crate::core::a2a::deliver_message::DeliverMessage;
use crate::core::a2a::delivery::{
    clear_expiry, consult_wake_gate, read_expiry, record_wake,
    sender_task_state as map_sender_task_state, ApplyOutcome, LadderConfig, LadderStep,
    LadderWatchers, SenderTaskState, WakeDecision, WAKE_LINE,
};
use crate::core::a2a::inbox::{
    inbox_dir_for, now_unix, runs_with_uninjected, sweep_retention, Inbox, QueuedMessage,
};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::sink::{ladder_pass as shared_ladder_pass, AgentSink};
use crate::core::a2a::{
    a2a_rate_limited, advertised_url, map_job_status, pod_name, role_description, role_skills,
    A2AError, A2aModel, A2aTask, DeliveryMeta, MessageSink, TaskBackend, ROLE_ORCHESTRATOR,
    ROLE_WORKER,
};
use crate::core::args::RetryArgs;
use crate::core::commands::{diff, kill, retry};
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobMetadata, JobStatus};
use crate::core::{a2a_live, git, run_creds};
use crate::daemon::Hosts;
use crate::engine::capability::InjectChannel;
use crate::engine::EngineRegistry;
use crate::orchestrate::session_control::set_paused;
use crate::orchestrate::sessions_api::{
    deliver_message, deliver_synthetic_message, DeliverOutcome, SessionsApiState,
};
use crate::orchestrate::state::{SessionState, SessionStatus};

const SEEN_CACHE_CAP: usize = 4096;
const MAX_SLOTS: usize = 16384;
const DIFF_CACHE_TTL: Duration = Duration::from_secs(30);

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

fn wake_gated(
    id: &str,
    claimed: &[QueuedMessage],
    always_record: bool,
    send: impl FnOnce() -> bool,
) -> ApplyOutcome {
    let batch: Vec<String> = claimed.iter().map(|m| m.message_id.clone()).collect();
    let now = now_unix();
    if consult_wake_gate(id, &batch, now) == WakeDecision::Hold {
        return ApplyOutcome::Held;
    }
    if always_record {
        record_wake(id, &batch, now);
    }
    if send() {
        if !always_record {
            record_wake(id, &batch, now);
        }
        ApplyOutcome::HookAck
    } else {
        ApplyOutcome::Held
    }
}

fn text_art(id: String, name: &str, desc: &str, text: String) -> Artifact {
    Artifact {
        artifact_id: id,
        name: Some(name.into()),
        description: Some(desc.into()),
        parts: vec![Part::text(text)],
        metadata: None,
        extensions: None,
    }
}

fn err_resp(status: StatusCode, code: &str, msg: impl Into<String>) -> Response {
    let body = serde_json::json!({ "code": code, "message": msg.into() });
    (status, Json(body)).into_response()
}

fn make_task(
    id: &str,
    inbox: &Path,
    base: TaskState,
    status_message: Option<String>,
    err: Option<String>,
    artifacts: Vec<Artifact>,
) -> A2aTask {
    let (state, error) = match map_sender_task_state(
        Inbox::new(inbox).pending_count(),
        read_expiry(inbox).as_ref(),
    ) {
        SenderTaskState::Submitted => (TaskState::Submitted, err),
        SenderTaskState::Failed { reason } => (TaskState::Failed, Some(reason)),
        SenderTaskState::Working => (base, err),
    };
    A2aTask {
        id: id.into(),
        context_id: Some(id.into()),
        state,
        status_message,
        error,
        artifacts: (!artifacts.is_empty()).then_some(artifacts),
    }
}

/// Maps a [`SessionStatus`] and paused flag to A2A [`TaskState`].
pub fn map_session_status(status: SessionStatus, paused: bool) -> TaskState {
    match status {
        SessionStatus::Starting
        | SessionStatus::Restarting
        | SessionStatus::Running
        | SessionStatus::Backoff => TaskState::Working,
        SessionStatus::Stopped if paused => TaskState::Canceled,
        SessionStatus::Stopped => TaskState::Completed,
        SessionStatus::Failed | SessionStatus::StartBlocked => TaskState::Failed,
    }
}

/// Derives a stable opencode synthetic message id (`msg_` + sanitized id).
fn sanitize_synthetic_id(id: &str) -> String {
    let s: String = id
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '-'))
        .collect();
    if s.is_empty() {
        "a2a".into()
    } else {
        s
    }
}

/// Distinguishes the two outer views of a run.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RunKind {
    Job,
    Session,
}

impl RunKind {
    fn parse(k: &str, h: Hosts) -> Option<Self> {
        match (k, h.jobs, h.sessions) {
            ("job", true, _) => Some(Self::Job),
            ("session", _, true) => Some(Self::Session),
            _ => None,
        }
    }

    fn noun(self) -> &'static str {
        if self == Self::Job {
            "job"
        } else {
            "session"
        }
    }
}

/// What differs between a job and a session for A2A task and message handling.
trait RunTarget: AgentSink {
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError>;
    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError>;
    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError>;
}

struct JobTarget {
    config: Arc<Config>,
    ladder: LadderConfig,
    diff_cache: Mutex<HashMap<String, (Instant, String)>>,
}

impl JobTarget {
    fn is_claude(m: &JobMetadata) -> bool {
        m.engine.as_deref() == Some("claude-code")
    }
    fn is_woken_by_hook(m: &JobMetadata) -> bool {
        !matches!(m.engine.as_deref(), Some("claude-code" | "opencode"))
    }

    fn cached_diff(&self, m: &JobMetadata, recompute: bool) -> Option<String> {
        let now = Instant::now();
        {
            let mut c = lock(&self.diff_cache);
            c.retain(|_, (at, _)| now.duration_since(*at) < DIFF_CACHE_TTL);
            if let Some((_, text)) = c.get(&m.job_id) {
                return Some(text.clone());
            }
        }
        if !recompute {
            return None;
        }
        let roots = git::expected_worktree_roots(&self.config, &m.project);
        let ok = m.external_worktree
            || git::worktree_gitdir_in_expected_roots(&m.worktree_path, &roots).is_ok();
        if !m.worktree_path.exists() || !ok {
            return None;
        }
        let text = diff::job_diff_text(m, &self.config.state_root)
            .map(|(t, _)| t)
            .unwrap_or_default();
        lock(&self.diff_cache).insert(m.job_id.clone(), (now, text.clone()));
        Some(text)
    }

    fn to_task(&self, m: &JobMetadata, req: bool) -> A2aTask {
        let st = compute_status(m, &self.config.state_root);
        let (mut msg, mut arts) = (None, Vec::new());
        if let Ok(bytes) = fs::read(JobMetadata::log_path(&self.config.state_root, &m.job_id)) {
            let log = String::from_utf8_lossy(&bytes);
            if let Some(r) =
                EngineRegistry::job_response(&self.config, m, &log).filter(|r| !r.is_empty())
            {
                msg = Some(r.clone());
                arts.push(text_art(
                    format!("{}-result", m.job_id),
                    "result.txt",
                    "Job result text",
                    r,
                ));
            }
        }
        let err = matches!(
            st,
            JobStatus::Failed | JobStatus::Incomplete | JobStatus::QuotaExhausted
        )
        .then(|| format!("Job ended with status: {st}"));
        if let Some(d) = self
            .cached_diff(m, st == JobStatus::Running || req)
            .filter(|d| !d.is_empty())
        {
            arts.push(text_art(
                format!("{}-diff", m.job_id),
                "changes.diff",
                "Worktree git diff",
                d,
            ));
        }
        make_task(
            &m.job_id,
            &self.inbox_dir(&m.job_id),
            map_job_status(st),
            msg,
            err,
            arts,
        )
    }

    fn resume_with(&self, m: &JobMetadata, prompt: &str, synth: bool) -> Result<(), SdkA2AError> {
        let (root, id) = (&self.config.state_root, &m.job_id);
        if let (true, Some(pid)) = (compute_status(m, root) == JobStatus::Running, m.pid) {
            let mut log_fn = |_stderr: bool, line: &str| {
                let p = JobMetadata::log_path(root, id);
                if let Ok(mut f) = fs::OpenOptions::new().create(true).append(true).open(p) {
                    let _ = f.write_all(format!("[a2a interrupt] {line}\n").as_bytes());
                }
            };
            kill::terminate_process_to(
                &self.config,
                id,
                pid,
                m.pid_start_time,
                Some(m.retry_count),
                &mut log_fn,
            )
            .map_err(|e| {
                SdkA2AError::internal(format!(
                    "failed to stop the running attempt before resuming job '{id}': {e}"
                ))
            })?;
        }
        if synth {
            a2a_live::mark_synthetic_resume(id, m.retry_count + 1);
        }
        if run_creds::has_job_creds_expected(root, id) && !run_creds::has_job_creds(id) {
            return Err(SdkA2AError::internal(
                "this job uses per-run credentials; retry the Job in kubeadp instead of sending an A2A follow-up",
            ));
        }
        let args = RetryArgs {
            job_id: id.clone(),
            prompt: Some(prompt.into()),
            ..Default::default()
        };
        retry::run(&self.config, &args).map_err(|e| {
            SdkA2AError::invalid_params(format!("failed to resume job '{id}': {e}"))
        })?;
        Ok(())
    }

    fn resume_for(&self, m: &JobMetadata, claimed: &[QueuedMessage]) -> ApplyOutcome {
        if Self::is_woken_by_hook(m) {
            // Count the attempt even on failure so a broken job is not retried endlessly.
            wake_gated(&m.job_id, claimed, true, || {
                self.resume_with(m, WAKE_LINE, false).is_ok()
            })
        } else if self
            .resume_with(m, &join_framed(claimed), Self::is_claude(m))
            .is_ok()
        {
            ApplyOutcome::Applied
        } else {
            ApplyOutcome::Held
        }
    }
}

impl AgentSink for JobTarget {
    fn ladder_config(&self) -> LadderConfig {
        self.ladder
    }
    fn inbox_dir(&self, id: &str) -> PathBuf {
        inbox_dir_for(&self.config.state_root, id)
    }

    fn undeliverable(&self, id: &str) -> Option<String> {
        match JobMetadata::resolve(&self.config.state_root, id) {
            Ok(m) if m.status == Some(JobStatus::Killed) => Some(format!(
                "A2A message not delivered: job '{id}' was killed by the operator"
            )),
            Ok(_) => None,
            Err(_) => Some(format!(
                "A2A message not delivered: job '{id}' no longer exists"
            )),
        }
    }

    fn is_idle(&self, id: &str) -> bool {
        JobMetadata::resolve(&self.config.state_root, id).is_ok_and(|m| {
            compute_status(&m, &self.config.state_root) != JobStatus::Running
                || (self.config.a2a_live_stdin && a2a_live::lookup(id).is_some())
        })
    }

    fn apply_idle_turn(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let Ok(m) = JobMetadata::resolve(&self.config.state_root, id) else {
            return ApplyOutcome::Held;
        };
        if compute_status(&m, &self.config.state_root) != JobStatus::Running {
            return self.resume_for(&m, claimed);
        }
        if !self.config.a2a_live_stdin {
            return ApplyOutcome::Held;
        }
        let Some(ch) = a2a_live::lookup(id) else {
            return ApplyOutcome::Held;
        };
        if !ch.is_alive_for(m.pid, m.pid_start_time) {
            return ApplyOutcome::Held;
        }
        if Self::is_claude(&m) {
            if ch.deliver_line(&join_framed(claimed), true).is_ok() {
                ch.touch();
                return ApplyOutcome::Applied;
            }
            a2a_live::close_for(id);
            ApplyOutcome::Held
        } else {
            wake_gated(id, claimed, false, || {
                let ok = ch.deliver_line(WAKE_LINE, false).is_ok();
                if ok {
                    ch.touch();
                }
                ok
            })
        }
    }

    fn apply_interrupt(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        JobMetadata::resolve(&self.config.state_root, id)
            .map(|m| self.resume_for(&m, claimed))
            .unwrap_or(ApplyOutcome::Held)
    }
}

impl RunTarget for JobTarget {
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        Ok(self.to_task(
            &JobMetadata::load(&self.config.state_root, id)
                .map_err(|_| A2AError::task_not_found(id))?,
            true,
        ))
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let jobs = list_jobs(&self.config.state_root, None)
            .map_err(|e| A2AError::internal(format!("failed to list jobs: {e}")))?;
        Ok(jobs
            .into_iter()
            .filter(|m| ctx.is_none_or(|c| m.job_id == c))
            .map(|m| self.to_task(&m, false))
            .filter(|t| st.is_none_or(|sf| &t.state == sf))
            .collect())
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let m = JobMetadata::load(&self.config.state_root, id)
            .map_err(|_| A2AError::task_not_found(id))?;
        if compute_status(&m, &self.config.state_root).is_terminal() {
            return Err(A2AError::task_not_cancelable(id));
        }
        kill::run_exact(&self.config, &m.job_id)
            .map_err(|e| A2AError::internal(format!("failed to kill job {id}: {e}")))?;
        Ok(self.to_task(
            &JobMetadata::load(&self.config.state_root, &m.job_id).unwrap_or(m),
            true,
        ))
    }
}

struct SessionTarget {
    api: Arc<SessionsApiState>,
    inbox_root: PathBuf,
    ladder: LadderConfig,
}

impl SessionTarget {
    fn is_session(&self, name: &str) -> bool {
        self.api.controls.contains_key(name)
            || lock(&self.api.supervisor_state).sessions.contains_key(name)
    }

    fn to_task(&self, s: &SessionState) -> A2aTask {
        let paused = self
            .api
            .controls
            .get(&s.name)
            .is_some_and(|c| c.paused.load(Ordering::SeqCst));
        let msg = s
            .last_health_result
            .clone()
            .or_else(|| s.last_exit_reason.clone());
        let err = (s.status == SessionStatus::Failed)
            .then(|| s.last_exit_reason.clone())
            .flatten();
        make_task(
            &s.name,
            &self.inbox_dir(&s.name),
            map_session_status(s.status, paused),
            msg,
            err,
            vec![],
        )
    }

    fn deliver_synthetic(&self, session: &str, m: &QueuedMessage) -> bool {
        let id = format!("msg_{}", sanitize_synthetic_id(&m.message_id));
        let desc = format!("A2A from {} (hop {})", m.sender, m.hop);
        let md = serde_json::json!({"source": "a2a", "sender": m.sender, "message_id": m.message_id, "hop": m.hop});
        matches!(
            deliver_synthetic_message(
                &self.api, session, &m.sender, &id, &m.framed, &desc, &md, false
            ),
            DeliverOutcome::Accepted { .. }
        )
    }
}

impl AgentSink for SessionTarget {
    fn ladder_config(&self) -> LadderConfig {
        self.ladder
    }
    fn inbox_dir(&self, id: &str) -> PathBuf {
        inbox_dir_for(&self.inbox_root, id)
    }
    fn unclaimed_step(&self) -> LadderStep {
        LadderStep::Queued
    }

    fn undeliverable(&self, id: &str) -> Option<String> {
        (!self.is_session(id))
            .then(|| format!("A2A message not delivered: session '{id}' no longer exists"))
    }

    fn is_idle(&self, id: &str) -> bool {
        lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .is_some_and(|s| s.status == SessionStatus::Running)
    }

    fn apply_idle_turn(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let engine = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .and_then(|s| s.engine.clone());
        let ok = match engine.as_deref() {
            Some("opencode") => claimed.iter().all(|m| self.deliver_synthetic(id, m)),
            // Claude sessions are woken by the asyncRewake waiter (`a2a-wait`); never paste as user input.
            Some("claude-code") => return ApplyOutcome::Held,
            _ => matches!(
                deliver_message(
                    &self.api,
                    id,
                    &claimed[0].sender,
                    &join_framed(claimed),
                    false
                ),
                DeliverOutcome::Accepted { .. }
            ),
        };
        if ok {
            ApplyOutcome::Applied
        } else {
            ApplyOutcome::Held
        }
    }

    fn apply_interrupt(&self, id: &str, claimed: &[QueuedMessage]) -> ApplyOutcome {
        self.apply_idle_turn(id, claimed)
    }
}

impl RunTarget for SessionTarget {
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let s = lock(&self.api.supervisor_state)
            .sessions
            .get(id)
            .cloned()
            .ok_or_else(|| A2AError::task_not_found(id))?;
        Ok(self.to_task(&s))
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let rows: Vec<_> = lock(&self.api.supervisor_state)
            .sessions
            .values()
            .cloned()
            .collect();
        let mut out: Vec<_> = rows
            .iter()
            .map(|s| self.to_task(s))
            .filter(|t| {
                ctx.is_none_or(|c| t.context_id.as_deref() == Some(c))
                    && st.is_none_or(|sf| &t.state == sf)
            })
            .collect();
        out.sort_by(|a, b| a.id.cmp(&b.id));
        Ok(out)
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let ctrl = self
            .api
            .controls
            .get(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        set_paused(&ctrl, true);
        let mut st = lock(&self.api.supervisor_state);
        let s = st
            .sessions
            .get_mut(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        if s.status != SessionStatus::Failed {
            s.status = SessionStatus::Stopped;
        }
        let s = s.clone();
        drop(st);
        Ok(self.to_task(&s))
    }
}

struct RunSlot {
    gate: Arc<Mutex<()>>,
    last_interrupt: Mutex<Option<Instant>>,
}

/// Unified A2A runtime for jobs-only, sessions-only, and dual-host agents.
pub struct RunA2A {
    hosts: Hosts,
    ladder: LadderConfig,
    job: Option<JobTarget>,
    session: Option<SessionTarget>,
    slots: Mutex<HashMap<String, Arc<RunSlot>>>,
    slot_order: Mutex<VecDeque<String>>,
    seen: Mutex<VecDeque<String>>,
    interrupt_pending: Mutex<HashSet<String>>,
    ladders: LadderWatchers,
    test_ladder_disabled: AtomicBool,
}

impl RunA2A {
    pub fn new(
        config: Arc<Config>,
        hosts: Hosts,
        session_inbox_root: PathBuf,
        ladder: LadderConfig,
        sessions: Option<Arc<SessionsApiState>>,
    ) -> Self {
        let job = hosts.jobs.then(|| JobTarget {
            config,
            ladder,
            diff_cache: Mutex::new(HashMap::new()),
        });
        let session = hosts
            .sessions
            .then_some(sessions)
            .flatten()
            .map(|api| SessionTarget {
                api,
                inbox_root: session_inbox_root,
                ladder,
            });
        Self {
            hosts,
            ladder,
            job,
            session,
            slots: Mutex::new(HashMap::new()),
            slot_order: Mutex::new(VecDeque::new()),
            seen: Mutex::new(VecDeque::new()),
            interrupt_pending: Mutex::new(HashSet::new()),
            ladders: LadderWatchers::new(),
            test_ladder_disabled: AtomicBool::new(false),
        }
    }

    pub fn for_jobs(config: Arc<Config>) -> Self {
        let ladder = LadderConfig {
            ack_secs: config.a2a_ack_secs,
            force_secs: config.a2a_force_secs,
            ttl_secs: config.a2a_inbox_ttl_secs,
        };
        let root = config.state_root.clone();
        Self::new(config, Hosts::JOBS, root, ladder, None)
    }

    pub fn card_model(&self, listen: &str) -> A2aModel {
        let role = if self.hosts.sessions {
            ROLE_ORCHESTRATOR
        } else {
            ROLE_WORKER
        };
        let mut skills = role_skills(role);
        if self.hosts.sessions && self.hosts.jobs {
            skills.extend(role_skills(ROLE_WORKER));
        }
        A2aModel {
            name: pod_name(role),
            description: role_description(role).into(),
            version: crate::build_version().into(),
            skills,
            url: advertised_url(&format!("http://{listen}")),
        }
    }

    #[cfg(test)]
    pub(crate) fn set_test_ladder_disabled(&self, v: bool) {
        self.test_ladder_disabled.store(v, Ordering::Relaxed);
    }

    fn target(&self, k: RunKind) -> Option<&dyn RunTarget> {
        match k {
            RunKind::Job => self.job.as_ref().map(|t| t as &dyn RunTarget),
            RunKind::Session => self.session.as_ref().map(|t| t as &dyn RunTarget),
        }
    }

    fn resolve(&self, id: &str) -> Option<RunKind> {
        if self.session.as_ref().is_some_and(|s| s.is_session(id)) {
            return Some(RunKind::Session);
        }
        self.job.is_some().then_some(RunKind::Job)
    }

    pub fn recover_pending(self: &Arc<Self>) {
        let mut roots: Vec<_> = self.session.iter().map(|s| s.inbox_root.clone()).collect();
        if let Some(j) = &self.job {
            if !roots.contains(&j.config.state_root) {
                roots.push(j.config.state_root.clone());
            }
        }
        for root in roots {
            sweep_retention(&root);
            for run in runs_with_uninjected(&root) {
                if self.resolve(&run).is_some() {
                    self.ensure_ladder(&run);
                }
            }
        }
    }

    fn slot(&self, id: &str) -> Arc<RunSlot> {
        let (mut order, mut map) = (lock(&self.slot_order), lock(&self.slots));
        if !map.contains_key(id) {
            let mut skipped = 0usize;
            while map.len() >= MAX_SLOTS && skipped < order.len() {
                let Some(oldest) = order.pop_front() else {
                    break;
                };
                if map.get(&oldest).is_some_and(|s| Arc::strong_count(s) > 1) {
                    order.push_back(oldest);
                    skipped += 1;
                } else {
                    map.remove(&oldest);
                }
            }
            order.push_back(id.into());
        }
        map.entry(id.into())
            .or_insert_with(|| {
                Arc::new(RunSlot {
                    gate: Arc::new(Mutex::new(())),
                    last_interrupt: Mutex::new(None),
                })
            })
            .clone()
    }

    fn is_seen(&self, run_id: &str, msg_id: &str) -> bool {
        let key = format!("{run_id}\0{msg_id}");
        lock(&self.seen).iter().any(|id| *id == key)
    }

    fn mark_seen(&self, run_id: &str, msg_id: &str) {
        let key = format!("{run_id}\0{msg_id}");
        let mut seen = lock(&self.seen);
        if seen.iter().any(|id| *id == key) {
            return;
        }
        seen.push_back(key);
        while seen.len() > SEEN_CACHE_CAP {
            seen.pop_front();
        }
    }

    fn enqueue(
        &self,
        k: RunKind,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let dir = self
            .target(k)
            .ok_or_else(|| SdkA2AError::task_not_found(id))?
            .inbox_dir(id);
        clear_expiry(&dir);
        let label = if k == RunKind::Job { "run" } else { "session" };
        let msg = QueuedMessage {
            message_id: msg_id.into(),
            sender: sender.into(),
            hop: meta.hop,
            context_id: meta.context_id,
            task_id: meta.task_id,
            framed: text.into(),
            queued_at: now_unix(),
        };
        Inbox::with_ttl(&dir, self.ladder.ttl_secs)
            .enqueue(msg)
            .map(|_| ())
            .map_err(|e| {
                SdkA2AError::internal(format!(
                    "failed to enqueue the A2A message into the {label} inbox: {e}"
                ))
            })
    }

    fn check_rate_limit(&self, slot: &RunSlot) -> Result<(), SdkA2AError> {
        let min = self
            .job
            .as_ref()
            .map_or(0, |j| j.config.a2a_interrupt_min_secs);
        if let (true, Some(last)) = (min > 0, *lock(&slot.last_interrupt)) {
            let since = last.elapsed().as_secs();
            if since < min {
                let wait = min.saturating_sub(since).max(1);
                return Err(a2a_rate_limited(format!(
                    "interrupt rate limit: this job was interrupted {since}s ago; retry in {wait}s"
                )));
            }
        }
        Ok(())
    }

    fn escalate_job_interrupt(&self, id: &str) -> Result<(), SdkA2AError> {
        let job = self
            .job
            .as_ref()
            .ok_or_else(|| SdkA2AError::task_not_found(id))?;
        let slot = self.slot(id);
        let _gate = lock(&slot.gate);
        self.check_rate_limit(&slot)?;
        let m = JobMetadata::resolve(&job.config.state_root, id)
            .map_err(|_| SdkA2AError::task_not_found(id))?;
        let woken = JobTarget::is_woken_by_hook(&m);
        let inbox = Inbox::with_ttl(job.inbox_dir(id), self.ladder.ttl_secs);
        let claimed = inbox.claim_for_resume();
        if claimed.is_empty() {
            return Ok(());
        }
        *lock(&slot.last_interrupt) = Some(Instant::now());
        let joined = join_framed(&claimed);
        let res = job.resume_with(
            &m,
            if woken { WAKE_LINE } else { &joined },
            JobTarget::is_claude(&m),
        );
        for msg in &claimed {
            if !woken && res.is_ok() {
                inbox.mark_injected(&msg.message_id, InjectChannel::Interrupt.as_str());
            } else {
                inbox.release_claim(&msg.message_id);
            }
        }
        res
    }

    fn ladder_pass(&self, id: &str, k: RunKind, int: bool) -> LadderStep {
        let slot = self.slot(id);
        let _gate = lock(&slot.gate);
        match k {
            RunKind::Job => self.job.as_ref().map_or(LadderStep::Injected, |j| {
                shared_ladder_pass(j, id, int, now_unix())
            }),
            RunKind::Session => self.session.as_ref().map_or(LadderStep::Injected, |s| {
                shared_ladder_pass(s, id, int, now_unix())
            }),
        }
    }

    fn ensure_ladder(self: &Arc<Self>, run_id: &str) {
        if self.test_ladder_disabled.load(Ordering::Relaxed) {
            return;
        }
        let Some(k) = self.resolve(run_id) else {
            return;
        };
        let Some(t) = self.target(k) else { return };
        let dir = t.inbox_dir(run_id);
        let (me, me2) = (Arc::clone(self), Arc::clone(self));
        let (id, id2) = (run_id.to_string(), run_id.to_string());
        self.ladders.ensure(
            run_id,
            move || {
                let int = lock(&me.interrupt_pending).contains(&id);
                let step = me.ladder_pass(&id, k, int);
                if matches!(step, LadderStep::Interrupt | LadderStep::Injected) {
                    lock(&me.interrupt_pending).remove(&id);
                }
                step
            },
            move || {
                let empty = Inbox::new(&dir).uninjected_count() == 0;
                if empty {
                    lock(&me2.interrupt_pending).remove(&id2);
                }
                empty
            },
        );
    }

    fn deliver_to(
        self: &Arc<Self>,
        k: RunKind,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let int = meta.interrupt;
        match k {
            RunKind::Job => {
                if self.is_seen(id, msg_id) {
                    return Ok(());
                }
                let j = self
                    .job
                    .as_ref()
                    .ok_or_else(|| SdkA2AError::task_not_found(id))?;
                let row = JobMetadata::resolve(&j.config.state_root, id)
                    .map_err(|_| SdkA2AError::task_not_found(id))?;
                if row.status == Some(JobStatus::Killed) {
                    return Err(SdkA2AError::invalid_params(format!("job '{id}' was killed by the operator and cannot be resumed with a message")));
                }
                if !row.worktree_path.exists() {
                    return Err(SdkA2AError::task_not_found(id));
                }
                if int {
                    self.check_rate_limit(&self.slot(id))?;
                }
                self.enqueue(k, id, sender, text, msg_id, meta)?;
                self.mark_seen(id, msg_id);
                if int {
                    let res = self.escalate_job_interrupt(id);
                    if res.is_err() {
                        self.ensure_ladder(id);
                    }
                    return res;
                }
            }
            RunKind::Session => {
                let s = self
                    .session
                    .as_ref()
                    .ok_or_else(|| SdkA2AError::task_not_found(id))?;
                if !lock(&s.api.supervisor_state).sessions.contains_key(id) {
                    return Err(SdkA2AError::task_not_found(id));
                }
                if lock(&s.api.message_limits)
                    .record(id, sender, Instant::now())
                    .is_some()
                {
                    return Err(SdkA2AError::invalid_params(
                        "session message budget exhausted",
                    ));
                }
                self.enqueue(k, id, sender, text, msg_id, meta)?;
                if int {
                    lock(&self.interrupt_pending).insert(id.into());
                    let step = self.ladder_pass(id, k, true);
                    let empty = Inbox::new(s.inbox_dir(id)).uninjected_count() == 0;
                    if matches!(step, LadderStep::Interrupt | LadderStep::Injected) || empty {
                        lock(&self.interrupt_pending).remove(id);
                        if empty {
                            return Ok(());
                        }
                    }
                }
            }
        }
        self.ensure_ladder(id);
        Ok(())
    }
}

impl TaskBackend for RunA2A {
    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let k = self
            .resolve(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        self.target(k)
            .ok_or_else(|| A2AError::task_not_found(id))?
            .get_task(id)
    }

    fn list_tasks(
        &self,
        ctx: Option<&str>,
        st: Option<&TaskState>,
    ) -> Result<Vec<A2aTask>, A2AError> {
        let mut out = Vec::new();
        if let Some(s) = &self.session {
            out.extend(s.list_tasks(ctx, st)?);
        }
        if let Some(j) = &self.job {
            out.extend(j.list_tasks(ctx, st)?);
        }
        Ok(out)
    }

    fn cancel_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let k = self
            .resolve(id)
            .ok_or_else(|| A2AError::task_not_found(id))?;
        self.target(k)
            .ok_or_else(|| A2AError::task_not_found(id))?
            .cancel_task(id)
    }
}

impl MessageSink for Arc<RunA2A> {
    fn deliver_with_meta(
        &self,
        id: &str,
        sender: &str,
        text: &str,
        msg_id: &str,
        meta: DeliveryMeta,
    ) -> Result<(), SdkA2AError> {
        let k = self
            .resolve(id)
            .ok_or_else(|| SdkA2AError::task_not_found(id))?;
        self.deliver_to(k, id, sender, text, msg_id, meta)
    }
}

/// `POST /api/v1/a2a/deliver` handler shared by jobs-only, sessions-only, and dual-host agents.
pub async fn deliver(State(a2a): State<Arc<RunA2A>>, Json(req): Json<DeliverMessage>) -> Response {
    let Some(kind) = RunKind::parse(&req.to.kind, a2a.hosts) else {
        let (exp, host) = if a2a.hosts.sessions {
            ("session", "an orchestrator")
        } else {
            ("job", "a worker")
        };
        return err_resp(
            StatusCode::NOT_FOUND,
            "unknown_target",
            format!(
                "no such {exp} (kind '{}' is not served by {host})",
                req.to.kind
            ),
        );
    };
    let meta = DeliveryMeta {
        hop: req.hop,
        interrupt: false,
        ..Default::default()
    };
    match a2a.deliver_to(
        kind,
        &req.to.name,
        &req.from.address(),
        &req.framed(),
        &req.message_id,
        meta,
    ) {
        Ok(()) => (
            StatusCode::OK,
            Json(serde_json::json!({ "delivered": true, "delivery": "queued" })),
        )
            .into_response(),
        Err(e) if e.code == error_code::TASK_NOT_FOUND => err_resp(
            StatusCode::NOT_FOUND,
            "unknown_target",
            format!("no such {}", kind.noun()),
        ),
        Err(e) => err_resp(
            StatusCode::SERVICE_UNAVAILABLE,
            "target_unreachable",
            e.message,
        ),
    }
}

/// Builds the server-routed `POST /api/v1/a2a/deliver` router.
pub fn deliver_router(a2a: Arc<RunA2A>) -> Router {
    Router::new()
        .route("/api/v1/a2a/deliver", axum::routing::post(deliver))
        .with_state(a2a)
}
