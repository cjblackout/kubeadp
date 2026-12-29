//! WebSocket terminal attach endpoint (`GET /api/v1/sessions/{name}/attach`).
//!
//! Supports:
//! - `claude` (`pty_remote_control`): attaches to the supervised PTY master via
//!   `PtyBroadcaster` (non-blocking fan-out) and writes `rw` input/resize to
//!   `SessionControl::pty_input` under the shared writer lock.
//! - `opencode` (server-backed): spawns a per-attachment `opencode attach` child
//!   in a fresh PTY and kills its process group on detach.
//! - `antigravity` (`pty-interactive`, fallback `stream-json`): attaches to the
//!   supervised PTY master via `PtyBroadcaster` (non-blocking fan-out) and
//!   writes `rw` input/resize to `SessionControl::pty_input` under the shared
//!   writer lock; falls back to `stream-json` when interactive launch is
//!   unavailable (config flag or binary capability probe).
//! - All other engines: returns `409 not_attachable`.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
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
use crate::orchestrate::pty::{
    kill_process_group_with_grace, poll_and_read_pty, spawn_in_pty, Pty, PtyInput,
    PTY_WRITE_TOTAL_DEADLINE,
};
use crate::orchestrate::session_control::{
    PtyBroadcaster, PtySubscriberRx, SessionControl, MAX_ATTACHMENTS_PER_SESSION,
};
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

/// Selected session-terminal transport reported in the attach `state` frame.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AttachTransport {
    PtyRemoteControl,
    OpencodeAttach,
    PtyInteractive,
    StreamJson,
}

impl AttachTransport {
    pub fn as_str(self) -> &'static str {
        match self {
            AttachTransport::PtyRemoteControl => "pty_remote_control",
            AttachTransport::OpencodeAttach => "opencode_attach",
            AttachTransport::PtyInteractive => "pty-interactive",
            AttachTransport::StreamJson => "stream-json",
        }
    }
}

/// Pure spawn plan for an `agy --conversation <id>` interactive TUI.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AntigravityInteractivePlan {
    pub program: PathBuf,
    pub args: Vec<String>,
    pub env: HashMap<String, String>,
    pub workdir: PathBuf,
}

/// Builds the `agy --conversation <id>` spawn plan without spawning any process.
pub fn build_antigravity_interactive_plan(
    antigravity_binary: &Path,
    conversation_id: &str,
    workdir: &Path,
    base_env: &HashMap<String, String>,
) -> AntigravityInteractivePlan {
    let mut env = base_env.clone();
    env.insert("TERM".to_string(), "xterm-256color".to_string());
    AntigravityInteractivePlan {
        program: antigravity_binary.to_path_buf(),
        args: vec!["--conversation".to_string(), conversation_id.to_string()],
        env,
        workdir: workdir.to_path_buf(),
    }
}

/// Returns whether the `antigravity` `pty-interactive` transport is enabled by config/env.
pub fn antigravity_interactive_enabled() -> bool {
    std::env::var("KUBEADP_ANTIGRAVITY_PTY_INTERACTIVE")
        .map(|v| v != "0" && !v.eq_ignore_ascii_case("false"))
        .unwrap_or(true)
}

/// Cached probe results, keyed by the binary's path string.
fn antigravity_probe_cache() -> &'static Mutex<HashMap<String, bool>> {
    static CACHE: std::sync::OnceLock<Mutex<HashMap<String, bool>>> = std::sync::OnceLock::new();
    CACHE.get_or_init(|| Mutex::new(HashMap::new()))
}

/// Probes whether `antigravity_binary` supports `--conversation` for interactive TUI attach.
/// The answer of the `--help` subprocess is cached per binary path.
pub fn probe_antigravity_interactive(antigravity_binary: &Path) -> bool {
    let key = antigravity_binary.to_string_lossy().into_owned();
    {
        let cache = antigravity_probe_cache()
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some(&cached) = cache.get(&key) {
            return cached;
        }
    }
    let home = crate::core::program::process_home();
    let Ok(mut cmd) = crate::core::program::engine_program(antigravity_binary, &home, &[]) else {
        return false;
    };
    cmd.arg("--help");
    // A failed start may be temporary and is not cached.
    let output = match crate::core::reaper::output_tracked(&mut cmd) {
        Ok(output) if output.status.success() => output,
        _ => return false,
    };
    let stdout = String::from_utf8_lossy(&output.stdout);
    let stderr = String::from_utf8_lossy(&output.stderr);
    let result = stdout.contains("--conversation") || stderr.contains("--conversation");
    let mut cache = antigravity_probe_cache()
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    cache.insert(key, result);
    result
}

