//! Exit-reason classification, bounded child escalation, and failed cool-down.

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

pub(crate) fn classify_clean_text(buf: &[u8]) -> String {
    let raw = String::from_utf8_lossy(buf);
    crate::core::job::strip_ansi_escapes(&raw)
        .chars()
        .filter(|c| *c == '\n' || !c.is_control())
        .collect::<String>()
        .to_lowercase()
}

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
    clean_lines
        .split('\n')
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .find_map(classify_terminal_line)
}

const FIXED_TERMINAL_REASONS: &[(&[&str], &str)] = &[
    (
        &[
            "network error",
            "connection refused",
            "connection reset",
            "timed out",
            "econnrefused",
            "could not connect",
        ],
        "network error (from terminal)",
    ),
    (
        &[
            "terms of service",
            "accept the terms",
            "please accept the terms",
            "first run",
            "setup required",
        ],
        "terms or first-start screen (from terminal)",
    ),
    (
        &["out of memory", "allocation failed", "killed by oom"],
        "out of memory (from terminal)",
    ),
    (
        &[
            "invalid configuration",
            "configuration error",
            "invalid config",
            "misconfigured",
        ],
        "configuration error (from terminal)",
    ),
];

fn classify_terminal_line(line: &str) -> Option<String> {
    let lower = line.trim().to_lowercase();
    let l = lower.as_str();
    let usage = [
        "usage limit",
        "rate limit",
        "limit reached",
        "too many requests",
        "quota exceeded",
    ];
    if usage.iter().any(|p| l.starts_with(p)) {
        return Some(match extract_reset_time(l) {
            Some(t) => format!("usage limit reached (resets at {t}) (from terminal)"),
            None => "usage limit reached (from terminal)".to_string(),
        });
    }
    let provider = [
        "provider error",
        "api error",
        "internal server error",
        "bad gateway",
    ];
    if provider.iter().any(|p| l.starts_with(p)) {
        return Some(match extract_http_status(l) {
            Some(s) => format!("provider error (status {s}) (from terminal)"),
            None => "provider error (from terminal)".to_string(),
        });
    }
    FIXED_TERMINAL_REASONS
        .iter()
        .find(|(prefixes, _)| prefixes.iter().any(|p| l.starts_with(p)))
        .map(|(_, reason)| (*reason).to_string())
}

fn extract_reset_time(line: &str) -> Option<String> {
    let chars: Vec<char> = line.chars().collect();
    let digit = |i: usize| chars.get(i).is_some_and(char::is_ascii_digit);
    let colon = (1..chars.len()).find(|&i| chars[i] == ':' && digit(i - 1) && digit(i + 1))?;
    let start = if colon > 1 && digit(colon - 2) {
        colon - 2
    } else {
        colon - 1
    };
    let end = if colon + 2 < chars.len() && digit(colon + 2) {
        colon + 3
    } else {
        colon + 2
    };
    Some(chars[start..end].iter().collect())
}

fn extract_http_status(clean: &str) -> Option<String> {
    let w: Vec<char> = clean.chars().collect();
    let (mut i, mut first) = (0, None);
    while i < w.len() {
        if !w[i].is_ascii_digit() {
            i += 1;
            continue;
        }
        let mut j = i;
        while j < w.len() && w[j].is_ascii_digit() {
            j += 1;
        }
        if j - i == 3 {
            let code: String = w[i..j].iter().collect();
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

fn is_pid_alive_sys(pid: u32) -> bool {
    let mut status: libc::c_int = 0;
    let res = unsafe { libc::waitpid(pid as i32, &mut status, libc::WNOHANG) };
    if res > 0 {
        return false;
    }
    if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
        let ret = unsafe { libc::kill(pid as i32, 0) };
        return !(ret != 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ESRCH));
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
    let err_msg = match stuck_pid {
        Some(pid) => format!("unkillable child pid {pid}"),
        None => format!(
            "exceeded {} crashes within {:.1}s",
            session.max_crashes, session.crash_window_secs
        ),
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
    let stop = || shutdown.load(Ordering::SeqCst) || paused.load(Ordering::SeqCst);
    let start = Instant::now();
    while start.elapsed() < cooldown {
        if stop() {
            return;
        }
        thread::sleep(Duration::from_millis(100));
    }
    if stop() {
        return;
    }
    if let Some(pid) = stuck_pid {
        while is_pid_alive_fn(pid) {
            if stop() {
                return;
            }
            thread::sleep(Duration::from_millis(200));
        }
        if stop() {
            return;
        }
        if let Some(t) = child_pid_tracker {
            t.store(0, Ordering::SeqCst);
        }
        if let Some(t) = child_start_tracker {
            t.store(0, Ordering::SeqCst);
        }
        log_event(
            &session.name,
            &format!("Stuck child pid {pid} has disappeared. Clearing crash tracker and resuming supervision."),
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
        if let Some(s) = st.sessions.get_mut(&session.name) {
            s.pid = None;
            s.status = SessionStatus::Starting;
        }
    }
    save_shared_state(state_root, shared_state);
}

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
    }
    if res < 0 && std::io::Error::last_os_error().raw_os_error() == Some(libc::ECHILD) {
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
