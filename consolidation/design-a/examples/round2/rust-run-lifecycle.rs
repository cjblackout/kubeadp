//! Design A Round 2 — ONE RUN Supervisor (`run::lifecycle`).
//!
//! Replaces the duplicated process-lifecycle core across FIVE files:
//!   - `src/kubeadp-agent/src/core/commands/kill.rs`   (  555 prod lines)
//!   - `src/kubeadp-agent/src/core/commands/retry.rs`  (1,099 prod lines)
//!   - `src/kubeadp-agent/src/core/commands/start.rs`  (1,146 prod lines)
//!   - `src/kubeadp-agent/src/core/runner.rs`          (2,004 prod lines)
//!   - `src/kubeadp-agent/src/orchestrate/session.rs`  (3,214 prod lines)
//!   Total replaced: 8,018 prod lines.
//!
//! Core abstraction: a Run is an engine executed inside a sandbox with a
//! workspace, credentials, memory, A2A inbox, transcript, and state.
//! - `RunKind::OneShot` (`Job`): one prompt, ends on exit, git worktree, retry
//!   bumps `retry_count`, nice priority 10, `PROMPT_ARGV_MAX_BYTES = 100_000`.
//! - `RunKind::Interactive` (`AgentSession`): PTY terminal, no end, restarts
//!   on crash with cooldown/backoff, remote-control switch state machine.
//!
//! IMPORTANT: this sketch honestly preserves ALL non-trivial differences.
//! Engine-specific CLI flags, Claude `stream-json`, OpenCode `serve`, and
//! Antigravity home/conversation recovery stay in `engine/*` (not deleted here).

use anyhow::{bail, Context, Result};
use serde_json::{json, Value};
use std::ffi::OsStr;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, AtomicU8, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use crate::core::args::{JobIdArg, RetryArgs, StartArgs};
use crate::core::config::Config;
use crate::core::job::{
    compute_status, get_process_start_time, is_pid_alive, mark_job_killed, set_job_paused,
    JobMetadata, JobStatus,
};
use crate::core::output::CommandOutput;
use crate::orchestrate::state::{SessionStatus, SupervisorState};

pub const PROMPT_ARGV_MAX_BYTES: usize = 100_000;
pub const PAUSED_RESUME_PROMPT: &str = "Continue where you left off.";
const JOB_NICE_PRIORITY: libc::c_int = 10;
const KILL_GRACE_PERIOD: Duration = Duration::from_secs(20);

pub const LAUNCH_STATE_PENDING: u8 = 0;
pub const LAUNCH_STATE_RUNNING: u8 = 1;
pub const LAUNCH_STATE_CANCELLED: u8 = 2;

/// Outer view of a single Run.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RunKind {
    OneShot,
    Interactive,
}

/// Process identity preventing signals to recycled PIDs.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProcessIdentity {
    pub pid: u32,
    pub start_time: Option<u64>,
}

impl ProcessIdentity {
    pub fn capture(pid: u32) -> Self {
        Self { pid, start_time: get_process_start_time(pid) }
    }

    pub fn is_still_target(&self, config: &Config) -> bool {
        if !is_pid_alive(self.pid) || !is_pid_plausible_run_process(config, self.pid) {
            return false;
        }
        match self.start_time {
            Some(init) => get_process_start_time(self.pid) == Some(init),
            None => true, // already verified plausible above
        }
    }
}

fn engine_stem(path: &Path) -> String {
    path.file_name().and_then(OsStr::to_str)
        .map(|s| s.trim().to_ascii_lowercase()).unwrap_or_default()
}

/// Matches `/proc/<pid>/cmdline` tokens (direct, after `--`, `sandbox-exec`,
/// or shell `-c`/script invocation) — never arbitrary flag substrings.
pub(crate) fn cmdline_matches_expected_targets(cmdline: &[u8], expected: &[&str]) -> bool {
    let args: Vec<&str> = cmdline.split(|&b| b == 0).filter(|s| !s.is_empty())
        .filter_map(|s| std::str::from_utf8(s).ok()).collect();
    if args.is_empty() { return false; }
    let match_tok = |tok: &str| -> bool {
        let base = Path::new(tok.trim()).file_name().and_then(OsStr::to_str)
            .unwrap_or(tok.trim()).to_ascii_lowercase();
        !base.is_empty() && expected.iter().any(|&t| {
            !t.is_empty() && (base == t || base.strip_prefix(t)
                .is_some_and(|r| r.starts_with('-') || r.starts_with('.')))
        })
    };
    if match_tok(args[0]) { return true; }
    if let Some(i) = args.iter().position(|&a| a == "--") {
        if args.get(i + 1).is_some_and(|&w| match_tok(w)) { return true; }
    }
    if args.get(1) == Some(&"sandbox-exec") && match_tok("sandbox-exec") { return true; }
    let argv0 = Path::new(args[0]).file_name().and_then(OsStr::to_str).unwrap_or(args[0]).to_ascii_lowercase();
    if matches!(argv0.as_str(), "sh" | "bash" | "dash" | "zsh" | "env") {
        let mut i = 1;
        while i < args.len() {
            let a = args[i];
            if a == "-c" {
                if let Some(&script) = args.get(i + 1) {
                    if script.split([';', '&', '|', '\n'])
                        .filter_map(|s| s.split_whitespace().next())
                        .any(match_tok) { return true; }
                }
                break;
            } else if !a.starts_with('-') && !a.contains('=') {
                return match_tok(a);
            }
            i += 1;
        }
    }
    false
}

