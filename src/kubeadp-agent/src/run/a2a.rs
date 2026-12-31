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

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::{a2a_router, AuthVerifier, WELL_KNOWN_AGENT_CARD_PATH};
    use crate::core::job::{get_process_start_time, open_state_db};
    use crate::orchestrate::config::SessionConfig;
    use crate::orchestrate::session_control::{SessionControl, SessionControlRegistry};
    use crate::orchestrate::session_log::SessionLogs;
    use crate::orchestrate::state::SupervisorState;
    use axum::body::Body;
    use axum::http::{HeaderMap, Request};
    use http_body_util::BodyExt;
    use tempfile::TempDir;
    use tower::ServiceExt;

    const CONV: &str = "550e8400-e29b-41d4-a716-446655440000";

    fn test_config(dir: &TempDir) -> Config {
        Config {
            state_root: dir.path().to_path_buf(),
            workspace_root: dir.path().to_path_buf(),
            ..Default::default()
        }
    }

    fn test_job_meta(id: &str, wt: PathBuf, status: JobStatus) -> JobMetadata {
        JobMetadata {
            job_id: id.into(),
            project: "test-proj".into(),
            prompt: "p".into(),
            resolved_prompt: "p".into(),
            model: Some("test-model".into()),
            effort: None,
            sandbox: false,
            mode: "accept-edits".into(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: wt,
            branch: format!("job/{id}"),
            base_ref: "main".into(),
            conversation_id: Some(CONV.into()),
            retry_count: 0,
            pid: (status == JobStatus::Running).then(std::process::id),
            pid_start_time: (status == JobStatus::Running)
                .then(|| get_process_start_time(std::process::id()))
                .flatten(),
            exit_code: match status {
                JobStatus::Done => Some(0),
                JobStatus::Running => None,
                JobStatus::Killed => Some(137),
                _ => Some(1),
            },
            status: Some(status),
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
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        }
    }

    fn save_job(cfg: &Config, id: &str, status: JobStatus, make_wt: bool) -> JobMetadata {
        let wt = cfg.workspace_root.join(id);
        if make_wt {
            fs::create_dir_all(&wt).unwrap();
        }
        let m = test_job_meta(id, wt, status);
        m.save(&cfg.state_root).unwrap();
        let log = JobMetadata::log_path(&cfg.state_root, id);
        if let Some(p) = log.parent() {
            let _ = fs::create_dir_all(p);
        }
        match status {
            JobStatus::Done => {
                let _ = fs::write(&log, r#"{"status":"SUCCESS","response":"Success result"}"#);
            }
            JobStatus::Failed => {
                let _ = fs::write(&log, r#"{"status":"ERROR","error":"Failed error"}"#);
            }
            _ => {}
        }
        m
    }

    fn resumable_done_job(tmp: &TempDir, id: &str, min_secs: u64) -> (Config, PathBuf) {
        let state_root = tmp.path().join("state");
        let wt = tmp.path().join("wt");
        let home = tmp.path().join("home");
        let cache = home.join(".gemini/antigravity-cli/cache");
        fs::create_dir_all(&wt).unwrap();
        fs::create_dir_all(&cache).unwrap();
        fs::write(
            cache.join("onboarding.json"),
            r#"{"onboardingComplete":true}"#,
        )
        .unwrap();
        let cfg = Config {
            state_root: state_root.clone(),
            home,
            workspace_root: tmp.path().join("ws"),
            repos_root: tmp.path().join("ws/.agent-repos"),
            antigravity_path: tmp.path().join("fake-antigravity"),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: PathBuf::from("opencode"),
            a2a_interrupt_min_secs: min_secs,
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&state_root).unwrap();
        let m = test_job_meta(id, wt.clone(), JobStatus::Done);
        m.save(&state_root).unwrap();
        let log = JobMetadata::log_path(&state_root, id);
        fs::create_dir_all(log.parent().unwrap()).unwrap();
        fs::write(&log, "{\"status\":\"SUCCESS\",\"response\":\"done ok\"}\n").unwrap();
        (cfg, wt)
    }

    fn write_fake_engine(bin: &Path, wt: &Path) {
        let script = format!(
            "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; head -n 1 > {stdin} 2>/dev/null; cat >/dev/null 2>&1; echo '{{\"status\":\"SUCCESS\",\"response\":\"ok\"}}'\n}}\n",
            argv = wt.join("argv.txt").display(),
            stdin = wt.join("stdin.txt").display(),
        );
        crate::core::spawn::write_executable_script(bin, &script).unwrap();
    }

    fn first_stdin_json(wt: &Path) -> Option<serde_json::Value> {
        let raw = fs::read_to_string(wt.join("stdin.txt")).unwrap_or_default();
        (!raw.trim().is_empty()).then(|| serde_json::from_str(raw.trim_end()).unwrap())
    }

    fn wait_for_log_and_stdin(log: &Path, wt: &Path) -> serde_json::Value {
        let deadline = Instant::now() + Duration::from_secs(20);
        loop {
            if fs::read_to_string(log)
                .unwrap_or_default()
                .contains("SUCCESS")
            {
                if let Some(v) = first_stdin_json(wt) {
                    return v;
                }
            }
            assert!(
                Instant::now() < deadline,
                "resumed turn never reached fake engine"
            );
            std::thread::sleep(Duration::from_millis(100));
        }
    }

    fn age_pending(inbox: &Inbox, secs: u64) {
        let now = now_unix();
        let _ = inbox.with_conn(|c| {
            c.execute(
                "UPDATE a2a_message SET queued_at=?1 WHERE run_id=?2 AND fake=?3 AND injected_at IS NULL",
                rusqlite::params![now.saturating_sub(secs), inbox.run_id(), i64::from(inbox.fake())],
            )
            .map_err(|e| e.to_string())?;
            Ok(())
        });
    }

    fn register_live_reader(
        cfg: &Config,
        id: &str,
        m: &JobMetadata,
        wt: &Path,
        frame: a2a_live::LiveFrame,
    ) -> std::process::Child {
        let out = wt.join("received.txt");
        let mut child = std::process::Command::new("/bin/sh")
            .arg("-c")
            .arg(format!("cat >> {}", out.display()))
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null())
            .spawn()
            .unwrap();
        let stdin = child.stdin.take().unwrap();
        a2a_live::register(
            id,
            std::process::id(),
            m.pid_start_time,
            stdin,
            JobMetadata::log_path(&cfg.state_root, id),
            frame,
        );
        child
    }

    fn test_session_cfg(name: &str) -> SessionConfig {
        SessionConfig {
            name: name.into(),
            workdir: PathBuf::from("/tmp"),
            session_id: "s1".into(),
            claude_code_binary: PathBuf::from("/bin/true"),
            claude_args: vec![],
            antigravity_binary: PathBuf::from("antigravity"),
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

    fn make_session_a2a(
        root: PathBuf,
        ladder: LadderConfig,
    ) -> (Arc<RunA2A>, Arc<SessionsApiState>) {
        let mut st = SupervisorState::new(100);
        for (name, status, reason) in [
            ("sess-1", SessionStatus::Running, None),
            ("sess-2", SessionStatus::Failed, Some("crashed")),
            ("sess-3", SessionStatus::Stopped, None),
        ] {
            let mut s = SessionState::new(name.into());
            s.status = status;
            s.last_exit_reason = reason.map(str::to_string);
            st.sessions.insert(name.into(), s);
        }
        let controls = SessionControlRegistry::new();
        controls.insert(Arc::new(SessionControl::new(test_session_cfg("sess-1"))));
        let api = SessionsApiState::new(
            Arc::new(Mutex::new(st)),
            controls,
            Arc::new(SessionLogs::from_env()),
        );
        let a2a = Arc::new(RunA2A::new(
            Arc::new(Config::default()),
            Hosts::SESSIONS,
            root,
            ladder,
            Some(Arc::clone(&api)),
        ));
        (a2a, api)
    }

    fn single_session_a2a(
        root: PathBuf,
        name: &str,
        status: SessionStatus,
        engine: Option<&str>,
        with_ctrl: bool,
        ladder: LadderConfig,
    ) -> (
        Arc<RunA2A>,
        Arc<SessionsApiState>,
        Option<Arc<SessionControl>>,
    ) {
        let mut st = SupervisorState::new(100);
        let mut s = SessionState::new(name.into());
        s.status = status;
        s.engine = engine.map(str::to_string);
        st.sessions.insert(name.into(), s);
        let controls = SessionControlRegistry::new();
        let ctrl = with_ctrl.then(|| {
            let c = Arc::new(SessionControl::new(test_session_cfg(name)));
            controls.insert(Arc::clone(&c));
            c
        });
        let api = SessionsApiState::new(
            Arc::new(Mutex::new(st)),
            controls,
            Arc::new(SessionLogs::from_env()),
        );
        let a2a = Arc::new(RunA2A::new(
            Arc::new(Config::default()),
            Hosts::SESSIONS,
            root,
            ladder,
            Some(Arc::clone(&api)),
        ));
        (a2a, api, ctrl)
    }

    async fn post_json(app: &Router, uri: &str, body: &str) -> (StatusCode, serde_json::Value) {
        let res = app
            .clone()
            .oneshot(
                Request::builder()
                    .method("POST")
                    .uri(uri)
                    .header("content-type", "application/json")
                    .body(Body::from(body.to_string()))
                    .unwrap(),
            )
            .await
            .unwrap();
        let status = res.status();
        let bytes = res.into_body().collect().await.unwrap().to_bytes();
        let json = serde_json::from_slice(&bytes).unwrap_or(serde_json::Value::Null);
        (status, json)
    }

    fn job_inbox(root: &Path, id: &str) -> Inbox {
        Inbox::new(inbox_dir_for(root, id))
    }

    // ---- Job backend tests ----------------------------------------------

    #[test]
    fn test_unknown_task_returns_not_found() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let a2a = RunA2A::for_jobs(cfg);
        assert_eq!(
            a2a.get_task("nonexistent").unwrap_err().code,
            "taskNotFound"
        );
    }

    #[test]
    fn test_state_mapping_and_get_task() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let a2a = RunA2A::for_jobs(cfg.clone());
        for (id, st, want, has_err) in [
            ("job-done", JobStatus::Done, TaskState::Completed, false),
            ("job-failed", JobStatus::Failed, TaskState::Failed, true),
            ("job-killed", JobStatus::Killed, TaskState::Canceled, false),
        ] {
            save_job(&cfg, id, st, false);
            let t = a2a.get_task(id).unwrap();
            assert_eq!(
                (
                    t.id.as_str(),
                    t.context_id.as_deref(),
                    t.state,
                    t.error.is_some()
                ),
                (id, Some(id), want, has_err)
            );
        }
    }

    #[test]
    fn test_list_tasks_and_filtering() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let a2a = RunA2A::for_jobs(cfg.clone());
        save_job(&cfg, "job1", JobStatus::Done, false);
        save_job(&cfg, "job2", JobStatus::Failed, false);
        assert_eq!(a2a.list_tasks(None, None).unwrap().len(), 2);
        assert_eq!(a2a.list_tasks(Some("job1"), None).unwrap()[0].id, "job1");
        assert_eq!(
            a2a.list_tasks(None, Some(&TaskState::Failed)).unwrap()[0].id,
            "job2"
        );
    }

    #[test]
    fn test_cancel_terminal_task_returns_not_cancelable() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        save_job(&cfg, "term-job", JobStatus::Done, false);
        assert_eq!(
            RunA2A::for_jobs(cfg)
                .cancel_task("term-job")
                .unwrap_err()
                .code,
            "taskNotCancelable"
        );
    }

    #[test]
    fn test_cancel_task_exact_match_only() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let a2a = RunA2A::for_jobs(cfg.clone());
        for id in ["job-prefix", "job-prefix-extra", "job%1", "job_1"] {
            save_job(&cfg, id, JobStatus::Done, false);
        }
        for (id, want) in [
            ("job-pre", "taskNotFound"),
            ("job-prefix", "taskNotCancelable"),
            ("job%", "taskNotFound"),
            ("job_", "taskNotFound"),
            ("job%1", "taskNotCancelable"),
            ("job_1", "taskNotCancelable"),
        ] {
            assert_eq!(a2a.cancel_task(id).unwrap_err().code, want, "{id}");
        }
    }

    #[test]
    fn test_artifacts_from_job_log() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let m = save_job(&cfg, "job-with-res", JobStatus::Done, false);
        fs::write(
            JobMetadata::log_path(&cfg.state_root, &m.job_id),
            r#"{"status":"SUCCESS","response":"Found the bug in file.rs"}"#,
        )
        .unwrap();
        let t = RunA2A::for_jobs(cfg).get_task("job-with-res").unwrap();
        assert_eq!(
            t.status_message.as_deref(),
            Some("Found the bug in file.rs")
        );
        let arts = t.artifacts.unwrap();
        assert_eq!(
            (
                arts.len(),
                arts[0].name.as_deref(),
                arts[0].parts[0].as_text()
            ),
            (1, Some("result.txt"), Some("Found the bug in file.rs"))
        );
    }

    #[test]
    fn test_artifact_of_an_opencode_job() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let mut m = save_job(&cfg, "job-opencode", JobStatus::Done, false);
        m.engine = Some("opencode".into());
        m.save(&cfg.state_root).unwrap();
        fs::write(
            JobMetadata::log_path(&cfg.state_root, &m.job_id),
            r#"{"type":"text","part":{"type":"text","text":"Found the bug"}}"#,
        )
        .unwrap();
        let t = RunA2A::for_jobs(cfg).get_task("job-opencode").unwrap();
        assert_eq!(t.status_message.as_deref(), Some("Found the bug"));
        assert_eq!(t.artifacts.unwrap().len(), 1);
    }

    #[test]
    fn test_diff_cache_skips_finished_jobs_and_refreshes_active() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let repo = tmp.path().join("repo");
        fs::create_dir_all(&repo).unwrap();
        for args in [
            vec!["init", "-b", "main"],
            vec!["config", "user.name", "Test"],
            vec!["config", "user.email", "test@test.com"],
        ] {
            assert!(std::process::Command::new("git")
                .current_dir(&repo)
                .args(args)
                .status()
                .unwrap()
                .success());
        }
        fs::write(repo.join("tracked.txt"), "v1\n").unwrap();
        assert!(std::process::Command::new("git")
            .current_dir(&repo)
            .args(["add", "tracked.txt"])
            .status()
            .unwrap()
            .success());
        assert!(std::process::Command::new("git")
            .current_dir(&repo)
            .args(["commit", "-m", "initial"])
            .status()
            .unwrap()
            .success());
        fs::write(repo.join("untracked.txt"), "new\n").unwrap();

        let done = test_job_meta("done-job", repo.clone(), JobStatus::Done);
        done.save(&cfg.state_root).unwrap();
        fs::create_dir_all(JobMetadata::log_dir(&cfg.state_root)).unwrap();
        let policy =
            crate::sandbox::SandboxPolicy::for_job("done-job", &repo, None, None, Some(vec![]));
        crate::sandbox::SandboxPolicy::write_policy_file(
            &policy,
            &git::job_policy_path(&cfg.state_root, "done-job"),
        )
        .unwrap();
        std::env::set_var(
            "KUBEADP_SANDBOX_LAUNCHER",
            git::test_support::agent_binary_for_tests(),
        );

        let a2a = RunA2A::for_jobs(cfg);
        assert_eq!(
            a2a.list_tasks(None, None)
                .unwrap()
                .iter()
                .find(|t| t.id == "done-job")
                .unwrap()
                .artifacts,
            None
        );
        let arts = a2a
            .get_task("done-job")
            .unwrap()
            .artifacts
            .expect("explicit request attaches diff");
        assert!(arts
            .iter()
            .any(|a| a.name.as_deref() == Some("changes.diff")));
    }

    #[tokio::test]
    async fn test_http_a2a_endpoints() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        save_job(&cfg, "job-http-1", JobStatus::Done, false);
        let model = A2aModel {
            name: "kubeadp-agent-worker-http-1".into(),
            description: "Test".into(),
            version: "0.1.0".into(),
            skills: vec![],
            url: "http://localhost:8002".into(),
        };
        let auth: AuthVerifier = Arc::new(|h: &HeaderMap| {
            h.get(axum::http::header::AUTHORIZATION)
                .and_then(|v| v.to_str().ok())
                == Some("Bearer http-token")
        });
        let app = a2a_router(model, Arc::new(RunA2A::for_jobs(cfg)), None, Some(auth));
        for (method, uri, auth_hdr, body, want) in [
            ("GET", WELL_KNOWN_AGENT_CARD_PATH, false, "", StatusCode::OK),
            ("GET", "/tasks/job-http-1", true, "", StatusCode::OK),
            ("GET", "/tasks/nonexistent", true, "", StatusCode::NOT_FOUND),
            ("POST", "/rpc", false, "{}", StatusCode::UNAUTHORIZED),
            (
                "POST",
                "/message:send",
                false,
                "{}",
                StatusCode::UNAUTHORIZED,
            ),
            ("POST", "/message:send", true, "{}", StatusCode::BAD_REQUEST),
        ] {
            let mut b = Request::builder().method(method).uri(uri);
            if auth_hdr {
                b = b.header("authorization", "Bearer http-token");
            }
            if !body.is_empty() {
                b = b.header("content-type", "application/json");
            }
            let res = app
                .clone()
                .oneshot(b.body(Body::from(body)).unwrap())
                .await
                .unwrap();
            assert_eq!(res.status(), want, "{method} {uri}");
        }
    }

    #[tokio::test]
    async fn test_server_routed_deliver() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        save_job(&cfg, "job-rcv", JobStatus::Running, true);
        let a2a = Arc::new(RunA2A::for_jobs(cfg));
        a2a.set_test_ladder_disabled(true);
        let app = deliver_router(a2a);
        let m1 = r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"session","name":"s-1"},"to":{"namespace":"default","agent":"worker-a","kind":"job","name":"job-rcv"},"contextId":"ctx-1","text":"hello","hop":0}"#;
        let (st, body) = post_json(&app, "/api/v1/a2a/deliver", m1).await;
        assert_eq!(
            (st, body["delivered"].as_bool(), body["delivery"].as_str()),
            (StatusCode::OK, Some(true), Some("queued"))
        );
        let inbox = job_inbox(tmp.path(), "job-rcv");
        let pending = inbox.pending();
        assert_eq!(pending.len(), 1);
        assert_eq!(pending[0].sender, "default/ag-1/session/s-1");
        assert!(pending[0]
            .framed
            .contains(") ---\nhello\n--- END CONTENT ("));
        let (st, _) = post_json(&app, "/api/v1/a2a/deliver", m1).await;
        assert_eq!((st, inbox.pending().len()), (StatusCode::OK, 1));
        for payload in [
            r#"{"messageId":"m-miss","from":{"kind":"session","name":"s-1"},"to":{"kind":"job","name":"no-such-job"},"text":"hi","hop":0}"#,
            r#"{"messageId":"m-sess","from":{"kind":"job","name":"job-1"},"to":{"kind":"session","name":"s-1"},"text":"hi","hop":0}"#,
        ] {
            let (st, body) = post_json(&app, "/api/v1/a2a/deliver", payload).await;
            assert_eq!(
                (st, body["code"].as_str()),
                (StatusCode::NOT_FOUND, Some("unknown_target"))
            );
        }
    }

    // ---- Job sink & ladder tests ----------------------------------------

    #[test]
    fn sink_validation_guards() {
        let tmp = TempDir::new().unwrap();
        let cfg = Config {
            state_root: tmp.path().join("state"),
            workspace_root: tmp.path().join("ws"),
            ..Default::default()
        };
        crate::core::job::ensure_state_store(&cfg.state_root).unwrap();
        save_job(&cfg, "killed", JobStatus::Killed, true);
        save_job(&cfg, "ghost", JobStatus::Done, false);
        let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
        // sink_unknown_job_returns_task_not_found
        assert_eq!(
            a2a.deliver_with_meta("nope", "s", "hi", "m1", DeliveryMeta::default())
                .unwrap_err()
                .code,
            error_code::TASK_NOT_FOUND
        );
        // sink_killed_job_is_never_woken
        let err = a2a
            .deliver_with_meta("killed", "s", "hi", "m1", DeliveryMeta::default())
            .unwrap_err();
        assert_eq!(err.code, error_code::INVALID_PARAMS);
        assert!(err.message.contains("killed"));
        // sink_worktree_gone_returns_task_not_found
        assert_eq!(
            a2a.deliver_with_meta("ghost", "s", "hi", "m1", DeliveryMeta::default())
                .unwrap_err()
                .code,
            error_code::TASK_NOT_FOUND
        );
    }

    #[test]
    fn sink_rate_limits_second_interrupt_within_interval() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = TempDir::new().unwrap();
        let (cfg, wt) = resumable_done_job(&tmp, "ratelimit", 3600);
        write_fake_engine(&cfg.antigravity_path, &wt);
        let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
        let int = DeliveryMeta {
            hop: 1,
            interrupt: true,
            ..Default::default()
        };
        assert!(a2a
            .deliver_with_meta("ratelimit", "s", "first", "m1", int.clone())
            .is_ok());
        let err = a2a
            .deliver_with_meta("ratelimit", "s", "second", "m2", int)
            .unwrap_err();
        assert_eq!(err.code, error_code::INVALID_PARAMS);
        assert!(err.message.contains("rate limit"));
        assert!(!a2a.is_seen("ratelimit", "m2"));
    }

    #[test]
    fn sink_applies_a_message_id_only_once_and_rejected_stays_retryable() {
        let tmp = TempDir::new().unwrap();
        let (cfg, wt) = resumable_done_job(&tmp, "idem", 0);
        write_fake_engine(&cfg.antigravity_path, &wt);
        let root = cfg.state_root.clone();
        let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
        // rejected_delivery_stays_retryable_under_the_same_message_id
        assert!(a2a
            .deliver_with_meta("ghost", "s", "hi", "m1", DeliveryMeta::default())
            .is_err());
        // sink_applies_a_message_id_only_once
        assert!(a2a
            .deliver_with_meta("idem", "s", "hi", "m1", DeliveryMeta::default())
            .is_ok());
        assert!(a2a
            .deliver_with_meta("idem", "s", "hi", "m1", DeliveryMeta::default())
            .is_ok());
        assert_eq!(job_inbox(&root, "idem").pending().len(), 1);
        assert_eq!(JobMetadata::load(&root, "idem").unwrap().retry_count, 0);
    }

    #[test]
    fn only_antigravity_is_woken_without_the_message() {
        let tmp = TempDir::new().unwrap();
        let mut m = test_job_meta("woken", tmp.path().into(), JobStatus::Done);
        for (eng, woken) in [
            (None, true),
            (Some("antigravity"), true),
            (Some("claude-code"), false),
            (Some("opencode"), false),
        ] {
            m.engine = eng.map(str::to_string);
            assert_eq!(JobTarget::is_woken_by_hook(&m), woken, "{eng:?}");
        }
    }

    #[test]
    fn ladder_resumes_done_antigravity_and_claude_jobs() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        // sink_deliver_queues_and_the_ladder_resumes_done_job_at_the_idle_turn
        // the_ladder_resumes_a_done_antigravity_job_with_a_wake_line
        for (id, claude) in [("agy-e2e", false), ("claude-e2e", true)] {
            let tmp = TempDir::new().unwrap();
            let (mut cfg, wt) = resumable_done_job(&tmp, id, 0);
            cfg.a2a_ack_secs = 300;
            if claude {
                cfg.claude_code_path = tmp.path().join("fake-claude");
                write_fake_engine(&cfg.claude_code_path, &wt);
                let mut m = JobMetadata::load(&cfg.state_root, id).unwrap();
                m.engine = Some("claude-code".into());
                m.save(&cfg.state_root).unwrap();
            } else {
                write_fake_engine(&cfg.antigravity_path, &wt);
            }
            let root = cfg.state_root.clone();
            let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
            a2a.set_test_ladder_disabled(true);
            a2a.deliver_with_meta(
                id,
                "other",
                "please fix the flake",
                "m1",
                DeliveryMeta::default(),
            )
            .unwrap();
            let inbox = job_inbox(&root, id);
            age_pending(&inbox, 301);
            assert_eq!(
                a2a.ladder_pass(id, RunKind::Job, false),
                LadderStep::IdleTurn
            );
            let after = JobMetadata::load(&root, id).unwrap();
            assert_eq!(after.retry_count, 1);
            assert_eq!(after.conversation_id.as_deref(), Some(CONV));
            let v = wait_for_log_and_stdin(&JobMetadata::log_path(&root, id), &wt);
            if claude {
                assert!(inbox.pending().is_empty());
                assert_eq!(v["type"], "user");
                assert_eq!(v["isSynthetic"], true);
                assert_eq!(v["parent_tool_use_id"], serde_json::Value::Null);
                assert!(v["message"]["content"]
                    .as_str()
                    .unwrap()
                    .contains("please fix the flake"));
            } else {
                assert_eq!(inbox.uninjected_count(), 1);
                assert_eq!(v["event"], "user");
                let c = v["message"]["content"].as_str().unwrap();
                assert!(c.starts_with(WAKE_LINE) && !c.contains("fix the flake"));
                assert_eq!(a2a.ladder_pass(id, RunKind::Job, false), LadderStep::Queued);
            }
        }
    }

    #[test]
    fn concurrent_ladder_passes_resume_exactly_once() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        for i in 0..20 {
            let tmp = TempDir::new().unwrap();
            let id = format!("concur-{i}");
            let (mut cfg, wt) = resumable_done_job(&tmp, &id, 0);
            cfg.a2a_ack_secs = 300;
            write_fake_engine(&cfg.antigravity_path, &wt);
            let root = cfg.state_root.clone();
            let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
            a2a.set_test_ladder_disabled(true);
            a2a.deliver_with_meta(&id, "selma", "fix flake", "cm1", DeliveryMeta::default())
                .unwrap();
            age_pending(&job_inbox(&root, &id), 301);
            let (a1, a2, j1, j2) = (Arc::clone(&a2a), Arc::clone(&a2a), id.clone(), id.clone());
            let t1 = std::thread::spawn(move || a1.ladder_pass(&j1, RunKind::Job, false));
            let t2 = std::thread::spawn(move || a2.ladder_pass(&j2, RunKind::Job, false));
            let _ = (t1.join().unwrap(), t2.join().unwrap());
            let after = JobMetadata::load(&root, &id).unwrap();
            assert_eq!(after.retry_count, 1, "iteration {i}");
            assert!(after
                .retry_prompt
                .as_deref()
                .is_some_and(|p| p.starts_with(WAKE_LINE)));
            assert_eq!(job_inbox(&root, &id).pending().len(), 1);
        }
    }

    #[test]
    fn ladder_expiry_late_kill_unblock_and_recover() {
        let tmp = TempDir::new().unwrap();
        let (mut cfg, wt) = resumable_done_job(&tmp, "exp", 0);
        cfg.a2a_ack_secs = 300;
        cfg.a2a_inbox_ttl_secs = 3600;
        write_fake_engine(&cfg.antigravity_path, &wt);
        let root = cfg.state_root.clone();
        test_job_meta("exp", wt.clone(), JobStatus::Running)
            .save(&root)
            .unwrap();
        let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg.clone())));
        a2a.set_test_ladder_disabled(true);
        // ladder_expires_the_sender_task_after_the_ttl & an_expired_message_is_removed_and_does_not_block_the_next_one
        a2a.deliver_with_meta("exp", "s", "first", "m1", DeliveryMeta::default())
            .unwrap();
        age_pending(&job_inbox(&root, "exp"), 900);
        assert_eq!(
            a2a.ladder_pass("exp", RunKind::Job, false),
            LadderStep::Queued
        );
        age_pending(&job_inbox(&root, "exp"), 3601);
        assert!(matches!(
            a2a.ladder_pass("exp", RunKind::Job, false),
            LadderStep::Expired { .. }
        ));
        assert_eq!(job_inbox(&root, "exp").uninjected_count(), 0);
        a2a.deliver_with_meta("exp", "s", "second", "m2", DeliveryMeta::default())
            .unwrap();
        assert_eq!(
            a2a.ladder_pass("exp", RunKind::Job, false),
            LadderStep::Queued
        );
        // ladder_never_wakes_a_job_killed_after_the_enqueue
        test_job_meta("latekill", wt.clone(), JobStatus::Done)
            .save(&root)
            .unwrap();
        a2a.deliver_with_meta("latekill", "s", "hi", "m1", DeliveryMeta::default())
            .unwrap();
        test_job_meta("latekill", wt.clone(), JobStatus::Killed)
            .save(&root)
            .unwrap();
        age_pending(&job_inbox(&root, "latekill"), 100);
        assert!(matches!(
            a2a.ladder_pass("latekill", RunKind::Job, false),
            LadderStep::Expired { .. }
        ));
        assert_eq!(JobMetadata::load(&root, "latekill").unwrap().retry_count, 0);
        // recover_pending_starts_a_watcher_for_messages_queued_before_a_restart
        test_job_meta("recover", wt, JobStatus::Running)
            .save(&root)
            .unwrap();
        job_inbox(&root, "recover")
            .enqueue(QueuedMessage {
                message_id: "m1".into(),
                sender: "s".into(),
                hop: 0,
                context_id: None,
                task_id: None,
                framed: "left over".into(),
                queued_at: now_unix(),
            })
            .unwrap();
        let rec = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
        assert!(!rec.ladders.is_active("recover"));
        rec.recover_pending();
        assert!(rec.ladders.is_active("recover"));
    }

    #[test]
    fn sink_live_delivery_claude_and_antigravity() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        a2a_live::with_isolated_live(|| {
            // sink_live_delivery_writes_to_running_stdin, _synthetic_line_for_a_claude_job, _wake_line_for_an_antigravity_job
            for (id, claude, frame) in [
                ("live-agy", false, a2a_live::LiveFrame::Antigravity),
                ("live-cc", true, a2a_live::LiveFrame::Claude),
            ] {
                let tmp = TempDir::new().unwrap();
                let wt = tmp.path().join("wt");
                fs::create_dir_all(&wt).unwrap();
                let cfg = Config {
                    state_root: tmp.path().join("state"),
                    workspace_root: tmp.path().join("ws"),
                    a2a_live_stdin: true,
                    a2a_ack_secs: 300,
                    ..Default::default()
                };
                crate::core::job::ensure_state_store(&cfg.state_root).unwrap();
                let mut m = test_job_meta(id, wt.clone(), JobStatus::Running);
                if claude {
                    m.engine = Some("claude-code".into());
                }
                m.save(&cfg.state_root).unwrap();
                let mut reader = register_live_reader(&cfg, id, &m, &wt, frame);
                let root = cfg.state_root.clone();
                let a2a = Arc::new(RunA2A::for_jobs(Arc::new(cfg)));
                a2a.set_test_ladder_disabled(true);
                a2a.deliver_with_meta(
                    id,
                    "peer",
                    "please live-deliver",
                    "m1",
                    DeliveryMeta::default(),
                )
                .unwrap();
                age_pending(&job_inbox(&root, id), 301);
                assert_eq!(
                    a2a.ladder_pass(id, RunKind::Job, false),
                    LadderStep::IdleTurn
                );
                let deadline = Instant::now() + Duration::from_secs(10);
                let needle = if claude {
                    "please live-deliver"
                } else {
                    WAKE_LINE
                };
                let out = loop {
                    let c = fs::read_to_string(wt.join("received.txt")).unwrap_or_default();
                    if c.contains(needle) {
                        break c;
                    }
                    assert!(Instant::now() < deadline, "live output missing: {c:?}");
                    std::thread::sleep(Duration::from_millis(50));
                };
                let v: serde_json::Value =
                    serde_json::from_str(out.lines().find(|l| l.contains(needle)).unwrap())
                        .unwrap();
                if claude {
                    assert_eq!(v["type"], "user");
                    assert_eq!(v["isSynthetic"], true);
                    assert_eq!(
                        v["message"]["content"].as_str(),
                        Some("please live-deliver")
                    );
                    assert!(job_inbox(&root, id).pending().is_empty());
                } else {
                    assert_eq!(v["event"], "user");
                    assert_eq!(v["message"]["content"].as_str(), Some(WAKE_LINE));
                    assert!(!out.contains("please live-deliver"));
                    assert_eq!(job_inbox(&root, id).uninjected_count(), 1);
                }
                assert_eq!(JobMetadata::load(&root, id).unwrap().retry_count, 0);
                let _ = reader.kill();
                let _ = reader.wait();
                a2a_live::close_for(id);
            }
        });
    }

    #[test]
    fn slot_bounds_and_enqueue_metadata() {
        let tmp = TempDir::new().unwrap();
        let a2a = RunA2A::for_jobs(Arc::new(test_config(&tmp)));
        // test_enqueue_preserves_context_and_task_ids
        let meta = DeliveryMeta {
            hop: 1,
            interrupt: false,
            context_id: Some("ctx-42".into()),
            task_id: Some("task-99".into()),
        };
        a2a.enqueue(RunKind::Job, "job1", "peer-a", "hello", "m-ctx", meta)
            .unwrap();
        let p = job_inbox(tmp.path(), "job1").pending();
        assert_eq!(
            (p.len(), p[0].context_id.as_deref(), p[0].task_id.as_deref()),
            (1, Some("ctx-42"), Some("task-99"))
        );
        // test_slot_map_does_not_evict_held_slot & slot_map_is_bounded_and_evicts_oldest_first
        let held = a2a.slot("held-job");
        for i in 0..(MAX_SLOTS + 50) {
            a2a.slot(&format!("j{i}"));
        }
        assert!(lock(&a2a.slots).len() <= MAX_SLOTS);
        assert!(!lock(&a2a.slots).contains_key("j0"));
        assert!(Arc::ptr_eq(&held, &a2a.slot("held-job")));
    }

    // ---- Session backend & ladder tests ---------------------------------

    #[test]
    fn test_map_session_status() {
        for (st, paused, want) in [
            (SessionStatus::Starting, false, TaskState::Working),
            (SessionStatus::Restarting, false, TaskState::Working),
            (SessionStatus::Running, false, TaskState::Working),
            (SessionStatus::Backoff, false, TaskState::Working),
            (SessionStatus::Stopped, false, TaskState::Completed),
            (SessionStatus::Stopped, true, TaskState::Canceled),
            (SessionStatus::Failed, false, TaskState::Failed),
            (SessionStatus::Failed, true, TaskState::Failed),
            (SessionStatus::StartBlocked, false, TaskState::Failed),
        ] {
            assert_eq!(map_session_status(st, paused), want, "{st:?}/{paused}");
        }
    }

    #[test]
    fn session_backend_get_list_cancel_and_claude_idle() {
        let tmp = TempDir::new().unwrap();
        let (a2a, api) = make_session_a2a(tmp.path().to_path_buf(), LadderConfig::default());
        // test_get_task_success_and_unknown
        assert_eq!(a2a.get_task("sess-1").unwrap().state, TaskState::Working);
        let t2 = a2a.get_task("sess-2").unwrap();
        assert_eq!(
            (t2.state, t2.error.as_deref()),
            (TaskState::Failed, Some("crashed"))
        );
        assert_eq!(
            a2a.get_task("nonexistent").unwrap_err().code,
            "taskNotFound"
        );
        // test_list_tasks_and_filtering
        let all = a2a.list_tasks(None, None).unwrap();
        assert_eq!(
            all.iter().map(|t| t.id.as_str()).collect::<Vec<_>>(),
            vec!["sess-1", "sess-2", "sess-3"]
        );
        assert_eq!(a2a.list_tasks(Some("sess-1"), None).unwrap().len(), 1);
        assert_eq!(
            a2a.list_tasks(None, Some(&TaskState::Working))
                .unwrap()
                .len(),
            1
        );
        assert_eq!(
            a2a.list_tasks(None, Some(&TaskState::Failed)).unwrap()[0].id,
            "sess-2"
        );
        // test_session_ladder_claude_idle_keeps_queued_for_the_waiter
        let mut cs = SessionState::new("sess-claude".into());
        cs.status = SessionStatus::Running;
        cs.engine = Some("claude-code".into());
        lock(&api.supervisor_state)
            .sessions
            .insert("sess-claude".into(), cs);
        let st_target = a2a.session.as_ref().unwrap();
        let claimed = [QueuedMessage {
            message_id: "m-c".into(),
            sender: "peer".into(),
            hop: 1,
            context_id: None,
            task_id: None,
            framed: "hi".into(),
            queued_at: now_unix(),
        }];
        assert!(st_target.is_idle("sess-claude"));
        assert_eq!(
            st_target.apply_idle_turn("sess-claude", &claimed),
            ApplyOutcome::Held
        );
        // test_cancel_task_success_and_unknown
        assert_eq!(a2a.cancel_task("unknown").unwrap_err().code, "taskNotFound");
        let cancelled = a2a.cancel_task("sess-1").unwrap();
        assert_eq!(cancelled.state, TaskState::Canceled);
        assert!(api
            .controls
            .get("sess-1")
            .unwrap()
            .paused
            .load(Ordering::SeqCst));
        assert_eq!(
            lock(&api.supervisor_state).sessions["sess-1"].status,
            SessionStatus::Stopped
        );
    }

    #[tokio::test]
    async fn session_http_card_auth_and_shared_rate_limiter() {
        let tmp = TempDir::new().unwrap();
        let (a2a, api) = make_session_a2a(tmp.path().to_path_buf(), LadderConfig::default());
        let pty = crate::orchestrate::pty::Pty::open().unwrap();
        lock(&api.controls.get("sess-1").unwrap().pty_input).put(pty.master);
        let model = crate::core::a2a::testenv::with_env(
            &[
                ("KUBEADP_A2A_NAME", None),
                ("A2A_SELF_NAME", Some("kubeadp-agent-orchestrator-test-1")),
                ("POD_NAME", None),
                ("HOSTNAME", None),
                ("KUBEADP_A2A_URL", None),
            ],
            || a2a.card_model("127.0.0.1:8002"),
        );
        // test_http_a2a_card_and_tasks
        let app = a2a_router(
            model.clone(),
            Arc::clone(&a2a),
            Some(Arc::clone(&a2a)),
            None,
        );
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
        let card: serde_json::Value =
            serde_json::from_slice(&res.into_body().collect().await.unwrap().to_bytes()).unwrap();
        assert_eq!(card["name"], "kubeadp-agent-orchestrator-test-1");
        assert_eq!(card["skills"][0]["id"], "session-message");
        assert_eq!(
            post_json(&app, "/tasks/sess-1:cancel", "{}").await.1["status"]["state"],
            "TASK_STATE_CANCELED"
        );
        // test_a2a_router_shares_rest_rate_limiter
        let send = |id: u32| {
            format!(
                r#"{{"message":{{"messageId":"m{id}","taskId":"sess-1","role":"ROLE_USER","parts":[{{"text":"hello"}}],"metadata":{{"a2a.sender":"noisy","a2a.hop":1}}}}}}"#
            )
        };
        assert_eq!(
            post_json(&app, "/message:send", &send(1)).await.0,
            StatusCode::OK
        );
        assert_eq!(lock(&api.message_limits).uses("sess-1", "noisy"), 1);
        {
            let mut lim = lock(&api.message_limits);
            while lim.uses("sess-1", "noisy") < sessions_api::MESSAGE_RATE_MAX {
                lim.record("sess-1", "noisy", Instant::now());
            }
        }
        let (st, body) = post_json(&app, "/message:send", &send(2)).await;
        assert_eq!(st, StatusCode::BAD_REQUEST);
        assert!(body.to_string().contains("budget exhausted"));
        // test_http_a2a_auth_enforced
        let auth: AuthVerifier = Arc::new(|h: &HeaderMap| {
            h.get(axum::http::header::AUTHORIZATION)
                .and_then(|v| v.to_str().ok())
                == Some("Bearer test-secret")
        });
        let authed = a2a_router(model, Arc::clone(&a2a), Some(a2a), Some(auth));
        assert_eq!(
            authed
                .clone()
                .oneshot(
                    Request::builder()
                        .uri(WELL_KNOWN_AGENT_CARD_PATH)
                        .body(Body::empty())
                        .unwrap()
                )
                .await
                .unwrap()
                .status(),
            StatusCode::OK
        );
        let unauth = authed
            .clone()
            .oneshot(
                Request::builder()
                    .uri("/tasks")
                    .body(Body::empty())
                    .unwrap(),
            )
            .await
            .unwrap();
        assert_eq!(unauth.status(), StatusCode::UNAUTHORIZED);
        assert_eq!(
            unauth
                .headers()
                .get(axum::http::header::WWW_AUTHENTICATE)
                .and_then(|v| v.to_str().ok()),
            Some("Bearer")
        );
        assert_eq!(
            authed
                .oneshot(
                    Request::builder()
                        .uri("/tasks")
                        .header("authorization", "Bearer test-secret")
                        .body(Body::empty())
                        .unwrap()
                )
                .await
                .unwrap()
                .status(),
            StatusCode::OK
        );
    }

    #[test]
    fn sink_backend_to_session_hook_sees_the_message() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let root_s = root.to_string_lossy().into_owned();
        let (inbox, dir) =
            crate::core::a2a::testenv::with_env(&[("AGENT_RUN_STATE_ROOT", Some(&root_s))], || {
                let (a2a, _, _) = single_session_a2a(
                    root.clone(),
                    "project-a",
                    SessionStatus::Running,
                    None,
                    false,
                    LadderConfig::default(),
                );
                a2a.deliver("project-a", "peer-agent", "hello from the sink", "msg-1")
                    .unwrap();
                let dir = inbox_dir_for(&root, "project-a");
                let inbox = Inbox::new(&dir);
                assert_eq!(inbox.pending().len(), 1);
                (inbox, dir)
            });
        let dir_s = dir.to_string_lossy().into_owned();
        let rc = crate::core::a2a::testenv::with_env(
            &[(crate::core::a2a::inbox::INBOX_ENV, Some(&dir_s))],
            || crate::core::a2a::inject::run_a2a_hook(&["PostToolUse".into()]),
        );
        assert_eq!(
            (rc, inbox.injected("msg-1"), inbox.pending().is_empty()),
            (0, true, true)
        );
    }

    #[test]
    fn interrupt_stays_queued_and_delivers_when_session_ready() {
        // interrupt_delivery_that_cannot_be_written_stays_queued
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let (a2a, _, _) = single_session_a2a(
            root.clone(),
            "project-a",
            SessionStatus::Running,
            None,
            false,
            LadderConfig::default(),
        );
        let int = DeliveryMeta {
            hop: 0,
            interrupt: true,
            ..Default::default()
        };
        a2a.deliver_with_meta("project-a", "peer", "urgent", "msg-1", int.clone())
            .unwrap();
        let inbox = job_inbox(&root, "project-a");
        assert!(!inbox.injected("msg-1") && inbox.uninjected_count() == 1);
        assert!(
            a2a.ladders.is_active("project-a")
                && lock(&a2a.interrupt_pending).contains("project-a")
        );

        // interrupt_queued_during_starting_delivers_on_interrupt_channel_when_ready
        let tmp2 = TempDir::new().unwrap();
        let root2 = tmp2.path().join("state-root");
        let ladder = LadderConfig {
            ack_secs: 3600,
            force_secs: 7200,
            ttl_secs: 14400,
        };
        let (a2a2, api2, ctrl) = single_session_a2a(
            root2.clone(),
            "project-a",
            SessionStatus::Starting,
            None,
            true,
            ladder,
        );
        a2a2.deliver_with_meta("project-a", "peer", "urgent-2", "msg-int-1", int)
            .unwrap();
        assert!(lock(&a2a2.interrupt_pending).contains("project-a"));
        let pty = crate::orchestrate::pty::Pty::open().unwrap();
        lock(&ctrl.as_ref().unwrap().pty_input).put(pty.master);
        lock(&api2.supervisor_state)
            .sessions
            .get_mut("project-a")
            .unwrap()
            .status = SessionStatus::Running;
        let inbox2 = job_inbox(&root2, "project-a");
        let deadline = Instant::now() + Duration::from_secs(3);
        while !inbox2.injected("msg-int-1") && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(50));
        }
        lock(&ctrl.unwrap().pty_input).take();
        assert!(inbox2.injected("msg-int-1"));
    }

    #[test]
    fn sanitize_synthetic_id_keeps_safe_chars_and_never_yields_empty() {
        assert_eq!(sanitize_synthetic_id("abc-123_XYZ"), "abc-123_XYZ");
        assert_eq!(sanitize_synthetic_id("a b/c:dé"), "abcd");
        assert_eq!(sanitize_synthetic_id("///"), "a2a");
    }

    struct MockServe {
        port: u16,
        seen: Arc<Mutex<Vec<(String, String)>>>,
    }

    impl MockServe {
        fn new() -> Self {
            let listener = std::net::TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, 0)).unwrap();
            let port = listener.local_addr().unwrap().port();
            let seen = Arc::new(Mutex::new(Vec::new()));
            let seen_c = Arc::clone(&seen);
            std::thread::spawn(move || {
                use std::io::{BufRead, Read};
                for stream in listener.incoming().flatten() {
                    let mut r = std::io::BufReader::new(stream.try_clone().unwrap());
                    let mut line = String::new();
                    let _ = r.read_line(&mut line);
                    let mut len = 0usize;
                    loop {
                        let mut h = String::new();
                        if r.read_line(&mut h).unwrap_or(0) == 0 || h == "\r\n" {
                            break;
                        }
                        if let Some(v) = h.to_ascii_lowercase().strip_prefix("content-length:") {
                            len = v.trim().parse().unwrap_or(0);
                        }
                    }
                    let mut body = vec![0u8; len];
                    let _ = r.read_exact(&mut body);
                    let body = String::from_utf8_lossy(&body).into_owned();
                    lock(&seen_c).push((line.clone(), body.clone()));
                    let path = line.split_whitespace().nth(1).unwrap_or("");
                    let resp = if path.ends_with("/synthetic") {
                        format!(r#"{{"data":{{"type":"synthetic","payload":{body}}}}}"#)
                    } else if path == "/api/session/active" {
                        "{}".into()
                    } else {
                        r#"{"data":{"id":"ses_test1"}}"#.into()
                    };
                    let mut w = stream;
                    let _ = write!(w, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resp}", resp.len());
                }
            });
            Self { port, seen }
        }
    }

    #[test]
    fn opencode_session_synthetic_and_cold_serve_cases() {
        // opencode_session_delivers_each_message_as_its_own_synthetic_not_a_user_message
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let mock = MockServe::new();
        crate::engine::opencode::serve::write_state(
            &crate::engine::opencode::serve::state_path(&root, "opencode-sess"),
            &crate::engine::opencode::serve::ServeState {
                port: mock.port,
                session_id: Some("ses_test1".into()),
                ready: true,
                password: None,
            },
        )
        .unwrap();
        let root_s = root.to_string_lossy().into_owned();
        let _env = crate::core::a2a::testenv::Guard::set(&[
            ("AGENT_RUN_STATE_ROOT", Some(&root_s)),
            ("AGENT_RUN_WORKSPACE_ROOT", Some(&root_s)),
        ]);
        let ladder = LadderConfig {
            ack_secs: 3600,
            force_secs: 7200,
            ttl_secs: 14400,
        };
        let (a2a, _, ctrl) = single_session_a2a(
            root.clone(),
            "opencode-sess",
            SessionStatus::Running,
            Some("opencode"),
            true,
            ladder,
        );
        lock(&ctrl.unwrap().pty_input).put(3);
        let int = DeliveryMeta {
            hop: 1,
            interrupt: true,
            ..Default::default()
        };
        a2a.deliver_with_meta("opencode-sess", "peer-a", "first", "m-1", int.clone())
            .unwrap();
        a2a.deliver_with_meta("opencode-sess", "peer-a", "second", "m-2", int.clone())
            .unwrap();
        let inbox = job_inbox(&root, "opencode-sess");
        let deadline = Instant::now() + Duration::from_secs(3);
        while (!inbox.injected("m-1") || !inbox.injected("m-2")) && Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(50));
        }
        assert!(inbox.injected("m-1") && inbox.injected("m-2"));
        let reqs = lock(&mock.seen).clone();
        assert!(!reqs.iter().any(|(l, _)| l.contains("/prompt")));
        let syn: Vec<_> = reqs
            .iter()
            .filter(|(l, _)| l.contains("/synthetic"))
            .collect();
        assert_eq!(syn.len(), 2);
        let v1: serde_json::Value = serde_json::from_str(&syn[0].1).unwrap();
        assert_eq!(
            (
                v1["id"].as_str(),
                v1["description"].as_str(),
                v1["text"].as_str()
            ),
            (
                Some("msg_m-1"),
                Some("A2A from peer-a (hop 1)"),
                Some("first")
            )
        );
        // opencode_session_with_no_serve_state_keeps_the_message_queued_not_user
        let (cold, _, _) = single_session_a2a(
            root.clone(),
            "opencode-cold",
            SessionStatus::Running,
            Some("opencode"),
            true,
            ladder,
        );
        cold.deliver_with_meta("opencode-cold", "peer-a", "cold", "m-cold-1", int)
            .unwrap();
        std::thread::sleep(Duration::from_millis(150));
        let ci = job_inbox(&root, "opencode-cold");
        assert!(!ci.injected("m-cold-1") && ci.uninjected_count() == 1);
    }

    #[tokio::test]
    async fn test_session_server_routed_deliver() {
        let tmp = TempDir::new().unwrap();
        let root = tmp.path().join("state-root");
        let (a2a, _, _) = single_session_a2a(
            root.clone(),
            "sess-1",
            SessionStatus::Running,
            None,
            false,
            LadderConfig::default(),
        );
        let app = deliver_router(a2a);
        let m1 = r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"job","name":"job-1"},"to":{"namespace":"default","agent":"orch-a","kind":"session","name":"sess-1"},"contextId":"ctx-1","text":"hello","hop":0}"#;
        let (st, body) = post_json(&app, "/api/v1/a2a/deliver", m1).await;
        assert_eq!(
            (st, body["delivered"].as_bool()),
            (StatusCode::OK, Some(true))
        );
        let inbox = job_inbox(&root, "sess-1");
        assert_eq!(inbox.pending().len(), 1);
        assert_eq!(inbox.pending()[0].sender, "default/ag-1/job/job-1");
        assert_eq!(
            post_json(&app, "/api/v1/a2a/deliver", m1).await.0,
            StatusCode::OK
        );
        assert_eq!(inbox.pending().len(), 1);
        for payload in [
            r#"{"messageId":"m-miss","from":{"kind":"job","name":"job-1"},"to":{"kind":"session","name":"no-such-session"},"text":"hi","hop":0}"#,
            r#"{"messageId":"m-job","from":{"kind":"session","name":"s-1"},"to":{"kind":"job","name":"job-1"},"text":"hi","hop":0}"#,
        ] {
            let (st, body) = post_json(&app, "/api/v1/a2a/deliver", payload).await;
            assert_eq!(
                (st, body["code"].as_str()),
                (StatusCode::NOT_FOUND, Some("unknown_target"))
            );
        }
    }
}
