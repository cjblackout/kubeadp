use crate::orchestrate::backoff::{BackoffManager, CrashWindowTracker, SlideWindowBackoff};
use crate::orchestrate::config::{warn_if_symlink_workdir, SessionConfig, SupervisorConfig};
use crate::orchestrate::logging::{log_error, log_event};
use crate::orchestrate::pty::{
    kill_process_group_with_grace, poll_and_read_pty, spawn_in_pty, KillResult, Pty,
};
use crate::orchestrate::session_events::SessionEvents;
use crate::orchestrate::session_file::{
    classify_transcript, get_transcript_fingerprint, output_contains_resume_not_found,
    quarantine_corrupt_session_file, ResumeFailTracker, TranscriptStatus, RESUME_NOT_FOUND_ERROR,
};
use crate::orchestrate::session_log::SessionLogs;
use crate::orchestrate::state::{
    save_shared_state, save_supervisor_state, SessionState, SessionStatus, SupervisorState,
};

use std::os::unix::process::ExitStatusExt;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicBool, AtomicU32, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant, SystemTime};

/// Truncates the byte buffer to at most `max_bytes` then lossy-decodes to UTF-8,
/// replacing newlines with `\n`. Never panics on non-char boundaries.
pub fn format_tail_utf8_safe(buf: &[u8], max_bytes: usize) -> String {
    let slice = if buf.len() > max_bytes {
        &buf[buf.len() - max_bytes..]
    } else {
        buf
    };
    String::from_utf8_lossy(slice).replace('\n', "\\n")
}

/// Reduces a captured screen buffer to printable lowercase text: ANSI escape
/// sequences and control characters are removed so known exit-reason phrases
/// still match. Used only to *classify* a reason; the result is a fixed label,
/// never free text from the screen.
fn classify_clean_text(buf: &[u8]) -> String {
    let raw = String::from_utf8_lossy(buf);
    let stripped = crate::core::job::strip_ansi_escapes(&raw);
    stripped
        .chars()
        .filter(|c| *c == '\n' || !c.is_control())
        .collect::<String>()
        .to_lowercase()
}

/// The reason a process ended that was neither asked to stop nor given a reason
/// while it ran: the sign-in state, the API error the conversation of this run
/// stands at, then terminal lines in the form the engines print them. A clean
/// exit is never labelled by an error or a line. The result is a fixed label,
/// never text of the screen or the conversation.
fn classify_exit_reason(
    sign_in: Option<&str>,
    api_error: Option<&crate::engine::claude_code::transcript::TranscriptApiError>,
    exit_code: Option<i32>,
    clean_lines: &str,
) -> Option<String> {
    if sign_in == Some("not-logged-in") {
        return Some("sign-in required or expired".to_string());
    }
    if exit_code == Some(0) {
        return None;
    }
    if let Some(error) = api_error {
        return Some(match (error.status, error.error_kind.as_deref()) {
            (Some(429), _) | (None, Some("rate_limit")) => "usage limit reached".to_string(),
            (Some(status), _) => format!("provider error (status {status})"),
            (None, Some(kind)) => format!("provider error ({kind})"),
            (None, None) => "provider error".to_string(),
        });
    }
    classify_terminal_patterns(clean_lines)
}

/// Matches known engine-form terminal lines, each fired only when the phrase is
/// a whole line (or opens the line) — the form the engines print them — so a
/// phrase buried in conversation text never matches. The returned version
/// states that it came from the terminal.
fn classify_terminal_patterns(clean_lines: &str) -> Option<String> {
    for line in clean_lines.split('\n') {
        let line = line.trim();
        if line.is_empty() {
            continue;
        }
        if let Some(reason) = classify_terminal_line(line) {
            return Some(reason);
        }
    }
    None
}

/// Classifies a single whole terminal line against engine-form phrase tables.
fn classify_terminal_line(line: &str) -> Option<String> {
    let lower = line.trim().to_lowercase();
    let l = lower.as_str();
    if starts_with_any(
        l,
        &[
            "usage limit",
            "rate limit",
            "limit reached",
            "too many requests",
            "quota exceeded",
        ],
    ) {
        return Some(usage_limit_reason(l));
    }
    if starts_with_any(
        l,
        &[
            "provider error",
            "api error",
            "internal server error",
            "bad gateway",
        ],
    ) {
        return Some(match extract_http_status(l) {
            Some(s) => format!("provider error (status {s}) (from terminal)"),
            None => "provider error (from terminal)".to_string(),
        });
    }
    if starts_with_any(
        l,
        &[
            "network error",
            "connection refused",
            "connection reset",
            "timed out",
            "econnrefused",
            "could not connect",
        ],
    ) {
        return Some("network error (from terminal)".to_string());
    }
    if starts_with_any(
        l,
        &[
            "terms of service",
            "accept the terms",
            "please accept the terms",
            "first run",
            "setup required",
        ],
    ) {
        return Some("terms or first-start screen (from terminal)".to_string());
    }
    if starts_with_any(l, &["out of memory", "allocation failed", "killed by oom"]) {
        return Some("out of memory (from terminal)".to_string());
    }
    if starts_with_any(
        l,
        &[
            "invalid configuration",
            "configuration error",
            "invalid config",
            "misconfigured",
        ],
    ) {
        return Some("configuration error (from terminal)".to_string());
    }
    None
}

fn starts_with_any(line: &str, phrases: &[&str]) -> bool {
    phrases.iter().any(|p| line.starts_with(p))
}

/// Builds the usage-limit reason, carrying the reset/retry time when the engine
/// names one (for example "Rate limit exceeded, retry at 14:32").
fn usage_limit_reason(line: &str) -> String {
    match extract_reset_time(line) {
        Some(t) => format!("usage limit reached (resets at {t}) (from terminal)"),
        None => "usage limit reached (from terminal)".to_string(),
    }
}

/// Extracts a clock time (`H:MM` / `HH:MM`) the engine names for a rate limit.
fn extract_reset_time(line: &str) -> Option<String> {
    let chars: Vec<char> = line.chars().collect();
    let digit = |i: usize| chars.get(i).is_some_and(char::is_ascii_digit);
    let colon = (1..chars.len()).find(|&i| chars[i] == ':' && digit(i - 1) && digit(i + 1))?;
    let start = if colon > 1 && digit(colon - 2) {
        colon - 2
    } else {
        colon - 1
    };
    let end = (colon..chars.len())
        .find(|&i| i > colon && !digit(i))
        .unwrap_or(chars.len());
    Some(chars[start..end].iter().collect())
}

/// Extracts a 3-digit HTTP status that follows a status marker the engine
/// prints ("HTTP 429", "status 429", "API Error: 429") — never the first
/// 4xx/5xx number in arbitrary text.
fn extract_http_status(clean: &str) -> Option<String> {
    for marker in ["http", "status", "api error"] {
        if let Some(idx) = clean.find(marker) {
            let tail: Vec<char> = clean[idx + marker.len()..].chars().take(20).collect();
            if let Some(code) = find_status_code(&tail) {
                return Some(code);
            }
        }
    }
    None
}

/// Finds the first 3-or-4-digit status code group in a window, preferring a
/// 4xx/5xx (a real HTTP error) over an earlier 2xx/3xx code.
fn find_status_code(window: &[char]) -> Option<String> {
    let mut i = 0;
    let mut first: Option<String> = None;
    while i < window.len() {
        if !window[i].is_ascii_digit() {
            i += 1;
            continue;
        }
        let mut j = i;
        while j < window.len() && window[j].is_ascii_digit() {
            j += 1;
        }
        let digits: String = window[i..j].iter().collect();
        if digits.len() >= 3 {
            let code = &digits[..3];
            if code.starts_with('4') || code.starts_with('5') {
                return Some(code.to_string());
            }
            if first.is_none() {
                first = Some(code.to_string());
            }
        }
        i = j;
    }
    first
}

/// Ensures a session's working directory exists, creating it if missing.
/// Refuses unsafe paths (relative paths, `..` components, or `/`).
pub fn ensure_session_workdir(workdir: &Path) -> Result<(), String> {
    if !workdir.is_absolute() {
        return Err(format!(
            "refusing to create non-absolute session workdir '{}'",
            workdir.display()
        ));
    }
    if workdir
        .components()
        .any(|c| matches!(c, std::path::Component::ParentDir))
    {
        return Err(format!(
            "refusing to create session workdir with '..': '{}'",
            workdir.display()
        ));
    }
    if workdir.parent().is_none() {
        return Err("refusing to use '/' as session workdir".to_string());
    }
    if !workdir.exists() {
        std::fs::create_dir_all(workdir).map_err(|e| {
            format!(
                "failed to create session workdir '{}': {}",
                workdir.display(),
                e
            )
        })?;
    }
    Ok(())
}

/// The sandbox policy file the launch of a session reads.
fn launch_policy_path(session_id: &str) -> PathBuf {
    std::env::temp_dir().join(format!("session-policy-{session_id}.json"))
}

/// Removes the sandbox policy files of a deleted session.
pub(crate) fn remove_policy_files(state_root: &Path, session: &SessionConfig) {
    for path in [
        launch_policy_path(&session.session_id),
        crate::core::git::session_policy_path(state_root, &session.workdir),
    ] {
        let _ = std::fs::remove_file(path);
    }
}

pub fn run_session_loop(
    control: Arc<crate::orchestrate::session_control::SessionControl>,
    supervisor_config: SupervisorConfig,
    state_root: PathBuf,
    shared_state: Arc<Mutex<SupervisorState>>,
    shutdown: Arc<AtomicBool>,
    session_logs: Arc<SessionLogs>,
    events: SessionEvents,
) {
    // The session config is read from the control's shared slot at the start
    // of every iteration, so a live remote-control switch (which updates the
    // slot in place) is picked up by the next engine spawn without restarting
    // the session thread.
    let initial = control
        .config_slot
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .clone();
    // Fix #4: use SlideWindowBackoff for backoff computation.
    let mut swb = SlideWindowBackoff::new(
        initial.base_backoff_secs,
        initial.max_backoff_secs,
        initial.backoff_window_secs,
    );
    // Keep BackoffManager alive for compat (on_run_finished / PTY-eof path still uses it).
    let mut backoff_mgr = BackoffManager::new(
        initial.base_backoff_secs,
        initial.max_backoff_secs,
        initial.healthy_run_secs,
    );
    let mut crash_tracker = CrashWindowTracker::new(initial.max_crashes, initial.crash_window_secs);
    let mut restart_count: u32 = 0;
    let mut force_resume = false;
    let mut force_fresh_antigravity = false;
    let mut resume_fail_tracker = ResumeFailTracker::new();

    warn_if_symlink_workdir(&initial.name, &initial.workdir);

    let home = match std::env::var("HOME") {
        Ok(h) if !h.trim().is_empty() => PathBuf::from(h.trim()),
        _ => PathBuf::from("/home/coder"),
    };
    let cfg_path = home.join(".claude.json");
    let settings_path = home.join(".claude").join("settings.json");

    while !shutdown.load(Ordering::SeqCst) && !control.paused.load(Ordering::SeqCst) {
        let session = control
            .config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone();
        let pty_input = control.pty_input.clone();

        // Test-only trigger: simulate an unhandled thread termination
        #[cfg(feature = "test-hooks")]
        if let Ok(die_file) = std::env::var("CLAUDE_SUPERVISOR_TEST_THREAD_DIE") {
            let p = Path::new(&die_file);
            if p.exists() {
                let _ = std::fs::remove_file(p);
                log_event(
                    &session.name,
                    "Test trigger: exiting session thread immediately",
                );
                return;
            }
        }

        let child_pid_tracker = Arc::new(AtomicU32::new(0));
        let child_pid_clone = Arc::clone(&child_pid_tracker);
        // The child's process-identity anchor (`/proc/<pid>/stat` start
        // ticks), recorded fresh each attempt at spawn alongside the pid, so
        // the recovery/cooldown kill paths can tell the recorded child from
        // an unrelated process that later reused the PID (never signal a
        // recycled PID).
        let child_start_clone = Arc::clone(&control.child_start_tracker);
        let session_name = session.name.clone();

        let iteration_result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
            // Test-only trigger: simulate an unhandled panic in the session loop
            #[cfg(feature = "test-hooks")]
            if let Ok(panic_file) = std::env::var("CLAUDE_SUPERVISOR_TEST_PANIC_ONCE") {
                // The file names the session that panics; an empty file means
                // the first one that gets here.
                let p = Path::new(&panic_file);
                let wanted = std::fs::read_to_string(p).ok();
                if wanted.is_some_and(|w| w.trim().is_empty() || w.trim() == session.name) {
                    let _ = std::fs::remove_file(p);
                    panic!("test-induced intentional panic");
                }
            }

            run_session_iteration(
                &session,
                &supervisor_config,
                &state_root,
                &shared_state,
                &shutdown,
                &control.paused,
                &cfg_path,
                &settings_path,
                &mut swb,
                &mut backoff_mgr,
                &mut crash_tracker,
                &mut restart_count,
                &child_pid_clone,
                &child_start_clone,
                &session_logs,
                &mut force_resume,
                &mut force_fresh_antigravity,
                &mut resume_fail_tracker,
                &pty_input,
                &control.config_slot,
                &control.rc_switch,
                &events,
            )
        }));

        match iteration_result {
            Ok(should_continue) => {
                if !should_continue || shutdown.load(Ordering::SeqCst) {
                    break;
                }
            }
            Err(payload) => {
                let panic_msg = if let Some(s) = payload.downcast_ref::<&str>() {
                    s.to_string()
                } else if let Some(s) = payload.downcast_ref::<String>() {
                    s.clone()
                } else {
                    "unknown panic payload".to_string()
                };

                log_event(
                    &session_name,
                    &format!("Session loop caught panic: {}. Recovering...", panic_msg),
                );

                // Reclaim any PTY master fd stored before the panic so a closed
                // raw fd cannot remain published in `pty_input` during backoff.
                pty_input.lock().unwrap_or_else(|e| e.into_inner()).take();

                // Terminate child process group if child was running
                let pid = child_pid_tracker.load(Ordering::SeqCst);
                if pid > 0 {
                    let start_ticks = control.child_start_tracker.load(Ordering::SeqCst);
                    let start_time = (start_ticks > 0).then_some(start_ticks);
                    crate::orchestrate::pty::signal_process_group_if_target(
                        pid,
                        start_time,
                        libc::SIGKILL,
                    );
                    let mut status: libc::c_int = 0;
                    let _ = unsafe { libc::waitpid(pid as i32, &mut status, libc::WNOHANG) };
                }

                // Account as crash
                restart_count += 1;
                let now_epoch = SystemTime::now()
                    .duration_since(SystemTime::UNIX_EPOCH)
                    .map(|d| d.as_secs_f64())
                    .unwrap_or(0.0);
                let failed = crash_tracker.record_crash(now_epoch);

                // Release the lock before the write.
                {
                    let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                    if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                        sess_st.pid = None;
                        sess_st.restart_count = restart_count;
                        sess_st.last_exit_reason = Some(format!("panic: {}", panic_msg));
                        if failed {
                            sess_st.status = SessionStatus::Failed;
                        } else {
                            sess_st.status = SessionStatus::Backoff;
                        }
                    }
                }
                save_shared_state(&state_root, &shared_state);

                if failed {
                    events.record(
                        &session.name,
                        "failed",
                        &format!("session failed after {} crashes", restart_count),
                        &[],
                    );
                    // Fix #3: failed cooldown instead of sleeping forever.
                    handle_failed_cooldown(
                        &session,
                        &state_root,
                        &shared_state,
                        &shutdown,
                        &control.paused,
                        Some(&child_pid_tracker),
                        Some(&control.child_start_tracker),
                        &mut crash_tracker,
                        &mut restart_count,
                        None,
                    );
                    // After cooldown we resume supervising (break this match arm
                    // so the outer while loop continues).
                    continue;
                }

                // Fix #4: use sliding-window backoff.
                let backoff_duration = swb.record_restart_and_delay(now_epoch);
                log_event(
                    &session.name,
                    &format!(
                        "Backing off for {:.2}s before retry following panic...",
                        backoff_duration.as_secs_f64()
                    ),
                );
                let sleep_start = Instant::now();
                while sleep_start.elapsed() < backoff_duration {
                    if shutdown.load(Ordering::SeqCst) || control.paused.load(Ordering::SeqCst) {
                        break;
                    }
                    thread::sleep(Duration::from_millis(50));
                }
            }
        }
    }

    // On shutdown exit
    // Finalise session memory: save any still-open interrupted turn as a turn
    // of its own (disk-only, then a detached HTTP flush) before leaving. This
    // covers a stop, a deletion, a suspension and a SIGTERM within the grace
    // period. Idempotent with the delete-session and compaction paths. The
    // iteration's own turn state is not reachable from the supervisor loop;
    // session_end only finalises the sink's disk state and HTTP flush, so a
    // fresh (empty) turn state is sufficient here.
    #[cfg(feature = "a2a")]
    {
        let session = control
            .config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone();
        SessionMemorySink::from_session(
            &state_root,
            &session,
            Arc::new(TurnState::new()),
            events.clone(),
        )
        .session_end();
    }

    let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(sess_st) = st.sessions.get_mut(&initial.name) {
        if sess_st.status != SessionStatus::Failed {
            sess_st.status = SessionStatus::Stopped;
        }
    }
}

fn is_pid_alive_sys(pid: u32) -> bool {
    let mut status: libc::c_int = 0;
    let res = unsafe { libc::waitpid(pid as i32, &mut status, libc::WNOHANG) };
    if res > 0 {
        return false;
    }
    if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
        let ret = unsafe { libc::kill(pid as i32, 0) };
        if ret != 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ESRCH) {
            return false;
        }
        return true;
    }
    if res == 0 {
        return true;
    }
    false
}

#[allow(clippy::too_many_arguments)]
fn handle_failed_cooldown(
    session: &SessionConfig,
    state_root: &Path,
    shared_state: &Arc<Mutex<SupervisorState>>,
    shutdown: &Arc<AtomicBool>,
    paused: &Arc<AtomicBool>,
    child_pid_tracker: Option<&Arc<AtomicU32>>,
    child_start_tracker: Option<&Arc<AtomicU64>>,
    crash_tracker: &mut CrashWindowTracker,
    restart_count: &mut u32,
    stuck_pid: Option<u32>,
) {
    handle_failed_cooldown_custom(
        session,
        state_root,
        shared_state,
        shutdown,
        paused,
        child_pid_tracker,
        child_start_tracker,
        crash_tracker,
        restart_count,
        stuck_pid,
        is_pid_alive_sys,
    );
}

#[allow(clippy::too_many_arguments)]
pub fn handle_failed_cooldown_custom<F>(
    session: &SessionConfig,
    state_root: &Path,
    shared_state: &Arc<Mutex<SupervisorState>>,
    shutdown: &Arc<AtomicBool>,
    paused: &Arc<AtomicBool>,
    child_pid_tracker: Option<&Arc<AtomicU32>>,
    child_start_tracker: Option<&Arc<AtomicU64>>,
    crash_tracker: &mut CrashWindowTracker,
    restart_count: &mut u32,
    stuck_pid: Option<u32>,
    mut is_pid_alive_fn: F,
) where
    F: FnMut(u32) -> bool,
{
    let cooldown = Duration::from_secs_f64(session.failed_cooldown_secs.max(0.01));

    let crash_key = format!("session:crash:{}", session.name);
    let err_msg = if let Some(pid) = stuck_pid {
        format!("unkillable child pid {pid}")
    } else {
        format!(
            "exceeded {} crashes within {:.1}s",
            session.max_crashes, session.crash_window_secs
        )
    };
    crate::logging::fail_event(
        tracing::Level::ERROR,
        &crash_key,
        &crate::logging::FailureContext {
            component: "supervisor",
            session: Some(&session.name),
            msg: "session marked failed",
            ..Default::default()
        },
        "retry",
        &err_msg,
    );

    let cooldown_start = Instant::now();
    while cooldown_start.elapsed() < cooldown {
        if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
            return;
        }
        thread::sleep(Duration::from_millis(100));
    }

    if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
        return;
    }

    if let Some(pid) = stuck_pid {
        while is_pid_alive_fn(pid) {
            if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
                return;
            }
            thread::sleep(Duration::from_millis(200));
        }

        if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
            return;
        }

        if let Some(tracker) = child_pid_tracker {
            tracker.store(0, Ordering::SeqCst);
        }
        if let Some(start_tracker) = child_start_tracker {
            start_tracker.store(0, Ordering::SeqCst);
        }
        log_event(
            &session.name,
            &format!(
                "Stuck child pid {} has disappeared. Clearing crash tracker and resuming supervision.",
                pid
            ),
        );
    } else {
        log_event(
            &session.name,
            "Failed cooldown expired. Clearing crash tracker and resuming supervision.",
        );
    }

    crash_tracker.clear();
    *restart_count = 0;

    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.pid = None;
            sess_st.status = SessionStatus::Starting;
        }
    }
    save_shared_state(state_root, shared_state);
}

/// Bounded escalation helper:
/// Checks try_wait / waitpid. If still alive:
/// 1. Sends SIGTERM to child process group.
/// 2. Polls up to `kill_grace` with WNOHANG.
/// 3. If still alive: sends SIGKILL to child process group.
/// 4. Polls up to `kill_wait` with WNOHANG.
/// 5. If reaped: returns KillResult::Reaped.
/// 6. If not reaped within deadline: returns KillResult::Unkillable.
///
/// `start_time` is the process identity anchor recorded at spawn (see
/// [`crate::orchestrate::pty::is_same_process`]): before every signal the
/// PID is re-verified, so a recycled PID held by an unrelated process is
/// never signalled (the escalation signatures are unchanged in effect -- the
/// identity check only ever refuses to signal a PID that no longer belongs
/// to the child this `Child` handle describes).
pub fn bounded_child_escalation<F>(
    child_pid: u32,
    start_time: Option<u64>,
    child: &mut std::process::Child,
    kill_grace: Duration,
    kill_wait: Duration,
    mut waitpid_fn: F,
) -> KillResult
where
    F: FnMut(libc::pid_t, *mut libc::c_int, libc::c_int) -> libc::pid_t,
{
    let mut status: libc::c_int = 0;
    let res = waitpid_fn(child_pid as i32, &mut status, libc::WNOHANG);
    if res > 0 {
        let _ = child.try_wait();
        return KillResult::Reaped(Some(status));
    } else if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
        let _ = child.try_wait();
        return KillResult::Reaped(None);
    }

    let _ = crate::orchestrate::pty::signal_process_group_if_target(
        child_pid,
        start_time,
        libc::SIGTERM,
    );

    let start = Instant::now();
    let mut reaped = false;
    let mut exit_status = None;

    while start.elapsed() < kill_grace {
        let mut st: libc::c_int = 0;
        let res = waitpid_fn(child_pid as i32, &mut st, libc::WNOHANG);
        if res > 0 {
            exit_status = Some(st);
            reaped = true;
            break;
        } else if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
            reaped = true;
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }

    if !reaped {
        let _ = crate::orchestrate::pty::signal_process_group_if_target(
            child_pid,
            start_time,
            libc::SIGKILL,
        );
        let kill_start = Instant::now();
        while kill_start.elapsed() < kill_wait {
            let mut st: libc::c_int = 0;
            let res = waitpid_fn(child_pid as i32, &mut st, libc::WNOHANG);
            if res > 0 {
                exit_status = Some(st);
                reaped = true;
                break;
            } else if res < 0
                && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD)
            {
                reaped = true;
                break;
            }
            thread::sleep(Duration::from_millis(50));
        }
    }

    if reaped {
        let _ = child.try_wait();
        for _ in 0..1024 {
            let mut st: libc::c_int = 0;
            let res = waitpid_fn(-(child_pid as i32), &mut st, libc::WNOHANG);
            if res <= 0 {
                break;
            }
        }
        KillResult::Reaped(exit_status)
    } else {
        KillResult::Unkillable
    }
}

struct SessionIterationContext<'a> {
    session: &'a SessionConfig,
    state_root: &'a Path,
    shared_state: &'a Arc<Mutex<SupervisorState>>,
    shutdown: &'a Arc<AtomicBool>,
    paused: &'a Arc<AtomicBool>,
}

/// Resolves the engine a session must run on, enforcing engine isolation.
///
/// The session engine is ALWAYS the Agent's resolved engine, which the operator
/// passes as `AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE` (core config
/// `default_session_engine`). There is no per-session override and no silent
/// fallback to another engine (claude/antigravity/opencode): when the Agent's engine is
/// missing or empty this returns `Err` instead of defaulting, and an engine the
/// pod does not register is likewise rejected. Callers log the returned
/// `EngineError` and treat it as a spawn failure.
fn resolve_session_engine(
    core_config: &crate::core::config::Config,
) -> Result<std::sync::Arc<dyn crate::engine::Engine>, crate::engine::EngineError> {
    let agent_session_engine = core_config
        .default_session_engine
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty());
    let agent_session_engine = match agent_session_engine {
        Some(e) => e,
        None => {
            return Err(crate::engine::EngineError::Internal(
                "no Agent engine configured (AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE unset); \
                 a session always runs on its Agent's engine, never on a fallback"
                    .to_string(),
            ));
        }
    };
    let registry = crate::engine::EngineRegistry::with_builtin(core_config);
    registry.resolve(
        crate::engine::RunKind::Session,
        None,
        Some(agent_session_engine),
    )
}

/// Host-side session memory handler attached to a session's delivery socket.
/// Bank and turn sync come strictly from the session's own supervisor config
/// (`session.env`); URL and API key come from the supervisor's resolved config;
/// state root is the host's state root. Requests never supply any of these.
#[cfg(feature = "a2a")]
pub(crate) struct SessionMemorySink {
    state_root: PathBuf,
    session_id: String,
    bank: Option<String>,
    turn_sync_enabled: bool,
    /// Save at the end of the session what was not saved after a turn.
    save_at_end: bool,
    tag: Option<String>,
    url: Option<String>,
    api_key: Option<String>,
    turn_state: Arc<TurnState>,
    events: SessionEvents,
    /// Key of the turn that was started last: engines call their start hook
    /// before every model request of a turn.
    started_turn: Mutex<Option<String>>,
}