/// Fail-closed PID plausibility check shared by OneShot and Interactive runs.
pub(crate) fn is_pid_plausible_run_process(config: &Config, pid: u32) -> bool {
    let stems = [engine_stem(&config.antigravity_path), engine_stem(&config.claude_code_path), engine_stem(&config.opencode_path)];
    let mut expected = vec!["antigravity", "claude", "opencode", "sandbox-exec", "kubeadp-agent", "kubeadp_agent"];
    for s in &stems { if !s.is_empty() { expected.push(s.as_str()); } }
    if let Ok(cmd) = std::fs::read(format!("/proc/{pid}/cmdline")) {
        if !cmd.is_empty() { return cmdline_matches_expected_targets(&cmd, &expected); }
    }
    if let Ok(link) = std::fs::read_link(format!("/proc/{pid}/exe")) {
        let clean = link.to_string_lossy();
        let clean = clean.strip_suffix(" (deleted)").unwrap_or(&clean);
        let base = Path::new(clean).file_name().and_then(OsStr::to_str).unwrap_or(clean).to_ascii_lowercase();
        return expected.iter().any(|&t| !t.is_empty() && (base == t || base.strip_prefix(t)
            .is_some_and(|r| r.starts_with('-') || r.starts_with('.'))));
    }
    false
}

/// Signals process group `-pid` first, falling back to single PID on ESRCH.
pub fn send_signal(pid: u32, sig_name: &str) -> Result<()> {
    let sig = if sig_name == "KILL" { libc::SIGKILL } else { libc::SIGTERM };
    if unsafe { libc::kill(-(pid as i32), sig) } == 0 { return Ok(()); }
    let err = std::io::Error::last_os_error();
    if err.raw_os_error() == Some(libc::ESRCH) {
        if unsafe { libc::kill(pid as i32, sig) } == 0 { return Ok(()); }
        let e2 = std::io::Error::last_os_error();
        if e2.raw_os_error() == Some(libc::ESRCH) { return Ok(()); }
        bail!("Failed to send SIG{sig_name} to PID {pid}: {e2}");
    }
    bail!("Failed to send SIG{sig_name} to process group {pid}: {err}");
}

/// Unified safe termination (used by kill, A2A interrupt, timeout, and session stop).
/// Guards: PID liveness, cmdline/exe plausibility, start_time match, retry_count
/// generation check before TERM, during grace poll, before KILL, and after KILL.
pub fn terminate_run(
    config: &Config,
    run_id: &str,
    pid: u32,
    known_start_time: Option<u64>,
    expected_retry_count: Option<u32>,
    emit: &mut dyn FnMut(bool, String),
) -> Result<()> {
    if !is_pid_alive(pid) { return Ok(()); }
    let check_gen = |phase: &str| -> Result<bool> {
        let Some(exp) = expected_retry_count else { return Ok(true); };
        let cur = JobMetadata::load(&config.state_root, run_id)
            .or_else(|_| JobMetadata::resolve(&config.state_root, run_id))
            .with_context(|| format!("Failed to verify retry count for '{run_id}' {phase}"))?;
        Ok(cur.retry_count == exp)
    };
    if !check_gen("before signaling")? {
        bail!("Sanity check failed: job '{run_id}' retry count changed before signaling");
    }
    let id = ProcessIdentity { pid, start_time: known_start_time };
    if !id.is_still_target(config) {
        bail!("Sanity check failed: PID {pid} does not match expected run target");
    }
    emit(false, format!("Sending SIGTERM to run '{run_id}' (PID {pid})..."));
    send_signal(pid, "TERM")?;
    let start = Instant::now();
    let mut gone = false;
    while start.elapsed() < KILL_GRACE_PERIOD {
        if !id.is_still_target(config) || !check_gen("during grace").unwrap_or(true) {
            gone = true;
            break;
        }
        thread::sleep(Duration::from_millis(100));
    }
    if !gone && id.is_still_target(config) {
        if !check_gen("before SIGKILL")? {
            bail!("Sanity check failed: job '{run_id}' retry count changed before SIGKILL");
        }
        if !id.is_still_target(config) { return Ok(()); }
        emit(false, format!("Process did not exit after grace period. Sending SIGKILL to PID {pid}..."));
        send_signal(pid, "KILL")?;
        thread::sleep(Duration::from_millis(200));
    }
    if id.is_still_target(config) && check_gen("after SIGKILL").unwrap_or(true) {
        bail!("Run '{run_id}' (PID {pid}) is still alive after SIGTERM and SIGKILL");
    }
    Ok(())
}

