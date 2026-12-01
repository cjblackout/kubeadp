//! WebSocket terminal attach endpoint (`GET /api/v1/sessions/{name}/attach`).
//!
//! Supports:
//! - `claude` (`pty_remote_control`): attaches to the supervised PTY master via
//!   `PtyBroadcaster` (non-blocking fan-out) and writes `rw` input/resize to
//!   `SessionControl::pty_input` under the shared writer lock.
//! - `opencode` (server-backed): spawns a per-attachment `opencode attach` child
//!   in a fresh PTY and kills its process group on detach.
//! - `agy` and all other engines: returns `409 not_attachable`.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::Ordering;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use axum::extract::ws::{CloseFrame, Message, WebSocket, WebSocketUpgrade};
use axum::extract::{Extension, Path as AxumPath, Query};
use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde::Deserialize;
use serde_json::json;

use crate::engine::opencode::serve;
use crate::orchestrate::logging::log_event;
use crate::orchestrate::pty::{
    kill_process_group_with_grace, poll_and_read_pty, spawn_in_pty, Pty, PtyInput,
    PTY_WRITE_TOTAL_DEADLINE,
};
use crate::orchestrate::session_control::{
    PtyBroadcaster, PtySubscriberRx, SessionControl, MAX_ATTACHMENTS_PER_SESSION,
};
use crate::orchestrate::session_log::redact_secrets;
use crate::server::sessions::SessionsApiState;

/// Maximum bytes replayed from the session ring buffer on connect (64 KiB).
pub const ATTACH_REPLAY_MAX_BYTES: usize = 64 * 1024;
/// Maximum incoming WebSocket frame size from the client (64 KiB).
pub const ATTACH_MAX_CLIENT_FRAME_BYTES: usize = 64 * 1024;
/// Maximum client input rate per attachment (1 MiB/s).
pub const ATTACH_INPUT_RATE_BYTES_PER_SEC: usize = 1024 * 1024;
/// Idle timeout without any frame in either direction (30 minutes).
pub const ATTACH_IDLE_TIMEOUT: Duration = Duration::from_secs(30 * 60);
/// Minimum and maximum terminal dimensions for resize frames.
pub const RESIZE_MIN: u16 = 1;
pub const RESIZE_MAX: u16 = 500;

/// Attachment mode (`ro` or `rw`).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AttachMode {
    Ro,
    Rw,
}

impl AttachMode {
    pub fn as_str(self) -> &'static str {
        match self {
            AttachMode::Ro => "ro",
            AttachMode::Rw => "rw",
        }
    }

    pub fn parse(s: &str) -> Option<Self> {
        match s {
            "ro" => Some(AttachMode::Ro),
            "rw" => Some(AttachMode::Rw),
            _ => None,
        }
    }
}

/// Query parameters for `GET /api/v1/sessions/{name}/attach`.
#[derive(Debug, Deserialize)]
pub struct AttachQuery {
    pub mode: Option<String>,
}

/// Client-to-server text JSON control frame.
#[derive(Debug, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
enum ClientControlFrame {
    Resize { cols: u32, rows: u32 },
}

/// Clamps terminal dimensions to `1..=500`.
pub fn clamp_winsize(cols: u32, rows: u32) -> (u16, u16) {
    let c = cols.clamp(RESIZE_MIN as u32, RESIZE_MAX as u32) as u16;
    let r = rows.clamp(RESIZE_MIN as u32, RESIZE_MAX as u32) as u16;
    (c, r)
}

/// Pure spawn plan for an `opencode attach` child process.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct OpencodeAttachPlan {
    pub program: String,
    pub args: Vec<String>,
    pub env: HashMap<String, String>,
    pub workdir: PathBuf,
    pub sandbox: bool,
}

/// Builds the `opencode attach` spawn plan without spawning any process.
pub fn build_opencode_attach_plan(
    port: u16,
    session_id: &str,
    workdir: &Path,
    password: Option<&str>,
    sandbox: bool,
    base_env: &HashMap<String, String>,
) -> OpencodeAttachPlan {
    let mut env = base_env.clone();
    env.insert("TERM".to_string(), "xterm-256color".to_string());
    if let Some(pw) = password {
        if !pw.is_empty() {
            env.insert("OPENCODE_SERVER_PASSWORD".to_string(), pw.to_string());
        }
    }
    let url = format!("http://127.0.0.1:{port}");
    let args = vec![
        "attach".to_string(),
        url,
        "--session".to_string(),
        session_id.to_string(),
        "--dir".to_string(),
        workdir.to_string_lossy().into_owned(),
    ];
    OpencodeAttachPlan {
        program: "opencode".to_string(),
        args,
        env,
        workdir: workdir.to_path_buf(),
        sandbox,
    }
}