#[cfg(feature = "a2a")]
impl SessionMemorySink {
    pub(crate) fn from_session(
        state_root: &Path,
        session: &SessionConfig,
        turn_state: Arc<TurnState>,
        events: SessionEvents,
    ) -> Self {
        let value = |name: &str| {
            session
                .env
                .get(name)
                .map(|v| v.trim().to_string())
                .filter(|v| !v.is_empty())
        };
        let switch = |name: &str| {
            value(name).map(|v| matches!(v.to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
        };
        let turn_sync_enabled = switch("AGENT_RUN_HINDSIGHT_TURN_SYNC").unwrap_or(false);
        let save_at_end = switch("AGENT_RUN_HINDSIGHT_AUTO_RETAIN").unwrap_or(turn_sync_enabled);
        let bank = value("AGENT_RUN_HINDSIGHT_BANK");
        let tag = value("AGENT_RUN_HINDSIGHT_TAG");
        // The daemon puts the values of its config file into the environment
        // when it starts.
        let url = std::env::var("AGENT_RUN_HINDSIGHT_URL")
            .ok()
            .map(|v| v.trim().to_string())
            .filter(|v| !v.is_empty());
        let api_key = std::env::var("AGENT_RUN_HINDSIGHT_API_KEY")
            .ok()
            .map(|v| v.trim().to_string())
            .filter(|v| !v.is_empty());
        if (turn_sync_enabled || save_at_end) && bank.is_none() {
            tracing::warn!(
                component = "hindsight",
                session = %session.name,
                error = "no bank configured",
                action = "ignored",
                "session memory is enabled but no bank is configured; skipping session memory"
            );
        }
        Self {
            state_root: state_root.to_path_buf(),
            session_id: session.name.clone(),
            bank,
            turn_sync_enabled,
            save_at_end,
            tag,
            url,
            api_key,
            turn_state,
            events,
            started_turn: Mutex::new(None),
        }
    }

    /// Turns are recorded when they are saved after each turn or at the end.
    fn records_turns(&self) -> bool {
        self.turn_sync_enabled || self.save_at_end
    }

    #[cfg(test)]
    pub(crate) fn new_for_test(
        state_root: PathBuf,
        session_id: String,
        bank: Option<String>,
        turn_sync_enabled: bool,
        url: Option<String>,
        api_key: Option<String>,
        turn_state: Arc<TurnState>,
    ) -> Self {
        Self {
            state_root,
            session_id,
            bank,
            turn_sync_enabled,
            save_at_end: turn_sync_enabled,
            tag: None,
            url,
            api_key,
            turn_state,
            events: SessionEvents::disabled(),
            started_turn: Mutex::new(None),
        }
    }
}

#[cfg(feature = "a2a")]
impl crate::core::a2a::local_api::LocalMemorySink for SessionMemorySink {
    fn turn_start(&self, turn_key: Option<&str>, user_text: &str) -> Result<(), String> {
        // The turn start is noted regardless of the memory sync: the live
        // remote-control switch reads it.
        let known = {
            let mut started = self.started_turn.lock().unwrap_or_else(|e| e.into_inner());
            let known = turn_key.is_some() && started.as_deref() == turn_key;
            *started = turn_key.map(str::to_string);
            known
        };
        if !known {
            self.turn_state.note_turn_start();
            self.events
                .record(&self.session_id, "turn_started", "turn started", &[]);
        }
        if !self.records_turns() {
            return Ok(());
        }
        let Some(bank) = self.bank.as_deref() else {
            return Ok(());
        };
        let recorded = crate::orchestrate::hindsight::set_session_tag(
            &self.state_root,
            &self.session_id,
            bank,
            self.tag.as_deref(),
        )
        .and_then(|()| {
            crate::orchestrate::hindsight::on_session_turn_start(
                &self.state_root,
                &self.session_id,
                bank,
                true,
                Some(true),
                Some(true),
                turn_key,
                user_text,
            )
        });
        match recorded {
            Ok(()) => {
                crate::logging::succeeded(&format!("hindsight-turn-start:{}", self.session_id));
                Ok(())
            }
            Err(err) => {
                // Repeated failures are reported once until the save succeeds
                // again (see logging::fail_event).
                crate::logging::fail_event(
                    tracing::Level::WARN,
                    &format!("hindsight-turn-start:{}", self.session_id),
                    &crate::logging::FailureContext {
                        component: "hindsight",
                        session: Some(&self.session_id),
                        msg: "failed to record session turn (continuing)",
                        ..Default::default()
                    },
                    "degraded",
                    &err.to_string(),
                );
                Ok(())
            }
        }
    }

    fn turn_end(&self, turn_key: Option<&str>, assistant_text: &str) -> Result<(), String> {
        // The turn activity is noted regardless of the memory sync: the live
        // remote-control switch reads it.
        let duration_ms = self.turn_state.note_turn_end();
        self.events.record(
            &self.session_id,
            "turn_finished",
            "turn finished",
            &[("duration_ms", serde_json::json!(duration_ms))],
        );
        if !self.records_turns() || assistant_text.trim().is_empty() {
            return Ok(());
        }
        let Some(bank) = self.bank.as_deref() else {
            return Ok(());
        };
        match crate::orchestrate::hindsight::record_turn_end(
            &self.state_root,
            &self.session_id,
            bank,
            turn_key,
            assistant_text,
            self.turn_sync_enabled,
        ) {
            Ok(true) => {
                crate::logging::succeeded(&format!("hindsight-turn-end:{}", self.session_id));
                let state_root = self.state_root.clone();
                let session_id = self.session_id.clone();
                let bank = bank.to_string();
                let url = self.url.clone();
                let api_key = self.api_key.clone();
                let _ = std::thread::Builder::new()
                    .name(format!("hindsight-flush-{}", self.session_id))
                    .spawn(move || {
                        // Repeated failures are reported once until a save
                        // succeeds again (see logging::fail_event).
                        match crate::orchestrate::hindsight::flush_retain_queue_on_startup(
                            &state_root,
                            url.as_deref(),
                            api_key.as_deref(),
                        ) {
                            Ok(report) => {
                                if report.sent > 0 {
                                    crate::logging::succeeded(&format!(
                                        "hindsight-save:{}",
                                        session_id
                                    ));
                                }
                                if report.failed > 0 {
                                    crate::logging::fail_event(
                                        tracing::Level::WARN,
                                        &format!("hindsight-save:{}", session_id),
                                        &crate::logging::FailureContext {
                                            component: "hindsight",
                                            session: Some(&session_id),
                                            msg: "failed to flush session turn memory (continuing)",
                                            ..Default::default()
                                        },
                                        "degraded",
                                        &format!(
                                            "{} queued memory item(s) could not be saved (bank {bank})",
                                            report.failed
                                        ),
                                    );
                                }
                            }
                            Err(err) => {
                                crate::logging::fail_event(
                                    tracing::Level::WARN,
                                    &format!("hindsight-save:{}", session_id),
                                    &crate::logging::FailureContext {
                                        component: "hindsight",
                                        session: Some(&session_id),
                                        msg: "failed to flush session turn memory (continuing)",
                                        ..Default::default()
                                    },
                                    "degraded",
                                    &err.to_string(),
                                );
                            }
                        }
                    });
            }
            Ok(false) => {
                // The turn was not recorded (already saved); the queue is
                // unchanged, but a working sink means the failure episode, if
                // any, is over.
                crate::logging::succeeded(&format!("hindsight-turn-end:{}", self.session_id));
            }
            Err(err) => {
                crate::logging::fail_event(
                    tracing::Level::WARN,
                    &format!("hindsight-turn-end:{}", self.session_id),
                    &crate::logging::FailureContext {
                        component: "hindsight",
                        session: Some(&self.session_id),
                        msg: "failed to save session turn memory (continuing)",
                        ..Default::default()
                    },
                    "degraded",
                    &err.to_string(),
                );
            }
        }
        Ok(())
    }

    fn compaction(&self) -> Result<(), String> {
        self.events
            .record(&self.session_id, "compaction", "session compacted", &[]);
        self.session_compaction();
        Ok(())
    }
}

/// The activity of the engine's current turn, as the session observes it. A
/// turn starts with the engine's start hook (UserPromptSubmit, the
/// Antigravity pre-invocation hook, the delivery-socket turn-start) and ends
/// with its end hook; output in between is irrelevant — a terminal program
/// redraws its input line and echoes what is typed.
#[derive(Default)]
pub(crate) struct TurnState {
    turn_start_ms: AtomicU64,
    last_turn_end_ms: AtomicU64,
    last_output_ms: AtomicU64,
}

impl TurnState {
    pub(crate) fn new() -> Self {
        Self::default()
    }

    /// The engine produced output (the silence-fallback timestamp only; it
    /// does not mark a turn).
    pub(crate) fn note_output(&self) {
        self.last_output_ms.store(
            crate::orchestrate::state::now_epoch_millis(),
            Ordering::SeqCst,
        );
    }

    /// The engine reported the start of a turn (its start hook).
    #[cfg_attr(not(feature = "a2a"), allow(dead_code))]
    pub(crate) fn note_turn_start(&self) {
        self.turn_start_ms.store(
            crate::orchestrate::state::now_epoch_millis(),
            Ordering::SeqCst,
        );
    }

    /// The engine reported the end of its turn. Returns how long the turn took;
    /// `None` when no start was observed for it (a message of another agent).
    #[cfg_attr(not(feature = "a2a"), allow(dead_code))]
    pub(crate) fn note_turn_end(&self) -> Option<u64> {
        let now = crate::orchestrate::state::now_epoch_millis();
        let previous_end = self.last_turn_end_ms.swap(now, Ordering::SeqCst);
        let start = self.turn_start_ms.load(Ordering::SeqCst);
        (start > 0 && start >= previous_end).then(|| now.saturating_sub(start))
    }

    /// Whether a turn is active: a start was observed and no end after it.
    /// `None` before any turn start has been observed: the turn state is
    /// unknown and the caller falls back to output silence.
    pub(crate) fn turn_active(&self) -> Option<bool> {
        let start = self.turn_start_ms.load(Ordering::SeqCst);
        if start == 0 {
            return None;
        }
        Some(start > self.last_turn_end_ms.load(Ordering::SeqCst))
    }

    /// Whether the last output is at least `stale_ms` old (the silence
    /// fallback when no turn state has been observed).
    pub(crate) fn output_stale(&self, stale_ms: u64) -> bool {
        let out = self.last_output_ms.load(Ordering::SeqCst);
        out > 0 && crate::orchestrate::state::now_epoch_millis() - out >= stale_ms
    }
}

/// Phases of a live remote-control switch inside the session read loop.
enum RcSwitchPhase {
    /// No switch in progress.
    Idle,
    /// Wait (without a limit) for the end of the engine's turn, then send the
    /// engine's toggle command (from its observer) as terminal input.
    SendWhenQuiet { target_on: bool },
    /// The command was sent (or is not needed); wait for the new state.
    Await { deadline: Instant, target_on: bool },
    /// The engine did not react in time or reported an error: only the engine
    /// process is restarted, never in the middle of a turn (the conversation
    /// is resumed on the next spawn).
    Restart,
}

/// Configurable windows for the live switch: how long the engine may keep
/// producing output before it counts as quiet, and how long it may take to
/// react to the switch command.
fn rc_switch_durations() -> (f64, f64) {
    let quiet: f64 = std::env::var("KUBEADP_RC_QUIET_SECS")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(5.0);
    let timeout: f64 = std::env::var("KUBEADP_RC_SWITCH_TIMEOUT_SECS")
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(60.0);
    (quiet.max(0.5), timeout.max(1.0))
}

/// The switch phase for the current state and the requested target. A new
/// request re-evaluates from scratch, so a newer request wins over a
/// running switch.
fn rc_switch_decide(cur: &str, target_on: bool, detector_present: bool) -> RcSwitchPhase {
    let already = (cur == "On" && target_on) || (cur == "Off" && !target_on);
    if already {
        return RcSwitchPhase::Idle;
    }
    if cur == "Unavailable" {
        // The engine reported an error; a fresh start reports it again.
        return RcSwitchPhase::Restart;
    }
    if cur == "Pending" && !detector_present {
        if target_on {
            // The engine started without the flag; the next spawn starts
            // with it and reports the connection.
            return RcSwitchPhase::Restart;
        }
        // Not reporting is already off.
        return RcSwitchPhase::Idle;
    }
    if cur == "Pending" && target_on {
        // The engine started with remote control on; it reports the
        // connection (or an error) on its own.
        return RcSwitchPhase::Await {
            deadline: Instant::now() + Duration::from_secs_f64(rc_switch_durations().1),
            target_on,
        };
    }
    RcSwitchPhase::SendWhenQuiet { target_on }
}

#[cfg(feature = "a2a")]
impl SessionMemorySink {
    /// Finalises session memory when the session ends (stopped, deleted,
    /// suspended, or the daemon is SIGTERM'd within its grace period). The
    /// still-open interrupted turn is saved to the on-disk retain queue
    /// synchronously (fast, no network) so it survives the stop even if the
    /// process exits immediately after; the actual HTTP flush runs on a
    /// detached thread so a memory service that does not answer never delays
    /// the stop. Exactly once across stop/delete/suspend/end.
    pub fn session_end(&self) {
        if !self.records_turns() {
            return;
        }
        let Some(bank) = self.bank.as_deref() else {
            return;
        };
        if let Err(err) = crate::orchestrate::hindsight::on_session_end_save_open(
            &self.state_root,
            &self.session_id,
            bank,
            self.save_at_end,
        ) {
            tracing::warn!(
                component = "hindsight",
                session = %self.session_id,
                bank = %bank,
                error = %err,
                "failed to save interrupted session turn at end (continuing)"
            );
        }
        let state_root = self.state_root.clone();
        let url = self.url.clone();
        let api_key = self.api_key.clone();
        let session_id = self.session_id.clone();
        let _ = std::thread::Builder::new()
            .name(format!("hindsight-endflush-{session_id}"))
            .spawn(move || {
                if let Err(err) = crate::orchestrate::hindsight::flush_retain_queue_on_startup(
                    &state_root,
                    url.as_deref(),
                    api_key.as_deref(),
                ) {
                    tracing::warn!(
                        component = "hindsight",
                        session = %session_id,
                        error = %err,
                        "failed to flush retained session item at end (will be sent at next start)"
                    );
                }
            });
    }

    /// Finalises session memory on a native session compaction: enqueues and
    /// closes the open segment under the stable `<session>:<segment>` document
    /// id and clears the injected-memory IDs. Calls [`crate::orchestrate::hindsight::on_session_compaction`].
    ///
    /// This is the single call the native session-compaction path needs. It is
    /// invoked through [`LocalMemorySink::compaction`] whenever the run reports a
    /// session compaction over the delivery socket, whether the compaction was
    /// user-initiated or program-initiated (an `EngineEvent::Compaction` in the
    /// session's stream), for every engine.
    pub fn session_compaction(&self) {
        if !self.records_turns() {
            return;
        }
        let Some(bank) = self.bank.as_deref() else {
            return;
        };
        if let Err(err) = crate::orchestrate::hindsight::on_session_compaction(
            &self.state_root,
            &self.session_id,
            bank,
        ) {
            tracing::warn!(
                component = "hindsight",
                session = %self.session_id,
                bank = %bank,
                error = %err,
                "failed to finalise session memory on compaction (continuing)"
            );
        }
    }
}

/// How often a running Claude Code session inspects its transcript for
/// structured authentication errors and checks whether a newer agent sign-in
/// has arrived. The file exchange itself runs once per agent in
/// `daemon::spawn_shared_timers`.
fn sign_in_check_interval() -> Duration {
    if cfg!(test) {
        Duration::from_millis(50)
    } else {
        Duration::from_secs(3)
    }
}

/// How long the Remote Control of a session must be off before it counts as
/// lost and not as a short interruption.
fn remote_off_grace() -> Duration {
    if cfg!(test) {
        Duration::from_millis(100)
    } else {
        Duration::from_secs(30)
    }
}

/// Last sign-in generation that triggered an idle restart per session, so a
/// session is restarted at most once per new sign-in.
type SignInGen = (Option<u64>, u64, usize);
static SIGN_IN_RESTARTED_GEN: std::sync::LazyLock<
    Mutex<std::collections::HashMap<String, SignInGen>>,
> = std::sync::LazyLock::new(|| Mutex::new(std::collections::HashMap::new()));

/// Pure decision helper: should a running Claude Code session restart now?
///
/// Returns `true` only when all conditions hold:
/// - `is_claude` is `true`,
/// - a structured authentication error was recorded in the transcript with no
///   later successful answer, or the Remote Control of the process went off by
///   itself (`sign_in_lost`),
/// - the agent now holds a valid sign-in (`agent_gen = Some(cur)`),
/// - `cur` differs from the sign-in the process started with (`started_gen`),
/// - we have not already restarted this session for `cur` (`already_restarted`),
/// - the session has no running turn (`idle`).
pub(crate) fn should_restart_for_sign_in(
    is_claude: bool,
    sign_in_lost: bool,
    started_gen: Option<SignInGen>,
    agent_gen: Option<SignInGen>,
    already_restarted: Option<SignInGen>,
    idle: bool,
) -> bool {
    if !is_claude || !sign_in_lost || !idle {
        return false;
    }
    let Some(cur) = agent_gen else {
        return false;
    };
    if started_gen == Some(cur) || already_restarted == Some(cur) {
        return false;
    }
    true
}

/// The sign-in an Antigravity session works with, as a stamp that changes with
/// every new one: a key in its environment, the key or the sign-in of the agent.
fn antigravity_sign_in_generation(
    home: &Path,
    env: &std::collections::HashMap<String, String>,
) -> Option<SignInGen> {
    let from_env = ["GEMINI_API_KEY", "GOOGLE_API_KEY"]
        .iter()
        .any(|k| env.get(*k).is_some_and(|v| !v.trim().is_empty()));
    if from_env {
        return Some((None, 0, 0));
    }
    if let Some(key) = crate::engine::antigravity::read_antigravity_api_key(home) {
        return Some((None, 0, key.len()));
    }
    crate::core::run_home::ANTIGRAVITY_SIGN_IN
        .iter()
        .find_map(|rel| crate::core::run_home::sign_in_generation(home, rel))
}

/// Tells the log of a session why it has not started yet.
fn record_waiting(events: &SessionEvents, session: &str, reason: &str) {
    if reason == "not-logged-in" {
        events.record(
            session,
            "signed_out",
            "the session starts when the engine is signed in on the agent",
            &[],
        );
    } else {
        events.record(
            session,
            "error",
            "the engine is not available; the session waits for it",
            &[("reason", serde_json::json!(reason))],
        );
    }
}

/// Synchronises a session's sign-in copy with the agent home and propagates
/// any accepted renewal to all other running sessions and jobs of the agent.
fn take_back_sign_in(session: &SessionConfig, agent_home: &Path, state_root: &Path, home: &Path) {
    if let Err(e) = crate::core::run_home::sync_sign_in(
        agent_home,
        state_root,
        home,
        crate::core::run_home::SIGN_IN,
    ) {
        log_error(
            &session.name,
            "ignored",
            &format!("{e:#}"),
            "the renewed sign-in of the session is not used by the agent",
        );
    }
}

/// The home directory the session's engine would use without one of its own.
fn session_base_home(session: &SessionConfig) -> PathBuf {
    let own = session
        .env
        .get("HOME")
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
        .map(PathBuf::from);
    own.unwrap_or_else(|| {
        if session.sandbox {
            crate::core::config::Config::load()
                .map(|c| c.sandbox_home.clone())
                .unwrap_or_else(|_| PathBuf::from("/home/agent"))
        } else {
            std::env::var("HOME")
                .ok()
                .filter(|h| !h.trim().is_empty())
                .map(PathBuf::from)
                .unwrap_or_else(|| PathBuf::from("/home/agent"))
        }
    })
}

#[allow(clippy::too_many_arguments)]
fn run_session_iteration(
    session: &SessionConfig,
    supervisor_config: &SupervisorConfig,
    state_root: &Path,
    shared_state: &Arc<Mutex<SupervisorState>>,
    shutdown: &Arc<AtomicBool>,
    paused: &Arc<AtomicBool>,
    cfg_path: &Path,
    settings_path: &Path,
    swb: &mut SlideWindowBackoff,
    backoff_mgr: &mut BackoffManager,
    crash_tracker: &mut CrashWindowTracker,
    restart_count: &mut u32,
    child_pid_tracker: &Arc<AtomicU32>,
    child_start_tracker: &Arc<AtomicU64>,
    session_logs: &SessionLogs,
    force_resume: &mut bool,
    force_fresh_antigravity: &mut bool,
    resume_fail_tracker: &mut ResumeFailTracker,
    pty_input: &Arc<Mutex<crate::orchestrate::pty::PtyInput>>,
    config_slot: &Arc<Mutex<SessionConfig>>,
    rc_switch: &Arc<AtomicBool>,
    events: &SessionEvents,
) -> bool {
    let ctx = SessionIterationContext {
        session,
        state_root,
        shared_state,
        shutdown,
        paused,
    };

    // The engine this session runs on is ALWAYS the Agent's resolved engine:
    // there is no per-session override and no silent fallback to another
    // engine (engine isolation). The operator passes the Agent's engine as
    // `AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE` (core config
    // `default_session_engine`); this is the only source. It selects the
    // spawn args, the setup steps and the message-delivery format. claude is
    // the historical supervisor PTY path; antigravity uses its live stream-json mode
    // (`--print "" --input-format stream-json`) reading consecutive turns
    // from the PTY, supervised by the same crash/restart/backoff loop.
    let core_config = crate::core::config::Config::load().unwrap_or_default();
    let eng = match resolve_session_engine(&core_config) {
        Ok(e) => e,
        Err(e) => {
            log_error(
                &session.name,
                "retry",
                &e.to_string(),
                "failed to resolve the session engine",
            );
            events.record(
                &session.name,
                "error",
                &format!("failed to resolve the session engine: {e}"),
                &[],
            );
            handle_spawn_error(
                &ctx,
                swb,
                crash_tracker,
                restart_count,
                format!("engine-resolve-error: {}", e),
            );
            return true;
        }
    };
    let engine = eng.id();

    let effective_terms = core_config
        .engine_terms
        .as_ref()
        .or(supervisor_config.engine_terms.as_ref());

    // 1. Engine-specific session setup hooks (e.g. A2A hook wiring). Home
    // preparation itself runs uniformly through `eng.prepare_home` below.
    if let Err(e) = eng.prepare_session(session, cfg_path, settings_path) {
        log_error(
            &session.name,
            "retry",
            &e.to_string(),
            "failed to prepare the session configuration",
        );
    }

    // 2. Wait until engine is installed and ready
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        let sess_st = st
            .sessions
            .entry(session.name.clone())
            .or_insert_with(|| SessionState::new(session.name.clone()));
        if sess_st.engine.is_none() {
            // A session state created before engine selection (or by a path
            // that did not seed it) records the effective engine so the API
            // reports it and a restart keeps the engine stable (E5).
            sess_st.engine = Some(engine.clone());
        }
        sess_st.status = SessionStatus::Starting;
    }

    let set_health = |reason: &str| {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.last_health_result = Some(reason.to_string());
        }
    };
    let last_health = || {
        let st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(&session.name)
            .and_then(|s| s.last_health_result.clone())
    };
    let on_wait = |reason: &str| {
        // A session that is tried again waits for the same thing as before.
        if last_health().as_deref() != Some(reason) {
            record_waiting(events, &session.name, reason);
        }
        set_health(reason);
    };
    let (ready, health_reason) = eng.readiness(
        session,
        Duration::from_secs_f64(session.readiness_poll_secs),
        shutdown,
        paused,
        &on_wait,
    );
    if ready || health_reason == "paused" || health_reason == "shutdown" {
        set_health(&health_reason);
    } else {
        on_wait(&health_reason);
    }

