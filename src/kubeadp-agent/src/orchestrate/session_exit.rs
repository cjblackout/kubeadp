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
use crate::orchestrate::pty::KillResult;
use crate::orchestrate::state::{save_shared_state, SessionStatus, SupervisorState};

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
pub(crate) fn classify_clean_text(buf: &[u8]) -> String {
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