/// Per-attachment 1 MiB/s input rate limiter.
pub struct InputRateLimiter {
    window_start: Instant,
    bytes_in_window: usize,
    limit_bytes_per_sec: usize,
}

impl InputRateLimiter {
    pub fn new(limit_bytes_per_sec: usize) -> Self {
        Self {
            window_start: Instant::now(),
            bytes_in_window: 0,
            limit_bytes_per_sec,
        }
    }

    pub fn allow(&mut self, bytes: usize, now: Instant) -> bool {
        if now.duration_since(self.window_start) >= Duration::from_secs(1) {
            self.window_start = now;
            self.bytes_in_window = 0;
        }
        if self.bytes_in_window.saturating_add(bytes) > self.limit_bytes_per_sec {
            return false;
        }
        self.bytes_in_window += bytes;
        true
    }
}

/// RAII guard that releases attachment slots and logs the detach audit event.
struct AttachGuard {
    session_name: String,
    caller: String,
    mode: AttachMode,
    control: Arc<SessionControl>,
    started_at: Instant,
}

impl Drop for AttachGuard {
    fn drop(&mut self) {
        self.control.attach_count.fetch_sub(1, Ordering::SeqCst);
        if self.mode == AttachMode::Rw {
            self.control.rw_attached.store(false, Ordering::SeqCst);
        }
        let duration_secs = self.started_at.elapsed().as_secs();
        log_event(
            &self.session_name,
            &format!(
                "attach_end caller={} mode={} duration_secs={}",
                self.caller,
                self.mode.as_str(),
                duration_secs
            ),
        );
    }
}

fn error_response(status: StatusCode, code: &str, message: &str) -> Response {
    (
        status,
        Json(json!({
            "error": message,
            "code": code,
        })),
    )
        .into_response()
}

fn state_frame_json(
    state: &Arc<Mutex<crate::orchestrate::state::SupervisorState>>,
    name: &str,
) -> String {
    let st = state.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(sess) = st.sessions.get(name) {
        json!({
            "type": "state",
            "status": sess.status.to_string(),
            "pid": sess.pid,
            "restart_count": sess.restart_count,
            "last_exit_reason": sess.last_exit_reason,
            "uptime_secs": sess.uptime_secs,
        })
        .to_string()
    } else {
        json!({
            "type": "state",
            "status": "unknown",
            "pid": null,
            "restart_count": 0,
            "last_exit_reason": null,
            "uptime_secs": 0.0,
        })
        .to_string()
    }
}

fn error_frame_json(code: &str, message: &str) -> String {
    json!({
        "type": "error",
        "code": code,
        "message": message,
    })
    .to_string()
}