    if !ready {
        // The program is missing: look again after the poll interval, not at once.
        let wait = Duration::from_secs_f64(session.readiness_poll_secs.max(1.0));
        let since = Instant::now();
        while since.elapsed() < wait {
            if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
                return false;
            }
            thread::sleep(Duration::from_millis(50));
        }
        return true;
    }

    // 2b. Materialise the instruction-file hierarchy (stream 6, design 6.1/6.2/6.3)
    // into the engine's witness files before spawning. FAIL-OPEN: on error, log
    // prominently and still start the session.
    //
    // Hierarchy (highest wins last): global -> per-session. The per-session
    // level is the session's private `instructions_file` when set (it takes
    // PRECEDENCE over the legacy `memory_file`), else
    // `<sessions-dir>/<name>.md`; the legacy `memory_file` keeps working
    // unchanged when the new per-session file is absent.
    {
        use crate::core::instructions::{self, ReadOutcome};
        // HOME as the run sees it: the value the (sandboxed or trusted)
        // session child inherits, so the witness files land where the engine
        // actually reads them. Sandboxed sessions run under the pod's
        // `sandbox_home` (default `/home/agent`); a trusted session inherits
        // the supervisor's HOME.
        let run_home = if !session.sandbox {
            std::env::var("HOME")
                .ok()
                .filter(|h| !h.trim().is_empty())
                .map(PathBuf::from)
                .unwrap_or_else(|| PathBuf::from("/home/agent"))
        } else {
            crate::core::config::Config::load()
                .map(|c| c.sandbox_home.clone())
                .unwrap_or_else(|_| PathBuf::from("/home/agent"))
        };

        let global = match instructions::read(&instructions::global_instructions_path()) {
            ReadOutcome::None => None,
            ReadOutcome::Content { path, text } => Some((path, text)),
            ReadOutcome::Missing(path) => {
                log_event(
                    &session.name,
                    &format!(
                        "instructions: global file {} not present; continuing without it",
                        path.display()
                    ),
                );
                None
            }
            ReadOutcome::Unreadable { path, reason } => {
                log_error(
                    &session.name,
                    "degraded",
                    &format!("{}: {reason}", path.display()),
                    "instructions: global file cannot be read, continuing without it",
                );
                None
            }
        };

        // Per-session level: an explicit `instructions_file` wins over the
        // default path; the new per-session file takes precedence over the
        // legacy `memory_file` when present.
        let explicit = session.instructions_file.as_deref();
        let per_session_default = instructions::session_instructions_path(&session.name);
        let per_used = explicit
            .map(PathBuf::from)
            .unwrap_or(per_session_default.clone());
        let per_session = match instructions::read(&per_used) {
            ReadOutcome::None => None,
            ReadOutcome::Content { path, text } => Some((path, text)),
            ReadOutcome::Missing(path) => {
                // An explicit per-session instructions_file that is missing is
                // logged once and skipped; the legacy memory_file fallback is
                // handled below.
                log_event(
                    &session.name,
                    &format!(
                        "instructions: per-session file {} not present{}",
                        path.display(),
                        if eng.supports_legacy_memory_file() && session.memory_file.is_some() {
                            "; falling back to the legacy memory_file"
                        } else {
                            "; continuing without it"
                        }
                    ),
                );
                None
            }
            ReadOutcome::Unreadable { path, reason } => {
                log_error(
                    &session.name,
                    "degraded",
                    &format!("{}: {reason}", path.display()),
                    "instructions: per-session file cannot be read, continuing without it",
                );
                None
            }
        };

        let (_materialized, lines) = instructions::materialize(
            &engine,
            &run_home,
            &session.workdir,
            global,
            // claude per-session CLAUDE.md: new instructions_file takes
            // precedence over legacy memory_file when present.
            if per_session.is_some() {
                per_session
            } else if eng.supports_legacy_memory_file() {
                session.memory_file.as_ref().and_then(|mf| {
                    match instructions::read(mf) {
                        ReadOutcome::Content { path, text } => Some((path, text)),
                        ReadOutcome::Missing(path) => {
                            log_event(
                                &session.name,
                                &format!(
                                    "instructions: legacy memory_file {} not present; continuing without it",
                                    path.display()
                                ),
                            );
                            None
                        }
                        ReadOutcome::Unreadable { path, reason } => {
                            log_error(&session.name, "degraded", &format!("{}: {reason}", path.display()), "instructions: legacy memory_file cannot be read, continuing without it");
                            None
                        }
                        ReadOutcome::None => None,
                    }
                })
            } else {
                None
            },
        );
        for line in &lines {
            match line.strip_prefix("ERROR: ") {
                Some(error) => log_error(
                    &session.name,
                    "degraded",
                    error,
                    "the session starts with incomplete settings",
                ),
                None => log_event(&session.name, line),
            }
        }
    }

    // 3. Check session transcript validity (fix #2: new policy). Claude-only:
    // antigravity sessions have no ~/.claude transcript; `resolve_session_file` and
    // the quarantine/resume logic are claude-specific.
    let session_file = eng.session_file(supervisor_config, session);
    if eng.has_session_transcript() {
        match classify_transcript(&session_file) {
            TranscriptStatus::Unusable => {
                // Empty / garbage file: quarantine and start fresh.
                *force_resume = false;
                match quarantine_corrupt_session_file(&session_file) {
                    Ok(backup) => {
                        log_event(
                            &session.name,
                            &format!(
                                "Session transcript has no parseable lines. Quarantined {} -> {}",
                                session_file.display(),
                                backup.display()
                            ),
                        );
                    }
                    Err(e) => {
                        log_error(
                            &session.name,
                            "degraded",
                            &e.to_string(),
                            "failed to quarantine an unusable session transcript",
                        );
                    }
                }
            }
            // Usable or Missing: proceed normally (no quarantine for truncated/corrupt lines).
            TranscriptStatus::Usable | TranscriptStatus::Missing => {}
        }
    }

    let fingerprint_before = get_transcript_fingerprint(&session_file);
    // Position the transcript auth tracker before spawning the child so an
    // authentication error written right after launch is never skipped.
    let mut sign_in_tracker =
        crate::engine::claude_code::transcript::TranscriptAuthTracker::at_end(&session_file);
    let mut session_for_cmd = session.clone();
    let is_antigravity = eng.id() == "antigravity";
    let session_home = session_base_home(session);
    let sign_in_started_gen = if is_antigravity {
        antigravity_sign_in_generation(&session_home, &session.env)
    } else {
        crate::core::run_home::sign_in_generation(&session_home, ".claude/.credentials.json")
    };
    let mut antigravity_signed_out = false;
    let mut sign_in_prev_has_file =
        crate::core::run_home::has_agent_sign_in(&session_home, ".claude/.credentials.json");
    let mut sign_in_auth_without_file = ready;
    let mut remote_off_since: Option<Instant> = None;
    let antigravity_state =
        crate::core::antigravity_home::session_state_home(state_root, &session.name);
    if is_antigravity {
        if let Err(e) = crate::core::antigravity_home::prepare_session_state(
            &session_home,
            &antigravity_state,
            &session.workdir,
        ) {
            let msg = format!("failed to prepare the Antigravity state of the session: {e:#}");
            log_error(&session.name, "retry", &msg, "the session cannot start");
            handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
            return true;
        }
    }
    let prep_home = if is_antigravity {
        antigravity_state.as_path()
    } else {
        session_home.as_path()
    };
    match eng.prepare_home(
        prep_home,
        &session.workdir,
        session.accept_terms.unwrap_or(true),
        effective_terms,
    ) {
        Ok(crate::engine::setup::EngineSetupOutcome::Ready) => {
            crate::engine::setup::record_engine_setup_for(
                &session.name,
                crate::engine::setup::EngineSetupState::Ready,
                None,
            );
        }
        Ok(crate::engine::setup::EngineSetupOutcome::Required(reason)) => {
            let msg = format!("EngineSetupRequired: {reason}");
            crate::engine::setup::record_engine_setup_for(
                &session.name,
                crate::engine::setup::EngineSetupState::Required,
                Some(reason),
            );
            log_error(
                &session.name,
                "refused",
                &msg,
                "engine setup is required before the session can start",
            );
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            let sess_st = st
                .sessions
                .entry(session.name.clone())
                .or_insert_with(|| SessionState::new(session.name.clone()));
            sess_st.status = SessionStatus::Failed;
            sess_st.last_exit_reason = Some(msg);
            return false;
        }
        Err(e) => {
            log_error(
                &session.name,
                "continue",
                &e,
                "failed to prepare engine home",
            );
        }
    }
    let is_resume = if is_antigravity {
        if *force_fresh_antigravity {
            *force_fresh_antigravity = false;
            log_event(
                &session.name,
                "Antigravity forced fresh start after previous resume failed",
            );
            false
        } else {
            let (conv_id, reason) = crate::engine::antigravity::resolve_antigravity_resume_id(
                &antigravity_state,
                &session.workdir,
            );
            if let Some(conv_id) = conv_id {
                session_for_cmd.env.insert(
                    crate::engine::antigravity::ANTIGRAVITY_CONVERSATION_ID_ENV.to_string(),
                    conv_id,
                );
                true
            } else {
                if let Some(msg) = reason {
                    log_event(&session.name, &msg);
                }
                false
            }
        }
    } else {
        *force_resume || session_file.exists()
    };

    // 4. Build command arguments using the resolved engine's session_command (design B2).
    let resume_mode = if is_resume {
        crate::engine::ResumeMode::Resume
    } else {
        crate::engine::ResumeMode::Start
    };

    let mut launch_plan = match eng.session_command(&session_for_cmd, resume_mode) {
        Ok(p) => p,
        Err(e) => {
            log_error(
                &session.name,
                "retry",
                &e.to_string(),
                "failed to build the session launch plan",
            );
            handle_spawn_error(
                &ctx,
                swb,
                crash_tracker,
                restart_count,
                format!("launch-plan-error: {}", e),
            );
            return true;
        }
    };

    let prepared = match &session.repository {
        None => Ok(()),
        Some(_) => crate::core::config::Config::load()
            .and_then(|cfg| crate::orchestrate::session_repo::prepare(&cfg, session))
            .map_err(|e| format!("{e:#}")),
    };
    if let Err(e) = prepared.and_then(|()| ensure_session_workdir(&session.workdir)) {
        log_error(&session.name, "retry", &e, "the session cannot start");
        handle_spawn_error(
            &ctx,
            swb,
            crash_tracker,
            restart_count,
            format!("workdir-error: {}", e),
        );
        return true;
    }

    // The session-clone init container keeps a note next to the workdir of
    // what it did to the session's repository (the kept folder of a changed
    // url, or a blocked ref change). Report it to the control plane, which
    // surfaces it in the AgentSession conditions.
    let repo_note = crate::orchestrate::session_repo::read_repo_note(&session.workdir);
    let repo_note_changed = {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        let sess_st = st
            .sessions
            .entry(session.name.clone())
            .or_insert_with(|| SessionState::new(session.name.clone()));
        let changed = sess_st.repo_note != repo_note;
        if changed {
            sess_st.repo_note = repo_note.clone();
        }
        changed
    };
    if repo_note_changed {
        save_shared_state(state_root, shared_state);
    }

    let mut cmd = Command::new(&launch_plan.program);
    cmd.current_dir(&session.workdir);
    cmd.envs(launch_plan.env.iter().cloned());
    cmd.args(&launch_plan.args);

    // A trusted session (`sandbox: false`) runs `claude` directly, unwrapped.
    // (sqlite inbox): the session's durable A2A inbox. Named to the
    // agent by the `KUBEADP_A2A_INBOX_DIR` env var (below, after the command
    // is finalized); the inbox itself lives in the shared per-pod
    // `state.sqlite` and the sandbox gets NO directory grant for it (requests
    // go through the pod-local HTTP API, authenticated by the per-run token).
    // Rooted at the shared per-pod state root (like the worker's inboxes),
    // NOT the deprecated /tmp state file location: the inbox must survive a
    // pod restart like the rest of the state.
    #[cfg(feature = "a2a")]
    let a2a_inbox_dir = crate::core::a2a::inbox::inbox_dir_for(state_root, &session.name);
    // Bind the session's per-run delivery socket. The same path is used inside
    // and outside the sandbox (in the state root), so the sandbox needs no
    // special mount. The socket must stay alive until the child exits, so it
    // lives for the whole iteration and is torn down when it returns. Without
    // an outbound sender the session serves receive-only (log one line).
    // The turn state the live remote-control switch reads: turn ends arrive
    // from the engine's hooks (through the delivery socket), from its
    // result events (Antigravity stream) and its transcript (Claude Code);
    // output arrives from the PTY read loop below.
    let turn_state = Arc::new(TurnState::new());
    #[cfg(feature = "a2a")]
    let _delivery_socket = {
        let sender = format!("session/{}", session.name);
        let memory = Box::new(SessionMemorySink::from_session(
            state_root,
            session,
            turn_state.clone(),
            events.clone(),
        ));
        let sink: Option<Box<dyn crate::core::a2a::local_api::LocalSink>> =
            match crate::core::a2a::outbound::OutboundSender::from_env(
                crate::core::a2a::outbound::SenderKind::Session,
                &session.name,
            ) {
                Some(s) => Some(Box::new(s)),
                None => {
                    log_event(
                        &session.name,
                        "no outbound sender configured; delivery socket serves receive only",
                    );
                    None
                }
            };
        let bound = crate::core::a2a::delivery_sock::DeliverySocket::bind(
            state_root,
            &session.name,
            sink,
            sender,
            Some(memory),
        );
        match bound {
            Ok(sock) => {
                crate::logging::succeeded(&format!("delivery-sock:{}", session.name));
                sock
            }
            Err(e) => {
                crate::logging::fail_event(
                    tracing::Level::ERROR,
                    &format!("delivery-sock:{}", session.name),
                    &crate::logging::FailureContext {
                        component: "supervisor",
                        session: Some(&session.name),
                        msg: "cannot bind the delivery socket",
                        ..Default::default()
                    },
                    "retry",
                    &e.to_string(),
                );
                handle_spawn_error(
                    &ctx,
                    swb,
                    crash_tracker,
                    restart_count,
                    format!("a2a-delivery-socket: {e}"),
                );
                return true;
            }
        }
    };
    // Under `test-hooks`, the process-global `sandbox_passthrough` switch also lets
    // tests run unwrapped on platforms without sandbox support.
    let wrap_in_sandbox = session.sandbox && {
        #[cfg(feature = "test-hooks")]
        {
            !crate::sandbox::testhook::sandbox_passthrough()
        }
        #[cfg(not(feature = "test-hooks"))]
        {
            true
        }
    };
    // Never spawn a session without its expected per-run credentials
    // (for example right after a daemon restart wiped the tmpfs).
    if crate::core::run_creds::has_session_creds_expected(state_root, &session.name)
        && !crate::core::run_creds::has_session_creds(&session.name)
    {
        log_event(&session.name, "waiting for credentials");
        while crate::core::run_creds::has_session_creds_expected(state_root, &session.name)
            && !crate::core::run_creds::has_session_creds(&session.name)
        {
            if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
                return false;
            }
            std::thread::sleep(Duration::from_millis(500));
        }
    }

    // Apply session contexts on first start of the workspace (without commit,
    // excluded in info/exclude). contexts.json lives in the in-memory session
    // directory (never on the persistent volume); the completion marker stays
    // in the state directory. Unreadable or invalid contexts stop startup.
    let sess_data_dir = state_root.join("session-data").join(&session.name);
    let sess_ctx_file = crate::core::access_token::session_access_dir(&session.name)
        .map(|d| d.join("contexts.json"));
    match sess_ctx_file {
        Ok(ref ctx_path) if ctx_path.exists() => {
            let raw = match std::fs::read_to_string(ctx_path) {
                Ok(s) => s,
                Err(e) => {
                    let msg = format!("failed to read session contexts: {e}");
                    log_error(&session.name, "retry", &msg, "the session cannot start");
                    handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                    return false;
                }
            };
            let ctxs = match serde_json::from_str::<crate::core::contexts::JobContexts>(&raw) {
                Ok(c) => c,
                Err(e) => {
                    let msg = format!("failed to parse session contexts: {e}");
                    log_error(&session.name, "retry", &msg, "the session cannot start");
                    handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                    return false;
                }
            };
            if !ctxs.is_empty() {
                let scratch = sess_data_dir.join("ctx-scratch");
                if let Err(e) = crate::core::contexts::write_without_commit(
                    &session.workdir,
                    &ctxs,
                    &scratch,
                    &sess_data_dir,
                ) {
                    let msg = format!("failed to write session contexts: {e}");
                    log_error(&session.name, "retry", &msg, "the session cannot start");
                    handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                    return false;
                }
            }
        }
        Ok(_) => {}
        Err(e) => {
            let msg = format!("failed to resolve in-memory session contexts dir: {e}");
            log_error(&session.name, "retry", &msg, "the session cannot start");
            handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
            return false;
        }
    }

    // A sandboxed session works in a home of its own; see `run_home` for what
    // it shares. An explicit HOME of the session is the choice of its owner.
    let agent_home = session_home;
    let own_home = if wrap_in_sandbox && !session.env.contains_key("HOME") {
        match crate::core::run_home::prepare(
            &agent_home,
            &crate::core::run_home::session_home(state_root, &session.name),
            eng.id() == "opencode",
        ) {
            Ok(own) => Some(own),
            Err(e) => {
                let msg = format!("failed to prepare the home of the session: {e:#}");
                log_error(&session.name, "retry", &msg, "the session cannot start");
                handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                return true;
            }
        }
    } else {
        None
    };
    let session_home = own_home
        .as_ref()
        .map_or_else(|| agent_home.clone(), |own| own.home.clone());

    // Materialize per-run settings ONCE into the in-memory `creds_dir/settings/`.
    // If materialization fails, record the error in session status and refuse
    // to start the session without its settings.
    let sess_cred_env_once = crate::core::run_creds::load_session_env(&session.name);
    let mut run_settings_env: Vec<(String, String)> = Vec::new();
    let mut run_settings_rw_dirs: Vec<PathBuf> = Vec::new();
    let mut run_settings_ro_paths: Vec<PathBuf> = Vec::new();
    // An Antigravity session always gets a home of its own; the other engines
    // only need the directory when there are settings to deliver.
    let mut run_settings = crate::core::run_creds::load_session_settings(&session.name);
    let run_dir = if is_antigravity {
        run_settings.get_or_insert_with(Default::default);
        let fresh = crate::core::antigravity_home::session_run_dir(&session.name).and_then(|dir| {
            match std::fs::remove_dir_all(&dir) {
                Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e),
                _ => Ok(dir),
            }
        });
        match fresh {
            Ok(dir) => Some(dir),
            Err(e) => {
                let msg = format!("failed to prepare the home of the session: {e}");
                log_error(&session.name, "retry", &msg, "the session cannot start");
                handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                return false;
            }
        }
    } else {
        crate::core::run_creds::session_creds_dir(&session.name)
    };
    if let Some(settings) = run_settings {
        if let Some(cdir) = run_dir {
            let existing_oc = launch_plan
                .env
                .iter()
                .find(|(k, _)| k == "OPENCODE_CONFIG_CONTENT")
                .map(|(_, v)| v.clone())
                .or_else(|| std::env::var("OPENCODE_CONFIG_CONTENT").ok());
            match crate::core::run_settings::materialize_run_settings(
                engine.as_str(),
                &cdir,
                &session_home,
                &settings,
                &sess_cred_env_once,
                existing_oc.as_deref(),
            )
            .and_then(|mut materialized| {
                if is_antigravity {
                    use crate::core::antigravity_home;
                    let state = antigravity_home::use_session_state(
                        &materialized.settings_dir,
                        &antigravity_state,
                    )?;
                    materialized.rw_dirs.push(state);
                    let mounted: Vec<PathBuf> =
                        crate::core::run_creds::session_ro_binds(&session.name)
                            .into_iter()
                            .map(|(_, dest)| {
                                crate::core::run_creds::expand_cred_mount_dest(&dest, &session_home)
                            })
                            .collect();
                    antigravity_home::link_mounted_paths(
                        &session_home,
                        &materialized.settings_dir,
                        mounted.iter().map(PathBuf::as_path),
                    )?;
                }
                Ok(materialized)
            }) {
                Ok(materialized) => {
                    if !materialized.args.is_empty() {
                        crate::core::run_settings::merge_claude_cli_args(
                            &mut launch_plan.args,
                            &materialized.args,
                        );
                    }
                    if materialized.ro_paths.is_empty() {
                        run_settings_ro_paths.push(materialized.settings_dir);
                    } else {
                        run_settings_ro_paths = materialized.ro_paths;
                    }
                    run_settings_rw_dirs = materialized.rw_dirs;
                    run_settings_env = materialized.env;
                }
                Err(e) => {
                    let msg = format!("failed to materialize run settings: {e}");
                    log_error(&session.name, "retry", &msg, "the session cannot start");
                    handle_spawn_error(&ctx, swb, crash_tracker, restart_count, msg);
                    return false;
                }
            }
        }
    }

    if wrap_in_sandbox {
        let mut grants_cfg =
            session
                .grants
                .as_ref()
                .map(|g| crate::sandbox::policy::GrantsConfig {
                    ro_paths: g.ro_paths.clone(),
                    rw_paths: g.rw_paths.clone(),
                    env: g.env.clone(),
                });
        // When the session itself declares no grants, apply the effective
        // grants delivered from the Project through the unified per-run payload.
        if grants_cfg.is_none() {
            if let Some(settings) = crate::core::run_creds::load_session_settings(&session.name) {
                if let Some(ref g) = settings.grants {
                    let mut sg = crate::orchestrate::config::SessionGrants::from_payload(g);
                    for warn in sg.sanitize(&session.name) {
                        log_event(&session.name, &warn);
                    }
                    grants_cfg = Some(crate::sandbox::policy::GrantsConfig {
                        ro_paths: sg.ro_paths,
                        rw_paths: sg.rw_paths,
                        env: sg.env,
                    });
                }
            }
        }
        // The session's own `env` entries and engine launch-plan env entries
        // (e.g. per-session `OPENCODE_SERVER_PASSWORD`) are explicit choices:
        // their names pass the sandbox env filter without a separate grant.
        if !session.env.is_empty() || !launch_plan.env.is_empty() {
            let g = grants_cfg.get_or_insert_with(Default::default);
            for k in session.env.keys() {
                if !g.env.contains(k) {
                    g.env.push(k.clone());
                }
            }
            for (k, _) in &launch_plan.env {
                if !g.env.contains(k) {
                    g.env.push(k.clone());
                }
            }
        }
        let base_policy = crate::sandbox::SandboxPolicy::for_session(
            &session.session_id,
            &session.workdir,
            grants_cfg,
        )
        .with_program_ro_paths(&launch_plan.program);
        let base_policy = if let Ok(cfg) = crate::core::config::Config::load() {
            base_policy
                .with_workspace_root(&cfg.workspace_root, Some(&cfg.jobs_dir_name))
                .with_shared_rw(match &own_home {
                    Some(own) => own.shared.clone(),
                    None => vec![agent_home.clone()],
                })
                .with_extra_ro_paths(&cfg.sandbox_ro_paths)
                .with_extra_ro_paths(&match &session.repository {
                    Some(r) => crate::core::source::borrowed_objects(&cfg, &r.key)
                        .into_iter()
                        .collect::<Vec<_>>(),
                    None => Vec::new(),
                })
                .with_extra_env_allow(&cfg.sandbox_env_allow)
        } else {
            base_policy
        };
        // The session's per-run delivery socket directory is an ordinary
        // read-only path of the sandbox policy (same value inside and outside
        // the sandbox), so the agent can reach its own socket without a
        // special mount.
        #[cfg(feature = "a2a")]
        let base_policy = {
            let mut bp = base_policy;
            bp.ro
                .push(crate::core::a2a::delivery_sock::delivery_dir_path(
                    state_root,
                    &session.name,
                ));
            bp
        };
        // Per-run Kubernetes access credentials (`spec.access`): the
        // operator delivered the token files into the session's private
        // access directory. Mount the DIRECTORY read-only -- a token renewed
        // by rename inside it becomes visible to the run -- and allow
        // KUBECONFIG through the env filter (the value is set on the final
        // command below).
        let base_policy = {
            let mut bp = base_policy;
            if let Some(own) = &own_home {
                bp.rw.push(own.home.clone());
                bp.ro.extend(own.linked.iter().cloned());
                // A folder the owner of the session chose for Claude Code.
                bp.rw
                    .extend(session.env.get("CLAUDE_CONFIG_DIR").map(PathBuf::from));
            }
            // Per-run credentials: the operator writes the files into a
            // private per-run directory. Mount the DIRECTORY read-only -- a
            // token renewed by rename inside it becomes visible to the run
            // -- and point KUBEADP_TOKEN_FILE at the server token inside
            // (every session), and KUBECONFIG at the kubeconfig (a session
            // whose spec.access was granted). The grant follows the
            // ENTITLEMENT (session.access), not the token files: after a
            // daemon restart the directory is empty and the operator
            // re-delivers the token a few seconds later.
            match crate::core::access_token::ensure_session_dir(&session.name) {
                Ok(dir) => {
                    bp.ro.push(dir.clone());
                    bp.run_access_dir = Some(dir.clone());
                    if !bp
                        .env_allow
                        .contains(&crate::core::access_token::SERVER_TOKEN_ENV.to_string())
                    {
                        bp.env_allow
                            .push(crate::core::access_token::SERVER_TOKEN_ENV.to_string());
                    }
                    if session.access {
                        bp.env_allow
                            .push(crate::core::access_token::KUBECONFIG_ENV.to_string());
                    }
                }
                Err(e) => {
                    log_error(
                        &session.name,
                        "retry",
                        &e.to_string(),
                        "failed to prepare the access directory of the session",
                    );
                }
            }
            // The operator control plane, for the session's own CLI: the
            // daemon exports the server URL and the namespace it runs in
            // (both injected by the controller), so `kubeadp-cli` inside the
            // session needs neither --server nor --namespace. The session
            // authenticates with its own access token, never with a
            // credential of the Agent.
            for name in [
                crate::core::access_token::SERVER_ENV,
                crate::core::access_token::NAMESPACE_ENV,
            ] {
                if !bp.env_allow.contains(&name.to_string()) {
                    bp.env_allow.push(name.to_string());
                }
            }
            let sess_creds_dir = crate::core::run_creds::session_creds_dir(&session.name);
            let sess_cred_env = crate::core::run_creds::load_session_env(&session.name);
            if let Some(dir) = sess_creds_dir {
                if !bp.ro.contains(&dir) {
                    bp.ro.push(dir);
                }
            }
            for (source, dest) in crate::core::run_creds::session_ro_binds(&session.name) {
                let expanded = crate::core::run_creds::expand_cred_mount_dest(&dest, &session_home);
                bp.ro_binds.push(crate::sandbox::policy::RoBind {
                    source,
                    dest: expanded,
                });
            }
            for (k, _) in &sess_cred_env {
                if !bp.env_allow.contains(k) {
                    bp.env_allow.push(k.clone());
                }
            }
            for p in &run_settings_rw_dirs {
                if !bp.rw.contains(p) {
                    bp.rw.push(p.clone());
                }
            }
            for p in &run_settings_ro_paths {
                if !bp.ro.contains(p) {
                    bp.ro.push(p.clone());
                }
            }
            for (k, _) in &run_settings_env {
                if !bp.env_allow.contains(k) {
                    bp.env_allow.push(k.clone());
                }
            }
            // The git hardening variables the worker sets for its own
            // checkpoint/revert/compact git calls in the session worktree
            // (`git_hardening_env`) only reach the in-sandbox git when the
            // policy allows them: GIT_CONFIG_GLOBAL/SYSTEM pin git's config to
            // /dev/null (a planted global/system config or hook path is
            // ignored), GIT_TERMINAL_PROMPT forbids interactive prompts, and
            // GIT_INDEX_FILE names the checkpoint's temporary index (always
            // under the worktree's gitdir, never a credential).
            for v in [
                "GIT_CONFIG_GLOBAL",
                "GIT_CONFIG_SYSTEM",
                "GIT_TERMINAL_PROMPT",
                "GIT_INDEX_FILE",
                "GIT_OPTIONAL_LOCKS",
            ] {
                if !bp.env_allow.iter().any(|e| e == v) {
                    bp.env_allow.push(v.to_string());
                }
            }
            bp
        };
        // Every pod credential (operator token, jobset root key, the mesh
        // token directory) is hidden so a sandboxed session can never read
        // the credentials that guard the host's /api/v1, A2A and jobset
        // surfaces. Each part is a no-op when the host has no such file.
        let policy = base_policy
            .hide_agent_credentials()
            // The access directories of all runs; the session's own one,
            // granted read-only above, stays visible.
            .with_hidden_path(Some(&crate::core::access_token::access_root()))
            .with_hidden_path(Some(&crate::core::job_data::job_data_root(state_root)))
            .with_hidden_path(Some(&crate::core::run_home::session_data_root(state_root)));
        // phase 3 (sqlite inbox): the session's A2A inbox lives in the
        // shared per-pod `state.sqlite`, which the sandbox NEVER gets (the
        // grant was removed: the database is host-owned). The sandboxed
        // receive side reaches its inbox through the pod-local HTTP API,
        // named by `KUBEADP_A2A_INBOX_DIR` and authenticated by the per-run
        // token set below.
        // (No sandbox grant: the inbox is host-side only.)
        let policy_path = launch_policy_path(&session.session_id);
        for path in policy.missing_ro_paths() {
            log_event(
                &session.name,
                &format!("read-only path {} does not exist, skipped", path.display()),
            );
        }
        if let Err(e) = crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path) {
            // A session whose policy file cannot be written must not start
            // unsandboxed: fail the launch with a clear reason like every other
            // pre-exec failure below.
            log_error(
                &session.name,
                "retry",
                &format!("{}: {e}", policy_path.display()),
                "failed to write the sandbox policy of the session",
            );
            handle_spawn_error(
                &ctx,
                swb,
                crash_tracker,
                restart_count,
                format!("sandbox-policy-error: {}", e),
            );
            return true;
        }
        // Also record the same policy at a path the engine layer can derive
        // from the state root and the session workdir (it knows the workdir,
        // not the session id): the worker-side checkpoint/revert/compact git
        // calls run in this session's sandbox, keyed by it. Best-effort: a
        // failure here only means those worker-side git calls refuse to run
        // (fail closed); the session launch itself uses the file above.
        let engine_policy_path =
            crate::core::git::session_policy_path(state_root, &session.workdir);
        if let Err(e) =
            crate::sandbox::SandboxPolicy::write_policy_file(&policy, &engine_policy_path)
        {
            log_event(
                &session.name,
                &format!(
                    "failed to write session sandbox policy for the engine layer '{}': {}",
                    engine_policy_path.display(),
                    e
                ),
            );
        }
        let launcher = crate::sandbox::find_launcher_exe();
        let mut sandboxed_cmd = Command::new(launcher);
        sandboxed_cmd.current_dir(&session.workdir);
        sandboxed_cmd.envs(&session.env);

        // Pass through granted environment variables from the supervisor's process environment
        if let Some(ref g) = session.grants {
            for (k, v) in std::env::vars() {
                let allowed = g.env.iter().any(|pattern| {
                    if pattern.ends_with('*') {
                        let prefix = &pattern[..pattern.len() - 1];
                        k.starts_with(prefix)
                    } else {
                        &k == pattern
                    }
                });
                if allowed {
                    sandboxed_cmd.env(k, v);
                }
            }
        }
        // The session's own `env` wins over a same-named pod variable that a
        // grant pattern passed through above, and engine launch-plan env
        // (e.g. per-session `OPENCODE_SERVER_PASSWORD`) is applied on top.
        sandboxed_cmd.envs(&session.env);
        sandboxed_cmd.envs(launch_plan.env.iter().cloned());

        sandboxed_cmd.arg("sandbox-exec");
        sandboxed_cmd.arg("--policy");
        sandboxed_cmd.arg(policy_path.to_string_lossy().to_string());
        sandboxed_cmd.arg("--");
        sandboxed_cmd.arg(&launch_plan.program);
        sandboxed_cmd.args(&launch_plan.args);
        cmd = sandboxed_cmd;
    } else {
        // Rebuild the unwrapped command after `materialize_run_settings` may
        // have merged CLI flags (e.g. Claude Code `--mcp-config`,
        // `--append-system-prompt-file`, `--plugin-dir`) into `launch_plan.args`.
        let mut plain_cmd = Command::new(&launch_plan.program);
        plain_cmd.current_dir(&session.workdir);
        plain_cmd.envs(launch_plan.env.iter().cloned());
        plain_cmd.args(&launch_plan.args);
        cmd = plain_cmd;
    }

    // : Apply A2A sender identity so messages from this session carry
    // `<A2A_SELF_PREFIX>/<session_name>`.
    crate::core::runner::apply_a2a_self_name(&mut cmd, &session.name);

    // Per-run credentials: point KUBEADP_TOKEN_FILE at the server token
    // inside the session's access directory (every session) and KUBECONFIG
    // at the kubeconfig (a session whose spec.access was granted). The
    // variables follow the entitlement (session.access), not the token
    // files: after a daemon restart the directory is empty and the operator
    // re-delivers the token a few seconds later. Sandboxed sessions reach
    // the files through the read-only directory mount granted above; trusted
    // sessions read them directly. `tokenFile` makes every client re-read a
    // renewed token by itself.
    if let Ok(dir) = crate::core::access_token::session_access_dir(&session.name) {
        cmd.env(
            crate::core::access_token::SERVER_TOKEN_ENV,
            dir.join(crate::core::access_token::SERVER_TOKEN_FILE),
        );
        if session.access {
            cmd.env(
                crate::core::access_token::KUBECONFIG_ENV,
                dir.join(crate::core::access_token::KUBECONFIG_FILE),
            );
        }
    }
    if let Some(own) = &own_home {
        cmd.env("HOME", &own.home);
    }
    for (k, v) in sess_cred_env_once {
        cmd.env(k, v);
    }
    for (k, v) in run_settings_env {
        cmd.env(k, v);
    }
    // Last, so user-provided environment cannot point the session's CLI at
    // another server or namespace: the session's token is only valid on its
    // own operator.
    if let Ok(url) = std::env::var(crate::core::access_token::OPERATOR_URL_ENV) {
        if !url.trim().is_empty() {
            cmd.env(crate::core::access_token::SERVER_ENV, url);
        }
    }
    if let Ok(ns) = std::env::var(crate::core::access_token::NAMESPACE_ENV) {
        if !ns.trim().is_empty() {
            cmd.env(crate::core::access_token::NAMESPACE_ENV, ns);
        }
    }

    // phase 1 (a2a builds): name the session's durable A2A inbox for
    // the injecting processes (the `mcp-a2a` receive side and the `a2a-hook`
    // subcommand), on the final (sandboxed or trusted) command. The var
    // matches the default `KUBEADP_*` sandbox allow pattern (and the
    // session's grants filter), so it passes through.
    #[cfg(feature = "a2a")]
    cmd.env(crate::core::a2a::inbox::INBOX_ENV, &a2a_inbox_dir);
    // The per-run delivery socket path, exported at the same value inside and
    // outside the sandbox (§6.9); the session's receive side prefers it over
    // the pod-local HTTP API when set.
    #[cfg(feature = "a2a")]
    cmd.env(
        crate::core::a2a::delivery_sock::SOCKET_ENV,
        crate::core::a2a::delivery_sock::delivery_socket_path(state_root, &session.name),
    );
    // USER-VISIBLE A2A ECHO (3.7): hand the resolved supervisor config
    // down as `KUBEADP_A2A_ECHO` so the in-session harness (`a2a-hook`,
    // `mcp-a2a`) echoes every message to the transcript. `KUBEADP_*` passes
    // the default sandbox env filter (and the session's grants filter). The
    // child reads it verbatim ("0"/"false" turns the echo off).
    #[cfg(feature = "a2a")]
    cmd.env(
        crate::core::a2a::inject::A2A_ECHO_ENV,
        if core_config.a2a_echo { "1" } else { "0" },
    );
    // Record the attempt's start timestamp BEFORE minting the per-run inbox
    // token and saving `session_state` so `start_time_epoch` in SQLite and the
    // HMAC-bound token given to the child agree on the exact second (N3).
    let start_epoch = SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    // phase 3: the sandbox has NO database grant, so the receive side
    // reaches its inbox through the pod-local HTTP API. Hand it the per-run
    // token (derived host-side from the jobset root key; the sandbox never
    // sees the key). Absent a root key nothing is set and the receive side
    // falls back to the (now ungranted) direct inbox, which a sandboxed
    // agent simply finds empty.
    #[cfg(feature = "a2a")]
    if let Some(token) = crate::core::a2a::http::token_for_run(&a2a_inbox_dir, start_epoch) {
        cmd.env(crate::core::a2a::receive::INBOX_TOKEN_ENV, token);
    }
    // N4: hand the sandboxed receive side the REAL inbox API address — the
    // loopback form of the same listener this host serves — so a changed
    // listen port cannot break delivery silently.
    #[cfg(feature = "a2a")]
    if let Some(url) = crate::core::a2a::receive::inbox_url_for_listen(
        &crate::orchestrate::http_server::listen_addr_from_env(),
    ) {
        cmd.env(crate::core::a2a::receive::INBOX_URL_ENV, url);
    }

    // 5. Open PTY
    let mut pty = match Pty::open() {
        Ok(p) => p,
        Err(e) => {
            log_error(&session.name, "retry", &e.to_string(), "failed to open PTY");
            handle_spawn_error(
                &ctx,
                swb,
                crash_tracker,
                restart_count,
                format!("pty-error: {}", e),
            );
            return true;
        }
    };

    if let Err(e) = pty.set_master_nonblocking() {
        log_error(
            &session.name,
            "retry",
            &e.to_string(),
            "failed to set the terminal of the session to non-blocking",
        );
        handle_spawn_error(
            &ctx,
            swb,
            crash_tracker,
            restart_count,
            format!("pty-error: {}", e),
        );
        return true;
    }

    // 6. Spawn child process (fix #8: spawn from session thread for PDEATHSIG)
    let start_time_instant = Instant::now();
    let start_rfc3339 = crate::orchestrate::logging::rfc3339_now();

    let mut child = match spawn_in_pty(cmd, &pty) {
        Ok(c) => c,
        Err(e) => {
            log_error(
                &session.name,
                "retry",
                &format!(
                    "program '{}', workdir '{}': {e}",
                    launch_plan.program.display(),
                    session.workdir.display()
                ),
                &format!("failed to start {}", eng.id()),
            );
            handle_spawn_error(
                &ctx,
                swb,
                crash_tracker,
                restart_count,
                format!("spawn-error: {}", e),
            );
            return true;
        }
    };
    let tracked_child = crate::core::reaper::TrackedChild::new(child.id());

    // Slave is duplicated in child, close supervisor's copy of slave
    pty.close_slave();
    // Publish the master fd so the sessions API can type messages into the
    // live child; drained on the shutdown path below (and via the drop guard
    // if an unexpected unwind occurs before `pty` is dropped).
    struct PtySlotGuard<'a>(&'a Mutex<crate::orchestrate::pty::PtyInput>);
    impl Drop for PtySlotGuard<'_> {
        fn drop(&mut self) {
            let mut guard = self.0.lock().unwrap_or_else(|e| e.into_inner());
            guard.take();
            guard.notify_state_change();
        }
    }
    pty_input
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .put(pty.master);
    let _pty_slot_guard = PtySlotGuard(pty_input);

    let child_pid = child.id();
    child_pid_tracker.store(child_pid, Ordering::SeqCst);
    // Record the process-identity anchor for this attempt alongside the pid:
    // the recovery paths (panic, cooldown, pty-close, hang, shutdown) use it
    // to refuse signaling a PID that an unrelated process has reused.
    child_start_tracker.store(
        crate::core::job::get_process_start_time(child_pid).unwrap_or(0),
        Ordering::SeqCst,
    );
    // The local identity anchor read once after spawn: every kill path below
    // re-verifies the PID against it before signaling, so a PID recycled by
    // an unrelated process is never signaled.
    let child_start_time = {
        let ticks = child_start_tracker.load(Ordering::SeqCst);
        (ticks > 0).then_some(ticks)
    };

    // Remote-control observer: each engine reports its own remote control
    // the way it exposes it (Antigravity in the terminal, Claude Code in a
    // state file beside the process). OpenCode never reports it, and a
    // disabled session keeps `remote_control` None so the operator can
    // render its own state.
    let mut rc_observer: Option<Box<dyn crate::engine::RemoteControlObserver>> =
        eng.new_remote_control_observer(session, child_pid as i32);

    // Release the lock before the write.
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.pid = Some(child_pid);
            sess_st.start_time = Some(start_rfc3339);
            sess_st.start_time_epoch = Some(start_epoch);
            sess_st.status = SessionStatus::Running;
            crate::logging::succeeded(&format!("session:crash:{}", session.name));
            sess_st.restart_count = *restart_count;
            // Every spawn starts with a fresh pending state: the old
            // name/url are cleared until the engine reports them again.
            sess_st.remote_control = rc_observer
                .as_ref()
                .map(|_| crate::orchestrate::remote_control::SessionRemoteControlStatus::pending());
        }
    }
    save_shared_state(state_root, shared_state);

    let started_model = session
        .model
        .clone()
        .unwrap_or_else(|| "default".to_string());
    events.record(
        &session.name,
        "started",
        &format!("session started on engine {engine}"),
        &[
            ("engine", serde_json::json!(engine)),
            ("model", serde_json::json!(started_model)),
            ("restart_count", serde_json::json!(*restart_count)),
        ],
    );

    // 6b. Post-spawn hook: a server-backed engine (opencode) starts a
    // background warm-up here. The per-spawn `spawn_stop` flag is set when this
    // iteration's PTY loop exits (stop, restart, crash, or supervisor shutdown
    // all end the loop), so the warm-up thread is always tied to this spawn's
    // lifecycle and never leaks across restarts. The hook is engine-agnostic:
    // it is a no-op for every engine without a warm-up.
    let spawn_stop = Arc::new(AtomicBool::new(false));
    eng.after_session_spawn(session, &spawn_stop);

    // 7. PTY Output forwarder & hang detection loop
    let mut tail_buf: Vec<u8> = Vec::with_capacity(4096);
    let mut line_buf: Vec<u8> = Vec::new();
    let mut last_pty_output = Instant::now();
    let mut sign_in_checked = Instant::now();
    let is_claude_session = eng.id() == "claude-code";
    let mut sign_in_restart = false;
    let sign_in_process_start = std::time::SystemTime::now() - Duration::from_millis(20);
    let mut active_session_file = session_file.clone();
    let mut previous_transcripts: std::collections::HashSet<PathBuf> =
        std::collections::HashSet::new();
    let mut transcript_ambiguous = false;
    let mut auth_probe_rx: Option<std::sync::mpsc::Receiver<Option<bool>>> = None;
    let auth_probe_stop = Arc::new(AtomicBool::new(false));
    // Startup screen safety net: if no ready prompt arrives within the limit,
    // transition once to StartBlocked with the last readable redacted lines.
    let mut startup_screen = crate::engine::setup::new_startup_parser();
    let startup_started = Instant::now();
    let startup_since = std::time::SystemTime::now() - Duration::from_millis(20);
    let mut startup_checked: Option<Instant> = None;
    let mut past_start = false;
    let mut reported_start_blocked = false;
    let mut blocked_at_sign_in = false;
    let mut exit_reason = None;
    let mut captured_status = None;
    let mut child_is_unkillable = false;
    let mut buf = [0u8; 1024];
    let broadcaster = pty_input
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .broadcaster();
    pty_input
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .notify_state_change();

    let mut rc_phase = RcSwitchPhase::Idle;

    // Publishes a fresh remote-control status to the session state.
    let publish_rc = |status: crate::orchestrate::remote_control::SessionRemoteControlStatus| {
        let snapshot = {
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                sess_st.remote_control = Some(status);
            }
            st.clone()
        };
        let _ = save_supervisor_state(state_root, &snapshot);
        pty_input
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .notify_state_change();
    };

    // The session terminal's last reported size; the screen model is re-sized
    // only when it changes.
    let mut last_screen_size: (u16, u16) = (0, 0);

    while !shutdown.load(Ordering::SeqCst) && !paused.load(Ordering::SeqCst) {
        // The screen model must track the session terminal's actual size:
        // the viewer can resize the pty and the wrapping of what the detector
        // reads follows. The first pass also reports the size, so it doubles
        // as the creation-time size.
        let (rows, cols) = pty_input.lock().unwrap_or_else(|e| e.into_inner()).size();
        if (rows, cols) != last_screen_size {
            last_screen_size = (rows, cols);
            if let Some(o) = rc_observer.as_mut() {
                o.set_screen_size(rows, cols);
            }
        }
        // The engine's remote-control report is read on every pass of the
        // loop, not only when the PTY is idle: the read is self-limiting
        // (every second while a switch is in progress or the state is not
        // settled, every 10 s otherwise), and a decision that rests on a
        // stale report (is the turn over? is the switch applied?) is a
        // decision made mid-turn.
        if let Some(o) = rc_observer.as_mut() {
            if let Some(status) = o.poll(!matches!(rc_phase, RcSwitchPhase::Idle)) {
                publish_rc(status);
            }
        }
        // Live remote-control switch (requested through the sessions API
        // while the session runs): the engine's remote-control command is
        // sent as terminal input once the engine's turn ends, and only the
        // engine process is restarted if it does not react within the
        // switch timeout or reports an error — never in the middle of a
        // turn. The next spawn resumes the same conversation and
        // re-establishes the requested setting from the shared config slot.
        // A new request re-evaluates the switch from the current state, so
        // a second change of the setting during a running switch wins.
        if rc_switch.load(Ordering::SeqCst) {
            rc_switch.store(false, Ordering::SeqCst);
            let new_cfg = config_slot
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .clone();
            let target_on = new_cfg.remote_control.unwrap_or(true);
            // Whether this engine reports its remote control at all
            // (OpenCode does not: the switch applies only after a restart).
            if !eng.supports_remote_control() {
                log_event(
                    &session.name,
                    "Remote control switch applied: the engine does not report remote control.",
                );
                rc_phase = RcSwitchPhase::Idle;
            } else {
                let cur = rc_observer
                    .as_ref()
                    .map(|o| o.current().state.clone())
                    .unwrap_or_else(|| "Pending".to_string());
                let phase = rc_switch_decide(&cur, target_on, rc_observer.is_some());
                // Keep the session status in step with the switch: waiting
                // for the end of the turn is Pending with a message, and an
                // already-matching request reports the current state.
                let set_rc_status =
                    |status: crate::orchestrate::remote_control::SessionRemoteControlStatus| {
                        let snapshot = {
                            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                                sess_st.remote_control = Some(status);
                            }
                            st.clone()
                        };
                        let _ = save_supervisor_state(state_root, &snapshot);
                        pty_input
                            .lock()
                            .unwrap_or_else(|e| e.into_inner())
                            .notify_state_change();
                    };
                match &phase {
                    RcSwitchPhase::SendWhenQuiet { .. } => {
                        set_rc_status(
                            crate::orchestrate::remote_control::SessionRemoteControlStatus {
                                state: crate::orchestrate::remote_control::STATE_PENDING
                                    .to_string(),
                                name: None,
                                url: None,
                                message: Some(
                                    "Waiting for the end of the turn to switch remote control"
                                        .to_string(),
                                ),
                            },
                        );
                    }
                    RcSwitchPhase::Idle => {
                        if let Some(o) = rc_observer.as_ref() {
                            set_rc_status(o.current());
                        }
                    }
                    _ => {}
                }
                if matches!(phase, RcSwitchPhase::Idle) {
                    log_event(
                        &session.name,
                        "Remote control switch applied: already in the requested state.",
                    );
                }
                // A running switch is read every second by the poll at the
                // top of the loop (switch_active), so the turn-end decision
                // never rests on a stale report.
                rc_phase = phase;
            }
        }
        // The end of the turn comes from the engine's own report (its busy
        // or idle state) where it has one, then the session's turn state
        // (the engine's turn hooks); silence is only the fallback where no
        // turn has been observed yet.
        // The observer is a parameter, not a capture: a capture would hold
        // the immutable borrow across the `as_mut` refreshes below.
        let is_quiet = |obs: Option<&dyn crate::engine::RemoteControlObserver>| -> bool {
            if let Some(busy) = obs.and_then(|o| o.turn_busy()) {
                return !busy;
            }
            match turn_state.turn_active() {
                Some(active) => !active,
                None => turn_state.output_stale((rc_switch_durations().0 * 1000.0) as u64),
            }
        };
        match rc_phase {
            RcSwitchPhase::Idle => {}
            RcSwitchPhase::SendWhenQuiet { target_on } => {
                // The report is re-read right before the decision: "is the
                // turn over?" must not be answered from a report that is a
                // second or more old.
                if let Some(o) = rc_observer.as_mut() {
                    if let Some(status) = o.refresh_now() {
                        publish_rc(status);
                    }
                }
                // No limit while the engine's turn is still going: a long
                // tool call is silent, but it is not the end of the turn.
                if is_quiet(rc_observer.as_deref()) {
                    // The toggle command comes from the engine's observer
                    // (the command differs per engine and per target state).
                    match rc_observer
                        .as_ref()
                        .and_then(|o| o.switch_command(target_on))
                    {
                        Some(cmd) => {
                            let frame = crate::server::sessions::paste_frame(cmd.as_bytes());
                            let written = pty_input
                                .lock()
                                .unwrap_or_else(|e| e.into_inner())
                                .write_all(&frame, Instant::now() + Duration::from_secs(10))
                                .is_ok();
                            log_event(
                                &session.name,
                                if written {
                                    "Remote control switch command sent to the engine."
                                } else {
                                    "warning: could not send the remote control switch command to the engine."
                                },
                            );
                            // The switch timeout counts only from here.
                            rc_phase = RcSwitchPhase::Await {
                                deadline: Instant::now()
                                    + Duration::from_secs_f64(rc_switch_durations().1),
                                target_on,
                            };
                        }
                        None => {
                            // The engine has no command for this target state
                            // (the Claude Code off target): restart the engine
                            // process at the end of the turn, which resumes
                            // the same conversation without the option. An
                            // empty command is never written to the terminal.
                            log_event(
                                &session.name,
                                "Remote control switch: no toggle command for this state; the engine process will be restarted.",
                            );
                            rc_phase = RcSwitchPhase::Restart;
                        }
                    }
                }
            }
            RcSwitchPhase::Await {
                deadline,
                target_on,
            } => {
                let cur = rc_observer
                    .as_ref()
                    .map(|o| o.current().state.clone())
                    .unwrap_or_else(|| "Pending".to_string());
                let matches = (cur == "On" && target_on) || (cur == "Off" && !target_on);
                if matches {
                    log_event(
                        &session.name,
                        if target_on {
                            "Remote control is now on."
                        } else {
                            "Remote control is now off."
                        },
                    );
                    events.record(
                        &session.name,
                        if target_on {
                            "remote_control_on"
                        } else {
                            "remote_control_off"
                        },
                        if target_on {
                            "remote control switched on"
                        } else {
                            "remote control switched off"
                        },
                        &[("engine", serde_json::json!(engine))],
                    );
                    pty_input
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .notify_state_change();
                    rc_phase = RcSwitchPhase::Idle;
                } else if cur == "Unavailable" || Instant::now() > deadline {
                    rc_phase = RcSwitchPhase::Restart;
                }
            }
            RcSwitchPhase::Restart => {
                // The report is re-read right before the kill: the restart
                // must wait for the end of the turn, and that decision must
                // not rest on a report that is a second or more old.
                if let Some(o) = rc_observer.as_mut() {
                    if let Some(status) = o.refresh_now() {
                        publish_rc(status);
                    }
                }
                if is_quiet(rc_observer.as_deref()) {
                    // Never kill in the middle of a turn: wait for it to
                    // end, then restart the engine process only.
                    log_event(
                        &session.name,
                        "Remote control switch: restarting the engine process with the same conversation.",
                    );
                    if let KillResult::Reaped(Some(raw)) = kill_process_group_with_grace(
                        child_pid,
                        child_start_time,
                        Duration::from_secs_f64(session.kill_grace_secs),
                        Duration::from_secs_f64(session.kill_wait_secs),
                    ) {
                        captured_status =
                            Some(std::os::unix::process::ExitStatusExt::from_raw(raw));
                    }
                    break;
                }
            }
        }
        match poll_and_read_pty(pty.master, &mut buf, 100) {
            Ok(Some(0)) => {
                // EOF on PTY master
                break;
            }
            Ok(Some(n)) => {
                last_pty_output = Instant::now();
                let chunk = &buf[..n];
                // Turn state: every chunk is output (the silence fallback).
                turn_state.note_output();
                if !past_start {
                    startup_screen.process(chunk);
                }
                // Remote-control observer: the single PTY reader feeds it,
                // so no second reader is needed.
                if let Some(o) = rc_observer.as_mut() {
                    if let Some(status) = o.feed(chunk) {
                        publish_rc(status);
                    }
                }
                let chunk_str = String::from_utf8_lossy(chunk);
                let has_password = session.env.contains_key("OPENCODE_SERVER_PASSWORD")
                    || launch_plan
                        .env
                        .iter()
                        .any(|(k, _)| k == "OPENCODE_SERVER_PASSWORD");
                let has_dropped_banner = chunk_str
                    .lines()
                    .any(|l| should_drop_session_log_line(l, has_password));
                if let Some(ref b) = broadcaster {
                    if has_dropped_banner {
                        let filtered: String = chunk_str
                            .split_inclusive('\n')
                            .filter(|l| !should_drop_session_log_line(l, has_password))
                            .collect();
                        if !filtered.is_empty() {
                            b.broadcast(filtered.as_bytes());
                        }
                    } else {
                        b.broadcast(chunk);
                    }
                }
                if session.prefix_output {
                    for &byte in chunk {
                        line_buf.push(byte);
                        if byte == b'\n' {
                            let line_str = String::from_utf8_lossy(&line_buf);
                            if !should_drop_session_log_line(&line_str, has_password) {
                                let mut formatted =
                                    Vec::with_capacity(line_buf.len() + session.name.len() + 3);
                                formatted
                                    .extend_from_slice(format!("[{}] ", session.name).as_bytes());
                                formatted.extend_from_slice(&line_buf);
                                session_logs.append(&session.name, &formatted);
                            }
                            line_buf.clear();
                        }
                    }
                } else if has_dropped_banner {
                    let filtered: String = chunk_str
                        .split_inclusive('\n')
                        .filter(|l| !should_drop_session_log_line(l, has_password))
                        .collect();
                    if !filtered.is_empty() {
                        session_logs.append(&session.name, filtered.as_bytes());
                    }
                } else {
                    // Raw and immediate forwarding
                    session_logs.append(&session.name, chunk);
                }

                // Maintain rolling tail buffer
                tail_buf.extend_from_slice(&buf[..n]);
                if tail_buf.len() > 4096 {
                    let excess = tail_buf.len() - 4096;
                    tail_buf.drain(..excess);
                }
            }
            Ok(None) => {
                // Timeout (100ms)
                if session.prefix_output && !line_buf.is_empty() {
                    let mut formatted = Vec::with_capacity(line_buf.len() + session.name.len() + 3);
                    formatted.extend_from_slice(format!("[{}] ", session.name).as_bytes());
                    formatted.extend_from_slice(&line_buf);
                    session_logs.append(&session.name, &formatted);
                    line_buf.clear();
                }

                // Start screens nobody answers, checked every second.
                if !past_start
                    && startup_checked.is_none_or(|t| t.elapsed() >= Duration::from_secs(1))
                {
                    startup_checked = Some(Instant::now());
                    match crate::engine::setup::evaluate_startup_gate(
                        eng.past_start_screens(session, startup_since),
                        startup_started.elapsed(),
                        reported_start_blocked,
                        &startup_screen,
                    ) {
                        crate::engine::setup::StartupGateTransition::Wait => {}
                        crate::engine::setup::StartupGateTransition::Passed => {
                            past_start = true;
                            blocked_at_sign_in = false;
                            if reported_start_blocked {
                                crate::engine::setup::record_engine_setup_for(
                                    &session.name,
                                    crate::engine::setup::EngineSetupState::Ready,
                                    None,
                                );
                                let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                                if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                                    sess_st.status = SessionStatus::Running;
                                    sess_st.last_exit_reason = None;
                                    sess_st.start_blocked_lines.clear();
                                }
                            }
                            exit_reason = None;
                        }
                        crate::engine::setup::StartupGateTransition::EnterBlocked {
                            lines,
                            reason,
                        } => {
                            reported_start_blocked = true;
                            blocked_at_sign_in = is_antigravity
                                && lines
                                    .iter()
                                    .any(|l| l.to_lowercase().contains("not signed in"));
                            crate::engine::setup::record_engine_setup_for(
                                &session.name,
                                crate::engine::setup::EngineSetupState::Blocked,
                                Some(reason.clone()),
                            );
                            log_event(&session.name, &reason);
                            events.record(
                                &session.name,
                                "waiting_for_input",
                                "the start screen of the engine waits for an answer",
                                &[("engine", serde_json::json!(engine))],
                            );
                            exit_reason = Some("start blocked".to_string());
                            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                                sess_st.status = SessionStatus::StartBlocked;
                                sess_st.last_exit_reason = Some(reason);
                                sess_st.start_blocked_lines = lines;
                            }
                        }
                    }
                }

                // Inspect structured transcript entries for Claude Code
                // authentication errors. Terminal output is never matched, and
                // an expired access token with a refresh token is normal.
                // Drain any completed single-shot background auth probe without blocking.
                if let Some(rx) = auth_probe_rx.as_ref() {
                    match rx.try_recv() {
                        Ok(Some(ok)) => {
                            sign_in_auth_without_file = ok;
                            auth_probe_rx = None;
                        }
                        Ok(None) | Err(std::sync::mpsc::TryRecvError::Disconnected) => {
                            // Timeout, error, or shutdown = unknown: keep last state.
                            auth_probe_rx = None;
                        }
                        Err(std::sync::mpsc::TryRecvError::Empty) => {}
                    }
                }

                // File exchange across all sessions and jobs runs once per
                // agent in `daemon::spawn_shared_timers`.
                if (is_claude_session || is_antigravity)
                    && sign_in_checked.elapsed() >= sign_in_check_interval()
                {
                    sign_in_checked = Instant::now();
                    let antigravity_gen = is_antigravity
                        .then(|| antigravity_sign_in_generation(&agent_home, &session.env))
                        .flatten();
                    let agent_has_sign_in = if is_antigravity {
                        antigravity_gen.is_some()
                    } else {
                        crate::core::run_home::has_agent_sign_in(
                            &agent_home,
                            ".claude/.credentials.json",
                        )
                    };
                    // Only launch a single-shot auth probe on a background thread
                    // when `.credentials.json` disappears (never every 3 s and
                    // never blocking the supervision loop). A session using an
                    // API key, env token, or cloud provider works without it.
                    if is_claude_session
                        && !agent_has_sign_in
                        && sign_in_prev_has_file
                        && auth_probe_rx.is_none()
                    {
                        let (tx, rx) = std::sync::mpsc::channel();
                        let bin = session.claude_code_binary.clone();
                        let env_map = session.env.clone();
                        let stop = Arc::clone(&auth_probe_stop);
                        let timeout = if cfg!(test) {
                            Duration::from_millis(400)
                        } else {
                            Duration::from_secs(5)
                        };
                        std::thread::spawn(move || {
                            let (ok, reason) = crate::orchestrate::readiness::claude_readiness(
                                &bin, &env_map, timeout, &stop,
                            );
                            let result = if ok {
                                Some(true)
                            } else if reason == "not-logged-in" {
                                Some(false)
                            } else {
                                // Timeout, error, or shutdown = unknown.
                                None
                            };
                            let _ = tx.send(result);
                        });
                        auth_probe_rx = Some(rx);
                    } else if agent_has_sign_in {
                        sign_in_auth_without_file = true;
                    }
                    sign_in_prev_has_file = agent_has_sign_in;
                    let agent_gen = if is_antigravity {
                        antigravity_gen
                    } else if agent_has_sign_in {
                        crate::core::run_home::sign_in_generation(
                            &agent_home,
                            ".claude/.credentials.json",
                        )
                    } else {
                        None
                    };
                    // Follow the active main transcript after /clear or fork.
                    if is_claude_session {
                        use crate::engine::claude_code::transcript::{
                            discover_active_transcript, ActiveTranscript,
                        };
                        match discover_active_transcript(
                            &active_session_file,
                            sign_in_process_start,
                            &previous_transcripts,
                        ) {
                            ActiveTranscript::Unchanged => {}
                            ActiveTranscript::Switched {
                                path,
                                session_id: new_sid,
                            } => {
                                previous_transcripts.insert(active_session_file.clone());
                                active_session_file = path.clone();
                                transcript_ambiguous = false;
                                let _ = sign_in_tracker.switch_to(&active_session_file);
                                let mut cfg = config_slot.lock().unwrap_or_else(|e| e.into_inner());
                                cfg.session_id = new_sid;
                                if cfg.transcript_path.is_some() {
                                    cfg.transcript_path = Some(path);
                                }
                                *force_resume = true;
                            }
                            ActiveTranscript::Ambiguous => {
                                transcript_ambiguous = true;
                            }
                        }
                        let _ = sign_in_tracker.poll(&active_session_file);
                    }

                    // A quiet session writes no error into its transcript when
                    // its sign-in is lost; only its Remote Control goes off.
                    let remote_off = is_claude_session
                        && rc_observer.as_deref().is_some_and(|o| {
                            o.current().state == crate::orchestrate::remote_control::STATE_OFF
                        });
                    remote_off_since =
                        remote_off.then(|| remote_off_since.unwrap_or_else(Instant::now));
                    let remote_dropped =
                        remote_off_since.is_some_and(|t| t.elapsed() >= remote_off_grace());
                    // Antigravity asks for the sign-in on its start screen and
                    // does not read a new one while it waits there.
                    let is_signed_out_now = if is_antigravity {
                        blocked_at_sign_in || (!agent_has_sign_in && sign_in_started_gen.is_some())
                    } else {
                        sign_in_tracker.auth_error
                            || (!agent_has_sign_in && !sign_in_auth_without_file)
                    };
                    antigravity_signed_out |= is_antigravity && is_signed_out_now;
                    let health_changed = {
                        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                        match st.sessions.get_mut(&session.name) {
                            Some(sess_st) => {
                                let was_signed_out =
                                    sess_st.last_health_result.as_deref() == Some("not-logged-in");
                                if is_signed_out_now != was_signed_out {
                                    let health = if is_signed_out_now {
                                        "not-logged-in"
                                    } else {
                                        "ok"
                                    };
                                    sess_st.last_health_result = Some(health.to_string());
                                }
                                is_signed_out_now != was_signed_out
                            }
                            None => false,
                        }
                    };
                    if health_changed {
                        if is_signed_out_now {
                            events.record(
                                &session.name,
                                "signed_out",
                                "sign-in lost; waiting for re-authentication",
                                &[],
                            );
                        } else {
                            events.record(&session.name, "signed_in", "sign-in restored", &[]);
                        }
                        save_shared_state(state_root, shared_state);
                    }

                    let already_restarted = SIGN_IN_RESTARTED_GEN
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .get(&session.name)
                        .copied();
                    if !transcript_ambiguous
                        && should_restart_for_sign_in(
                            true,
                            sign_in_tracker.auth_error || remote_dropped || antigravity_signed_out,
                            sign_in_started_gen,
                            agent_gen,
                            already_restarted,
                            blocked_at_sign_in || is_quiet(rc_observer.as_deref()),
                        )
                    {
                        if let Some(cur) = agent_gen {
                            SIGN_IN_RESTARTED_GEN
                                .lock()
                                .unwrap_or_else(|e| e.into_inner())
                                .insert(session.name.clone(), cur);
                        }
                        tracing::info!(
                            component = "sign-in",
                            session = %session.name,
                            reason = if sign_in_tracker.auth_error {
                                "structured authentication error followed by a newer agent sign-in"
                            } else if antigravity_signed_out {
                                "the session was signed out and the agent has a new sign-in"
                            } else {
                                "Remote Control went off and the agent has a newer sign-in"
                            },
                            "restarting signed-out idle session to apply new sign-in"
                        );
                        log_event(
                            &session.name,
                            "Restarting signed-out session now that it is idle and a new sign-in is available on the Agent; conversation will resume.",
                        );
                        let reaped = kill_process_group_with_grace(
                            child_pid,
                            child_start_time,
                            Duration::from_secs_f64(session.kill_grace_secs),
                            Duration::from_secs_f64(session.kill_wait_secs),
                        );
                        match reaped {
                            KillResult::Reaped(Some(status)) => {
                                captured_status =
                                    Some(std::os::unix::process::ExitStatusExt::from_raw(status));
                            }
                            KillResult::Reaped(None) => {
                                if let Some(s) = tracked_child.recover_echild(
                                    &std::io::Error::from_raw_os_error(libc::ECHILD),
                                ) {
                                    captured_status = Some(s);
                                }
                            }
                            KillResult::Unkillable => {
                                child_is_unkillable = true;
                            }
                        }
                        exit_reason = Some("sign-in renewed".to_string());
                        sign_in_restart = true;
                        break;
                    }
                }

                // Hang detection
                if session.hang_timeout_secs > 0.0
                    && last_pty_output.elapsed()
                        >= Duration::from_secs_f64(session.hang_timeout_secs)
                {
                    log_event(
                        &session.name,
                        &format!(
                            "Hang detected (no output for {:.1}s). Terminating process group...",
                            session.hang_timeout_secs
                        ),
                    );
                    let reaped = kill_process_group_with_grace(
                        child_pid,
                        child_start_time,
                        Duration::from_secs_f64(session.kill_grace_secs),
                        Duration::from_secs_f64(session.kill_wait_secs),
                    );
                    match reaped {
                        KillResult::Reaped(Some(status)) => {
                            captured_status =
                                Some(std::os::unix::process::ExitStatusExt::from_raw(status));
                        }
                        KillResult::Reaped(None) => {
                            if let Some(s) = tracked_child
                                .recover_echild(&std::io::Error::from_raw_os_error(libc::ECHILD))
                            {
                                captured_status = Some(s);
                            }
                        }
                        KillResult::Unkillable => {
                            child_is_unkillable = true;
                        }
                    }
                    exit_reason = Some("hang detected".to_string());
                    break;
                }

                // Check if child has exited
                match child.try_wait() {
                    Ok(Some(s)) => {
                        captured_status = Some(s);
                        break;
                    }
                    Ok(None) => {}
                    Err(e) => {
                        if let Some(s) = tracked_child.recover_echild(&e) {
                            captured_status = Some(s);
                        }
                        break;
                    }
                }
            }
            Err(e) => {
                log_error(
                    &session.name,
                    "degraded",
                    &e.to_string(),
                    "PTY forwarder error",
                );
                break;
            }
        }
    }

    // End of the PTY stream: release whatever the redactor is still holding so
    // live viewers see the same tail as the log replay.
    if let Some(ref b) = broadcaster {
        b.flush();
    }

    // The spawn's iteration ended (stop, restart, crash, or shutdown): end the
    // background warm-up that was tied to this spawn so it never outlives it.
    // Signal any in-flight background auth probe to exit promptly.
    auth_probe_stop.store(true, Ordering::SeqCst);
    // Stop any per-spawn background warm-up thread.
    spawn_stop.store(true, Ordering::SeqCst);

    // Flush any remaining partial line in prefix mode
    if session.prefix_output && !line_buf.is_empty() {
        let mut formatted = Vec::with_capacity(line_buf.len() + session.name.len() + 3);
        formatted.extend_from_slice(format!("[{}] ", session.name).as_bytes());
        formatted.extend_from_slice(&line_buf);
        session_logs.append(&session.name, &formatted);
        line_buf.clear();
    }

    // 8. Clean up process & master fd
    // Reclaim the shared PTY slot (any in-flight API message races the close
    // and drops cleanly) before the master fd is closed.
    drop(_pty_slot_guard);
    pty.close_master();

    if captured_status.is_none() {
        match child.try_wait() {
            Ok(Some(s)) => {
                captured_status = Some(s);
            }
            Err(e) => {
                if let Some(s) = tracked_child.recover_echild(&e) {
                    captured_status = Some(s);
                }
            }
            Ok(None) => {}
        }
    }

    let mut pty_exited_on_its_own = false;

    if captured_status.is_none()
        && !shutdown.load(Ordering::SeqCst)
        && !paused.load(Ordering::SeqCst)
    {
        // Child is still alive after PTY EOF/error.
        // Wait up to pty_eof_grace_secs before escalating to kill_process_group_with_grace.
        let pty_eof_grace = Duration::from_secs_f64(session.pty_eof_grace_secs);
        let grace_start = Instant::now();
        while grace_start.elapsed() < pty_eof_grace
            && !shutdown.load(Ordering::SeqCst)
            && !paused.load(Ordering::SeqCst)
        {
            match child.try_wait() {
                Ok(Some(s)) => {
                    captured_status = Some(s);
                    pty_exited_on_its_own = true;
                    break;
                }
                Ok(None) => thread::sleep(Duration::from_millis(50)),
                Err(e) => {
                    if let Some(s) = tracked_child.recover_echild(&e) {
                        captured_status = Some(s);
                        pty_exited_on_its_own = true;
                    }
                    break;
                }
            }
        }

        if captured_status.is_none() && !shutdown.load(Ordering::SeqCst) {
            log_event(
                &session.name,
                &format!(
                    "PTY closed and child still alive after {:.1}s grace. Killing process group (reason: pty-closed)...",
                    session.pty_eof_grace_secs
                ),
            );
            let reaped = kill_process_group_with_grace(
                child_pid,
                child_start_time,
                Duration::from_secs_f64(session.kill_grace_secs),
                Duration::from_secs_f64(session.kill_wait_secs),
            );
            match reaped {
                KillResult::Reaped(Some(status)) => {
                    captured_status = Some(std::os::unix::process::ExitStatusExt::from_raw(status));
                }
                KillResult::Reaped(None) => {
                    if let Some(s) = tracked_child
                        .recover_echild(&std::io::Error::from_raw_os_error(libc::ECHILD))
                    {
                        captured_status = Some(s);
                    }
                }
                KillResult::Unkillable => {
                    child_is_unkillable = true;
                }
            }
            if exit_reason.is_none() {
                exit_reason = Some("pty-closed".to_string());
            }
        }
    }

    // Bounded child wait: do not block in child.wait() if child is still alive.
    // Poll try_wait, honouring shutdown and kill-grace/kill-wait deadlines (SIGTERM -> SIGKILL -> bounded wait).
    if captured_status.is_none() && !child_is_unkillable {
        let kill_grace = Duration::from_secs_f64(session.kill_grace_secs);
        let kill_wait = Duration::from_secs_f64(session.kill_wait_secs);
        let res = bounded_child_escalation(
            child_pid,
            child_start_time,
            &mut child,
            kill_grace,
            kill_wait,
            |p, st, opt| unsafe { libc::waitpid(p, st, opt) },
        );
        match res {
            KillResult::Reaped(Some(status)) => {
                captured_status = Some(std::os::unix::process::ExitStatusExt::from_raw(status));
            }
            KillResult::Reaped(None) => {
                if let Some(s) =
                    tracked_child.recover_echild(&std::io::Error::from_raw_os_error(libc::ECHILD))
                {
                    captured_status = Some(s);
                }
            }
            KillResult::Unkillable => {
                child_is_unkillable = true;
            }
        }
    }
    drop(tracked_child);

    if child_is_unkillable {
        log_event(
            &session.name,
            &format!("child pid {} unkillable (uninterruptible)", child_pid),
        );
        exit_reason = Some("unkillable".to_string());
    } else {
        child_pid_tracker.store(0, Ordering::SeqCst);
        child_start_tracker.store(0, Ordering::SeqCst);
    }
    let uptime = start_time_instant.elapsed().as_secs_f64();

    let exit_code = captured_status.as_ref().and_then(|s| s.code());
    let exit_signal = captured_status.as_ref().and_then(|s| s.signal());

    // A reason decided while the run was live (sign-in renewed, pty-closed,
    // hang, start blocked, unkillable) is authoritative over anything derived
    // from the terminal. It is taken here so the rc/signal fallback below never
    // masks the terminal classification for an abnormal exit.
    let persisted_reason = exit_reason.take();

    // The rc/signal itself is a fact (never free text), used only as a fallback
    // when neither a reliable reason nor a terminal phrase matched.
    let code_reason = if exit_code == Some(125) {
        // 125 is the sandbox launcher's "setup failed, command never ran".
        // Its first line is the launcher's own message: no engine has written yet.
        let first: String =
            crate::core::job::strip_ansi_escapes(&String::from_utf8_lossy(&tail_buf))
                .lines()
                .map(str::trim)
                .find(|l| !l.is_empty())
                .unwrap_or("")
                .chars()
                .filter(|c| !c.is_control())
                .take(200)
                .collect();
        Some(format!("sandbox-setup-failed (rc=125): {first}"))
    } else if let Some(code) = exit_code {
        Some(format!("exit: {code}"))
    } else {
        exit_signal.map(|sig| format!("signal: {sig}"))
    };

    // Whether this run ends by request. A stop always names itself as the
    // reason; it is never shadowed by a pattern or the terminal.
    let stopped_by_operator = is_desired_stopped(shared_state, &session.name);
    let paused_by_operator = paused.load(Ordering::SeqCst);
    let supervisor_stopped =
        shutdown.load(Ordering::SeqCst) || paused_by_operator || stopped_by_operator;
    let next = if supervisor_stopped {
        "stop"
    } else {
        "restart"
    };

    // The reason, from reliable sources first — never free terminal text.
    // Order: (1) a requested stop, (2) a reason decided while the run was live,
    // (3) the auth probe's sign-in state, (4) the API error the transcript of this
    // run ends at, (5) known engine-form terminal lines — and (5) only for a
    // non-zero, unrequested exit, so a clean exit is never labelled by what the
    // conversation happened to talk about. The remaining rc/signal is the
    // fallback.
    let sign_in_state = {
        let st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(&session.name)
            .and_then(|s| s.last_health_result.clone())
    };
    let reason = if supervisor_stopped {
        if stopped_by_operator {
            "stopped on request".to_string()
        } else if paused_by_operator {
            "paused on request".to_string()
        } else {
            "stopped by the supervisor".to_string()
        }
    } else if let Some(persisted) = persisted_reason {
        persisted
    } else {
        if eng.has_session_transcript() {
            // The last lines may have been written after the last look.
            let _ = sign_in_tracker.poll(&active_session_file);
        }
        classify_exit_reason(
            sign_in_state.as_deref(),
            sign_in_tracker.api_error.as_ref(),
            exit_code,
            &classify_clean_text(&tail_buf),
        )
        .or(code_reason)
        .unwrap_or_else(|| "unknown; see the session transcript and terminal".to_string())
    };

    crate::orchestrate::logging::log_exit(&crate::orchestrate::logging::SessionExit {
        session_name: session.name.clone(),
        engine: engine.clone(),
        exit_code,
        exit_signal,
        uptime_secs: uptime,
        restart_count: *restart_count,
        supervisor_stopped,
        next: next.to_string(),
        reason: reason.clone(),
    });

    let exit_event = if supervisor_stopped {
        "stopped"
    } else {
        "exited"
    };
    events.record(
        &session.name,
        exit_event,
        &format!("session exited on engine {engine} ({reason}); {next}"),
        &[
            ("engine", serde_json::json!(engine)),
            (
                "exit_code",
                exit_code
                    .map(|c| serde_json::json!(c))
                    .unwrap_or(serde_json::Value::Null),
            ),
            (
                "exit_signal",
                exit_signal
                    .map(|s| serde_json::json!(s))
                    .unwrap_or(serde_json::Value::Null),
            ),
            ("uptime_secs", serde_json::json!(uptime)),
            ("restart_count", serde_json::json!(*restart_count)),
            ("reason", serde_json::json!(reason)),
            ("next", serde_json::json!(next)),
        ],
    );

    // Self-healing: if launch with --session-id exited within the configured
    // resume-failure uptime window and output contains "already in use",
    // switch to --resume for subsequent launches in memory.
    let tail_str_owned = String::from_utf8_lossy(&tail_buf).into_owned();

    // Record this run's usage into the quota ledger (best-effort). Sessions
    // keep no durable log file, so the only usage source is the structured
    // output this run captured on the PTY (antigravity's stream-json emits it; claude
    // and opencode session transports generally do not). Keyed on
    // `(session_name, run_index)` so each spawn-to-exit run records exactly
    // once across the session's resume/restart cycles.
    if let Some(usage) = eng.extract_usage(&tail_str_owned) {
        crate::core::quota::ledger::record_usage_for_session(
            state_root,
            &session.name,
            &engine,
            "",
            *restart_count,
            &usage,
        );
    }
    let tail_str = &tail_str_owned;
    if is_antigravity
        && is_resume
        && exit_code != Some(0)
        && uptime <= session.resume_fail_uptime_secs
        && crate::engine::antigravity::output_contains_antigravity_resume_not_found(tail_str)
    {
        *force_fresh_antigravity = true;
        log_event(
            &session.name,
            "Antigravity resume exited early with missing conversation; forcing one fresh start on next launch",
        );
    }

    // The claude-only resume/transcript machinery: an antigravity session never
    // resumes a claude transcript (its conversation lives in antigravity's own store,
    // keyed by `--conversation`), so the `already in use` switch and the
    // fast-resume quarantine do not apply.
    if eng.has_session_transcript() {
        if !is_resume
            && uptime <= session.resume_fail_uptime_secs
            && !*force_resume
            && tail_str.contains("already in use")
        {
            log_event(
                &session.name,
                "Detected 'already in use' with --session-id; switching to --resume for subsequent launches",
            );
            *force_resume = true;
        }

        let fingerprint_after = get_transcript_fingerprint(&session_file);
        if fingerprint_after.is_none() {
            resume_fail_tracker.reset();
        } else if let (Some(last_fp), Some(curr_fp)) = (
            resume_fail_tracker.last_fingerprint(),
            fingerprint_after.as_ref(),
        ) {
            if last_fp != curr_fp {
                resume_fail_tracker.reset();
            }
        }

        if is_resume && exit_code != Some(0) && uptime <= session.resume_fail_uptime_secs {
            if output_contains_resume_not_found(tail_str) {
                if fingerprint_before.is_some() && fingerprint_after == fingerprint_before {
                    let count = resume_fail_tracker.record_failure(fingerprint_after);
                    if session.resume_fail_quarantine_after > 0
                        && count >= session.resume_fail_quarantine_after
                    {
                        match quarantine_corrupt_session_file(&session_file) {
                            Ok(backup) => {
                                log_event(
                                    &session.name,
                                    &format!(
                                        "Session transcript failed to resume {} consecutive times within {:.1}s with missing session error ('{}') and identical size/mtime. Quarantined {} -> {} and starting fresh with --session-id.",
                                        count,
                                        session.resume_fail_uptime_secs,
                                        RESUME_NOT_FOUND_ERROR,
                                        session_file.display(),
                                        backup.display()
                                    ),
                                );
                                *force_resume = false;
                                resume_fail_tracker.reset();
                            }
                            Err(e) => {
                                log_error(
                                    &session.name,
                                    "degraded",
                                    &e.to_string(),
                                    "failed to quarantine a stuck session transcript",
                                );
                            }
                        }
                    } else {
                        log_event(
                            &session.name,
                            &format!(
                                "Resume failed early with missing session error (consecutive fast resume failures: {}/{}); {} not quarantined (no decision yet), retrying next iteration.",
                                count,
                                session.resume_fail_quarantine_after,
                                session_file.display()
                            ),
                        );
                    }
                } else {
                    resume_fail_tracker.reset();
                }
            }
            // Failures whose output does not contain the resume error neither count nor reset an existing streak.
        } else if !is_resume || exit_code == Some(0) {
            resume_fail_tracker.reset();
        }
    }

    // Release the lock before the write.
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.pid = if child_is_unkillable {
                Some(child_pid)
            } else {
                None
            };
            sess_st.uptime_secs = Some(uptime);
            sess_st.last_exit_reason = Some(reason.clone());
            if child_is_unkillable {
                sess_st.status = SessionStatus::Failed;
            }
        }
    }
    save_shared_state(state_root, shared_state);

    if shutdown.load(Ordering::SeqCst) {
        {
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                sess_st.status = SessionStatus::Stopped;
            }
        }
        save_shared_state(state_root, shared_state);
        return false;
    }

    // Controlled stop (STOP control from the sessions API): the child was
    // deliberately killed, not crashed. Exit without crash accounting so a
    // STOP never trips max_crashes or flips the session to Failed.
    if paused.load(Ordering::SeqCst) || is_desired_stopped(shared_state, &session.name) {
        {
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                sess_st.pid = None;
                sess_st.status = SessionStatus::Stopped;
            }
        }
        save_shared_state(state_root, shared_state);
        return false;
    }

    if child_is_unkillable {
        *restart_count += 1;
        {
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                sess_st.restart_count = *restart_count;
            }
        }
        handle_failed_cooldown(
            session,
            state_root,
            shared_state,
            shutdown,
            paused,
            Some(child_pid_tracker),
            Some(child_start_tracker),
            crash_tracker,
            restart_count,
            Some(child_pid),
        );
        return !shutdown.load(Ordering::SeqCst);
    }

    if let Some(own) = &own_home {
        take_back_sign_in(session, &agent_home, state_root, &own.home);
    }

    // A planned restart after a new sign-in on the Agent is not a crash: do
    // not bump crash counters or trip backoff/max_crashes, and relaunch right
    // away so the conversation resumes with the new sign-in.
    if sign_in_restart {
        {
            let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
            if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                sess_st.last_health_result = None;
                sess_st.last_exit_reason = Some("sign-in renewed".to_string());
            }
        }
        save_shared_state(state_root, shared_state);
        return !shutdown.load(Ordering::SeqCst);
    }

    // 9. Backoff & crash window accounting
    *restart_count += 1;
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.restart_count = *restart_count;
        }
    }

    let pty_healthy = pty_exited_on_its_own && exit_code == Some(0);
    let healthy = pty_healthy || backoff_mgr.on_run_finished(uptime);
    if healthy {
        crash_tracker.clear();
        resume_fail_tracker.reset();
        if pty_healthy {
            backoff_mgr.reset();
        }
    } else {
        let now_epoch = SystemTime::now()
            .duration_since(SystemTime::UNIX_EPOCH)
            .map(|d| d.as_secs_f64())
            .unwrap_or(0.0);

        let failed = crash_tracker.record_crash(now_epoch);

        if failed {
            // Release the lock before the write.
            {
                let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
                if let Some(sess_st) = st.sessions.get_mut(&session.name) {
                    sess_st.status = SessionStatus::Failed;
                }
            }
            save_shared_state(state_root, shared_state);

            // Fix #3: cooldown + resume instead of sleeping forever.
            handle_failed_cooldown(
                session,
                state_root,
                shared_state,
                shutdown,
                paused,
                Some(child_pid_tracker),
                Some(child_start_tracker),
                crash_tracker,
                restart_count,
                None,
            );
            // After cooldown, resume supervising.
            return !shutdown.load(Ordering::SeqCst);
        }
    }

    // Fix #4: compute backoff from sliding window.
    let now_epoch = SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .map(|d| d.as_secs_f64())
        .unwrap_or(0.0);
    let backoff_duration = swb.record_restart_and_delay(now_epoch);

    // Release the lock before the write.
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.status = SessionStatus::Backoff;
        }
    }
    save_shared_state(state_root, shared_state);

    log_event(
        &session.name,
        &format!(
            "Backing off for {:.2}s before retry...",
            backoff_duration.as_secs_f64()
        ),
    );

    let sleep_start = Instant::now();
    while sleep_start.elapsed() < backoff_duration {
        if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }

    true
}