/// Selects the attach transport for `engine`, falling back to `stream-json`
/// for `antigravity` when interactive launch is disabled or unavailable.
pub fn select_attach_transport(
    engine: &str,
    antigravity_interactive_enabled: bool,
    antigravity_interactive_available: bool,
) -> Result<AttachTransport, &'static str> {
    match engine {
        "" | "claude-code" => Ok(AttachTransport::PtyRemoteControl),
        "opencode" => Ok(AttachTransport::OpencodeAttach),
        "antigravity" => {
            if antigravity_interactive_enabled && antigravity_interactive_available {
                Ok(AttachTransport::PtyInteractive)
            } else {
                Ok(AttachTransport::StreamJson)
            }
        }
        _ => Err("not_attachable"),
    }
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

/// Resolves the password for `opencode attach`: prefers the per-session
/// password persisted in the serve state file, falling back to the process
/// environment (`OPENCODE_PASSWORD` / `OPENCODE_SERVER_PASSWORD`).
fn resolve_opencode_attach_password(
    state_password: Option<&str>,
    env_password: Option<&str>,
) -> Option<String> {
    state_password
        .filter(|p| !p.is_empty())
        .or_else(|| env_password.filter(|p| !p.is_empty()))
        .map(str::to_string)
}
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
            env.insert("OPENCODE_PASSWORD".to_string(), pw.to_string());
            env.insert("OPENCODE_SERVER_PASSWORD".to_string(), pw.to_string());
        }
    }
    let url = format!("http://127.0.0.1:{port}");
    // opencode 2.x has no `attach` subcommand: the TUI connects to a running
    // server with `--server <url> --session <id> [directory]`.
    let args = vec![
        "--server".to_string(),
        url,
        "--session".to_string(),
        session_id.to_string(),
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
            // The other viewers learn that write access is free.
            self.control.state_notify.notify_waiters();
        }
        let duration_secs = self.started_at.elapsed().as_secs();
        tracing::info!(
            component = "supervisor",
            session = %self.session_name,
            caller = %self.caller,
            mode = %self.mode.as_str(),
            duration_secs = duration_secs,
            "attach_end"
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
    transport: AttachTransport,
    writer: bool,
) -> String {
    let st = state.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(sess) = st.sessions.get(name) {
        json!({
            "type": "state",
            "transport": transport.as_str(),
            "status": sess.status.to_string(),
            "pid": sess.pid,
            "restart_count": sess.restart_count,
            "last_exit_reason": sess.last_exit_reason,
            "uptime_secs": sess.uptime_secs,
            "writer": writer,
        })
        .to_string()
    } else {
        json!({
            "type": "state",
            "transport": transport.as_str(),
            "status": "unknown",
            "pid": null,
            "restart_count": 0,
            "last_exit_reason": null,
            "uptime_secs": 0.0,
            "writer": writer,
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

    // The runtime engine is always the Agent's engine (engine isolation): it
    // is seeded into the session state at spawn. Read it from there -- there
    // is no per-session engine on the config to fall back to.
    let runtime_engine = state
        .supervisor_state
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .sessions
        .get(&name)
        .and_then(|s| s.engine.clone())
        .unwrap_or_default();
    let engine = runtime_engine.as_str();
    let antigravity_available = if engine == "antigravity" && antigravity_interactive_enabled() {
        let binary = control.config.antigravity_binary.clone();
        // The probe runs a `--help` subprocess: keep it off the runtime worker.
        tokio::task::spawn_blocking(move || probe_antigravity_interactive(&binary))
            .await
            .unwrap_or(false)
    } else {
        false
    };
    let transport = match select_attach_transport(
        engine,
        antigravity_interactive_enabled(),
        antigravity_available,
    ) {
        Ok(t) => t,
        Err(_) => {
            return error_response(
                StatusCode::CONFLICT,
                "not_attachable",
                &format!(
                    "engine '{engine}' does not support terminal attach yet (planned for a later phase)"
                ),
            );
        }
    };
    let is_opencode = transport == AttachTransport::OpencodeAttach;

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
        // Config::load reads files: keep it off the runtime worker.
        let state_root = tokio::task::spawn_blocking(crate::core::config::Config::load)
            .await
            .ok()
            .and_then(|loaded| loaded.ok().map(|c| c.state_root))
            .unwrap_or_default();
        let state_file = serve::state_path(&state_root, &name);
        let serve_state = serve::read_state(&state_file);
        match serve_state {
            Some(s) if s.ready && s.session_id.is_some() => {
                let env_pw = std::env::var("OPENCODE_PASSWORD")
                    .or_else(|_| std::env::var("OPENCODE_SERVER_PASSWORD"))
                    .ok();
                let password =
                    resolve_opencode_attach_password(s.password.as_deref(), env_pw.as_deref());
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

    tracing::info!(
        component = "supervisor",
        session = %name,
        caller = %caller,
        mode = %mode.as_str(),
        "attach_start"
    );

    let guard = AttachGuard {
        session_name: name.clone(),
        caller,
        mode,
        control: Arc::clone(&control),
        started_at: Instant::now(),
    };
    if mode == AttachMode::Rw {
        guard.control.state_notify.notify_waiters();
    }

    ws.max_frame_size(ATTACH_MAX_CLIENT_FRAME_BYTES)
        .max_message_size(ATTACH_MAX_CLIENT_FRAME_BYTES)
        .on_upgrade(move |socket| {
            handle_ws(socket, state, name, mode, guard, transport, opencode_plan)
        })
}

struct OpencodeChildGuard {
    pid: u32,
    start_time: Option<u64>,
    stop: Arc<AtomicBool>,
    child: Option<std::process::Child>,
    reader: Option<std::thread::JoinHandle<()>>,
    _pty: Pty,
    // Keep the reaper tracking active until after `child.wait()` in `Drop`.
    _tracked: crate::core::reaper::TrackedChild,
}

impl Drop for OpencodeChildGuard {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
        let _ = kill_process_group_with_grace(
            self.pid,
            self.start_time,
            Duration::from_secs(2),
            Duration::from_secs(2),
        );
        if let Some(mut c) = self.child.take() {
            let _ = c.wait();
        }
        // Join the reader thread before `_pty` drops and closes `master_fd`.
        if let Some(h) = self.reader.take() {
            let _ = h.join();
        }
    }
}

async fn handle_ws(
    mut socket: WebSocket,
    state: Arc<SessionsApiState>,
    name: String,
    mode: AttachMode,
    guard: AttachGuard,
    transport: AttachTransport,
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
    let initial_state = state_frame_json(
        &state.supervisor_state,
        &name,
        transport,
        guard.control.rw_attached.load(Ordering::SeqCst),
    );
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
        let mut pty = match Pty::open() {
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
        let child = match spawn_in_pty(cmd, &pty) {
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
        let tracked = crate::core::reaper::TrackedChild::new(child.id());
        pty.close_slave();
        let pid = child.id();
        let start_time = crate::core::job::get_process_start_time(pid);
        let child_pty_input = Arc::new(Mutex::new(PtyInput::new(pty.master)));
        let broadcaster = Arc::new(PtyBroadcaster::default());
        let rx = broadcaster.subscribe();
        let master_fd = pty.master;
        let stop = Arc::new(AtomicBool::new(false));
        let stop_reader = Arc::clone(&stop);
        let reader = std::thread::Builder::new()
            .name(format!("opencode-attach-{name}"))
            .spawn(move || {
                let mut buf = [0u8; 4096];
                while !stop_reader.load(Ordering::Relaxed) {
                    match poll_and_read_pty(master_fd, &mut buf, 100) {
                        Ok(Some(0)) | Err(_) => break,
                        Ok(Some(n)) => broadcaster.broadcast(&buf[..n]),
                        Ok(None) => {}
                    }
                }
                broadcaster.flush();
            })
            .ok();
        let child_guard = OpencodeChildGuard {
            pid,
            start_time,
            stop,
            child: Some(child),
            reader,
            _pty: pty,
            _tracked: tracked,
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
                let st = state_frame_json(&state.supervisor_state, &name, transport, guard.control.rw_attached.load(Ordering::SeqCst));
                if socket.send(Message::Text(st.into())).await.is_err() {
                    break;
                }
                idle_sleep.as_mut().reset(tokio::time::Instant::now() + ATTACH_IDLE_TIMEOUT);
            }
            maybe_chunk = pty_rx.recv() => {
                match maybe_chunk {
                    Some(chunk) => {
                        if socket.send(Message::Binary(chunk.into())).await.is_err() {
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
                "--server",
                "http://127.0.0.1:41234",
                "--session",
                "ses_abc123",
                "/workspace/proj",
            ]
        );
        assert_eq!(
            plan.env.get("TERM").map(String::as_str),
            Some("xterm-256color")
        );
        assert_eq!(
            plan.env.get("OPENCODE_PASSWORD").map(String::as_str),
            Some("secret-pw"),
            "OPENCODE_PASSWORD must be forwarded when set"
        );
        assert_eq!(
            plan.env.get("OPENCODE_SERVER_PASSWORD").map(String::as_str),
            Some("secret-pw")
        );
        assert_eq!(plan.env.get("FOO").map(String::as_str), Some("bar"));
        assert!(plan.sandbox);
    }

    #[test]
    fn opencode_attach_password_prefers_state_file_over_env() {
        assert_eq!(
            resolve_opencode_attach_password(Some("state-pw"), Some("env-pw")).as_deref(),
            Some("state-pw")
        );
        assert_eq!(
            resolve_opencode_attach_password(None, Some("env-pw")).as_deref(),
            Some("env-pw")
        );
        assert_eq!(
            resolve_opencode_attach_password(Some(""), Some("env-pw")).as_deref(),
            Some("env-pw")
        );
        assert_eq!(resolve_opencode_attach_password(None, None), None);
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

    #[test]
    fn transport_selection_per_engine_and_fallback() {
        assert_eq!(
            select_attach_transport("", true, true),
            Ok(AttachTransport::PtyRemoteControl)
        );
        assert_eq!(
            select_attach_transport("claude-code", true, true),
            Ok(AttachTransport::PtyRemoteControl)
        );
        assert_eq!(
            select_attach_transport("opencode", true, true),
            Ok(AttachTransport::OpencodeAttach)
        );
        assert_eq!(
            select_attach_transport("antigravity", true, true),
            Ok(AttachTransport::PtyInteractive)
        );
        assert_eq!(
            select_attach_transport("antigravity", false, true),
            Ok(AttachTransport::StreamJson)
        );
        assert_eq!(
            select_attach_transport("antigravity", true, false),
            Ok(AttachTransport::StreamJson)
        );
        assert_eq!(
            select_attach_transport("unknown", true, true),
            Err("not_attachable")
        );
    }

    #[test]
    fn antigravity_interactive_plan_builds_expected_argv_and_env() {
        let mut base_env = HashMap::new();
        base_env.insert("FOO".to_string(), "bar".to_string());
        let plan = build_antigravity_interactive_plan(
            Path::new("/usr/local/bin/antigravity"),
            "conv-123",
            Path::new("/workspace/proj"),
            &base_env,
        );
        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/antigravity"));
        assert_eq!(plan.args, vec!["--conversation", "conv-123"]);
        assert_eq!(
            plan.env.get("TERM").map(String::as_str),
            Some("xterm-256color")
        );
        assert_eq!(plan.env.get("FOO").map(String::as_str), Some("bar"));
        assert_eq!(plan.workdir, PathBuf::from("/workspace/proj"));
    }

    #[test]
    fn state_frame_includes_transport_for_unknown_session() {
        let state = Arc::new(Mutex::new(crate::orchestrate::state::SupervisorState::new(
            0,
        )));
        let frame_str = state_frame_json(&state, "missing", AttachTransport::PtyInteractive, true);
        let frame: serde_json::Value = serde_json::from_str(&frame_str).unwrap();
        assert_eq!(frame["type"], "state");
        assert_eq!(frame["transport"], "pty-interactive");
        assert_eq!(frame["status"], "unknown");
        assert_eq!(frame["writer"], true);

        let fallback_str = state_frame_json(&state, "missing", AttachTransport::StreamJson, false);
        let fallback: serde_json::Value = serde_json::from_str(&fallback_str).unwrap();
        assert_eq!(fallback["transport"], "stream-json");
    }

    #[test]
    fn writer_arbitration_allows_single_rw_attachment() {
        let rw_attached = std::sync::atomic::AtomicBool::new(false);
        assert!(rw_attached
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_ok());
        assert!(rw_attached
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err());
        rw_attached.store(false, Ordering::SeqCst);
        assert!(rw_attached
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_ok());
    }

    #[test]
    fn probe_antigravity_interactive_with_fake_binary_scripts() {
        use std::os::unix::fs::PermissionsExt;
        let dir =
            std::env::temp_dir().join(format!("antigravity-probe-test-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();

        let ok_bin = dir.join("antigravity-ok");
        std::fs::write(
            &ok_bin,
            "#!/bin/sh\necho 'usage: agy --conversation <id>'\n",
        )
        .unwrap();
        std::fs::set_permissions(&ok_bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        assert!(probe_antigravity_interactive(&ok_bin));

        let no_flag_bin = dir.join("antigravity-no-flag");
        std::fs::write(&no_flag_bin, "#!/bin/sh\necho 'usage: agy --print'\n").unwrap();
        std::fs::set_permissions(&no_flag_bin, std::fs::Permissions::from_mode(0o755)).unwrap();
        assert!(!probe_antigravity_interactive(&no_flag_bin));

        assert!(!probe_antigravity_interactive(
            &dir.join("missing-antigravity")
        ));
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn probe_antigravity_interactive_caches_result_per_binary() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tempfile::tempdir().unwrap();
        let bin = dir.path().join("antigravity-counted");
        let counter = dir.path().join("invocations");
        std::fs::write(
            &bin,
            format!(
                "#!/bin/sh\necho x >> {}\necho 'usage: agy --conversation <id>'\n",
                counter.display()
            ),
        )
        .unwrap();
        std::fs::set_permissions(&bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        assert!(probe_antigravity_interactive(&bin));
        assert!(probe_antigravity_interactive(&bin));
        let n = std::fs::read_to_string(&counter)
            .map(|s| s.lines().count())
            .unwrap_or(0);
        assert_eq!(
            n, 1,
            "probe re-executed the binary instead of using the cache"
        );
    }
}
