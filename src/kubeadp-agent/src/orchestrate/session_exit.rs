//! Exit-reason classification, bounded child process escalation, and
//! failed-session cool-down accounting.

use std::path::Path;
use std::sync::atomic::{AtomicBool, AtomicU32, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use crate::orchestrate::backoff::CrashWindowTracker;
use crate::orchestrate::config::SessionConfig;
use crate::orchestrate::logging::log_event;
use crate::orchestrate::pty::{signal_process_group_if_target, KillResult};
use crate::orchestrate::state::{save_shared_state, SessionStatus, SupervisorState};

/// Truncates `buf` to at most `max_bytes` then lossy-decodes to UTF-8.
pub fn format_tail_utf8_safe(buf: &[u8], max_bytes: usize) -> String {
    let slice = if buf.len() > max_bytes {
        &buf[buf.len() - max_bytes..]
    } else {
        buf
    };
    String::from_utf8_lossy(slice).replace('\n', "\\n")
}

/// Strips ANSI escapes and control chars for exit-reason classification.
pub(crate) fn classify_clean_text(buf: &[u8]) -> String {
    let raw = String::from_utf8_lossy(buf);
    let stripped = crate::core::job::strip_ansi_escapes(&raw);
    stripped
        .chars()
        .filter(|c| *c == '\n' || !c.is_control())
        .collect::<String>()
        .to_lowercase()
}

/// Classifies an unexpected exit into a fixed label, never raw screen text.
pub(crate) fn classify_exit_reason(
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

pub(crate) fn classify_terminal_patterns(clean_lines: &str) -> Option<String> {
    clean_lines
        .split('\n')
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .find_map(classify_terminal_line)
}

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
            Some(status) => format!("provider error (status {status}, from terminal)"),
            None => "provider error (from terminal)".to_string(),
        });
    }
    if starts_with_any(
        l,
        &[
            "invalid api key",
            "authentication failed",
            "not logged in",
            "please log in",
            "login required",
            "sign in required",
            "unauthorized",
        ],
    ) {
        return Some("sign-in required or expired (from terminal)".to_string());
    }
    if starts_with_any(
        l,
        &[
            "context length exceeded",
            "context window exceeded",
            "prompt is too long",
            "maximum context length",
        ],
    ) {
        return Some("context limit reached (from terminal)".to_string());
    }
    if starts_with_any(l, &["overloaded", "service unavailable"]) {
        return Some("provider overloaded (from terminal)".to_string());
    }
    None
}

fn starts_with_any(line: &str, phrases: &[&str]) -> bool {
    phrases.iter().any(|p| line.starts_with(p))
}

fn usage_limit_reason(line: &str) -> String {
    match extract_reset_time(line) {
        Some(reset) => format!("usage limit reached (resets {reset}, from terminal)"),
        None => "usage limit reached (from terminal)".to_string(),
    }
}

fn extract_reset_time(line: &str) -> Option<String> {
    let idx = line.find("resets ")?;
    let rest = line[idx + "resets ".len()..].trim();
    let end = rest
        .find(['.', ',', ';', ')', '\n'])
        .unwrap_or(rest.len())
        .min(40);
    let snippet = rest[..end].trim();
    if snippet.is_empty() {
        None
    } else {
        Some(snippet.to_string())
    }
}

fn extract_http_status(clean: &str) -> Option<String> {
    let chars: Vec<char> = clean.chars().collect();
    find_status_code(&chars)
}

fn find_status_code(window: &[char]) -> Option<String> {
    let mut i = 0;
    let mut first = None;
    while i < window.len() {
        if !window[i].is_ascii_digit() {
            i += 1;
            continue;
        }
        let mut j = i;
        while j < window.len() && window[j].is_ascii_digit() {
            j += 1;
        }
        if j - i == 3 {
            let code: String = window[i..j].iter().collect();
            if matches!(code.as_str(), "429" | "500" | "502" | "503" | "504" | "529") {
                return Some(code);
            }
            if first.is_none() && (code.starts_with('4') || code.starts_with('5')) {
                first = Some(code);
            }
        }
        i = j;
    }
    first
}

pub(crate) fn is_pid_alive_sys(pid: u32) -> bool {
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
    res == 0
}

#[allow(clippy::too_many_arguments)]
pub(crate) fn handle_failed_cooldown(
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
            msg: "session entered Failed cooldown",
            ..Default::default()
        },
        "cooldown",
        &err_msg,
    );
    {
        let mut st = shared_state.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(s) = st.sessions.get_mut(&session.name) {
            s.status = SessionStatus::Failed;
            s.pid = None;
            s.last_exit_reason = Some(err_msg.clone());
        }
    }
    save_shared_state(state_root, shared_state);

    let start = Instant::now();
    while start.elapsed() < cooldown {
        if shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst) {
            return;
        }
        if let Some(pid) = stuck_pid {
            if !is_pid_alive_fn(pid) {
                log_event(
                    &session.name,
                    &format!("Stuck child pid {pid} exited during cooldown"),
                );
                break;
            }
            let start_time = child_start_tracker
                .map(|t| t.load(Ordering::SeqCst))
                .filter(|&v| v != 0);
            let _ = signal_process_group_if_target(pid, start_time, libc::SIGKILL);
        }
        thread::sleep(Duration::from_millis(50));
    }

    if let Some(tracker) = child_pid_tracker {
        tracker.store(0, Ordering::SeqCst);
    }
    if let Some(tracker) = child_start_tracker {
        tracker.store(0, Ordering::SeqCst);
    }
    crash_tracker.clear();
    let _ = restart_count;
}

/// Escalates SIGTERM -> SIGKILL with bounded waits, verifying PID start ticks.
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

    let _ = signal_process_group_if_target(child_pid, start_time, libc::SIGTERM);
    let (mut reaped, mut exit_status) = wait_bounded(child_pid, kill_grace, &mut waitpid_fn);

    if !reaped {
        let _ = signal_process_group_if_target(child_pid, start_time, libc::SIGKILL);
        (reaped, exit_status) = wait_bounded(child_pid, kill_wait, &mut waitpid_fn);
    }

    if reaped {
        let _ = child.try_wait();
        for _ in 0..1024 {
            let mut st: libc::c_int = 0;
            if waitpid_fn(-(child_pid as i32), &mut st, libc::WNOHANG) <= 0 {
                break;
            }
        }
        KillResult::Reaped(exit_status)
    } else {
        KillResult::Unkillable
    }
}

fn wait_bounded<F>(
    child_pid: u32,
    limit: Duration,
    waitpid_fn: &mut F,
) -> (bool, Option<libc::c_int>)
where
    F: FnMut(libc::pid_t, *mut libc::c_int, libc::c_int) -> libc::pid_t,
{
    let start = Instant::now();
    while start.elapsed() < limit {
        let mut st: libc::c_int = 0;
        let res = waitpid_fn(child_pid as i32, &mut st, libc::WNOHANG);
        if res > 0 {
            return (true, Some(st));
        }
        if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
            return (true, None);
        }
        thread::sleep(Duration::from_millis(50));
    }
    (false, None)
}