fn handle_spawn_error(
    ctx: &SessionIterationContext,
    swb: &mut SlideWindowBackoff,
    crash_tracker: &mut CrashWindowTracker,
    restart_count: &mut u32,
    reason: String,
) {
    let session = ctx.session;
    let state_root = ctx.state_root;
    let shared_state = ctx.shared_state;
    let shutdown = ctx.shutdown;
    let paused = ctx.paused;
    *restart_count += 1;
    let now_epoch = SystemTime::now()
        .duration_since(SystemTime::UNIX_EPOCH)
        .map(|d| d.as_secs_f64())
        .unwrap_or(0.0);

    let failed = crash_tracker.record_crash(now_epoch);

    // Release the lock before the write.
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(sess_st) = st.sessions.get_mut(&session.name) {
            sess_st.restart_count = *restart_count;
            sess_st.last_exit_reason = Some(reason);
            if failed {
                sess_st.status = SessionStatus::Failed;
            } else {
                sess_st.status = SessionStatus::Backoff;
            }
        }
    }
    save_shared_state(state_root, shared_state);

    if failed {
        // Fix #3: cooldown + resume.
        handle_failed_cooldown(
            session,
            state_root,
            shared_state,
            shutdown,
            paused,
            None,
            None,
            crash_tracker,
            restart_count,
            None,
        );
        return;
    }

    // Fix #4: sliding window backoff.
    let backoff_duration = swb.record_restart_and_delay(now_epoch);
    let sleep_start = Instant::now();
    while sleep_start.elapsed() < backoff_duration {
        if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }
}