/// `GET /api/v1/sessions/{name}/attach`
pub async fn attach_session(
    Extension(state): Extension<Arc<SessionsApiState>>,
    AxumPath(name): AxumPath<String>,
    Query(query): Query<AttachQuery>,
    headers: HeaderMap,
    ws: WebSocketUpgrade,
) -> Response {
    let mode = match query.mode.as_deref() {
        None => AttachMode::Ro,
        Some(m) => match AttachMode::parse(m) {
            Some(parsed) => parsed,
            None => {
                return error_response(
                    StatusCode::BAD_REQUEST,
                    "invalid_mode",
                    "mode must be 'ro' or 'rw'",
                )
            }
        },
    };

    let Some(control) = state.controls.get(&name) else {
        return error_response(
            StatusCode::NOT_FOUND,
            "session_not_found",
            &format!("no session named '{name}'"),
        );
    };

    let engine = control.config.engine.as_deref().unwrap_or("");
    let is_claude = engine.is_empty() || engine == "claude";
    let is_opencode = engine == "opencode";
    if !is_claude && !is_opencode {
        return error_response(
            StatusCode::CONFLICT,
            "not_attachable",
            &format!(
                "engine '{engine}' does not support terminal attach yet (planned for a later phase)"
            ),
        );
    }

    let is_running = control.running.load(Ordering::SeqCst)
        && !control.paused.load(Ordering::SeqCst)
        && !control.stop_requested.load(Ordering::SeqCst);

    if mode == AttachMode::Rw && !is_running {
        return error_response(
            StatusCode::CONFLICT,
            "not_running",
            &format!("session '{name}' is not running"),
        );
    }

    let opencode_plan = if is_opencode {
        let state_root = crate::core::config::Config::load()
            .map(|c| c.state_root)
            .unwrap_or_default();
        let state_file = serve::state_path(&state_root, &name);
        let serve_state = serve::read_state(&state_file);
        match serve_state {
            Some(s) if s.ready && s.session_id.is_some() => {
                let password = std::env::var("OPENCODE_SERVER_PASSWORD").ok();
                let workdir = control.config.workdir.clone();
                Some(build_opencode_attach_plan(
                    s.port,
                    s.session_id.as_deref().unwrap_or_default(),
                    &workdir,
                    password.as_deref(),
                    control.config.sandbox,
                    &control.config.env,
                ))
            }
            _ => {
                return error_response(
                    StatusCode::SERVICE_UNAVAILABLE,
                    "not_ready",
                    "opencode server is still warming up",
                );
            }
        }
    } else {
        None
    };

    // Atomically reserve an attachment slot (max 4).
    let prev_count = control.attach_count.fetch_add(1, Ordering::SeqCst);
    if prev_count >= MAX_ATTACHMENTS_PER_SESSION {
        control.attach_count.fetch_sub(1, Ordering::SeqCst);
        return error_response(
            StatusCode::TOO_MANY_REQUESTS,
            "too_many_attachments",
            "maximum of 4 concurrent attachments per session reached",
        );
    }

    if mode == AttachMode::Rw
        && control
            .rw_attached
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err()
    {
        control.attach_count.fetch_sub(1, Ordering::SeqCst);
        return error_response(
            StatusCode::CONFLICT,
            "writer_busy",
            "another rw attachment is active; reconnect with mode=ro",
        );
    }

    let caller = headers
        .get("x-kubeadp-caller")
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("anonymous")
        .to_string();

    log_event(
        &name,
        &format!("attach_start caller={} mode={}", caller, mode.as_str()),
    );

    let guard = AttachGuard {
        session_name: name.clone(),
        caller,
        mode,
        control: Arc::clone(&control),
        started_at: Instant::now(),
    };

    ws.on_upgrade(move |socket| handle_ws(socket, state, name, mode, guard, opencode_plan))
}

struct OpencodeChildGuard {
    pid: u32,
    start_time: Option<u64>,
    _pty: Pty,
}

impl Drop for OpencodeChildGuard {
    fn drop(&mut self) {
        let _ = kill_process_group_with_grace(
            self.pid,
            self.start_time,
            Duration::from_secs(2),
            Duration::from_secs(2),
        );
    }
}