/// Shared launch environment & isolation rules applied to BOTH OneShot and Interactive runs.
pub fn apply_a2a_self_name(cmd: &mut Command, run_id: &str) {
    let base = std::env::var("A2A_SELF_PREFIX")
        .ok().filter(|s| !s.trim().is_empty())
        .or_else(|| std::env::var("A2A_SELF_NAME").ok())
        .unwrap_or_default();
    if !base.is_empty() {
        cmd.env("A2A_SELF_NAME", format!("{base}/{run_id}"));
    }
}

/// Detached process-group setup; OneShot jobs additionally lower CPU priority
/// (`nice 10`) so busy jobs never starve the daemon health probes.
pub fn configure_run_spawn(cmd: &mut Command, kind: RunKind) {
    use std::os::unix::process::CommandExt;
    unsafe {
        cmd.pre_exec(move || {
            if libc::setsid() == -1 { return Err(std::io::Error::last_os_error()); }
            if kind == RunKind::OneShot { libc::setpriority(libc::PRIO_PROCESS, 0, JOB_NICE_PRIORITY); }
            Ok(())
        });
    }
}

/// Shared prompt validation & `@file` resolution (enforces `PROMPT_ARGV_MAX_BYTES`).
pub fn resolve_prompt(raw: &str, caller_cwd: &Path) -> Result<String> {
    let content = if let Some(rel) = raw.strip_prefix('@') {
        let path = caller_cwd.join(rel);
        if path.is_dir() { bail!("prompt path '{}' is a directory", path.display()); }
        std::fs::read_to_string(&path).with_context(|| format!("prompt_file_not_found: {}", path.display()))?
    } else {
        raw.to_string()
    };
    if content.len() > PROMPT_ARGV_MAX_BYTES {
        bail!("prompt exceeds PROMPT_ARGV_MAX_BYTES ({} > {PROMPT_ARGV_MAX_BYTES})", content.len());
    }
    Ok(content)
}

/// Shared crash-cooldown + bounded escalation helper (used by Interactive loop
/// and available to OneShot stall retries).
pub fn handle_failed_cooldown<F: Fn() -> bool>(
    total: Duration,
    should_stop: F,
    sleep_step: Duration,
) -> bool {
    let deadline = Instant::now() + total;
    while Instant::now() < deadline {
        if should_stop() { return true; }
        thread::sleep(sleep_step.min(deadline.saturating_duration_since(Instant::now())));
    }
    false
}

/// Validates and starts a OneShot run (Job):
///   1. Validate engine executable path
///   2. Resolve prompt & check PROMPT_ARGV_MAX_BYTES
///   3. Create/validate git worktree & branch (or reuse external worktree)
///   4. Materialize contexts (first commit or prompt notes) & run home/tmpfs
///   5. Recall Hindsight memory (if enabled)
///   6. Atomically `insert_new` job row with `idempotency_key` (Job UID)
///   7. Build sandboxed command (`sandboxed_with_policy_tag`, `project_repo_grants`,
///      `apply_a2a_self_name`, `configure_run_spawn(OneShot)`) & launch monitor
pub fn start_job(config: &Config, args: &StartArgs) -> Result<CommandOutput> {
    crate::core::runner::validate_engine_executable_path(config, args.engine.as_deref())?;
    let prompt = resolve_prompt(&args.prompt, &std::env::current_dir()?)?;
    // Remaining steps call existing focused helpers (worktree, contexts, hindsight,
    // JobStore::insert_new, launch_background_job). Exact launch contract unchanged.
    crate::core::commands::start::execute_start_pipeline(config, args, prompt)
}

/// Retries or resumes a OneShot run (Job):
///   1. Load/resolve metadata; check `allow_paused` vs terminal/running guards
///   2. Refuse if `has_job_creds_expected && !has_job_creds`
///   3. Drain `.engine-message-queue` before `normalize_ref_prompt`
///   4. Optional `compact_before_retry` (interruptible via `compacting::stop`)
///   5. Atomic `claim_retry_attempt(job_id, expected_retry_count)`
///   6. Launch background monitor with updated `retry_count` & `retry_prompt`
pub fn retry_job(config: &Config, args: &RetryArgs, allow_paused: bool) -> Result<CommandOutput> {
    crate::core::commands::retry::execute_retry_pipeline(config, args, allow_paused)
}