/// Returns `true` when `line` is a sensitive or noisy `opencode serve` banner
/// that must not reach session logs or attached terminals.
fn should_drop_session_log_line(line: &str, has_password: bool) -> bool {
    crate::engine::opencode::serve::should_drop_server_password_line(line)
        || crate::engine::opencode::serve::should_drop_unsecured_server_warning(line, has_password)
}

fn is_desired_stopped(shared_state: &Arc<Mutex<SupervisorState>>, name: &str) -> bool {
    let st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
    st.sessions
        .get(name)
        .and_then(|s| s.desired_state.as_deref())
        == Some("stopped")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_format_tail_utf8_safe_ascii() {
        let data = b"Hello, world!\nLine 2";
        let tail = format_tail_utf8_safe(data, 10);
        assert_eq!(tail, "ld!\\nLine 2");
    }

    #[test]
    fn test_format_tail_utf8_safe_multibyte_straddle() {
        // '─' is 3 bytes: 0xE2, 0x94, 0x80
        // '🤖' is 4 bytes: 0xF0, 0x9F, 0xA4, 0x96
        let mut data = Vec::new();
        data.extend_from_slice("prefix: ".as_bytes());
        for _ in 0..100 {
            data.extend_from_slice("───────".as_bytes());
            data.extend_from_slice("🤖".as_bytes());
        }
        // Test slicing at various offsets that land in the middle of multi-byte characters
        for max_bytes in [1, 2, 3, 4, 5, 10, 25, 50, 100, 500] {
            let tail = format_tail_utf8_safe(&data, max_bytes);
            // Must not panic and must produce valid string
            assert!(!tail.is_empty());
        }
    }

    #[test]
    fn test_format_tail_utf8_safe_empty() {
        let tail = format_tail_utf8_safe(b"", 500);
        assert_eq!(tail, "");
    }

    #[test]
    fn test_format_tail_utf8_safe_shorter_than_max() {
        let data = "Short string 🚀".as_bytes();
        let tail = format_tail_utf8_safe(data, 500);
        assert_eq!(tail, "Short string 🚀");
    }

    #[test]
    fn test_bounded_child_escalation_unkillable() {
        // Spawns a real child; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let mut child = Command::new("sleep")
            .arg("60")
            .spawn()
            .expect("spawn child");
        let child_pid = child.id();

        let start = Instant::now();
        let grace = Duration::from_millis(40);
        let kill_wait = Duration::from_millis(40);

        // Stub waitpid: always returns 0 (child appears unwaitable / stuck in D-state)
        let res = bounded_child_escalation(
            child_pid,
            crate::core::job::get_process_start_time(child_pid),
            &mut child,
            grace,
            kill_wait,
            |_p, _status, _opt| 0,
        );
        let elapsed = start.elapsed();

        // Clean up child process cleanly
        let _ = child.kill();
        let _ = child.wait();

        assert_eq!(res, KillResult::Unkillable);
        assert!(
            elapsed >= Duration::from_millis(70),
            "elapsed {:?} should be at least grace + kill_wait",
            elapsed
        );
        assert!(
            elapsed < Duration::from_millis(300),
            "elapsed {:?} exceeded bounded deadline",
            elapsed
        );
    }

    #[test]
    fn test_bounded_child_escalation_reaped_on_term() {
        // Spawns a real child; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        use std::os::unix::process::CommandExt;
        let mut cmd = Command::new("sleep");
        cmd.arg("60");
        cmd.process_group(0);
        let mut child = cmd.spawn().expect("spawn child");
        let child_pid = child.id();

        let grace = Duration::from_millis(500);
        let kill_wait = Duration::from_millis(500);

        let res = bounded_child_escalation(
            child_pid,
            crate::core::job::get_process_start_time(child_pid),
            &mut child,
            grace,
            kill_wait,
            |p, st, opt| unsafe { libc::waitpid(p, st, opt) },
        );

        assert!(res.is_reaped());
    }

    fn make_test_session(name: &str) -> SessionConfig {
        SessionConfig {
            name: name.to_string(),
            workdir: PathBuf::from("/tmp"),
            session_id: "id-test".to_string(),
            claude_code_binary: PathBuf::from("claude"),
            claude_args: vec![],
            antigravity_binary: std::path::PathBuf::from("antigravity"),
            env: std::collections::HashMap::new(),
            session_file: None,
            transcript_path: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 5.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 5.0,
            pty_eof_grace_secs: 10.0,
            kill_wait_secs: 15.0,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 2.0,
            max_backoff_secs: 60.0,
            healthy_run_secs: 30.0,
            max_crashes: 5,
            crash_window_secs: 60.0,
            prefix_output: false,
            failed_cooldown_secs: 300.0,
            backoff_window_secs: 600.0,
            resume_fail_quarantine_after: 5,
            resume_fail_uptime_secs: 5.0,
            repository: None,
        }
    }

    #[test]
    fn test_handle_failed_cooldown_with_stuck_pid() {
        let mut session = make_test_session("test-session");
        session.failed_cooldown_secs = 0.02;

        let state_root = std::env::temp_dir().join(format!(
            "test_state_root_{}_{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::SystemTime::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        let _ = std::fs::remove_dir_all(&state_root);
        std::fs::create_dir_all(&state_root).unwrap();
        let shared_state = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        {
            let mut st = shared_state.lock().unwrap();
            let mut sess = SessionState::new("test-session".to_string());
            sess.status = SessionStatus::Failed;
            sess.pid = Some(12345);
            st.sessions.insert("test-session".to_string(), sess);
        }
        let shutdown = Arc::new(AtomicBool::new(false));
        let child_pid_tracker = Arc::new(AtomicU32::new(12345));
        let child_start_tracker = Arc::new(AtomicU64::new(0));
        let mut crash_tracker = CrashWindowTracker::new(3, 60.0);
        crash_tracker.record_crash(1.0);
        let mut restart_count = 5;

        let mut check_count = 0;
        handle_failed_cooldown_custom(
            &session,
            &state_root,
            &shared_state,
            &shutdown,
            &shutdown,
            Some(&child_pid_tracker),
            Some(&child_start_tracker),
            &mut crash_tracker,
            &mut restart_count,
            Some(12345),
            |_pid| {
                check_count += 1;
                // Alive on first check, gone on second
                check_count <= 1
            },
        );

        assert_eq!(restart_count, 0);
        assert_eq!(child_pid_tracker.load(Ordering::SeqCst), 0);
        let st = shared_state.lock().unwrap();
        let sess = st.sessions.get("test-session").unwrap();
        assert_eq!(sess.status, SessionStatus::Starting);
        assert_eq!(sess.pid, None);
        let _ = std::fs::remove_dir_all(&state_root);
    }

    #[test]
    fn test_session_a2a_self_name_identity() {
        let _g = crate::test_env_lock();
        let saved_prefix = std::env::var("A2A_SELF_PREFIX").ok();
        let saved_name = std::env::var("A2A_SELF_NAME").ok();

        std::env::set_var("A2A_SELF_PREFIX", "kubeadp-agent-orchestrator-service");
        std::env::remove_var("A2A_SELF_NAME");

        let mut cmd = Command::new("claude");
        crate::core::runner::apply_a2a_self_name(&mut cmd, "project-a");

        let self_name = cmd
            .get_envs()
            .find(|(k, _)| *k == std::ffi::OsStr::new("A2A_SELF_NAME"))
            .and_then(|(_, v)| v.map(|v| v.to_string_lossy().into_owned()));
        assert_eq!(
            self_name.as_deref(),
            Some("kubeadp-agent-orchestrator-service/project-a")
        );

        // Restore env
        if let Some(p) = saved_prefix {
            std::env::set_var("A2A_SELF_PREFIX", p);
        } else {
            std::env::remove_var("A2A_SELF_PREFIX");
        }
        if let Some(n) = saved_name {
            std::env::set_var("A2A_SELF_NAME", n);
        } else {
            std::env::remove_var("A2A_SELF_NAME");
        }
    }

    // -- Engine isolation: a session always runs on its Agent's engine, and no
    //    other engine's binary may be launched for it. --

    static ISO_DIR_COUNTER: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);

    fn iso_test_dir() -> PathBuf {
        let cnt = ISO_DIR_COUNTER.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::SystemTime::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let dir = std::env::temp_dir().join(format!(
            "session_engine_iso_{}_{}_{}",
            std::process::id(),
            cnt,
            nanos
        ));
        std::fs::create_dir_all(&dir).expect("create test dir");
        dir
    }

    /// A tiny executable shell script that just succeeds (used as a stand-in
    /// engine binary so `session_command` / spawn can be exercised without a
    /// real engine).
    fn iso_fake_binary(dir: &Path, name: &str) -> PathBuf {
        let bin = dir.join(name);
        std::fs::write(&bin, "#!/bin/sh\nexit 0\n").expect("write fake engine binary");
        use std::os::unix::fs::PermissionsExt;
        let mut perms = std::fs::metadata(&bin)
            .expect("fake engine binary")
            .permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&bin, perms).expect("chmod fake engine binary");
        bin
    }

    /// Same, but records which binary was launched (its `argv[0]`, i.e. the
    /// full path the engine resolves to) by appending to `record`, then
    /// succeeds. Lets a test assert exactly WHICH engine binary was invoked.
    fn iso_fake_binary_record(dir: &Path, name: &str, record: &Path) -> PathBuf {
        let bin = dir.join(name);
        let record = record.to_string_lossy().to_string();
        std::fs::write(
            &bin,
            format!("#!/bin/sh\necho \"$0\" >> {record}\nexit 0\n"),
        )
        .expect("write recording fake engine binary");
        use std::os::unix::fs::PermissionsExt;
        let mut perms = std::fs::metadata(&bin)
            .expect("fake engine binary")
            .permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&bin, perms).expect("chmod fake engine binary");
        bin
    }

    fn iso_session_config(dir: &Path) -> SessionConfig {
        SessionConfig {
            name: "iso-session".to_string(),
            workdir: dir.to_path_buf(),
            session_id: "iso-1234".to_string(),
            claude_code_binary: dir.join("claude-code"),
            claude_args: vec![],
            antigravity_binary: dir.join("antigravity"),
            env: std::collections::HashMap::new(),
            session_file: None,
            transcript_path: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 5.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 5.0,
            pty_eof_grace_secs: 10.0,
            kill_wait_secs: 15.0,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 2.0,
            max_backoff_secs: 60.0,
            healthy_run_secs: 30.0,
            max_crashes: 5,
            crash_window_secs: 60.0,
            prefix_output: false,
            failed_cooldown_secs: 300.0,
            backoff_window_secs: 600.0,
            resume_fail_quarantine_after: 5,
            resume_fail_uptime_secs: 5.0,
            repository: None,
        }
    }

    /// A core `Config` whose default session engine (the Agent's engine) is
    /// `engine`, with a distinct fake binary per engine so a cross-engine
    /// selection would be detectable. `state_root` is the (existing) dir so an
    /// opencode `serve` state file can be written.
    fn iso_agent_config(dir: &Path, engine: Option<&str>) -> crate::core::config::Config {
        crate::core::config::Config {
            claude_code_path: iso_fake_binary(dir, "claude-code"),
            antigravity_path: iso_fake_binary(dir, "antigravity"),
            opencode_path: iso_fake_binary(dir, "opencode"),
            state_root: dir.to_path_buf(),
            default_session_engine: engine.map(str::to_string),
            ..Default::default()
        }
    }

    #[test]
    fn session_engine_isolation_uses_agent_engine_only() {
        // For each built-in engine, when the Agent's engine is that engine the
        // resolved engine MUST be that engine and its launch plan MUST name that
        // engine's own binary -- never another engine's binary.
        let dir = iso_test_dir();
        for engine in ["claude-code", "antigravity", "opencode"] {
            let cfg = iso_agent_config(&dir, Some(engine));
            let resolved = resolve_session_engine(&cfg).unwrap_or_else(|e| panic!("{engine}: {e}"));
            assert_eq!(resolved.id(), engine, "resolved engine id");

            // Point the binary this engine launches at a distinct fake; the
            // other engines' binaries stay distinct, so a cross-engine launch
            // plan would name one of them.
            let agent_bin = iso_fake_binary(&dir, &format!("agent-{engine}"));
            let mut session = iso_session_config(&dir);
            match engine {
                "claude-code" => session.claude_code_binary = agent_bin.clone(),
                "antigravity" => session.antigravity_binary = agent_bin.clone(),
                _ => {} // opencode launches config.opencode_path (set in cfg)
            }
            let plan = resolved
                .session_command(&session, crate::engine::ResumeMode::Start)
                .unwrap_or_else(|e| panic!("{engine}: session_command: {e}"));
            let plan_program = plan.program.to_string_lossy().to_string();

            // The launch plan names the Agent engine's own binary...
            if engine == "opencode" {
                assert_eq!(
                    plan_program,
                    cfg.opencode_path.to_string_lossy().to_string(),
                    "{engine}: plan program"
                );
            } else {
                assert_eq!(
                    plan_program,
                    agent_bin.to_string_lossy().to_string(),
                    "{engine}: plan program"
                );
            }
            // ...and NOT any of the other engines' default binary names.
            for other in ["claude-code", "antigravity", "opencode"] {
                if other != engine {
                    assert!(
                        !plan_program.ends_with(&format!("/{other}")),
                        "{engine}: launch plan points at another engine's binary: {plan_program}"
                    );
                }
            }
        }
    }

    #[test]
    fn session_engine_isolation_invoked_binary_is_the_agent_engine() {
        // Prove end-to-end (without a real engine) that the resolved engine
        // launches the Agent engine's binary: the fake records its invocation,
        // and we assert it is the Agent engine's, not another engine's.
        let dir = iso_test_dir();
        let record = dir.join("invoked");

        // Agent engine = claude. Point claude's binary at a fake that records
        // how it was invoked; antigravity/opencode stay distinct (and are not invoked).
        let claude_bin = iso_fake_binary_record(&dir, "claude-code", &record);
        let cfg = crate::core::config::Config {
            claude_code_path: claude_bin.clone(),
            antigravity_path: iso_fake_binary(&dir, "antigravity"),
            opencode_path: iso_fake_binary(&dir, "opencode"),
            state_root: dir.to_path_buf(),
            default_session_engine: Some("claude-code".to_string()),
            ..Default::default()
        };

        let resolved = resolve_session_engine(&cfg).expect("resolve the agent engine (claude)");
        assert_eq!(resolved.id(), "claude-code");

        let mut session = iso_session_config(&dir);
        session.claude_code_binary = claude_bin.clone();
        let plan = resolved
            .session_command(&session, crate::engine::ResumeMode::Start)
            .expect("claude session command");
        assert_eq!(
            plan.program, claude_bin,
            "claude must launch the agent engine's (claude) binary"
        );

        // Run the plan's program once; the fake records its argv[0].
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let status = Command::new(&plan.program)
            .args(&plan.args)
            .spawn()
            .expect("spawn claude fake binary")
            .wait()
            .expect("wait");
        assert!(status.success(), "claude fake binary should succeed");

        // The fake recorded the launched program's `argv[0]` (full path). Its
        // basename MUST be the Agent engine's (claude) binary, and no other
        // engine's binary may appear in the record.
        let program_base = plan
            .program
            .file_name()
            .map(|b| b.to_string_lossy().to_string())
            .unwrap_or_default();
        let record_text = std::fs::read_to_string(&record).unwrap_or_default();
        let invoked: Vec<String> = record_text
            .lines()
            .map(|p| {
                std::path::Path::new(p)
                    .file_name()
                    .map(|b| b.to_string_lossy().to_string())
                    .unwrap_or_else(|| p.to_string())
            })
            .collect();
        assert!(
            invoked.contains(&program_base),
            "the claude (agent) engine binary must be the one invoked: {invoked:?} (expected {program_base})"
        );
        assert!(
            !invoked
                .iter()
                .any(|b| b == "antigravity" || b == "opencode"),
            "another engine's binary must not be invoked: {invoked:?}"
        );
    }

    #[test]
    fn session_engine_isolation_refuses_without_an_agent_engine() {
        // No Agent engine (AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE unset): the
        // session must be refused, NOT silently started on claude/antigravity/opencode.
        let dir = iso_test_dir();
        let record = dir.join("invoked");
        let cfg = iso_agent_config(&dir, None);
        let err = resolve_session_engine(&cfg)
            .err()
            .expect("must refuse when no Agent engine is configured");
        assert!(
            matches!(err, crate::engine::EngineError::Internal(_)),
            "{err:?}"
        );
        // Nothing was launched: the record stays empty (no fallback engine ran).
        assert!(
            std::fs::read_to_string(&record)
                .map(|s| s.trim().is_empty())
                .unwrap_or(true),
            "no engine binary may be invoked without an Agent engine"
        );
    }

    #[test]
    fn test_ensure_session_workdir() {
        assert!(ensure_session_workdir(Path::new("relative/path")).is_err());
        assert!(ensure_session_workdir(Path::new("/tmp/../etc")).is_err());
        assert!(ensure_session_workdir(Path::new("/")).is_err());

        let base = std::env::temp_dir().join(format!(
            "test_ensure_session_workdir_{}",
            std::process::id()
        ));
        let _ = std::fs::remove_dir_all(&base);
        let nested = base.join("sessions").join("s1");
        assert!(!nested.exists());
        ensure_session_workdir(&nested).expect("creates missing workdir");
        assert!(nested.is_dir());
        let _ = std::fs::remove_dir_all(&base);
    }

    fn test_session_config(name: &str) -> SessionConfig {
        SessionConfig {
            name: name.to_string(),
            workdir: std::env::temp_dir(),
            session_id: format!("sid-{name}"),
            claude_code_binary: PathBuf::from("/bin/true"),
            claude_args: vec![],
            antigravity_binary: PathBuf::from("antigravity"),
            env: Default::default(),
            session_file: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 1.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 0.05,
            pty_eof_grace_secs: 0.05,
            kill_wait_secs: 0.05,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 0.01,
            max_backoff_secs: 0.05,
            healthy_run_secs: 30.0,
            max_crashes: 3,
            crash_window_secs: 60.0,
            prefix_output: true,
            transcript_path: None,
            failed_cooldown_secs: 0.05,
            backoff_window_secs: 60.0,
            resume_fail_quarantine_after: 3,
            resume_fail_uptime_secs: 60.0,
            repository: None,
        }
    }

    #[test]
    fn test_stop_then_process_exit_no_respawn() {
        let cfg = test_session_config("stop-test");
        let mut st = SupervisorState::new(1);
        let mut sess = SessionState::new("stop-test".to_string());
        sess.desired_state = Some("stopped".to_string());
        st.sessions.insert("stop-test".to_string(), sess);
        let shared = Arc::new(Mutex::new(st));
        let paused = Arc::new(AtomicBool::new(false));
        assert!(paused.load(Ordering::SeqCst) || is_desired_stopped(&shared, &cfg.name));
    }

    #[test]
    fn test_restart_request_respawns() {
        let cfg = test_session_config("restart-test");
        let ctrl = crate::orchestrate::session_control::SessionControl::new(cfg);
        ctrl.restart.store(true, Ordering::SeqCst);
        assert!(crate::orchestrate::session_control::take_restart(&ctrl));
        assert!(!crate::orchestrate::session_control::take_restart(&ctrl));
    }

    #[test]
    fn test_crash_nonzero_not_stopped_backoff_respawn() {
        let cfg = test_session_config("crash-test");
        let mut st = SupervisorState::new(1);
        st.sessions.insert(
            "crash-test".to_string(),
            SessionState::new("crash-test".to_string()),
        );
        let shared = Arc::new(Mutex::new(st));
        let paused = Arc::new(AtomicBool::new(false));
        assert!(!paused.load(Ordering::SeqCst) && !is_desired_stopped(&shared, &cfg.name));
        let mut swb = SlideWindowBackoff::new(0.01, 0.05, 60.0);
        let delay = swb.record_restart_and_delay(100.0);
        assert!(delay >= Duration::from_millis(10));
    }

    #[test]
    fn tracked_session_child_preserves_exit_code_after_grace_with_reap_round() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        let _grace = crate::core::reaper::set_test_zombie_grace(Duration::from_millis(50));

        let mut child = Command::new("sh")
            .arg("-c")
            .arg("exit 42")
            .spawn()
            .expect("spawn exiting session child");
        let pid = child.id();
        let tracked = crate::core::reaper::TrackedChild::new(pid);
        let _reap_only = crate::core::reaper::set_test_reap_only(pid);

        // Let the child exit and sit as a zombie past ZOMBIE_GRACE while the
        // reaper runs, simulating a session waiting during pty_eof_grace_secs.
        thread::sleep(Duration::from_millis(80));
        let round1 = crate::core::reaper::reap_round();
        assert_eq!(round1.orphans, 0);

        thread::sleep(Duration::from_millis(80));
        let round2 = crate::core::reaper::reap_round();
        assert_eq!(round2.orphans, 0);

        let status = match child.try_wait() {
            Ok(Some(s)) => s,
            Err(e) => tracked
                .recover_echild(&e)
                .expect("tracked child must recover exit status on ECHILD"),
            Ok(None) => child.wait().expect("child must have exited"),
        };
        assert_eq!(
            status.code(),
            Some(42),
            "tracked session child must retain its real exit code after grace"
        );
        drop(tracked);
    }

    #[test]
    fn test_already_in_use_self_heal_uses_configured_threshold() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().expect("tempdir");
        let root = dir.path();

        // A fake claude that reports "already in use" and exits at once, with
        // a threshold no start can meet.
        let bin_dir = root.join("bin");
        std::fs::create_dir_all(&bin_dir).unwrap();
        let fake = bin_dir.join("claude");
        std::fs::write(
            &fake,
            "#!/bin/sh\nif [ \"$1\" = auth ]; then echo '{\"loggedIn\": true}'; exit 0; fi\necho 'session already in use'\nexit 1\n",
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&fake, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut session = test_session_config("resume-heal");
        session.sandbox = false;
        session.claude_code_binary = fake;
        session.workdir = root.join("work");
        session.readiness_poll_secs = 0.05;
        session.resume_fail_uptime_secs = 0.0;
        session.transcript_path = Some(root.join("transcripts").join("sid-resume-heal.jsonl"));

        let supervisor_config = SupervisorConfig::default();
        let saved_home = std::env::var("HOME").ok();
        std::env::set_var("HOME", root);
        let cfg_path = root.join(".claude.json");
        let settings_path = root.join(".claude").join("settings.json");

        let saved_engine = std::env::var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE").ok();
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");

        let state_root = root.join("state");
        std::fs::create_dir_all(&state_root).unwrap();
        let shared_state = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        let shutdown = Arc::new(AtomicBool::new(false));
        let paused = Arc::new(AtomicBool::new(false));
        let mut swb = SlideWindowBackoff::new(0.01, 0.05, 60.0);
        let mut backoff_mgr = BackoffManager::new(0.01, 0.05, 30.0);
        let mut crash_tracker = CrashWindowTracker::new(3, 60.0);
        let mut restart_count = 0u32;
        let child_pid_tracker = Arc::new(AtomicU32::new(0));
        let child_start_tracker = Arc::new(AtomicU64::new(0));
        let session_logs = SessionLogs::new(64 * 1024);
        let mut force_resume = false;
        let mut force_fresh_antigravity = false;
        let mut resume_fail_tracker = ResumeFailTracker::new();
        let pty_input = Arc::new(Mutex::new(crate::orchestrate::pty::PtyInput::new(-1)));
        let config_slot = Arc::new(Mutex::new(session.clone()));
        let rc_switch = Arc::new(AtomicBool::new(false));
        let events = SessionEvents::disabled();

        run_session_iteration(
            &session,
            &supervisor_config,
            &state_root,
            &shared_state,
            &shutdown,
            &paused,
            &cfg_path,
            &settings_path,
            &mut swb,
            &mut backoff_mgr,
            &mut crash_tracker,
            &mut restart_count,
            &child_pid_tracker,
            &child_start_tracker,
            &session_logs,
            &mut force_resume,
            &mut force_fresh_antigravity,
            &mut resume_fail_tracker,
            &pty_input,
            &config_slot,
            &rc_switch,
            &events,
        );

        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
        if let Some(v) = saved_home {
            std::env::set_var("HOME", v);
        } else {
            std::env::remove_var("HOME");
        }

        assert!(
            !force_resume,
            "a run longer than the configured threshold must not switch to --resume"
        );
    }

    #[test]
    fn test_should_drop_session_log_line_filters_password_and_unsecured_warning() {
        let warn = "Warning: OPENCODE_SERVER_PASSWORD is not set; server is unsecured.\n";
        assert!(should_drop_session_log_line(warn, false));
        assert!(!should_drop_session_log_line(warn, true));
        assert!(should_drop_session_log_line(
            "server password secret-value\n",
            false
        ));
        assert!(!should_drop_session_log_line(
            "ready on 127.0.0.1:4096\n",
            false
        ));
    }

    #[test]
    fn test_remote_control_antigravity_banner_is_read_from_the_terminal() {
        let it = start_rc_iteration(
            "rc-antigravity",
            "antigravity",
            |_root| {
                "#!/bin/sh\n\
if [ \"$1\" = --help ]; then echo 'usage: antigravity --conversation <id>'; exit 0; fi\n\
printf '\\033[1mRemote control on for this session.\\033[0m\\n'\n\
printf 'Host\\033[1mname:\\033[0m my-host\\n'\n\
printf 'Open https://antigravity.google.com/r/abc12def456 on another device to take over;\\n'\n\
sleep 0.3\n\
exit 0\n"
                    .to_string()
            },
            Some(true),
            Some("rc-name".to_string()),
            None,
            None,
        );

        poll_for(
            "remote control On",
            std::time::Duration::from_secs(20),
            || {
                it.shared
                    .lock()
                    .unwrap()
                    .sessions
                    .get("rc-antigravity")
                    .and_then(|s| s.remote_control.as_ref())
                    .map(|rc| rc.state == "On")
                    .unwrap_or(false)
            },
        );
        {
            let st = it.shared.lock().unwrap();
            let sess = st.sessions.get("rc-antigravity").expect("session tracked");
            assert_eq!(sess.engine.as_deref(), Some("antigravity"));
            let rc = sess
                .remote_control
                .as_ref()
                .expect("remote control reported");
            assert_eq!(rc.state, "On");
            assert_eq!(rc.name.as_deref(), Some("my-host"));
            assert_eq!(
                rc.url.as_deref(),
                Some("https://antigravity.google.com/r/abc12def456")
            );
        }
        it.finish();
    }

    #[test]
    fn test_remote_control_claude_link_is_read_from_the_state_file() {
        let it = start_rc_iteration(
            "rc-claude",
            "claude-code",
            |root| {
                claude_rc_fake_script(
                    &root.join("transcripts").join("sid-rc-claude.jsonl"),
                    "idle",
                    false,
                )
            },
            Some(true),
            Some("rc-name".to_string()),
            None,
            None,
        );

        poll_for(
            "remote control On",
            std::time::Duration::from_secs(20),
            || {
                it.shared
                    .lock()
                    .unwrap()
                    .sessions
                    .get("rc-claude")
                    .and_then(|s| s.remote_control.as_ref())
                    .map(|rc| rc.state == "On")
                    .unwrap_or(false)
            },
        );
        {
            let st = it.shared.lock().unwrap();
            let sess = st.sessions.get("rc-claude").expect("session tracked");
            let rc = sess
                .remote_control
                .as_ref()
                .expect("remote control reported");
            assert_eq!(rc.state, "On");
            assert_eq!(rc.name.as_deref(), Some("rc-name"));
            assert_eq!(rc.url.as_deref(), Some("https://claude.ai/code/r/xyz987"));
        }
        it.finish();
    }

    #[test]
    fn test_remote_control_disabled_session_reports_nothing() {
        let it = start_rc_iteration(
            "rc-disabled",
            "claude-code",
            |_root| {
                "#!/bin/sh\n\
if [ \"$1\" = auth ]; then echo '{\"loggedIn\": true}'; exit 0; fi\n\
printf 'Remote control is active: https://claude.ai/code/r/xyz987\\n'\n\
printf '\\n> '\\nsleep 0.3\n\
exit 0\n"
                    .to_string()
            },
            Some(false),
            None,
            None,
            None,
        );

        poll_for(
            "iteration finished",
            std::time::Duration::from_secs(20),
            || {
                it.shared
                    .lock()
                    .unwrap()
                    .sessions
                    .contains_key("rc-disabled")
            },
        );
        {
            let st = it.shared.lock().unwrap();
            let sess = st.sessions.get("rc-disabled").expect("session tracked");
            // A disabled session is not watched; the operator reports Off for it.
            assert!(sess.remote_control.is_none());
        }
        it.finish();
    }

    /// Poll until `ok` holds; fail the test after `timeout`.
    fn poll_for(what: &str, timeout: std::time::Duration, ok: impl Fn() -> bool) {
        let start = std::time::Instant::now();
        while !ok() {
            assert!(start.elapsed() < timeout, "timed out waiting for {what}");
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
    }

    /// The shell PID variable (two dollar signs), assembled at runtime
    /// from two single dollars: the source must not carry a literal
    /// double dollar, because the gate's patch pipeline collapses it
    /// to a single one.
    fn shell_pid() -> String {
        format!("{}{}", '$', '$')
    }

    /// The script of a Claude stand-in: it writes the session state file the
    /// engine maintains (its remote control) and the bridge status line of
    /// the transcript, then reacts to the remote-control command on stdin by
    /// dropping the bridge from the state file. With a `busy` start it keeps
    /// a turn going for a few seconds first; `end_turn` rewrites the file as
    /// idle when that turn ends.
    fn claude_rc_fake_script(
        transcript: &std::path::Path,
        initial_status: &str,
        end_turn: bool,
    ) -> String {
        let burst = if initial_status == "busy" {
            "for i in 1 2 3 4 5; do\n  printf 'working %s\\n' \"$i\"\n  sleep 0.3\ndone\n"
        } else {
            ""
        };
        let end = if end_turn { "write_file idle on\n" } else { "" };
        let dd = shell_pid();
        format!(
            "#!/bin/sh\n\
             if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
             SID=\"{sid}\"\n\
             CFG=\"${{CLAUDE_CONFIG_DIR:-$HOME/.claude}}\"\n\
             mkdir -p \"$CFG/sessions\"\n\
             write_file() {{\n\
               if [ \"$2\" = on ]; then\n\
                 printf '{{\"pid\":%s,\"sessionId\":\"%s\",\"status\":\"%s\",\"bridgeSessionId\":\"session_%s\",\"updatedAt\":\"now\"}}\\n' \"{dd}\" \"$SID\" \"$1\" \"$SID\" > \"$CFG/sessions/{dd}.json\"\n\
               else\n\
                 printf '{{\"pid\":%s,\"sessionId\":\"%s\",\"status\":\"%s\",\"updatedAt\":\"now\"}}\\n' \"{dd}\" \"$SID\" \"$1\" > \"$CFG/sessions/{dd}.json\"\n\
               fi\n\
             }}\n\
             write_file {init} on\n\
             printf '{{\"type\":\"system\",\"subtype\":\"bridge_status\",\"url\":\"https://claude.ai/code/r/xyz987\",\"content\":\"/remote-control is active\"}}\\n' >> {t}\n\
             printf '>\\n'\n\
             {burst}\
             {end}\
             while IFS= read -r line; do\n\
               case \"$line\" in\n\
                 *remote-control*) write_file idle off; sleep 5 ;;\n\
               esac\n\
             done\n\
             sleep 30\n",
            // The transcript is named after the conversation.
            sid = transcript.file_stem().unwrap().to_string_lossy(),
            init = initial_status,
            t = transcript.display(),
            burst = burst,
            end = end,
        )
    }

    /// The shared scaffolding of the remote-control iteration tests: a
    /// temporary root with a fake engine binary, the session and supervisor
    /// configuration, the environment, and one read-loop iteration running
    /// in its own thread. `finish` stops the iteration and restores the
    /// environment.
    struct RcIteration {
        shared: Arc<Mutex<SupervisorState>>,
        config_slot: Arc<Mutex<SessionConfig>>,
        rc_switch: Arc<AtomicBool>,
        shutdown: Arc<AtomicBool>,
        thread: Option<std::thread::JoinHandle<bool>>,
        saved_engine: Option<String>,
        saved_home: Option<String>,
        quiet: bool,
        timeout: bool,
        _dir: tempfile::TempDir,
        _env: std::sync::MutexGuard<'static, ()>,
    }

    impl RcIteration {
        /// Stop the iteration and restore the environment.
        fn finish(self) {}
    }

    /// Also after a failed assertion: the thread and the environment must not
    /// leak into the tests that wait for the environment lock.
    impl Drop for RcIteration {
        fn drop(&mut self) {
            // Signal the iteration to stop so the read-loop thread exits
            // (it otherwise blocks on the live PTY) and the join returns.
            self.shutdown
                .store(true, std::sync::atomic::Ordering::SeqCst);
            if let Some(t) = self.thread.take() {
                let _ = t.join();
            }
            if let Some(v) = self.saved_engine.take() {
                std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
            } else {
                std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
            }
            if let Some(v) = self.saved_home.take() {
                std::env::set_var("HOME", v);
            } else {
                std::env::remove_var("HOME");
            }
            if self.quiet {
                std::env::remove_var("KUBEADP_RC_QUIET_SECS");
            }
            if self.timeout {
                std::env::remove_var("KUBEADP_RC_SWITCH_TIMEOUT_SECS");
            }
        }
    }

    /// One read-loop iteration of a fake engine; see [`RcIteration`]. The
    /// closure builds the fake's script and receives the temporary root.
    fn start_rc_iteration(
        name: &str,
        engine: &str,
        fake_script: impl FnOnce(&std::path::Path) -> String,
        remote_control: Option<bool>,
        remote_name: Option<String>,
        quiet_secs: Option<&str>,
        timeout_secs: Option<&str>,
    ) -> RcIteration {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().expect("tempdir");
        let root = dir.path();
        let bin_dir = root.join("bin");
        std::fs::create_dir_all(&bin_dir).unwrap();
        let fake = bin_dir.join(if engine == "antigravity" {
            "antigravity"
        } else {
            "claude"
        });
        std::fs::write(&fake, fake_script(root)).unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&fake, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut session = test_session_config(name);
        session.sandbox = false;
        if engine == "antigravity" {
            session.antigravity_binary = fake;
        } else {
            let transcript = root.join("transcripts").join(format!("sid-{name}.jsonl"));
            std::fs::create_dir_all(transcript.parent().unwrap()).unwrap();
            session.claude_code_binary = fake;
            session.transcript_path = Some(transcript);
        }
        session.workdir = root.join("work");
        std::fs::create_dir_all(&session.workdir).unwrap();
        session.readiness_poll_secs = 0.05;
        session.remote_control = remote_control;
        session.remote_name = remote_name;

        let supervisor_config = SupervisorConfig::default();
        let cfg_path = root.join(".claude.json");
        let settings_path = root.join("cc").join("settings.json");
        let saved_engine = std::env::var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE").ok();
        let saved_home = std::env::var("HOME").ok();
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", engine);
        let quiet = quiet_secs.is_some();
        let timeout = timeout_secs.is_some();
        if let Some(v) = quiet_secs {
            std::env::set_var("KUBEADP_RC_QUIET_SECS", v);
        }
        if let Some(v) = timeout_secs {
            std::env::set_var("KUBEADP_RC_SWITCH_TIMEOUT_SECS", v);
        }
        std::fs::create_dir_all(root.join("home")).unwrap();
        std::env::set_var("HOME", root.join("home"));

        let state_root = root.join("state");
        std::fs::create_dir_all(&state_root).unwrap();
        let shared_state = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        let shared = Arc::clone(&shared_state);
        let shutdown = Arc::new(AtomicBool::new(false));
        let paused = Arc::new(AtomicBool::new(false));
        let pty_input = Arc::new(Mutex::new(crate::orchestrate::pty::PtyInput::new(-1)));
        let config_slot = Arc::new(Mutex::new(session.clone()));
        let rc_switch = Arc::new(AtomicBool::new(false));
        let thread = Some(run_iteration_in_thread(
            session,
            supervisor_config,
            state_root,
            shared_state,
            Arc::clone(&shutdown),
            paused,
            cfg_path,
            settings_path,
            pty_input,
            Arc::clone(&config_slot),
            Arc::clone(&rc_switch),
        ));
        RcIteration {
            shared,
            config_slot,
            rc_switch,
            shutdown,
            thread,
            saved_engine,
            saved_home,
            quiet,
            timeout,
            _dir: dir,
            _env: _g,
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn run_iteration_in_thread(
        session: SessionConfig,
        supervisor_config: SupervisorConfig,
        state_root: std::path::PathBuf,
        shared_state: Arc<Mutex<SupervisorState>>,
        shutdown: Arc<AtomicBool>,
        paused: Arc<AtomicBool>,
        cfg_path: std::path::PathBuf,
        settings_path: std::path::PathBuf,
        pty_input: Arc<Mutex<crate::orchestrate::pty::PtyInput>>,
        config_slot: Arc<Mutex<SessionConfig>>,
        rc_switch: Arc<AtomicBool>,
    ) -> std::thread::JoinHandle<bool> {
        std::thread::spawn(move || {
            let mut swb = SlideWindowBackoff::new(0.01, 0.05, 60.0);
            let mut backoff_mgr = BackoffManager::new(0.01, 0.05, 30.0);
            let mut crash_tracker = CrashWindowTracker::new(3, 60.0);
            let mut restart_count = 0u32;
            let child_pid_tracker = Arc::new(AtomicU32::new(0));
            let child_start_tracker = Arc::new(AtomicU64::new(0));
            let session_logs = SessionLogs::new(64 * 1024);
            let mut force_resume = false;
            let mut force_fresh_antigravity = false;
            let mut resume_fail_tracker = ResumeFailTracker::new();
            let events = SessionEvents::disabled();
            run_session_iteration(
                &session,
                &supervisor_config,
                &state_root,
                &shared_state,
                &shutdown,
                &paused,
                &cfg_path,
                &settings_path,
                &mut swb,
                &mut backoff_mgr,
                &mut crash_tracker,
                &mut restart_count,
                &child_pid_tracker,
                &child_start_tracker,
                &session_logs,
                &mut force_resume,
                &mut force_fresh_antigravity,
                &mut resume_fail_tracker,
                &pty_input,
                &config_slot,
                &rc_switch,
                &events,
            )
        })
    }

    #[test]
    fn test_antigravity_sessions_do_not_share_their_state() {
        for name in ["agy-home-one", "agy-home-two"] {
            let it = start_rc_iteration(
                name,
                "antigravity",
                |root| {
                    format!(
                        "#!/bin/sh\n# The program is also asked for its version and plugins.\ncase \" $* \" in *\" --add-dir \"*) ;; *) exit 0 ;; esac\nreadlink -f \"$HOME/.gemini/antigravity-cli\" > '{0}.tmp'\nmv '{0}.tmp' '{0}'\nexec sleep 30\n",
                        root.join("seen").display()
                    )
                },
                None,
                None,
                None,
                None,
            );
            let root = it._dir.path().to_path_buf();
            let deadline = std::time::Instant::now() + Duration::from_secs(20);
            while !root.join("seen").exists() && std::time::Instant::now() < deadline {
                std::thread::sleep(Duration::from_millis(50));
            }
            let seen = std::fs::read_to_string(root.join("seen")).expect("the engine started");
            let own = crate::core::antigravity_home::session_state_home(&root.join("state"), name)
                .join(".gemini/antigravity-cli");
            assert_eq!(
                PathBuf::from(seen.trim()),
                std::fs::canonicalize(own).unwrap()
            );
            it.finish();
        }
    }

    /// Switches remote control off in a running session. Claude Code has no
    /// command for it, so its process is restarted. Returns what the engine
    /// reported about its turn when it was ended.
    fn turn_status_when_switched_off(name: &str, initial_status: &str, end_turn: bool) -> String {
        let it = start_rc_iteration(
            name,
            "claude-code",
            |root| {
                claude_rc_fake_script(
                    &root.join("transcripts").join(format!("sid-{name}.jsonl")),
                    initial_status,
                    end_turn,
                )
            },
            Some(true),
            Some("rc-name".to_string()),
            Some("0.5"),
            Some("10"),
        );
        poll_for("remote control On", Duration::from_secs(20), || {
            it.shared
                .lock()
                .unwrap()
                .sessions
                .get(name)
                .and_then(|s| s.remote_control.as_ref())
                .is_some_and(|rc| rc.state == "On")
        });
        it.config_slot
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remote_control = Some(false);
        it.rc_switch.store(true, Ordering::SeqCst);
        // The iteration ends with the engine process; the session loop then
        // starts the next one, which resumes the conversation.
        poll_for("end of the engine process", Duration::from_secs(20), || {
            it.thread.as_ref().is_some_and(|t| t.is_finished())
        });
        let reports = it._dir.path().join("home/.claude/sessions");
        let report = std::fs::read_dir(reports)
            .unwrap()
            .flatten()
            .find(|e| e.path().extension().is_some_and(|x| x == "json"))
            .expect("the engine reported its state");
        let report: serde_json::Value =
            serde_json::from_slice(&std::fs::read(report.path()).unwrap()).unwrap();
        report["status"].as_str().unwrap_or_default().to_string()
    }

    #[test]
    fn test_remote_control_switch_off_restarts_an_idle_engine() {
        assert_eq!(
            turn_status_when_switched_off("rc-idle", "idle", false),
            "idle"
        );
    }

    #[test]
    fn test_remote_control_switch_waits_for_the_end_of_the_turn_when_busy() {
        assert_eq!(
            turn_status_when_switched_off("rc-busy", "busy", true),
            "idle",
            "the engine must not be ended in the middle of its turn"
        );
    }

    #[test]
    fn test_remote_control_switch_last_request_wins() {
        let it = start_rc_iteration(
            "rc-last",
            "claude-code",
            |root| {
                // A long quiet window: a superseded request must not be
                // able to send its command before the winning one is
                // evaluated.
                claude_rc_fake_script(
                    &root.join("transcripts").join("sid-rc-last.jsonl"),
                    "busy",
                    false,
                )
            },
            Some(true),
            Some("rc-name".to_string()),
            Some("30"),
            Some("10"),
        );

        poll_for(
            "remote control On",
            std::time::Duration::from_secs(20),
            || {
                it.shared
                    .lock()
                    .unwrap()
                    .sessions
                    .get("rc-last")
                    .and_then(|s| s.remote_control.as_ref())
                    .map(|rc| rc.state == "On")
                    .unwrap_or(false)
            },
        );
        let pid_before = it
            .shared
            .lock()
            .unwrap()
            .sessions
            .get("rc-last")
            .unwrap()
            .pid;

        // Switch off and immediately back on: the last value counts.
        {
            let mut cfg = it.config_slot.lock().unwrap_or_else(|e| e.into_inner());
            cfg.remote_control = Some(false);
        }
        it.rc_switch
            .store(true, std::sync::atomic::Ordering::SeqCst);
        {
            let mut cfg = it.config_slot.lock().unwrap_or_else(|e| e.into_inner());
            cfg.remote_control = Some(true);
        }
        it.rc_switch
            .store(true, std::sync::atomic::Ordering::SeqCst);

        // The remote control is still on and the engine process is the
        // same: the off request was superseded.
        std::thread::sleep(std::time::Duration::from_millis(1000));
        {
            let st = it.shared.lock().unwrap();
            let s = st.sessions.get("rc-last").unwrap();
            assert_eq!(
                s.remote_control.as_ref().unwrap().state,
                "On",
                "the last request (on) must count"
            );
            assert_eq!(s.pid, pid_before, "no restart may have happened");
        }
        it.shutdown.store(true, std::sync::atomic::Ordering::SeqCst);
        it.finish();
    }

    #[test]
    fn test_remote_control_switch_without_a_reaction_restarts_the_engine_only() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().expect("tempdir");
        let root = dir.path();
        let bin_dir = root.join("bin");
        std::fs::create_dir_all(&bin_dir).unwrap();
        let transcript = root.join("transcripts").join("sid-rc-restart.jsonl");
        std::fs::create_dir_all(transcript.parent().unwrap()).unwrap();
        let argv_log = root.join("argv.log");
        let fake = bin_dir.join("claude");
        // Run 1 (remote control off): record the argv, create the
        // transcript, ignore stdin. Run 2 (restarted with remote control on
        // and the same conversation resumed): write the session state file
        // and the bridge status line of the transcript.
        let dd = shell_pid();
        std::fs::write(
            &fake,
            format!(
                "#!/bin/sh\n\
                 if [ \"$1\" = auth ]; then echo '{{\"loggedIn\": true}}'; exit 0; fi\n\
                 echo \"$@\" >> {a}\n\
                 echo '{{\"type\": \"test\"}}' >> {t}\n\
                 case \" $@ \" in\n\
                   *\" --remote-control \"*)\n\
                     SID=sid-rc-restart\n\
                     CFG=\"${{CLAUDE_CONFIG_DIR:-$HOME/.claude}}\"\n\
                     mkdir -p \"$CFG/sessions\"\n\
                     printf '{{\"pid\":%s,\"sessionId\":\"%s\",\"status\":\"idle\",\"bridgeSessionId\":\"session_%s\",\"updatedAt\":\"now\"}}\\n' \"{dd}\" \"$SID\" \"$SID\" > \"$CFG/sessions/{dd}.json\"\n\
                     printf '{{\"type\":\"system\",\"subtype\":\"bridge_status\",\"url\":\"https://claude.ai/code/r/xyz987\",\"content\":\"/remote-control is active\"}}\\n' >> {t}\n\
                     sleep 30\n\
                     ;;\n\
                   *)\n\
                     printf '>\\n'\n\
                     sleep 30\n\
                     ;;\n\
                 esac\n",
                a = argv_log.display(),
                t = transcript.display(),
            ),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&fake, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut session = test_session_config("rc-restart");
        session.sandbox = false;
        session.claude_code_binary = fake;
        session.workdir = root.join("work");
        std::fs::create_dir_all(&session.workdir).unwrap();
        session.readiness_poll_secs = 0.05;
        session.transcript_path = Some(transcript.clone());
        // Started without remote control: the observer is not created.
        session.remote_control = Some(false);
        session.remote_name = None;

        let supervisor_config = SupervisorConfig::default();
        session.use_supervisor_binaries(&supervisor_config);
        let control = Arc::new(
            crate::orchestrate::session_control::SessionControl::with_source(
                session.clone(),
                crate::orchestrate::session_control::SessionSource::Api,
            ),
        );
        let saved_engine = std::env::var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE").ok();
        let saved_home = std::env::var("HOME").ok();
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.5");
        std::env::set_var("KUBEADP_RC_SWITCH_TIMEOUT_SECS", "1");
        std::fs::create_dir_all(root.join("home")).unwrap();
        std::env::set_var("HOME", root.join("home"));

        let state_root = root.join("state");
        std::fs::create_dir_all(&state_root).unwrap();
        let shared_state = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        let shared = Arc::clone(&shared_state);
        let shutdown = Arc::new(AtomicBool::new(false));
        let shutdown2 = Arc::clone(&shutdown);
        let control2 = Arc::clone(&control);
        let loop_thread = std::thread::spawn(move || {
            run_session_loop(
                control2,
                supervisor_config,
                state_root,
                shared_state,
                shutdown2,
                SessionLogs::new(64 * 1024).into(),
                SessionEvents::disabled(),
            )
        });

        // The first engine process is up (remote control off, nothing reported).
        poll_for(
            "first engine process",
            std::time::Duration::from_secs(20),
            || {
                shared
                    .lock()
                    .unwrap()
                    .sessions
                    .get("rc-restart")
                    .map(|s| s.pid.is_some())
                    .unwrap_or(false)
            },
        );
        let pid_before = shared
            .lock()
            .unwrap()
            .sessions
            .get("rc-restart")
            .unwrap()
            .pid;

        // Switch the remote control on; the engine ignores the request.
        {
            let mut cfg = control
                .config_slot
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            cfg.remote_control = Some(true);
        }
        control
            .rc_switch
            .store(true, std::sync::atomic::Ordering::SeqCst);

        // After the switch timeout only the engine process is restarted, the
        // conversation is resumed, and the remote control is on again.
        poll_for(
            "remote control On after the restart",
            std::time::Duration::from_secs(30),
            || {
                shared
                    .lock()
                    .unwrap()
                    .sessions
                    .get("rc-restart")
                    .and_then(|s| s.remote_control.as_ref())
                    .map(|rc| rc.state == "On")
                    .unwrap_or(false)
            },
        );
        let st = shared.lock().unwrap();
        let s = st.sessions.get("rc-restart").unwrap();
        assert_eq!(
            s.remote_control.as_ref().unwrap().url.as_deref(),
            Some("https://claude.ai/code/r/xyz987")
        );
        assert!(
            s.restart_count >= 1,
            "the engine process must have been restarted"
        );
        assert_ne!(
            s.pid, pid_before,
            "the restarted engine process is a new one"
        );
        let argv = std::fs::read_to_string(&argv_log).unwrap();
        let lines: Vec<&str> = argv.lines().collect();
        assert!(
            lines.len() >= 2,
            "the engine process must have been restarted: {lines:?}"
        );
        assert!(
            !lines[0].contains("--remote-control"),
            "run 1 started without remote control: {lines:?}"
        );
        assert!(
            lines[1].contains("--remote-control"),
            "run 2 must start with the remote control on again: {lines:?}"
        );
        assert!(
            lines[1].contains("--resume"),
            "run 2 must resume the same conversation: {lines:?}"
        );
        drop(st);

        shutdown.store(true, std::sync::atomic::Ordering::SeqCst);
        let _ = loop_thread.join();

        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
        if let Some(v) = saved_home {
            std::env::set_var("HOME", v);
        } else {
            std::env::remove_var("HOME");
        }
        std::env::remove_var("KUBEADP_RC_QUIET_SECS");
        std::env::remove_var("KUBEADP_RC_SWITCH_TIMEOUT_SECS");
    }

    #[test]
    fn test_differs_only_in_remote_control() {
        let base = test_session_config("diff-rc");
        let mut a = base.clone();
        a.remote_control = Some(true);
        let mut b = base.clone();
        b.remote_control = Some(false);
        assert!(crate::orchestrate::entry::differs_only_in_remote_control(
            &a, &b
        ));
        let mut c = a.clone();
        c.remote_control = Some(false);
        c.remote_name = Some("other".to_string());
        assert!(crate::orchestrate::entry::differs_only_in_remote_control(
            &a, &c
        ));
        let mut d = c.clone();
        d.kill_wait_secs = 123.0;
        assert!(!crate::orchestrate::entry::differs_only_in_remote_control(
            &a, &d
        ));
        assert!(!crate::orchestrate::entry::differs_only_in_remote_control(
            &a,
            &a.clone()
        ));
        let mut e = base.clone();
        e.kill_wait_secs = 123.0;
        assert!(!crate::orchestrate::entry::differs_only_in_remote_control(
            &base, &e
        ));
    }

    #[test]
    fn test_should_restart_for_sign_in_only_when_signed_out_idle_and_new_gen() {
        let g1 = Some((Some(1_000_u64), 10_u64, 100_usize));
        let g2 = Some((Some(2_000_u64), 20_u64, 100_usize));

        // Structured auth error, idle, newer sign-in available, not yet restarted -> restart.
        assert!(should_restart_for_sign_in(true, true, g1, g2, None, true));
        // Structured auth error when agent had no sign-in -> restart once one arrives.
        assert!(should_restart_for_sign_in(true, true, None, g2, None, true));
        // No structured auth error -> never restart.
        assert!(!should_restart_for_sign_in(true, false, g1, g2, None, true));
        // Busy session waits until idle.
        assert!(!should_restart_for_sign_in(true, true, g1, g2, None, false));
        // Same sign-in active at the error -> do not restart.
        assert!(!should_restart_for_sign_in(true, true, g1, g1, None, true));
        // Already restarted for this generation -> no restart loop.
        assert!(!should_restart_for_sign_in(true, true, g1, g2, g2, true));
        // Agent still has no valid sign-in -> do not restart.
        assert!(!should_restart_for_sign_in(
            true, true, g1, None, None, true
        ));
        // Non-Claude engine does not restart.
        assert!(!should_restart_for_sign_in(false, true, g1, g2, None, true));
    }

    fn write_claude_creds(home: &Path, access: &str, refresh: &str, expires_at_ms: u64) {
        let path = home.join(".claude/.credentials.json");
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        let body = serde_json::json!({
            "claudeAiOauth": {
                "accessToken": access,
                "refreshToken": refresh,
                "expiresAt": expires_at_ms,
            }
        })
        .to_string();
        std::fs::write(path, body).unwrap();
    }

    struct FakeClaudeLoop {
        tmp: tempfile::TempDir,
        home: PathBuf,
        transcript: PathBuf,
        session: SessionConfig,
        sup: SupervisorConfig,
        shared: Arc<Mutex<SupervisorState>>,
        shutdown: Arc<AtomicBool>,
        handle: std::thread::JoinHandle<bool>,
    }

    fn start_fake_claude_session_loop(
        name: &str,
        initial_creds_exp_ms: u64,
        print_error_prose: bool,
    ) -> FakeClaudeLoop {
        use std::os::unix::fs::PermissionsExt as _;
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path();
        let home = root.join("home");
        let workdir = root.join("work");
        let state_root = root.join("state");
        let cfg_path = root.join("config.json");
        let settings_path = root.join("settings.json");
        let transcript = root.join("transcript.jsonl");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&workdir).unwrap();
        std::fs::create_dir_all(&state_root).unwrap();
        std::fs::write(&cfg_path, "{}").unwrap();
        std::fs::write(&settings_path, "{}").unwrap();
        // Seed with a valid JSONL entry so classify_transcript marks it Usable
        // (an empty file is quarantined before spawning).
        std::fs::write(&transcript, "{\"type\":\"system\"}\n").unwrap();
        write_claude_creds(&home, "at-init", "rt-init", initial_creds_exp_ms);

        let script = root.join("fake-claude.sh");
        let prose = if print_error_prose {
            "echo 'API Error: 401 authentication_failed OAuth token has expired'"
        } else {
            "echo 'ready'"
        };
        std::fs::write(
            &script,
            format!(
                "#!/bin/sh\nif [ \"$1\" = \"auth\" ] && [ \"$2\" = \"status\" ]; then\n  echo '{{\"loggedIn\":true}}'\n  exit 0\nfi\n{prose}\nwhile true; do sleep 1; done\n"
            ),
        )
        .unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut session = test_session_config(name);
        session.sandbox = false;
        session.remote_control = Some(name.starts_with("si-remote"));
        session.readiness_poll_secs = 0.05;
        session.claude_code_binary = script;
        session.workdir = workdir;
        session.transcript_path = Some(transcript.clone());
        session.session_id = "sid-keep-resume".to_string();
        session
            .env
            .insert("HOME".to_string(), home.to_string_lossy().into_owned());
        session.claude_args.clear();
        session.hang_timeout_secs = 0.0;
        session.kill_grace_secs = 1.0;
        session.kill_wait_secs = 1.0;

        let sup = SupervisorConfig::default();

        let shared = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        let shutdown = Arc::new(AtomicBool::new(false));
        let paused = Arc::new(AtomicBool::new(false));
        let pty_input = Arc::new(Mutex::new(crate::orchestrate::pty::PtyInput::new(-1)));
        let config_slot = Arc::new(Mutex::new(session.clone()));
        let rc_switch = Arc::new(AtomicBool::new(false));
        let handle = run_iteration_in_thread(
            session.clone(),
            sup.clone(),
            state_root,
            Arc::clone(&shared),
            Arc::clone(&shutdown),
            paused,
            cfg_path,
            settings_path,
            pty_input,
            config_slot,
            rc_switch,
        );
        // Wait for the fake child to start.
        let mut started = false;
        let deadline = Instant::now() + Duration::from_secs(5);
        while Instant::now() < deadline {
            if shared
                .lock()
                .unwrap()
                .sessions
                .get(name)
                .and_then(|s| s.pid)
                .is_some()
            {
                started = true;
                break;
            }
            std::thread::sleep(Duration::from_millis(20));
        }
        assert!(
            started,
            "fake claude session '{name}' did not start in time"
        );
        FakeClaudeLoop {
            tmp,
            home,
            transcript,
            session,
            sup,
            shared,
            shutdown,
            handle,
        }
    }

    #[test]
    fn a_quiet_session_that_lost_remote_control_restarts_with_the_new_sign_in() {
        let _env_guard = crate::test_env_lock();
        let saved_engine = std::env::var_os("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        let now = crate::core::run_home::now_epoch_ms();
        let l = start_fake_claude_session_loop("si-remote-lost", now + 300_000, false);
        let report = |bridge: serde_json::Value| {
            let dir = l.home.join(".claude/sessions");
            std::fs::create_dir_all(&dir).unwrap();
            let body = serde_json::json!({
                "sessionId": "sid-keep-resume", "status": "idle", "bridgeSessionId": bridge,
            });
            std::fs::write(dir.join("7.json"), body.to_string()).unwrap();
        };
        let remote = || {
            let st = l.shared.lock().unwrap();
            let s = st.sessions.get("si-remote-lost");
            s.and_then(|s| s.remote_control.as_ref().map(|r| r.state.clone()))
        };
        let reaches = |state: &str| {
            let until = Instant::now() + Duration::from_secs(15);
            while remote().as_deref() != Some(state) && Instant::now() < until {
                std::thread::sleep(Duration::from_millis(50));
            }
            remote().as_deref() == Some(state)
        };
        std::thread::sleep(Duration::from_millis(100));
        report(serde_json::json!("session_x"));
        assert!(reaches("On"));
        // A renewed sign-in alone does not restart a connected session.
        write_claude_creds(&l.home, "at-new", "rt-new", now + 7_200_000);
        std::thread::sleep(Duration::from_millis(700));
        assert!(!l.handle.is_finished());
        // The connection is gone, nothing is written into the transcript.
        report(serde_json::Value::Null);
        assert!(join_with_timeout(
            l.handle,
            Duration::from_secs(20),
            "remote control lost",
            "si-remote-lost",
            &l.shared,
            &l.shutdown,
        ));
        let reason = l.shared.lock().unwrap().sessions["si-remote-lost"]
            .last_exit_reason
            .clone();
        assert_eq!(reason.as_deref(), Some("sign-in renewed"));
        match saved_engine {
            Some(v) => std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v),
            None => std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE"),
        }
    }

    #[test]
    fn session_loop_expired_token_and_prose_do_not_restart_and_structured_error_restarts_once() {
        use std::io::Write as _;
        let _env_guard = crate::test_env_lock();
        let saved_quiet = std::env::var_os("KUBEADP_RC_QUIET_SECS");
        let saved_engine = std::env::var_os("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.5");
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        let now = crate::core::run_home::now_epoch_ms();
        let err_line = r#"{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate"}]}}"#;
        let prose_user = r#"{"type":"user","message":{"role":"user","content":[{"type":"text","text":"API Error: 401 authentication_failed OAuth token has expired"}]}}"#;
        let prose_assistant = r#"{"type":"assistant","isApiErrorMessage":false,"message":{"role":"assistant","content":[{"type":"text","text":"We discussed OAuth token has expired and Failed to authenticate"}]}}"#;

        // 1. Expired access token with valid refresh token + error prose in
        // terminal & transcript: must NOT mark signed out or restart on renewal.
        let l1 = start_fake_claude_session_loop("si-expired-ok", now.saturating_sub(60_000), true);
        {
            let mut f = std::fs::OpenOptions::new()
                .append(true)
                .open(&l1.transcript)
                .unwrap();
            writeln!(f, "{prose_user}").unwrap();
            writeln!(f, "{prose_assistant}").unwrap();
        }
        std::thread::sleep(Duration::from_millis(180));
        // Another session renews the sign-in; wait past the 0.5s quiet window.
        write_claude_creds(&l1.home, "at-renewed", "rt-renewed", now + 3_600_000);
        std::thread::sleep(Duration::from_millis(700));
        assert!(
            !l1.handle.is_finished(),
            "idle session with expired token or error prose must not restart"
        );
        assert_ne!(
            l1.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-expired-ok")
                .and_then(|s| s.last_health_result.as_deref()),
            Some("not-logged-in")
        );
        l1.shutdown.store(true, Ordering::SeqCst);
        let _ = l1.handle.join().unwrap();
        drop(l1.tmp);

        // 2. Real structured auth error + new sign-in -> restarts once with
        // same session_id; a second error on the SAME sign-in does NOT restart again.
        let l2 = start_fake_claude_session_loop("si-real-err", now + 300_000, false);
        assert_eq!(l2.session.session_id, "sid-keep-resume");
        {
            let mut f = std::fs::OpenOptions::new()
                .append(true)
                .open(&l2.transcript)
                .unwrap();
            writeln!(f, "{err_line}").unwrap();
        }
        // Wait until health flips to not-logged-in.
        let deadline = Instant::now() + Duration::from_secs(3);
        while Instant::now() < deadline {
            if l2
                .shared
                .lock()
                .unwrap()
                .sessions
                .get("si-real-err")
                .and_then(|s| s.last_health_result.as_deref())
                == Some("not-logged-in")
            {
                break;
            }
            std::thread::sleep(Duration::from_millis(25));
        }
        assert_eq!(
            l2.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-real-err")
                .and_then(|s| s.last_health_result.as_deref()),
            Some("not-logged-in")
        );
        // Same sign-in still present -> must NOT restart.
        std::thread::sleep(Duration::from_millis(180));
        assert!(
            !l2.handle.is_finished(),
            "must not restart before a newer sign-in arrives"
        );
        // Newer sign-in arrives -> idle session restarts once!
        write_claude_creds(&l2.home, "at-new", "rt-new", now + 7_200_000);
        let should_continue = l2.handle.join().unwrap();
        assert!(
            should_continue,
            "sign-in restart must ask supervisor to relaunch"
        );
        assert_eq!(
            l2.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-real-err")
                .and_then(|s| s.last_exit_reason.as_deref()),
            Some("sign-in renewed")
        );
        assert_eq!(l2.session.session_id, "sid-keep-resume");

        // Second iteration with the SAME sign-in + another error -> must NOT restart again.
        let cfg_path2 = l2.tmp.path().join("config.json");
        let settings_path2 = l2.tmp.path().join("settings.json");
        let state_root2 = l2.tmp.path().join("state");
        let h2b = run_iteration_in_thread(
            l2.session.clone(),
            l2.sup,
            state_root2,
            Arc::clone(&l2.shared),
            Arc::clone(&l2.shutdown),
            Arc::new(AtomicBool::new(false)),
            cfg_path2,
            settings_path2,
            Arc::new(Mutex::new(crate::orchestrate::pty::PtyInput::new(-1))),
            Arc::new(Mutex::new(l2.session.clone())),
            Arc::new(AtomicBool::new(false)),
        );
        std::thread::sleep(Duration::from_millis(150));
        {
            let mut f = std::fs::OpenOptions::new()
                .append(true)
                .open(&l2.transcript)
                .unwrap();
            writeln!(f, "{err_line}").unwrap();
        }
        std::thread::sleep(Duration::from_millis(700));
        assert!(
            !h2b.is_finished(),
            "second error with the same sign-in must not restart again"
        );
        l2.shutdown.store(true, Ordering::SeqCst);
        let _ = h2b.join().unwrap();
        drop(l2.tmp);
        if let Some(v) = saved_quiet {
            std::env::set_var("KUBEADP_RC_QUIET_SECS", v);
        } else {
            std::env::remove_var("KUBEADP_RC_QUIET_SECS");
        }
        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
    }

    #[test]
    fn session_loop_new_sign_in_before_error_still_restarts_once_and_api_key_without_file_is_healthy(
    ) {
        use std::io::Write as _;
        let _env_guard = crate::test_env_lock();
        let saved_quiet = std::env::var_os("KUBEADP_RC_QUIET_SECS");
        let saved_engine = std::env::var_os("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.5");
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        let now = crate::core::run_home::now_epoch_ms();
        let err_line = r#"{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","content":[{"type":"text","text":"Failed to authenticate"}]}}"#;

        // 1. Race case: new sign-in arrives on the agent BEFORE the loser's
        // structured error is appended/polled. Comparing against the process
        // start generation (`sign_in_started_gen`) must still trigger exactly
        // one idle restart.
        let l1 = start_fake_claude_session_loop("si-race-order", now + 300_000, false);
        write_claude_creds(&l1.home, "at-winner", "rt-winner", now + 7_200_000);
        std::thread::sleep(Duration::from_millis(120));
        {
            let mut f = std::fs::OpenOptions::new()
                .append(true)
                .open(&l1.transcript)
                .unwrap();
            writeln!(f, "{err_line}").unwrap();
        }
        let should_continue = l1.handle.join().unwrap();
        assert!(
            should_continue,
            "session must restart when a newer sign-in arrived before the error was polled"
        );
        assert_eq!(
            l1.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-race-order")
                .and_then(|s| s.last_exit_reason.as_deref()),
            Some("sign-in renewed")
        );
        drop(l1.tmp);

        // 2. Session authenticated without `.credentials.json` (API key / env
        // token / cloud provider): `auth status` reports loggedIn=true, so no
        // file missing check must mark it signed out or restart it.
        let l2 = start_fake_claude_session_loop("si-api-key", now + 300_000, false);
        std::fs::remove_file(l2.home.join(".claude/.credentials.json")).unwrap();
        std::thread::sleep(Duration::from_millis(700));
        assert!(
            !l2.handle.is_finished(),
            "API-key session without .credentials.json must not restart"
        );
        assert_ne!(
            l2.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-api-key")
                .and_then(|s| s.last_health_result.as_deref()),
            Some("not-logged-in")
        );
        l2.shutdown.store(true, Ordering::SeqCst);
        let _ = l2.handle.join().unwrap();
        drop(l2.tmp);

        if let Some(v) = saved_quiet {
            std::env::set_var("KUBEADP_RC_QUIET_SECS", v);
        } else {
            std::env::remove_var("KUBEADP_RC_QUIET_SECS");
        }
        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
    }

    fn join_with_timeout(
        handle: std::thread::JoinHandle<bool>,
        timeout: Duration,
        label: &str,
        name: &str,
        shared: &Arc<Mutex<SupervisorState>>,
        shutdown: &Arc<AtomicBool>,
    ) -> bool {
        let dl = Instant::now() + timeout;
        while !handle.is_finished() && Instant::now() < dl {
            std::thread::sleep(Duration::from_millis(25));
        }
        if !handle.is_finished() {
            let st = shared.lock().unwrap().sessions.get(name).cloned();
            shutdown.store(true, Ordering::SeqCst);
            let _ = handle.join();
            panic!("{label}: session '{name}' did not exit within {timeout:?}; state={st:?}");
        }
        handle.join().unwrap()
    }

    struct ProbeLoop {
        tmp: tempfile::TempDir,
        home: PathBuf,
        flag: PathBuf,
        shared: Arc<Mutex<SupervisorState>>,
        stop: Arc<AtomicBool>,
        handle: std::thread::JoinHandle<bool>,
    }

    fn start_probe_loop(name: &str, flag_name: &str, auth_branch: &str, now: u64) -> ProbeLoop {
        use std::os::unix::fs::PermissionsExt as _;
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path();
        let flag = root.join(flag_name);
        let script = root.join("fake-claude.sh");
        std::fs::write(
            &script,
            format!(
                "#!/bin/sh\nif [ \"$1\" = \"auth\" ] && [ \"$2\" = \"status\" ]; then\n  if [ -f \"{}\" ]; then {auth_branch}; fi\n  echo '{{\"loggedIn\":true}}'; exit 0\nfi\necho 'ready'\nwhile true; do sleep 1; done\n",
                flag.display()
            ),
        )
        .unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        let (home, work, state, tr) = (
            root.join("home"),
            root.join("work"),
            root.join("state"),
            root.join("t.jsonl"),
        );
        for d in [&home, &work, &state] {
            std::fs::create_dir_all(d).unwrap();
        }
        std::fs::write(root.join("cfg.json"), "{}").unwrap();
        std::fs::write(root.join("settings.json"), "{}").unwrap();
        std::fs::write(&tr, "{\"type\":\"system\"}\n").unwrap();
        write_claude_creds(&home, "at-1", "rt-1", now + 300_000);
        let mut s = test_session_config(name);
        s.sandbox = false;
        s.remote_control = Some(false);
        s.readiness_poll_secs = 0.05;
        s.claude_code_binary = script;
        s.workdir = work;
        s.transcript_path = Some(tr);
        s.env
            .insert("HOME".to_string(), home.to_string_lossy().into_owned());
        s.claude_args.clear();
        let shared = Arc::new(Mutex::new(SupervisorState::new(std::process::id())));
        let stop = Arc::new(AtomicBool::new(false));
        let h = run_iteration_in_thread(
            s.clone(),
            SupervisorConfig::default(),
            state,
            Arc::clone(&shared),
            Arc::clone(&stop),
            Arc::new(AtomicBool::new(false)),
            root.join("cfg.json"),
            root.join("settings.json"),
            Arc::new(Mutex::new(crate::orchestrate::pty::PtyInput::new(-1))),
            Arc::new(Mutex::new(s)),
            Arc::new(AtomicBool::new(false)),
        );
        let dl = Instant::now() + Duration::from_secs(5);
        while Instant::now() < dl
            && shared
                .lock()
                .unwrap()
                .sessions
                .get(name)
                .and_then(|st| st.pid)
                .is_none()
        {
            std::thread::sleep(Duration::from_millis(20));
        }
        ProbeLoop {
            tmp,
            home,
            flag,
            shared,
            stop,
            handle: h,
        }
    }

    #[test]
    fn a_session_that_waits_for_its_engine_says_so_in_its_log() {
        let tmp = tempfile::tempdir().unwrap();
        let db = crate::state::StateDb::open(tmp.path()).unwrap();
        let events = SessionEvents::from_store(Some(Arc::new(crate::state::SessionStore::new(db))));
        record_waiting(&events, "waits", "not-logged-in");
        record_waiting(&events, "waits", "claude-not-found");
        let log: Vec<serde_json::Value> = events
            .tail("waits", 10)
            .unwrap()
            .iter()
            .map(|l| serde_json::from_str(l).unwrap())
            .collect();
        assert_eq!(log.len(), 2, "{log:?}");
        assert_eq!(log[0]["event"], "signed_out");
        assert_eq!(log[1]["event"], "error");
        assert_eq!(log[1]["reason"], "claude-not-found");
    }

    #[test]
    fn session_loop_nonblocking_auth_probe_signed_out_and_hanging() {
        let _env_guard = crate::test_env_lock();
        let saved_quiet = std::env::var_os("KUBEADP_RC_QUIET_SECS");
        let saved_engine = std::env::var_os("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.5");
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        let now = crate::core::run_home::now_epoch_ms();

        // Case 1: auth status reports not logged in once .credentials.json is deleted.
        let p1 = start_probe_loop(
            "si-probe-out",
            "signed_out",
            "echo '{\"loggedIn\":false}'; exit 1",
            now,
        );
        std::fs::write(&p1.flag, "1").unwrap();
        std::fs::remove_file(p1.home.join(".claude/.credentials.json")).unwrap();
        let dl = Instant::now() + Duration::from_secs(3);
        while Instant::now() < dl
            && p1
                .shared
                .lock()
                .unwrap()
                .sessions
                .get("si-probe-out")
                .and_then(|s| s.last_health_result.as_deref())
                != Some("not-logged-in")
        {
            std::thread::sleep(Duration::from_millis(25));
        }
        assert_eq!(
            p1.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-probe-out")
                .and_then(|s| s.last_health_result.as_deref()),
            Some("not-logged-in")
        );
        let t1 = Instant::now();
        p1.stop.store(true, Ordering::SeqCst);
        join_with_timeout(
            p1.handle,
            Duration::from_secs(5),
            "probe-out-stop",
            "si-probe-out",
            &p1.shared,
            &p1.stop,
        );
        assert!(t1.elapsed() < Duration::from_secs(3));
        drop(p1.tmp);

        // Case 2: auth status hangs -> loop stays responsive, state unchanged.
        let p2 = start_probe_loop("si-probe-hang", "hang", "sleep 30; exit 1", now);
        std::fs::write(&p2.flag, "1").unwrap();
        std::fs::remove_file(p2.home.join(".claude/.credentials.json")).unwrap();
        std::thread::sleep(Duration::from_millis(200));
        let t2 = Instant::now();
        p2.stop.store(true, Ordering::SeqCst);
        join_with_timeout(
            p2.handle,
            Duration::from_secs(5),
            "probe-hang-stop",
            "si-probe-hang",
            &p2.shared,
            &p2.stop,
        );
        assert!(
            t2.elapsed() < Duration::from_secs(3),
            "hanging auth probe must never block supervision loop or stop"
        );
        assert_ne!(
            p2.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-probe-hang")
                .and_then(|s| s.last_health_result.as_deref()),
            Some("not-logged-in")
        );
        drop(p2.tmp);

        if let Some(v) = saved_quiet {
            std::env::set_var("KUBEADP_RC_QUIET_SECS", v);
        } else {
            std::env::remove_var("KUBEADP_RC_QUIET_SECS");
        }
        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
    }

    #[test]
    fn session_loop_after_clear_switches_resume_id_and_ambiguous_does_not_restart() {
        let _env_guard = crate::test_env_lock();
        let saved_quiet = std::env::var_os("KUBEADP_RC_QUIET_SECS");
        let saved_engine = std::env::var_os("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        std::env::set_var("KUBEADP_RC_QUIET_SECS", "0.5");
        std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "claude-code");
        let now = crate::core::run_home::now_epoch_ms();

        // Case 1: new transcript after /clear with structured auth error + new sign-in.
        let l1 = start_fake_claude_session_loop("si-clear-switch", now + 300_000, false);
        std::thread::sleep(Duration::from_millis(80));
        let cleared = l1.transcript.parent().unwrap().join("cleared-sid.jsonl");
        std::fs::write(
            &cleared,
            "{\"type\":\"assistant\",\"isApiErrorMessage\":true,\"error\":\"authentication_failed\",\"sessionId\":\"cleared-sid\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"Failed to authenticate\"}]}}\n",
        )
        .unwrap();
        let _ = std::fs::File::options()
            .write(true)
            .open(&cleared)
            .unwrap()
            .set_modified(SystemTime::now() + Duration::from_secs(1));
        write_claude_creds(
            &l1.home,
            "at-after-clear",
            "rt-after-clear",
            now + 7_200_000,
        );
        let should_continue = join_with_timeout(
            l1.handle,
            Duration::from_secs(5),
            "after-clear-restart",
            "si-clear-switch",
            &l1.shared,
            &l1.shutdown,
        );
        assert!(should_continue);
        assert_eq!(
            l1.shared
                .lock()
                .unwrap()
                .sessions
                .get("si-clear-switch")
                .and_then(|s| s.last_exit_reason.as_deref()),
            Some("sign-in renewed")
        );
        drop(l1.tmp);

        // Case 2: two candidate transcripts created at the same time -> no restart.
        let l2 = start_fake_claude_session_loop("si-clear-ambig", now + 300_000, false);
        let pdir = l2.transcript.parent().unwrap();
        std::fs::write(
            pdir.join("cand-a.jsonl"),
            "{\"type\":\"assistant\",\"isApiErrorMessage\":true,\"error\":\"authentication_failed\",\"sessionId\":\"cand-a\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"Failed to authenticate\"}]}}\n",
        )
        .unwrap();
        std::fs::write(
            pdir.join("cand-b.jsonl"),
            "{\"type\":\"assistant\",\"isApiErrorMessage\":true,\"error\":\"authentication_failed\",\"sessionId\":\"cand-b\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"Failed to authenticate\"}]}}\n",
        )
        .unwrap();
        write_claude_creds(&l2.home, "at-ambig", "rt-ambig", now + 7_200_000);
        std::thread::sleep(Duration::from_millis(700));
        assert!(
            !l2.handle.is_finished(),
            "ambiguous transcripts must not auto-restart"
        );
        l2.shutdown.store(true, Ordering::SeqCst);
        let _ = l2.handle.join().unwrap();
        drop(l2.tmp);

        if let Some(v) = saved_quiet {
            std::env::set_var("KUBEADP_RC_QUIET_SECS", v);
        } else {
            std::env::remove_var("KUBEADP_RC_QUIET_SECS");
        }
        if let Some(v) = saved_engine {
            std::env::set_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", v);
        } else {
            std::env::remove_var("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE");
        }
    }

    #[test]
    fn classify_clean_text_removes_control_chars_and_ansi() {
        // ANSI escapes + control characters + conversation text. Line endings
        // are preserved so whole-line phrase matching still works.
        let buf = b"\x1b[31muser: hello\x1b[0m\r\nassistant: how can I help?\x1b[2K";
        let clean = classify_clean_text(buf);
        assert!(!clean.contains('\x1b'), "ANSI sequences removed: {clean:?}");
        assert!(!clean.contains('\r'), "CR removed: {clean:?}");
        assert!(
            !clean.contains("\x1b[2K"),
            "erased line escape removed: {clean:?}"
        );
        assert!(
            clean.contains("assistant: how can i help?"),
            "conversation text lowered and kept printable: {clean:?}"
        );
        assert!(clean.chars().all(|c| c == '\n' || !c.is_control()));
    }

    #[test]
    fn classify_exit_reason_sign_in_state_wins() {
        // Sign-in state from the auth probe is reliable and always wins.
        assert_eq!(
            classify_exit_reason(Some("not-logged-in"), None, Some(1), "garbage screen text"),
            Some("sign-in required or expired".to_string())
        );
        assert_eq!(
            classify_exit_reason(Some("not-logged-in"), None, None, ""),
            Some("sign-in required or expired".to_string())
        );
    }

    #[test]
    fn classify_exit_reason_names_the_api_error_of_the_run() {
        use crate::engine::claude_code::transcript::TranscriptApiError;
        let error = |kind: Option<&str>, status| TranscriptApiError {
            error_kind: kind.map(str::to_string),
            status,
        };
        for (e, want) in [
            (error(Some("rate_limit"), Some(429)), "usage limit reached"),
            (error(Some("rate_limit"), None), "usage limit reached"),
            (error(None, Some(529)), "provider error (status 529)"),
            (
                error(Some("overloaded_error"), None),
                "provider error (overloaded_error)",
            ),
        ] {
            assert_eq!(
                classify_exit_reason(None, Some(&e), Some(1), "connection refused").as_deref(),
                Some(want)
            );
            // The user left the program: the error is not why it ended.
            assert_eq!(classify_exit_reason(None, Some(&e), Some(0), ""), None);
        }
    }

    #[test]
    fn classify_exit_reason_known_patterns() {
        assert_eq!(
            classify_exit_reason(None, None, Some(1), "Rate limit exceeded, retry at 14:32"),
            Some("usage limit reached (resets at 14:32) (from terminal)".to_string())
        );
        assert_eq!(
            classify_exit_reason(
                None,
                None,
                Some(1),
                "provider error: got HTTP 429 from the API"
            ),
            Some("provider error (status 429) (from terminal)".to_string())
        );
        assert_eq!(
            classify_exit_reason(None, None, Some(1), "connection refused: no route to host"),
            Some("network error (from terminal)".to_string())
        );
        assert_eq!(
            classify_exit_reason(
                None,
                None,
                Some(1),
                "Please accept the Terms of Service to continue"
            ),
            Some("terms or first-start screen (from terminal)".to_string())
        );
        assert_eq!(
            classify_exit_reason(None, None, Some(1), "out of memory: allocation failed"),
            Some("out of memory (from terminal)".to_string())
        );
        assert_eq!(
            classify_exit_reason(
                None,
                None,
                Some(1),
                "invalid configuration file at /etc/claude"
            ),
            Some("configuration error (from terminal)".to_string())
        );
    }

    #[test]
    fn classify_exit_reason_sign_in_phrase_never_a_reason() {
        // A bare sign-in phrase that is not on a whole engine-form line must
        // never label an exit: it is usually the conversation talking about auth.
        assert_eq!(
            classify_exit_reason(None, None, Some(1), "Session expired, please sign in again"),
            None
        );
        // A conversation line that merely quotes a phrase is not a reason.
        assert_eq!(
            classify_exit_reason(
                None,
                None,
                Some(1),
                "user: can you fix the rate limit issue?"
            ),
            None
        );
    }

    #[test]
    fn classify_exit_reason_conversation_text_never_reason_on_clean_exit() {
        // A normal (rc 0) exit is never labelled by what the conversation said,
        // even when a phrase appears on its own line.
        let conversation =
            "user: hi there\nassistant: how can i help?\nnote: rate limit mentioned\n";
        assert_eq!(
            classify_exit_reason(None, None, Some(0), conversation),
            None
        );
        // A quoted phrase on its own line is still not a reason for a clean exit.
        assert_eq!(
            classify_exit_reason(None, None, Some(0), "please accept the terms of service\n"),
            None
        );
    }

    #[test]
    fn classify_exit_reason_unknown_returns_none() {
        assert_eq!(
            classify_exit_reason(None, None, Some(7), "weird unknown output"),
            None
        );
        assert_eq!(classify_exit_reason(None, None, None, "   "), None);
    }

    #[test]
    fn log_exit_emits_facts_and_never_screen_text() {
        use crate::logging::capture_lines;
        let lines = capture_lines("supervisor", "info", || {
            crate::orchestrate::logging::log_exit(&crate::orchestrate::logging::SessionExit {
                session_name: "sess-1".to_string(),
                engine: "claude".to_string(),
                exit_code: Some(1),
                exit_signal: None,
                uptime_secs: 12.5,
                restart_count: 3,
                supervisor_stopped: false,
                next: "restart".to_string(),
                reason: "provider error (status 429)".to_string(),
            });
        });
        assert_eq!(lines.len(), 1);
        let l = &lines[0];
        assert_eq!(l["level"], "info");
        assert_eq!(l["component"], "supervisor");
        assert_eq!(l["session"], "sess-1");
        assert_eq!(l["engine"], "claude");
        assert_eq!(l["exit_code"], 1);
        assert_eq!(l["uptime_secs"], 12.5);
        assert_eq!(l["restart_count"], 3);
        assert_eq!(l["supervisor_stopped"], false);
        assert_eq!(l["next"], "restart");
        assert_eq!(l["reason"], "provider error (status 429)");
        // The structured line must not echo the raw screen / conversation text.
        let raw = l.to_string();
        assert!(
            !raw.contains("user:") && !raw.contains("\x1b"),
            "no screen text: {raw}"
        );
    }

    #[test]
    fn log_exit_supervisor_session_uses_orchestrator_component() {
        use crate::logging::capture_lines;
        let lines = capture_lines("supervisor", "info", || {
            crate::orchestrate::logging::log_exit(&crate::orchestrate::logging::SessionExit {
                session_name: "supervisor".to_string(),
                engine: "opencode".to_string(),
                exit_code: None,
                exit_signal: Some(9),
                uptime_secs: 3.0,
                restart_count: 0,
                supervisor_stopped: true,
                next: "stop".to_string(),
                reason: "signal 9".to_string(),
            });
        });
        assert_eq!(lines.len(), 1);
        assert_eq!(lines[0]["component"], "orchestrator");
        assert_eq!(lines[0]["session"], serde_json::Value::Null);
        assert_eq!(lines[0]["exit_signal"], 9);
        assert_eq!(lines[0]["supervisor_stopped"], true);
        assert_eq!(lines[0]["next"], "stop");
    }
}