async fn handle_ws(
    mut socket: WebSocket,
    state: Arc<SessionsApiState>,
    name: String,
    mode: AttachMode,
    guard: AttachGuard,
    opencode_plan: Option<OpencodeAttachPlan>,
) {
    // 1. Send ring replay (last 64 KiB, already redacted).
    if let Some(replay) = state
        .session_logs
        .tail_redacted(&name, ATTACH_REPLAY_MAX_BYTES)
    {
        if !replay.is_empty() && socket.send(Message::Binary(replay.into())).await.is_err() {
            return;
        }
    }

    // 2. Send initial state frame.
    let initial_state = state_frame_json(&state.supervisor_state, &name);
    if socket
        .send(Message::Text(initial_state.into()))
        .await
        .is_err()
    {
        return;
    }

    // 3. Set up PTY input + output subscriber (claude vs opencode).
    let (mut pty_rx, pty_input, _opencode_guard): (
        PtySubscriberRx,
        Arc<Mutex<PtyInput>>,
        Option<OpencodeChildGuard>,
    ) = if let Some(plan) = opencode_plan {
        let pty = match Pty::open() {
            Ok(p) => p,
            Err(e) => {
                let _ = socket
                    .send(Message::Text(
                        error_frame_json("pty_error", &format!("failed to open PTY: {e}")).into(),
                    ))
                    .await;
                return;
            }
        };
        let _ = pty.set_master_nonblocking();
        let mut cmd = std::process::Command::new(&plan.program);
        cmd.args(&plan.args)
            .current_dir(&plan.workdir)
            .envs(&plan.env);
        let child = match spawn_in_pty(cmd, &pty, None) {
            Ok(c) => c,
            Err(e) => {
                let _ = socket
                    .send(Message::Text(
                        error_frame_json(
                            "spawn_error",
                            &format!("failed to spawn opencode attach: {e}"),
                        )
                        .into(),
                    ))
                    .await;
                return;
            }
        };
        let pid = child.id();
        let start_time = crate::core::job::get_process_start_time(pid);
        let child_pty_input = Arc::new(Mutex::new(PtyInput::new(pty.master)));
        let broadcaster = Arc::new(PtyBroadcaster::default());
        let rx = broadcaster.subscribe();
        let master_fd = pty.master;
        std::thread::Builder::new()
            .name(format!("opencode-attach-{name}"))
            .spawn(move || {
                let mut buf = [0u8; 4096];
                loop {
                    match poll_and_read_pty(master_fd, &mut buf, 100) {
                        Ok(Some(0)) | Err(_) => break,
                        Ok(Some(n)) => broadcaster.broadcast(&buf[..n]),
                        Ok(None) => {}
                    }
                }
            })
            .ok();
        let child_guard = OpencodeChildGuard {
            pid,
            start_time,
            _pty: pty,
        };
        (rx, child_pty_input, Some(child_guard))
    } else {
        (
            guard.control.pty_broadcaster.subscribe(),
            Arc::clone(&guard.control.pty_input),
            None,
        )
    };

    let mut rate_limiter = InputRateLimiter::new(ATTACH_INPUT_RATE_BYTES_PER_SEC);
    let idle_sleep = tokio::time::sleep(ATTACH_IDLE_TIMEOUT);
    tokio::pin!(idle_sleep);

    loop {
        tokio::select! {
            _ = &mut idle_sleep => {
                let _ = socket.send(Message::Close(Some(CloseFrame {
                    code: 1001,
                    reason: "idle timeout".into(),
                }))).await;
                break;
            }
            _ = guard.control.state_notify.notified() => {
                let st = state_frame_json(&state.supervisor_state, &name);
                if socket.send(Message::Text(st.into())).await.is_err() {
                    break;
                }
                idle_sleep.as_mut().reset(tokio::time::Instant::now() + ATTACH_IDLE_TIMEOUT);
            }
            maybe_chunk = pty_rx.recv() => {
                match maybe_chunk {
                    Some(chunk) => {
                        let redacted = redact_secrets(&chunk);
                        if socket.send(Message::Binary(redacted.into())).await.is_err() {
                            break;
                        }
                        idle_sleep.as_mut().reset(tokio::time::Instant::now() + ATTACH_IDLE_TIMEOUT);
                    }
                    None => {
                        let _ = socket.send(Message::Close(Some(CloseFrame {
                            code: 1001,
                            reason: "pty stream closed".into(),
                        }))).await;
                        break;
                    }
                }
            }
            maybe_msg = socket.recv() => {
                let Some(Ok(msg)) = maybe_msg else {
                    break;
                };
                idle_sleep.as_mut().reset(tokio::time::Instant::now() + ATTACH_IDLE_TIMEOUT);
                match msg {
                    Message::Binary(bytes) => {
                        if bytes.len() > ATTACH_MAX_CLIENT_FRAME_BYTES {
                            let _ = socket.send(Message::Close(Some(CloseFrame {
                                code: 1009,
                                reason: "frame exceeds 64 KiB".into(),
                            }))).await;
                            break;
                        }
                        if mode == AttachMode::Ro {
                            let _ = socket.send(Message::Text(
                                error_frame_json("read_only", "attachment is read-only").into()
                            )).await;
                            continue;
                        }
                        if !rate_limiter.allow(bytes.len(), Instant::now()) {
                            let _ = socket.send(Message::Text(
                                error_frame_json("rate_limited", "input rate limit (1 MiB/s) exceeded").into()
                            )).await;
                            continue;
                        }
                        let write_res = {
                            let mut guard_in = pty_input.lock().unwrap_or_else(|e| e.into_inner());
                            guard_in.write_all(&bytes, Instant::now() + PTY_WRITE_TOTAL_DEADLINE)
                        };
                        if let Err(e) = write_res {
                            let _ = socket.send(Message::Text(
                                error_frame_json("write_failed", &format!("pty write failed: {e}")).into()
                            )).await;
                        }
                    }
                    Message::Text(text) => {
                        if text.len() > ATTACH_MAX_CLIENT_FRAME_BYTES {
                            let _ = socket.send(Message::Close(Some(CloseFrame {
                                code: 1009,
                                reason: "frame exceeds 64 KiB".into(),
                            }))).await;
                            break;
                        }
                        if mode == AttachMode::Ro {
                            let _ = socket.send(Message::Text(
                                error_frame_json("read_only", "attachment is read-only").into()
                            )).await;
                            continue;
                        }
                        if let Ok(ClientControlFrame::Resize { cols, rows }) = serde_json::from_str::<ClientControlFrame>(&text) {
                            let (c, r) = clamp_winsize(cols, rows);
                            let _ = pty_input.lock().unwrap_or_else(|e| e.into_inner()).set_winsize(c, r);
                        }
                    }
                    Message::Close(_) => break,
                    Message::Ping(_) | Message::Pong(_) => {}
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clamp_winsize_bounds() {
        assert_eq!(clamp_winsize(0, 0), (1, 1));
        assert_eq!(clamp_winsize(80, 24), (80, 24));
        assert_eq!(clamp_winsize(1000, 501), (500, 500));
    }

    #[test]
    fn attach_mode_parse() {
        assert_eq!(AttachMode::parse("ro"), Some(AttachMode::Ro));
        assert_eq!(AttachMode::parse("rw"), Some(AttachMode::Rw));
        assert_eq!(AttachMode::parse("admin"), None);
    }

    #[test]
    fn opencode_attach_plan_builds_expected_argv_and_env() {
        let mut base_env = HashMap::new();
        base_env.insert("FOO".to_string(), "bar".to_string());
        let plan = build_opencode_attach_plan(
            41234,
            "ses_abc123",
            Path::new("/workspace/proj"),
            Some("secret-pw"),
            true,
            &base_env,
        );
        assert_eq!(plan.program, "opencode");
        assert_eq!(
            plan.args,
            vec![
                "attach",
                "http://127.0.0.1:41234",
                "--session",
                "ses_abc123",
                "--dir",
                "/workspace/proj",
            ]
        );
        assert_eq!(
            plan.env.get("TERM").map(String::as_str),
            Some("xterm-256color")
        );
        assert_eq!(
            plan.env.get("OPENCODE_SERVER_PASSWORD").map(String::as_str),
            Some("secret-pw")
        );
        assert_eq!(plan.env.get("FOO").map(String::as_str), Some("bar"));
        assert!(plan.sandbox);
    }

    #[test]
    fn input_rate_limiter_enforces_1mib_per_sec() {
        let mut lim = InputRateLimiter::new(ATTACH_INPUT_RATE_BYTES_PER_SEC);
        let t0 = Instant::now();
        assert!(lim.allow(512 * 1024, t0));
        assert!(lim.allow(512 * 1024, t0));
        assert!(!lim.allow(1, t0));
        assert!(lim.allow(1024, t0 + Duration::from_secs(1)));
    }

    #[tokio::test]
    async fn broadcaster_drops_slow_subscriber_without_blocking() {
        let b = PtyBroadcaster::default();
        let mut fast = b.subscribe();
        let mut slow = b.subscribe();

        let big_chunk = vec![b'a'; 512 * 1024];
        b.broadcast(&big_chunk);
        assert_eq!(fast.recv().await.unwrap().len(), 512 * 1024);

        b.broadcast(&big_chunk);
        assert_eq!(fast.recv().await.unwrap().len(), 512 * 1024);

        // Third chunk exceeds 1 MiB for `slow` (which hasn't drained), dropping it.
        b.broadcast(b"third");
        assert_eq!(fast.recv().await.unwrap(), b"third");

        assert_eq!(slow.recv().await.unwrap().len(), 512 * 1024);
        assert_eq!(slow.recv().await.unwrap().len(), 512 * 1024);
        assert!(slow.recv().await.is_none());
    }
}