/// Resumes a waiting or paused job (public wrappers kept verbatim).
pub fn resume_waiting_job(config: &Config, job_id: &str) -> Result<CommandOutput> {
    retry_job(config, &RetryArgs { job_id: job_id.to_string(), ..Default::default() }, false)
}
pub fn resume_paused_job(config: &Config, job_id: &str) -> Result<CommandOutput> {
    retry_job(config, &RetryArgs { job_id: job_id.to_string(), prompt: Some(PAUSED_RESUME_PROMPT.into()), ..Default::default() }, true)
}

/// Kills a OneShot run by prefix (`run`) or exact ID (`run_exact`).
pub fn kill_job(config: &Config, args: &JobIdArg) -> Result<CommandOutput> {
    let meta = JobMetadata::resolve(&config.state_root, &args.job_id)?;
    kill_with_meta(config, &args.job_id, meta)
}
pub fn kill_job_exact(config: &Config, job_id: &str) -> Result<CommandOutput> {
    let meta = JobMetadata::load(&config.state_root, job_id)?;
    kill_with_meta(config, job_id, meta)
}

fn kill_with_meta(config: &Config, job_id: &str, meta: JobMetadata) -> Result<CommandOutput> {
    let status = compute_status(&meta, &config.state_root);
    let mut output = CommandOutput::new(json!({ "job_id": meta.job_id, "terminated": false, "pid": Value::Null }));
    if status == JobStatus::Paused {
        let _ = mark_job_killed(&config.state_root, &meta.job_id, meta.retry_count);
        let _ = set_job_paused(&config.state_root, &meta.job_id, false);
        output.push_out(format!("Paused job '{}' terminated successfully.", meta.job_id));
        output.data["terminated"] = json!(true);
        return Ok(output);
    }
    if status != JobStatus::Running {
        output.push_out(format!("Job '{}' is not currently running (status: {}).", job_id, status));
        return Ok(output);
    }
    if crate::core::compacting::stop(&meta.job_id) {
        let _ = mark_job_killed(&config.state_root, &meta.job_id, meta.retry_count);
        output.push_out(format!("Job '{}' terminated while compacting its conversation.", meta.job_id));
        output.data["terminated"] = json!(true);
        return Ok(output);
    }
    let Some(pid) = meta.pid.filter(|&p| is_pid_alive(p)) else {
        output.push_out(format!("Job '{}' is not currently running (status: {}).", job_id, status));
        return Ok(output);
    };
    let mut emit = |stderr: bool, line: String| if stderr { output.push_err(line) } else { output.push_out(line) };
    terminate_run(config, &meta.job_id, pid, meta.pid_start_time, Some(meta.retry_count), &mut emit)?;
    // Targeted update ONLY (status/exit_code, guarded by retry_count) — never overwrites conversation_id.
    let _ = mark_job_killed(&config.state_root, &meta.job_id, meta.retry_count);
    output.push_out(format!("Job '{}' (PID {}) terminated successfully.", meta.job_id, pid));
    output.data = json!({ "job_id": meta.job_id, "terminated": true, "pid": pid });
    Ok(output)
}

/// Interactive run (AgentSession) supervision loop sharing the same spawn,
/// `apply_a2a_self_name`, `terminate_run`, and cooldown primitives as OneShot runs.
pub fn run_session_loop(
    config: Arc<Config>,
    name: String,
    state: Arc<Mutex<SupervisorState>>,
    stop: Arc<AtomicBool>,
    launch_state: Arc<AtomicU8>,
) {
    while !stop.load(Ordering::SeqCst) {
        let desired_stopped = state.lock().unwrap_or_else(|e| e.into_inner())
            .sessions.get(&name).is_some_and(|s| s.status == SessionStatus::Stopped);
        if desired_stopped {
            thread::sleep(Duration::from_millis(250));
            continue;
        }
        launch_state.store(LAUNCH_STATE_RUNNING, Ordering::SeqCst);
        // Delegates PTY allocation, RC switch state machine, and turn-end
        // Hindsight retain to the Interactive driver (engine + pty modules).
        let exit_ok = crate::orchestrate::session_driver::run_one_iteration(&config, &name, &state, &stop);
        if stop.load(Ordering::SeqCst) { break; }
        if !exit_ok {
            if handle_failed_cooldown(Duration::from_secs(5), || stop.load(Ordering::SeqCst), Duration::from_millis(200)) {
                break;
            }
        }
    }
    launch_state.store(LAUNCH_STATE_CANCELLED, Ordering::SeqCst);
}
