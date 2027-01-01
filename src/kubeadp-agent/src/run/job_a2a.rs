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
use crate::core::args::{CompactFlag, RetryArgs};
use crate::core::commands::{diff, kill, retry};
use crate::core::config::Config;
use crate::core::job::{compute_status, list_jobs, JobMetadata, JobStatus};
use crate::core::{a2a_live, git, run_creds};
use crate::engine::capability::InjectChannel;
use crate::engine::EngineRegistry;
use crate::run::a2a::{overlay_task_state, DeliveryCheck, RunSlot, RunTarget};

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
        }
    }

    fn is_claude(m: &JobMetadata) -> bool {
        m.engine.as_deref() == Some("claude-code")
    }

    /// Whether the job's engine is OpenCode: its running turn has a private
    /// `opencode serve` child that stores A2A messages in the job's
    /// conversation (the serve-backed idle turn).
    fn is_opencode(m: &JobMetadata) -> bool {
        m.engine.as_deref() == Some("opencode")
    }

    /// Antigravity (and unset engine) receives only `WAKE_LINE`; its hook collects the message.
    fn is_woken_by_hook(m: &JobMetadata) -> bool {
        !matches!(m.engine.as_deref(), Some("claude-code" | "opencode"))
    }

    /// The serve-backed idle turn for a RUNNING opencode job: store every
    /// claimed message in the job's conversation through its private
    /// `opencode serve` child, oldest first, all-or-nothing. The synthetic id
    /// is stable per A2A message id (a 409 for the same id counts as
    /// delivered, so a repeated delivery is not added twice); the text is the
    /// framed text, unchanged; the metadata records the A2A source and
    /// identity. Any failure is `Held` (the shared ladder releases the claim;
    /// the next pass retries).
    fn store_via_serve(m: &JobMetadata, claimed: &[QueuedMessage]) -> ApplyOutcome {
        let Some(pid) = m.pid else {
            return ApplyOutcome::Held;
        };
        let messages = claimed
            .iter()
            .map(|q| {
                (
                    format!(
                        "msg_{}",
                        crate::core::a2a::inject::sanitize_synthetic_id(&q.message_id)
                    ),
                    q.framed.clone(),
                    format!("A2A from {} (hop {})", q.sender, q.hop),
                    serde_json::json!({
                        "source": "a2a",
                        "sender": q.sender,
                        "message_id": q.message_id,
                        "hop": q.hop,
                    }),
                )
            })
            .collect::<Vec<_>>();
        let stored = crate::engine::opencode::serve::job_conversation(
            pid as i32,
            m.conversation_id.as_deref(),
        )
        .and_then(|conversation| {
            crate::engine::opencode::serve::store_messages(&conversation, &messages)
        });
        match stored {
            Ok(()) => ApplyOutcome::Applied,
            Err(_) => ApplyOutcome::Held,
        }
    }

    fn is_seen(&self, id: &str, msg_id: &str) -> bool {
        let key = format!("{id}\0{msg_id}");
        lock(&self.seen).iter().any(|s| *s == key)
    }

    fn check_rate_limit(&self, slot: &RunSlot) -> Result<(), SdkA2AError> {
        let min = self.config.a2a_interrupt_min_secs;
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
        let status = compute_status(m, root);
        if let (true, Some(pid)) = (status == JobStatus::Running, m.pid) {
            let mut log_fn = |_stderr: bool, line: String| {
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
            // A job whose turn was interrupted is resumed as-is: its context is
            // preserved for the new turn and never compacted on the resume.
            compact_before_retry: if status == JobStatus::Interrupted {
                Some(CompactFlag::Off)
            } else {
                None
            },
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
                || Self::is_opencode(&m)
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
        // A RUNNING opencode job has no live stdin channel: its private serve
        // child stores the messages in the conversation (steered into the
        // running turn at its next model step, or starting the next one).
        if Self::is_opencode(&m) {
            return Self::store_via_serve(&m, claimed);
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
            let mut write_failed = false;
            let outcome = wake_gated(id, claimed, false, || {
                let ok = ch.deliver_line(WAKE_LINE, false).is_ok();
                if ok {
                    ch.touch();
                } else {
                    write_failed = true;
                }
                ok
            });
            if write_failed {
                a2a_live::close_for(id);
            }
            outcome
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
        slot: &RunSlot,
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
            self.check_rate_limit(slot)?;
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

    fn immediate_interrupt(&self, id: &str, slot: &RunSlot) -> Option<Result<(), SdkA2AError>> {
        let res = (|| {
            let _gate = lock(&slot.gate);
            self.check_rate_limit(slot)?;
            let m = JobMetadata::resolve(&self.config.state_root, id)
                .map_err(|_| SdkA2AError::task_not_found(id))?;
            let woken = Self::is_woken_by_hook(&m);
            let inbox = Inbox::with_ttl(self.inbox_dir(id), self.ladder.ttl_secs);
            let claimed = inbox.claim_for_resume();
            if claimed.is_empty() {
                return Ok(());
            }
            *lock(&slot.last_interrupt) = Some(Instant::now());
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

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::delivery::LadderStep;
    use crate::core::a2a::{
        a2a_router, A2aModel, AuthVerifier, DeliveryMeta, TaskBackend, WELL_KNOWN_AGENT_CARD_PATH,
    };
    use crate::core::job::{get_process_start_time, open_state_db};
    use crate::run::a2a::tests::post_json;
    use crate::run::a2a::{deliver_router, RunA2A};
    use a2a::error_code;
    use axum::body::Body;
    use axum::http::{HeaderMap, Request, StatusCode};
    use tempfile::TempDir;
    use tower::ServiceExt;

    const CONV: &str = "550e8400-e29b-41d4-a716-446655440000";

    fn test_config(dir: &TempDir) -> Config {
        Config {
            state_root: dir.path().into(),
            workspace_root: dir.path().into(),
            ..Default::default()
        }
    }

    fn test_meta(id: &str, wt: PathBuf, status: JobStatus) -> JobMetadata {
        JobMetadata {
            reason: None,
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
        let m = test_meta(id, wt, status);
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

    fn job_a2a(cfg: Arc<Config>) -> (Arc<RunA2A>, Arc<JobTarget>) {
        let t = Arc::new(JobTarget::new(cfg));
        let a2a = Arc::new(RunA2A::new(
            vec![Arc::clone(&t) as Arc<dyn RunTarget>],
            "a worker",
        ));
        (a2a, t)
    }

    fn resumable_done_job(tmp: &TempDir, id: &str, min_secs: u64) -> (Config, PathBuf) {
        let (state_root, wt, home) = (
            tmp.path().join("state"),
            tmp.path().join("wt"),
            tmp.path().join("home"),
        );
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
        test_meta(id, wt.clone(), JobStatus::Done)
            .save(&state_root)
            .unwrap();
        let log = JobMetadata::log_path(&state_root, id);
        fs::create_dir_all(log.parent().unwrap()).unwrap();
        fs::write(&log, "{\"status\":\"SUCCESS\",\"response\":\"done ok\"}\n").unwrap();
        (cfg, wt)
    }

    fn write_fake_engine(bin: &std::path::Path, wt: &std::path::Path) {
        let script = format!(
            "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; head -n 1 > {stdin} 2>/dev/null; cat >/dev/null 2>&1; echo '{{\"status\":\"SUCCESS\",\"response\":\"ok\"}}'\n}}\n",
            argv = wt.join("argv.txt").display(), stdin = wt.join("stdin.txt").display(),
        );
        crate::core::spawn::write_executable_script(bin, &script).unwrap();
    }

    fn wait_stdin_json(log: &std::path::Path, wt: &std::path::Path) -> serde_json::Value {
        let deadline = Instant::now() + Duration::from_secs(20);
        loop {
            if fs::read_to_string(log)
                .unwrap_or_default()
                .contains("SUCCESS")
            {
                let raw = fs::read_to_string(wt.join("stdin.txt")).unwrap_or_default();
                if !raw.trim().is_empty() {
                    return serde_json::from_str(raw.trim_end()).unwrap();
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
            ).map_err(|e| e.to_string())?;
            Ok(())
        });
    }

    #[test]
    fn test_unknown_task_returns_not_found() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        assert_eq!(
            job_a2a(cfg).0.get_task("nonexistent").unwrap_err().code,
            "taskNotFound"
        );
    }

    #[test]
    fn test_state_mapping_and_get_task() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let (a2a, _) = job_a2a(cfg.clone());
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
        let (a2a, _) = job_a2a(cfg.clone());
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
            job_a2a(cfg).0.cancel_task("term-job").unwrap_err().code,
            "taskNotCancelable"
        );
    }

    #[test]
    fn test_cancel_task_exact_match_only() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        let (a2a, _) = job_a2a(cfg.clone());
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
        let t = job_a2a(cfg).0.get_task("job-with-res").unwrap();
        let arts = t.artifacts.unwrap();
        assert_eq!(
            (
                t.status_message.as_deref(),
                arts.len(),
                arts[0].name.as_deref(),
                arts[0].parts[0].as_text()
            ),
            (
                Some("Found the bug in file.rs"),
                1,
                Some("result.txt"),
                Some("Found the bug in file.rs")
            )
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
        let t = job_a2a(cfg).0.get_task("job-opencode").unwrap();
        assert_eq!(
            (t.status_message.as_deref(), t.artifacts.unwrap().len()),
            (Some("Found the bug"), 1)
        );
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
        test_meta("done-job", repo.clone(), JobStatus::Done)
            .save(&cfg.state_root)
            .unwrap();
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
        let (a2a, _) = job_a2a(cfg);
        assert_eq!(
            a2a.list_tasks(None, None)
                .unwrap()
                .iter()
                .find(|t| t.id == "done-job")
                .unwrap()
                .artifacts,
            None
        );
        assert!(a2a
            .get_task("done-job")
            .unwrap()
            .artifacts
            .unwrap()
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
        let app = a2a_router(model, job_a2a(cfg).0, None, Some(auth));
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
            assert_eq!(
                app.clone()
                    .oneshot(b.body(Body::from(body)).unwrap())
                    .await
                    .unwrap()
                    .status(),
                want,
                "{method} {uri}"
            );
        }
    }

    #[tokio::test]
    async fn test_server_routed_deliver() {
        let tmp = TempDir::new().unwrap();
        let cfg = Arc::new(test_config(&tmp));
        open_state_db(&cfg.state_root).unwrap();
        save_job(&cfg, "job-rcv", JobStatus::Running, true);
        let (a2a, _) = job_a2a(cfg);
        a2a.set_test_ladder_disabled(true);
        let app = deliver_router(a2a);
        let m1 = r#"{"messageId":"m-1","from":{"namespace":"default","agent":"ag-1","kind":"session","name":"s-1"},"to":{"namespace":"default","agent":"worker-a","kind":"job","name":"job-rcv"},"contextId":"ctx-1","text":"hello","hop":0}"#;
        let (st, body) = post_json(&app, "/api/v1/a2a/deliver", m1).await;
        assert_eq!(
            (st, body["delivered"].as_bool(), body["delivery"].as_str()),
            (StatusCode::OK, Some(true), Some("queued"))
        );
        let inbox = Inbox::new(inbox_dir_for(tmp.path(), "job-rcv"));
        assert_eq!(inbox.pending().len(), 1);
        assert_eq!(inbox.pending()[0].sender, "default/ag-1/session/s-1");
        assert!(inbox.pending()[0]
            .framed
            .contains(") ---\nhello\n--- END CONTENT ("));
        assert_eq!(
            post_json(&app, "/api/v1/a2a/deliver", m1).await.0,
            StatusCode::OK
        );
        assert_eq!(inbox.pending().len(), 1);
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
        let (a2a, _) = job_a2a(Arc::new(cfg));
        assert_eq!(
            a2a.message_sink()
                .deliver_with_meta("nope", "s", "hi", "m1", DeliveryMeta::default())
                .unwrap_err()
                .code,
            error_code::TASK_NOT_FOUND
        );
        let err = a2a
            .message_sink()
            .deliver_with_meta("killed", "s", "hi", "m1", DeliveryMeta::default())
            .unwrap_err();
        assert_eq!(err.code, error_code::INVALID_PARAMS);
        assert!(err.message.contains("killed"));
        assert_eq!(
            a2a.message_sink()
                .deliver_with_meta("ghost", "s", "hi", "m1", DeliveryMeta::default())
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
        let (a2a, target) = job_a2a(Arc::new(cfg));
        let int = DeliveryMeta {
            hop: 1,
            interrupt: true,
            ..Default::default()
        };
        assert!(a2a
            .message_sink()
            .deliver_with_meta("ratelimit", "s", "first", "m1", int.clone())
            .is_ok());
        let err = a2a
            .message_sink()
            .deliver_with_meta("ratelimit", "s", "second", "m2", int)
            .unwrap_err();
        assert_eq!(err.code, error_code::INVALID_PARAMS);
        assert!(err.message.contains("rate limit"));
        assert!(!target.is_seen("ratelimit", "m2"));
    }

    #[test]
    fn sink_applies_a_message_id_only_once_and_rejected_stays_retryable() {
        let tmp = TempDir::new().unwrap();
        let (cfg, wt) = resumable_done_job(&tmp, "idem", 0);
        write_fake_engine(&cfg.antigravity_path, &wt);
        let root = cfg.state_root.clone();
        let (a2a, _) = job_a2a(Arc::new(cfg));
        assert!(a2a
            .message_sink()
            .deliver_with_meta("ghost", "s", "hi", "m1", DeliveryMeta::default())
            .is_err());
        assert!(a2a
            .message_sink()
            .deliver_with_meta("idem", "s", "hi", "m1", DeliveryMeta::default())
            .is_ok());
        assert!(a2a
            .message_sink()
            .deliver_with_meta("idem", "s", "hi", "m1", DeliveryMeta::default())
            .is_ok());
        assert_eq!(Inbox::new(inbox_dir_for(&root, "idem")).pending().len(), 1);
        assert_eq!(JobMetadata::load(&root, "idem").unwrap().retry_count, 0);
    }

    #[test]
    fn only_antigravity_is_woken_without_the_message() {
        let tmp = TempDir::new().unwrap();
        let mut m = test_meta("woken", tmp.path().into(), JobStatus::Done);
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
            let (a2a, target) = job_a2a(Arc::new(cfg));
            a2a.set_test_ladder_disabled(true);
            a2a.message_sink()
                .deliver_with_meta(
                    id,
                    "other",
                    "please fix the flake",
                    "m1",
                    DeliveryMeta::default(),
                )
                .unwrap();
            let inbox = Inbox::new(inbox_dir_for(&root, id));
            age_pending(&inbox, 301);
            assert_eq!(a2a.ladder_pass(&*target, id, false), LadderStep::IdleTurn);
            let after = JobMetadata::load(&root, id).unwrap();
            assert_eq!(
                (after.retry_count, after.conversation_id.as_deref()),
                (1, Some(CONV))
            );
            let v = wait_stdin_json(&JobMetadata::log_path(&root, id), &wt);
            if claude {
                assert!(inbox.pending().is_empty());
                assert_eq!(
                    (v["type"].as_str(), v["isSynthetic"].as_bool()),
                    (Some("user"), Some(true))
                );
                assert!(v["message"]["content"]
                    .as_str()
                    .unwrap()
                    .contains("please fix the flake"));
            } else {
                assert_eq!(inbox.uninjected_count(), 1);
                let c = v["message"]["content"].as_str().unwrap();
                assert!(c.starts_with(WAKE_LINE) && !c.contains("fix the flake"));
                assert_eq!(a2a.ladder_pass(&*target, id, false), LadderStep::Queued);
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
            let (a2a, target) = job_a2a(Arc::new(cfg));
            a2a.set_test_ladder_disabled(true);
            a2a.message_sink()
                .deliver_with_meta(&id, "selma", "fix flake", "cm1", DeliveryMeta::default())
                .unwrap();
            age_pending(&Inbox::new(inbox_dir_for(&root, &id)), 301);
            let (a1, a2, t1_, t2_, j1, j2) = (
                Arc::clone(&a2a),
                Arc::clone(&a2a),
                Arc::clone(&target),
                Arc::clone(&target),
                id.clone(),
                id.clone(),
            );
            let h1 = std::thread::spawn(move || a1.ladder_pass(&*t1_, &j1, false));
            let h2 = std::thread::spawn(move || a2.ladder_pass(&*t2_, &j2, false));
            let _ = (h1.join().unwrap(), h2.join().unwrap());
            let after = JobMetadata::load(&root, &id).unwrap();
            assert_eq!(after.retry_count, 1, "iteration {i}");
            assert!(after
                .retry_prompt
                .as_deref()
                .is_some_and(|p| p.starts_with(WAKE_LINE)));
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
        test_meta("exp", wt.clone(), JobStatus::Running)
            .save(&root)
            .unwrap();
        let (a2a, target) = job_a2a(Arc::new(cfg.clone()));
        a2a.set_test_ladder_disabled(true);
        a2a.message_sink()
            .deliver_with_meta("exp", "s", "first", "m1", DeliveryMeta::default())
            .unwrap();
        age_pending(&Inbox::new(inbox_dir_for(&root, "exp")), 900);
        assert_eq!(a2a.ladder_pass(&*target, "exp", false), LadderStep::Queued);
        age_pending(&Inbox::new(inbox_dir_for(&root, "exp")), 3601);
        assert!(matches!(
            a2a.ladder_pass(&*target, "exp", false),
            LadderStep::Expired { .. }
        ));
        assert_eq!(
            Inbox::new(inbox_dir_for(&root, "exp")).uninjected_count(),
            0
        );
        a2a.message_sink()
            .deliver_with_meta("exp", "s", "second", "m2", DeliveryMeta::default())
            .unwrap();
        assert_eq!(a2a.ladder_pass(&*target, "exp", false), LadderStep::Queued);
        test_meta("latekill", wt.clone(), JobStatus::Done)
            .save(&root)
            .unwrap();
        a2a.message_sink()
            .deliver_with_meta("latekill", "s", "hi", "m1", DeliveryMeta::default())
            .unwrap();
        test_meta("latekill", wt.clone(), JobStatus::Killed)
            .save(&root)
            .unwrap();
        age_pending(&Inbox::new(inbox_dir_for(&root, "latekill")), 100);
        assert!(matches!(
            a2a.ladder_pass(&*target, "latekill", false),
            LadderStep::Expired { .. }
        ));
        assert_eq!(JobMetadata::load(&root, "latekill").unwrap().retry_count, 0);
        test_meta("recover", wt, JobStatus::Running)
            .save(&root)
            .unwrap();
        Inbox::new(inbox_dir_for(&root, "recover"))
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
        let (rec, _) = job_a2a(Arc::new(cfg));
        rec.recover_pending();
        // Calling recover_pending succeeds without error and keeps the message queued.
        assert_eq!(
            Inbox::new(inbox_dir_for(&root, "recover")).uninjected_count(),
            1
        );
    }

    #[test]
    fn sink_live_delivery_claude_and_antigravity() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        a2a_live::with_isolated_live(|| {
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
                let mut m = test_meta(id, wt.clone(), JobStatus::Running);
                if claude {
                    m.engine = Some("claude-code".into());
                }
                m.save(&cfg.state_root).unwrap();
                let mut child = std::process::Command::new("/bin/sh")
                    .arg("-c")
                    .arg(format!("cat >> {}", wt.join("received.txt").display()))
                    .stdin(std::process::Stdio::piped())
                    .stdout(std::process::Stdio::null())
                    .stderr(std::process::Stdio::null())
                    .spawn()
                    .unwrap();
                a2a_live::register(
                    id,
                    std::process::id(),
                    m.pid_start_time,
                    child.stdin.take().unwrap(),
                    JobMetadata::log_path(&cfg.state_root, id),
                    frame,
                );
                let root = cfg.state_root.clone();
                let (a2a, target) = job_a2a(Arc::new(cfg));
                a2a.set_test_ladder_disabled(true);
                a2a.message_sink()
                    .deliver_with_meta(
                        id,
                        "peer",
                        "please live-deliver",
                        "m1",
                        DeliveryMeta::default(),
                    )
                    .unwrap();
                age_pending(&Inbox::new(inbox_dir_for(&root, id)), 301);
                assert_eq!(a2a.ladder_pass(&*target, id, false), LadderStep::IdleTurn);
                let needle = if claude {
                    "please live-deliver"
                } else {
                    WAKE_LINE
                };
                let deadline = Instant::now() + Duration::from_secs(10);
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
                    assert_eq!(
                        (v["type"].as_str(), v["isSynthetic"].as_bool()),
                        (Some("user"), Some(true))
                    );
                    assert!(Inbox::new(inbox_dir_for(&root, id)).pending().is_empty());
                } else {
                    assert_eq!(
                        (v["event"].as_str(), v["message"]["content"].as_str()),
                        (Some("user"), Some(WAKE_LINE))
                    );
                    assert!(!out.contains("please live-deliver"));
                    assert_eq!(Inbox::new(inbox_dir_for(&root, id)).uninjected_count(), 1);
                }
                assert_eq!(JobMetadata::load(&root, id).unwrap().retry_count, 0);
                let _ = child.kill();
                let _ = child.wait();
                a2a_live::close_for(id);
            }
        });
    }

    #[test]
    fn hook_woken_failed_live_write_closes_channel_and_gate_hold_keeps_it() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        a2a_live::with_isolated_live(|| {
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
            let claimed = [QueuedMessage {
                message_id: "m-wake".into(),
                sender: "peer".into(),
                hop: 0,
                context_id: None,
                task_id: None,
                framed: "hello".into(),
                queued_at: now_unix(),
            }];

            // 1. Broken pipe (closed reader): write fails -> channel closed, Held.
            let broken_id = "wake-broken";
            let m1 = test_meta(broken_id, wt.clone(), JobStatus::Running);
            m1.save(&cfg.state_root).unwrap();
            let mut dead_reader = std::process::Command::new("/bin/true")
                .stdin(std::process::Stdio::piped())
                .spawn()
                .unwrap();
            let dead_stdin = dead_reader.stdin.take().unwrap();
            let _ = dead_reader.wait();
            a2a_live::register(
                broken_id,
                std::process::id(),
                m1.pid_start_time,
                dead_stdin,
                JobMetadata::log_path(&cfg.state_root, broken_id),
                a2a_live::LiveFrame::Antigravity,
            );
            let (_, target) = job_a2a(Arc::new(cfg.clone()));
            assert_eq!(
                target.apply_idle_turn(broken_id, &claimed),
                ApplyOutcome::Held
            );
            assert!(
                a2a_live::lookup(broken_id).is_none(),
                "a failed wake-line write must close the broken live channel"
            );

            // 2. Wake gate Hold (cooldown active): channel MUST stay registered.
            let held_id = "wake-held";
            let m2 = test_meta(held_id, wt, JobStatus::Running);
            m2.save(&cfg.state_root).unwrap();
            let mut live_reader = std::process::Command::new("/bin/cat")
                .stdin(std::process::Stdio::piped())
                .stdout(std::process::Stdio::null())
                .spawn()
                .unwrap();
            a2a_live::register(
                held_id,
                std::process::id(),
                m2.pid_start_time,
                live_reader.stdin.take().unwrap(),
                JobMetadata::log_path(&cfg.state_root, held_id),
                a2a_live::LiveFrame::Antigravity,
            );
            assert_eq!(
                target.apply_idle_turn(held_id, &claimed),
                ApplyOutcome::HookAck
            );
            assert_eq!(
                target.apply_idle_turn(held_id, &claimed),
                ApplyOutcome::Held
            );
            assert!(
                a2a_live::lookup(held_id).is_some(),
                "a wake-gate Hold must keep the live channel open"
            );
            let _ = live_reader.kill();
            let _ = live_reader.wait();
            a2a_live::close_for(held_id);
        });
    }
}
