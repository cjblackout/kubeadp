//! Job implementation of [`RunTarget`] for A2A task and message delivery.

use std::collections::{HashMap, VecDeque};
use std::path::PathBuf;
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};
use std::{fs, io::Write};

use a2a::{A2AError as SdkA2AError, Artifact, Part, TaskState};

use crate::core::a2a::delivery::{
    consult_wake_gate, record_wake, ApplyOutcome, LadderConfig, WakeDecision, WAKE_LINE,
};
use crate::core::a2a::inbox::{inbox_dir_for, now_unix, Inbox, QueuedMessage};
use crate::core::a2a::inject::join_framed;
use crate::core::a2a::sink::AgentSink;
use crate::core::a2a::{a2a_rate_limited, map_job_status, A2AError, A2aTask};
use crate::core::args::RetryArgs;
use crate::core::commands::{diff, kill, retry};
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobMetadata, JobStatus};
use crate::core::{a2a_live, git, run_creds};
use crate::engine::capability::InjectChannel;
use crate::engine::EngineRegistry;
use crate::run::a2a::{overlay_task_state, DeliveryCheck, RunTarget};

const SEEN_CACHE_CAP: usize = 4096;
const DIFF_CACHE_TTL: Duration = Duration::from_secs(30);

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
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

/// [`RunTarget`] backed by the job SQLite store, worktrees, and live stdin.
pub struct JobTarget {
    config: Arc<Config>,
    ladder: LadderConfig,
    diff_cache: Mutex<HashMap<String, (Instant, String)>>,
    seen: Mutex<VecDeque<String>>,
    last_interrupt: Mutex<HashMap<String, Instant>>,
}

impl JobTarget {
    pub fn new(config: Arc<Config>) -> Self {
        let ladder = LadderConfig {
            ack_secs: config.a2a_ack_secs,
            force_secs: config.a2a_force_secs,
            ttl_secs: config.a2a_inbox_ttl_secs,
        };
        Self {
            config,
            ladder,
            diff_cache: Mutex::new(HashMap::new()),
            seen: Mutex::new(VecDeque::new()),
            last_interrupt: Mutex::new(HashMap::new()),
        }
    }

    fn is_claude(m: &JobMetadata) -> bool {
        m.engine.as_deref() == Some("claude-code")
    }

    /// Antigravity (and unset engine) receives only `WAKE_LINE`; its hook collects the message.
    fn is_woken_by_hook(m: &JobMetadata) -> bool {
        !matches!(m.engine.as_deref(), Some("claude-code" | "opencode"))
    }

    fn is_seen(&self, id: &str, msg_id: &str) -> bool {
        let key = format!("{id}\0{msg_id}");
        lock(&self.seen).iter().any(|s| *s == key)
    }

    fn check_rate_limit(&self, id: &str) -> Result<(), SdkA2AError> {
        let min = self.config.a2a_interrupt_min_secs;
        if let (true, Some(last)) = (min > 0, lock(&self.last_interrupt).get(id).copied()) {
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
        overlay_task_state(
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
    fn kind(&self) -> &'static str {
        "job"
    }

    fn inbox_label(&self) -> &'static str {
        "run"
    }

    fn inbox_root(&self) -> PathBuf {
        self.config.state_root.clone()
    }

    fn contains(&self, id: &str) -> bool {
        JobMetadata::load(&self.config.state_root, id).is_ok()
    }

    fn get_task(&self, id: &str) -> Result<A2aTask, A2AError> {
        let m = JobMetadata::load(&self.config.state_root, id)
            .map_err(|_| A2AError::task_not_found(id))?;
        Ok(self.to_task(&m, true))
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
        let fresh = JobMetadata::load(&self.config.state_root, &m.job_id).unwrap_or(m);
        Ok(self.to_task(&fresh, true))
    }

    fn check_delivery(
        &self,
        id: &str,
        _sender: &str,
        msg_id: &str,
        interrupt: bool,
    ) -> Result<DeliveryCheck, SdkA2AError> {
        if self.is_seen(id, msg_id) {
            return Ok(DeliveryCheck::Duplicate);
        }
        let row = JobMetadata::resolve(&self.config.state_root, id)
            .map_err(|_| SdkA2AError::task_not_found(id))?;
        if row.status == Some(JobStatus::Killed) {
            return Err(SdkA2AError::invalid_params(format!(
                "job '{id}' was killed by the operator and cannot be resumed with a message"
            )));
        }
        if !row.worktree_path.exists() {
            return Err(SdkA2AError::task_not_found(id));
        }
        if interrupt {
            self.check_rate_limit(id)?;
        }
        Ok(DeliveryCheck::Accept)
    }

    fn after_enqueue(&self, id: &str, msg_id: &str) {
        let key = format!("{id}\0{msg_id}");
        let mut seen = lock(&self.seen);
        if seen.iter().any(|s| *s == key) {
            return;
        }
        seen.push_back(key);
        while seen.len() > SEEN_CACHE_CAP {
            seen.pop_front();
        }
    }

    fn immediate_interrupt(&self, id: &str, gate: &Mutex<()>) -> Option<Result<(), SdkA2AError>> {
        let res = (|| {
            let _gate = lock(gate);
            self.check_rate_limit(id)?;
            let m = JobMetadata::resolve(&self.config.state_root, id)
                .map_err(|_| SdkA2AError::task_not_found(id))?;
            let woken = Self::is_woken_by_hook(&m);
            let inbox = Inbox::with_ttl(self.inbox_dir(id), self.ladder.ttl_secs);
            let claimed = inbox.claim_for_resume();
            if claimed.is_empty() {
                return Ok(());
            }
            lock(&self.last_interrupt).insert(id.into(), Instant::now());
            let joined = join_framed(&claimed);
            let res = self.resume_with(
                &m,
                if woken { WAKE_LINE } else { &joined },
                Self::is_claude(&m),
            );
            for msg in &claimed {
                if !woken && res.is_ok() {
                    inbox.mark_injected(&msg.message_id, InjectChannel::Interrupt.as_str());
                } else {
                    inbox.release_claim(&msg.message_id);
                }
            }
            res
        })();
        Some(res)
    }
}
