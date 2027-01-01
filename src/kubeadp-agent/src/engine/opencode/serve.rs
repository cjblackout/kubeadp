//! Server-backed opencode sessions.
//!
//! `opencode run -i` is NOT a long-lived interactive process: probed against
//! opencode 1.19.4 in a PTY it answers its positional message and exits with
//! status 0, later input is only echoed by the terminal. A session therefore
//! supervises `opencode serve` (headless, loopback only) and the engine talks
//! to it over HTTP:
//!
//! - readiness: `GET /session/status` answers 200 (`{}` while idle, a running
//!   session shows up as `{"<id>":{"type":"busy"}}`);
//! - the engine creates one opencode session (`POST /session` with an allow
//!   ruleset, body shape verified against 1.19.4: `permission` is an array of
//!   `{permission, pattern, action}` rules, the old object form answers 400)
//!   and keeps its id so a restart continues the same conversation;
//! - a message is `POST /session/{id}/prompt_async` (204), which queues behind a
//!   running turn: the same call is the user-message channel, the A2A injection
//!   channel and the in-flight delivery channel.
//!
//! The port and the session id live in a small JSON state file per session
//! under the engine state root, so the supervisor thread (readiness, restart)
//! and the HTTP delivery path share them without any shared memory.
//!
//! The HTTP client is a minimal `std::net::TcpStream` HTTP/1.1 client
//! (`Connection: close`): the server is loopback-only and the calls are tiny.

use std::io::{Read, Write};
use std::net::{Ipv4Addr, SocketAddr, TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Mutex;
use std::time::{Duration, Instant};

use serde::{Deserialize, Serialize};

use crate::engine::run::Compaction;
use crate::engine::MessageDelivery;

/// Per-request connect/read/write timeout of the loopback HTTP client.
const HTTP_TIMEOUT: Duration = Duration::from_secs(if cfg!(test) { 2 } else { 10 });

/// Start of the error for a server that took the request and did not answer in
/// time: it is alive but busy, typically during its cold start.
const NO_ANSWER: &str = "opencode serve not ready: no answer";

/// Upper bound for the response bytes the client reads (status JSON and
/// session objects are tiny; a runaway body is cut off).
const MAX_RESPONSE_BYTES: usize = 4 * 1024 * 1024;

/// How long readiness waits for `opencode serve` to answer.
pub const READY_DEADLINE: Duration = Duration::from_secs(90);

/// How long the background warm-up waits for the supervised `opencode serve` to
/// answer. A cold `opencode serve` (a first start installs into
/// `~/.config/opencode/node_modules`) can take minutes before its first request
/// is served, so the warm-up allows far longer than a single request may.
pub const WARMUP_DEADLINE: Duration = Duration::from_secs(600);

/// The persisted per-session serve state.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct ServeState {
    /// Loopback port of the supervised `opencode serve` of the current start.
    pub port: u16,
    /// The opencode session id (`ses_...`), kept across restarts.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub session_id: Option<String>,
    /// Whether the background warm-up has finished (`wait_ready` +
    /// `ensure_session`) for the current start. Reset by the supervisor on a
    /// fresh start and set by the warm-up thread on success, so the sessions
    /// API can report `engine_ready` and message delivery can tell a cold
    /// server (retryable) from a dead one.
    #[serde(default, skip_serializing_if = "is_false")]
    pub ready: bool,
    /// Per-session Basic-auth password for `opencode serve` (user `opencode`).
    /// Persisted with mode 0600, never logged, never returned by any API.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub password: Option<String>,
}

fn is_false(b: &bool) -> bool {
    !b
}

/// Process-wide sequence so two in-process writers (the background warm-up
/// thread and the HTTP delivery path, each on its own thread) never pick the
/// same state temp file name.
static STATE_TMP_SEQ: AtomicU64 = AtomicU64::new(0);

/// Serialises the read-modify-write of the per-session state file inside this
/// process: `warm_up` and `deliver` both read the state, talk to the server,
/// and write it back; without the lock one of them would overwrite the other's
/// update (session id lost, `ready` flag clobbered).
static STATE_LOCK: Mutex<()> = Mutex::new(());

/// The allow-all permission ruleset a headless session needs (the shape opencode
/// 2.x accepts: `permissions` array of `{action, resource, effect}` rules).
pub const ALLOW_ALL_SESSION_BODY: &str =
    r#"{"permissions":[{"action":"*","resource":"*","effect":"allow"}]}"#;

/// Path of the state file of a session: `<state_root>/opencode-serve/<name>.json`.
/// The name is reduced to a safe file stem so a session name can never escape
/// the directory.
pub fn state_path(state_root: &Path, session_name: &str) -> PathBuf {
    let stem: String = session_name
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || c == '-' || c == '_' || c == '.' {
                c
            } else {
                '_'
            }
        })
        .collect();
    let stem = if stem.is_empty() || stem.chars().all(|c| c == '.') {
        "session".to_string()
    } else {
        stem
    };
    state_root
        .join("opencode-serve")
        .join(format!("{stem}.json"))
}

/// Reads the state file; `None` when it is missing or unreadable.
pub fn read_state(path: &Path) -> Option<ServeState> {
    let bytes = std::fs::read(path).ok()?;
    serde_json::from_slice(&bytes).ok()
}

/// Writes the state file atomically (temp file in the same directory, rename)
/// with mode `0600` on Unix so the per-session password is never world-readable.
pub fn write_state(path: &Path, state: &ServeState) -> std::io::Result<()> {
    if let Some(dir) = path.parent() {
        std::fs::create_dir_all(dir)?;
    }
    let tmp = path.with_extension(format!(
        "json.tmp.{}-{}",
        std::process::id(),
        STATE_TMP_SEQ.fetch_add(1, Ordering::Relaxed)
    ));
    let mut opts = std::fs::OpenOptions::new();
    opts.create_new(true).write(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600);
    }
    let mut file = opts.open(&tmp)?;
    file.write_all(&serde_json::to_vec(state).map_err(std::io::Error::other)?)?;
    drop(file);
    std::fs::rename(&tmp, path)
}

/// Generates a random 32-character URL-safe password for `opencode serve`.
pub fn generate_password() -> String {
    use rand::Rng;
    const CHARSET: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
    let mut rng = rand::thread_rng();
    (0..32)
        .map(|_| {
            let idx = rng.gen_range(0..CHARSET.len());
            CHARSET[idx] as char
        })
        .collect()
}

/// Selects the password for a supervised `opencode serve` session: returns the
/// operator-configured `OPENCODE_SERVER_PASSWORD` or `OPENCODE_PASSWORD` from
/// `session_env` when non-empty, otherwise generates a fresh random password.
pub fn select_password(session_env: &std::collections::HashMap<String, String>) -> String {
    if let Some(pw) = session_env
        .get("OPENCODE_SERVER_PASSWORD")
        .filter(|v| !v.is_empty())
    {
        return pw.clone();
    }
    if let Some(pw) = session_env
        .get("OPENCODE_PASSWORD")
        .filter(|v| !v.is_empty())
    {
        return pw.clone();
    }
    generate_password()
}

/// Standard RFC 4648 base64 encoding for HTTP Basic auth headers.
fn base64_encode(input: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(input.len().div_ceil(3) * 4);
    for chunk in input.chunks(3) {
        let b0 = chunk[0] as u32;
        let b1 = if chunk.len() > 1 { chunk[1] as u32 } else { 0 };
        let b2 = if chunk.len() > 2 { chunk[2] as u32 } else { 0 };
        let n = (b0 << 16) | (b1 << 8) | b2;
        out.push(TABLE[((n >> 18) & 0x3f) as usize] as char);
        out.push(TABLE[((n >> 12) & 0x3f) as usize] as char);
        if chunk.len() > 1 {
            out.push(TABLE[((n >> 6) & 0x3f) as usize] as char);
        } else {
            out.push('=');
        }
        if chunk.len() > 2 {
            out.push(TABLE[(n & 0x3f) as usize] as char);
        } else {
            out.push('=');
        }
    }
    out
}

/// Picks a free loopback port by binding port 0 and releasing it. The tiny
/// window before `opencode serve` binds it is accepted: a collision makes the
/// start fail readiness and the supervisor restarts with a fresh port.
pub fn pick_free_port() -> std::io::Result<u16> {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))?;
    Ok(listener.local_addr()?.port())
}

/// A decoded HTTP answer.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HttpAnswer {
    /// Status code.
    pub status: u16,
    /// Body text (chunked transfer encoding already decoded).
    pub body: String,
}

/// Performs one HTTP/1.1 request against `127.0.0.1:<port>`.
/// When `password` is `Some` and non-empty, sends `Authorization: Basic` for
/// user `opencode`.
pub fn http(
    port: u16,
    method: &str,
    path: &str,
    body: Option<&str>,
    password: Option<&str>,
) -> Result<HttpAnswer, String> {
    let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
    let mut stream = TcpStream::connect_timeout(&addr, HTTP_TIMEOUT)
        .map_err(|e| format!("connect 127.0.0.1:{port}: {e}"))?;
    stream
        .set_read_timeout(Some(HTTP_TIMEOUT))
        .and_then(|_| stream.set_write_timeout(Some(HTTP_TIMEOUT)))
        .map_err(|e| format!("socket timeout: {e}"))?;

    let payload = body.unwrap_or("");
    let mut request = format!(
        "{method} {path} HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nAccept: application/json\r\nConnection: close\r\n"
    );
    if let Some(pw) = password.filter(|p| !p.is_empty()) {
        let encoded = base64_encode(format!("opencode:{pw}").as_bytes());
        request.push_str(&format!("Authorization: Basic {encoded}\r\n"));
    }
    if body.is_some() {
        request.push_str(&format!(
            "Content-Type: application/json\r\nContent-Length: {}\r\n",
            payload.len()
        ));
    }
    request.push_str("\r\n");
    request.push_str(payload);
    stream
        .write_all(request.as_bytes())
        .map_err(|e| format!("write request: {e}"))?;

    let mut raw = Vec::new();
    let mut buf = [0u8; 8192];
    loop {
        match stream.read(&mut buf) {
            Ok(0) => break,
            Ok(n) => {
                raw.extend_from_slice(&buf[..n]);
                if raw.len() > MAX_RESPONSE_BYTES {
                    return Err("response too large".to_string());
                }
            }
            // A server that closes without flushing a trailing read is fine as
            // long as the headers arrived; a timeout before that is an error.
            Err(e)
                if e.kind() == std::io::ErrorKind::WouldBlock
                    || e.kind() == std::io::ErrorKind::TimedOut =>
            {
                if raw.is_empty() {
                    return Err(format!(
                        "{NO_ANSWER} to {method} {path} within {HTTP_TIMEOUT:?}"
                    ));
                }
                break;
            }
            Err(e) => return Err(format!("read response: {e}")),
        }
    }
    parse_http_answer(&raw)
}

/// Parses a raw HTTP/1.1 response (status line, headers, optionally chunked body).
pub fn parse_http_answer(raw: &[u8]) -> Result<HttpAnswer, String> {
    let split = find_subslice(raw, b"\r\n\r\n")
        .ok_or_else(|| "malformed response: no header end".to_string())?;
    let head = String::from_utf8_lossy(&raw[..split]).to_string();
    let body_bytes = &raw[split + 4..];

    let mut lines = head.lines();
    let status_line = lines
        .next()
        .ok_or_else(|| "malformed response: empty".to_string())?;
    let status: u16 = status_line
        .split_whitespace()
        .nth(1)
        .and_then(|s| s.parse().ok())
        .ok_or_else(|| format!("malformed status line: {status_line}"))?;

    let chunked = lines.any(|l| {
        let l = l.to_ascii_lowercase();
        l.starts_with("transfer-encoding:") && l.contains("chunked")
    });
    let body = if chunked {
        decode_chunked(body_bytes)?
    } else {
        body_bytes.to_vec()
    };
    Ok(HttpAnswer {
        status,
        body: String::from_utf8_lossy(&body).to_string(),
    })
}

fn find_subslice(haystack: &[u8], needle: &[u8]) -> Option<usize> {
    haystack.windows(needle.len()).position(|w| w == needle)
}

/// Decodes an HTTP/1.1 chunked body.
fn decode_chunked(mut data: &[u8]) -> Result<Vec<u8>, String> {
    let mut out = Vec::new();
    loop {
        let line_end =
            find_subslice(data, b"\r\n").ok_or_else(|| "malformed chunked body".to_string())?;
        let size_line = String::from_utf8_lossy(&data[..line_end]).to_string();
        let size_hex = size_line.split(';').next().unwrap_or("").trim();
        let size = usize::from_str_radix(size_hex, 16)
            .map_err(|_| format!("bad chunk size: {size_hex}"))?;
        data = &data[line_end + 2..];
        if size == 0 {
            return Ok(out);
        }
        let needed = size
            .checked_add(2)
            .ok_or_else(|| "chunk size overflow".to_string())?;
        if data.len() < needed {
            return Err("truncated chunk".to_string());
        }
        out.extend_from_slice(&data[..size]);
        data = &data[needed..];
    }
}

/// Probes `GET /api/session/active` once and returns `true` when it answers 200.
pub fn probe_ready(port: u16, password: Option<&str>) -> bool {
    matches!(
        http(port, "GET", "/api/session/active", None, password),
        Ok(a) if a.status == 200
    )
}

/// Waits until `GET /api/session/active` answers 200 or the deadline/shutdown hits.
pub fn wait_ready(
    port: u16,
    password: Option<&str>,
    poll_interval: Duration,
    shutdown: &AtomicBool,
    deadline: Duration,
) -> Result<(), String> {
    let end = Instant::now() + deadline;
    let mut last = String::from("no answer yet");
    while Instant::now() < end {
        if shutdown.load(Ordering::SeqCst) {
            return Err("shutdown requested".to_string());
        }
        match http(port, "GET", "/api/session/active", None, password) {
            Ok(a) if a.status == 200 => return Ok(()),
            Ok(a) => last = format!("status {}", a.status),
            Err(e) => last = e,
        }
        std::thread::sleep(poll_interval.max(Duration::from_millis(50)));
    }
    Err(format!(
        "opencode serve not ready within {deadline:?}: {last}"
    ))
}

/// How long a server may take until it knows the provider of a login.
const LOGIN_READY_LIMIT: Duration = Duration::from_secs(90);
/// How long a provider may be known without the wanted method. The methods come
/// one after the other; a method that is still missing then does not exist.
const LOGIN_METHOD_SETTLE: Duration = Duration::from_secs(15);

/// Whether the list of `GET /api/integration` names the provider, and the
/// method with it. `None` when the provider is not listed.
fn login_method_listed(body: &str, provider: &str, method: &str) -> Option<bool> {
    let value: serde_json::Value = serde_json::from_str(body).ok()?;
    let entry = value
        .get("data")?
        .as_array()?
        .iter()
        .find(|e| e.get("id").and_then(|i| i.as_str()) == Some(provider))?;
    let methods = entry.get("methods").and_then(|m| m.as_array());
    Some(methods.is_some_and(|all| {
        all.iter()
            .any(|m| m.get("id").and_then(|i| i.as_str()) == Some(method))
    }))
}

/// Waits until the server can start a login. opencode answers requests before
/// it has loaded its providers, and a login that comes too early ends with
/// "Integration not found". `alive` tells whether the server still runs.
/// Returns `false` when it ended or never listed the provider: the login then
/// reports the reason itself.
pub(super) fn wait_login_ready(
    port: u16,
    password: &str,
    provider: &str,
    method: &str,
    mut alive: impl FnMut() -> bool,
) -> bool {
    let end = Instant::now() + LOGIN_READY_LIMIT;
    let mut listed_since = None;
    while alive() && Instant::now() < end {
        if let Ok(answer) = http(port, "GET", "/api/integration", None, Some(password)) {
            match login_method_listed(&answer.body, provider, method) {
                Some(true) => return true,
                Some(false) => {
                    let since = *listed_since.get_or_insert_with(Instant::now);
                    if since.elapsed() >= LOGIN_METHOD_SETTLE {
                        return true;
                    }
                }
                None => {}
            }
        }
        std::thread::sleep(Duration::from_millis(250));
    }
    false
}

/// Builds the `opencode serve` command that compacts a job's stored
/// conversation, launched exactly as a retry of this job would be launched --
/// through [`crate::core::runner::sandboxed`] -- so it runs under the same
/// sandbox policy with the same cleaned environment (HOME, per-job XDG data
/// dirs, proxy, A2A) and the same working directory, and none of the agent
/// program's API or Git tokens leak into it. The process is started as its own
/// process-group leader and the whole group is killed at the end. `session_id`
/// is the job's opencode conversation id. Returns the command (with its
/// referenced sandbox policy file) to the caller.
fn build_serve_command(
    config: &crate::core::config::Config,
    meta: &crate::core::job::JobMetadata,
    port: u16,
    password: &str,
) -> Result<(std::process::Command, std::path::PathBuf), String> {
    let plan = crate::engine::LaunchPlan {
        program: config.opencode_path.clone(),
        args: vec![
            "serve".to_string(),
            "--hostname".to_string(),
            "127.0.0.1".to_string(),
            "--port".to_string(),
            port.to_string(),
        ],
        env: vec![
            ("OPENCODE_SERVER_PASSWORD".to_string(), password.to_string()),
            ("OPENCODE_PASSWORD".to_string(), password.to_string()),
            ("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string()),
        ],
        stdin: crate::engine::StdinMode::Null,
        pty: false,
    };
    let (mut cmd, policy_path, _) =
        crate::core::runner::sandboxed_with_policy_tag(plan, config, meta, Some("compact"))
            .map_err(|e| format!("opencode serve launch setup failed: {e}"))?;
    cmd.current_dir(&meta.worktree_path);
    // The serve process must be its own process-group leader so the whole
    // group (the sandbox wrapper and anything opencode spawns) can be killed.
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        cmd.process_group(0);
    }
    Ok((cmd, policy_path))
}

/// Starts a fresh `opencode serve` for a job's stored conversation, compacts
/// it, and ALWAYS stops the server again (also on error or at the time limit)
/// so no process or port is left behind.
///
/// The serve process is launched exactly as a retry of this job is launched --
/// through [`crate::core::runner::sandboxed`] -- so it runs under the same
/// sandbox policy with the same cleaned environment (HOME, per-job XDG data
/// dirs, proxy, A2A) and the same working directory, and none of the agent
/// program's API or Git tokens leak into it. The process is started as its own
/// process-group leader and the whole group is killed at the end. `session_id`
/// is the job's opencode conversation id. Returns the outcome once the serve
/// process has been stopped.
pub fn compact_job_serve(
    config: &crate::core::config::Config,
    meta: &crate::core::job::JobMetadata,
    port: u16,
    password: &str,
    session_id: &str,
    limit: Duration,
) -> Result<Compaction, String> {
    let stop = crate::core::compacting::stop_flag(&meta.job_id);
    let (mut cmd, policy_path) = build_serve_command(config, meta, port, password)?;
    let child = match cmd.spawn() {
        Ok(c) => c,
        Err(e) => {
            // The sandbox policy file was written; it is not owned by any
            // guard yet, so remove it before propagating the error.
            let _ = std::fs::remove_file(&policy_path);
            return Err(format!("start opencode serve for the job: {e}"));
        }
    };
    // The guard guarantees the process group is killed and reaped and the
    // sandbox policy file removed on every path, including a panic while
    // waiting for or performing the compaction.
    let _guard = ServeProcessGuard::new(child, policy_path);

    wait_ready(
        port,
        Some(password),
        Duration::from_millis(200),
        &stop,
        Duration::from_secs(30),
    )?;
    compact(port, Some(password), session_id, limit, &stop)
}

/// Holds the serve child for `compact_job_serve` and guarantees the whole
/// process group is killed and reaped and the sandbox policy file removed when
/// it drops, no matter how the compaction returns (success, failure, timeout,
/// or a panic unwinding).
///
/// Shared with the claude engine: a claude compaction child is started the
/// same way (as its own process-group leader through the job sandbox) and must
/// be torn down and reaped on every path too.
pub(crate) struct ServeProcessGuard {
    pub(crate) child: std::process::Child,
    policy_path: std::path::PathBuf,
}

impl ServeProcessGuard {
    /// Wraps a freshly-spawned compaction child and its sandbox policy file.
    pub(crate) fn new(child: std::process::Child, policy_path: std::path::PathBuf) -> Self {
        Self { child, policy_path }
    }
}

impl Drop for ServeProcessGuard {
    fn drop(&mut self) {
        super::kill_child_tree(&mut self.child);
        let _ = std::fs::remove_file(&self.policy_path);
    }
}

/// Returns the id of the session to use: the stored one unless the server says
/// that it does not know it (404), else a freshly created session. Any other
/// failure is an error: a new session would drop the conversation.
pub fn ensure_session(
    port: u16,
    password: Option<&str>,
    existing: Option<&str>,
) -> Result<String, String> {
    if let Some(id) = existing {
        if valid_session_id(id) {
            let a = http(port, "GET", &format!("/api/session/{id}"), None, password)?;
            match a.status {
                200 => return Ok(id.to_string()),
                404 => {}
                status => {
                    return Err(format!(
                        "read session {id}: status {status}: {}",
                        truncate(&a.body, 300)
                    ))
                }
            }
        }
    }
    let answer = http(
        port,
        "POST",
        "/api/session",
        Some(ALLOW_ALL_SESSION_BODY),
        password,
    )?;
    if !(200..300).contains(&answer.status) {
        return Err(format!(
            "create session: status {}: {}",
            answer.status,
            truncate(&answer.body, 300)
        ));
    }
    let value: serde_json::Value =
        serde_json::from_str(&answer.body).map_err(|e| format!("create session: bad JSON: {e}"))?;
    value
        .get("data")
        .and_then(|d| d.get("id"))
        .or_else(|| value.get("id"))
        .and_then(|v| v.as_str())
        .filter(|id| valid_session_id(id))
        .map(str::to_string)
        .ok_or_else(|| "create session: no session id in the answer".to_string())
}

/// Warms up the supervised `opencode serve` recorded in `state_file`: polls
/// readiness with the long warm-up deadline and then creates (or reuses) the
/// opencode session, persisting its id, so the first user message never has to
/// wait for a cold server. `stop` aborts the warm-up when the session stops,
/// restarts, or the supervisor shuts down. Returns `Ok(true)` when the server
/// is warm and the session is persisted, `Ok(false)` when `stop` fired, and
/// `Err` when the deadline passed (the server stayed cold).
pub fn warm_up(
    state_file: &Path,
    stop: &AtomicBool,
    deadline: Duration,
    poll_interval: Duration,
) -> Result<bool, String> {
    let state = read_state(state_file).ok_or_else(|| {
        "opencode serve state is missing: the session was not started".to_string()
    })?;
    let password = state.password.as_deref();
    let end = Instant::now() + deadline;
    let id = loop {
        let left = end.saturating_duration_since(Instant::now());
        wait_ready(state.port, password, poll_interval, stop, left)?;
        match ensure_session(state.port, password, state.session_id.as_deref()) {
            // The first real request can take longer than the probe before it.
            Err(e) if is_not_ready(&e) && Instant::now() < end => continue,
            answer => break answer?,
        }
    };
    store_session(state_file, state, id, true)?;
    Ok(true)
}

/// Persists the session `id` and returns the id to use. `seen` is the state the
/// id was looked up or created with: when the warm-up and a delivery both create
/// a session, the first one stored wins, so no message ends in a second
/// conversation. Only this file access is locked, never an HTTP call.
fn store_session(
    state_file: &Path,
    seen: ServeState,
    id: String,
    ready: bool,
) -> Result<String, String> {
    let _guard = STATE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    let before = seen.session_id.clone();
    let mut current = read_state(state_file).unwrap_or(seen);
    let id = match &current.session_id {
        Some(other) if current.session_id != before => other.clone(),
        _ => id,
    };
    if current.session_id.as_deref() != Some(id.as_str()) || (ready && !current.ready) {
        current.session_id = Some(id.clone());
        current.ready |= ready;
        write_state(state_file, &current)
            .map_err(|e| format!("cannot persist the session id: {e}"))?;
    }
    Ok(id)
}

/// Whether the supervised `opencode serve` answered but has not finished its
/// warm-up yet (cold server, still starting): the delivery may be retried. A
/// truly dead server (nothing listening) is not `not_ready`.
pub fn is_not_ready(err: &str) -> bool {
    err.starts_with("opencode serve not ready")
}

/// Delivers `text` to the session recorded in `state_file`: waits for the
/// server of the current start, creates (or reuses) the opencode session and
/// queues the text as its next user message. The session id is persisted so a
/// restart continues the same conversation.
pub fn deliver(state_file: &Path, text: &str, ready_wait: Duration) -> Result<(), String> {
    let state = read_state(state_file).ok_or_else(|| {
        "opencode serve state is missing: the session was not started".to_string()
    })?;
    // Captured because `state` is moved into the `unwrap_or` fallback below;
    // the session was created on this port with this password.
    let port = state.port;
    let password = state.password.clone();
    let never = AtomicBool::new(false);
    wait_ready(
        port,
        password.as_deref(),
        Duration::from_millis(200),
        &never,
        ready_wait,
    )?;
    let id = ensure_session(port, password.as_deref(), state.session_id.as_deref())?;
    let id = store_session(state_file, state, id, false)?;
    prompt_async(port, password.as_deref(), &id, text)
}

/// Session ids are `ses_` plus alphanumerics; anything else never reaches a URL.
pub fn valid_session_id(id: &str) -> bool {
    id.starts_with("ses_")
        && id.len() <= 64
        && id.chars().all(|c| c.is_ascii_alphanumeric() || c == '_')
}

/// Queues `text` as the next user message of the session (2xx on success). A
/// request without an answer is sent once more: both carry the same message id,
/// so the server keeps one message.
pub fn prompt_async(
    port: u16,
    password: Option<&str>,
    session_id: &str,
    text: &str,
) -> Result<(), String> {
    if !valid_session_id(session_id) {
        return Err(format!("invalid session id: {session_id}"));
    }
    let id = format!("msg_{}", uuid::Uuid::new_v4().simple());
    let body = serde_json::json!({ "id": id, "text": text }).to_string();
    let path = format!("/api/session/{session_id}/prompt");
    let send = || http(port, "POST", &path, Some(&body), password);
    let answer = send().or_else(|e| if is_not_ready(&e) { send() } else { Err(e) })?;
    if (200..300).contains(&answer.status) {
        Ok(())
    } else {
        Err(format!(
            "prompt_async: status {}: {}",
            answer.status,
            truncate(&answer.body, 300)
        ))
    }
}

/// Posts `text` as a synthetic message of the session (2xx or 409 on success).
/// A synthetic message is stored by opencode as its own message kind (not a user
/// message); `id` must start with `msg_` so a repeated delivery of the same A2A
/// message is not added twice (a 409 for the same id counts as delivered). The
/// `delivery` mode is left to opencode's default (steer) so a running session is
/// steered and an idle session starts.
pub fn synthetic(
    port: u16,
    password: Option<&str>,
    session_id: &str,
    id: &str,
    text: &str,
    description: &str,
    metadata: &serde_json::Value,
) -> Result<(), String> {
    if !valid_session_id(session_id) {
        return Err(format!("invalid session id: {session_id}"));
    }
    if !id.starts_with("msg_") {
        return Err(format!("invalid synthetic id: {id}"));
    }
    let body = serde_json::json!({
        "id": id,
        "text": text,
        "description": description,
        "metadata": metadata,
        "delivery": "steer",
    })
    .to_string();
    let answer = http(
        port,
        "POST",
        &format!("/api/session/{session_id}/synthetic"),
        Some(&body),
        password,
    )?;
    // 2xx is a normal delivery; a 409 for the same id means the message was
    // already delivered (repeated delivery), which counts as delivered too.
    if (200..300).contains(&answer.status) || answer.status == 409 {
        Ok(())
    } else {
        Err(format!(
            "synthetic: status {}: {}",
            answer.status,
            truncate(&answer.body, 300)
        ))
    }
}

/// Delivers a synthetic message to the session recorded in `state_file`: waits
/// for the server of the current start, creates (or reuses) the opencode session
/// and posts the synthetic message. The session id is persisted so a restart
/// continues the same conversation.
pub fn deliver_synthetic(
    state_file: &Path,
    message_id: &str,
    text: &str,
    description: &str,
    metadata: &serde_json::Value,
    ready_wait: Duration,
) -> Result<(), String> {
    let state = read_state(state_file).ok_or_else(|| {
        "opencode serve state is missing: the session was not started".to_string()
    })?;
    let port = state.port;
    let password = state.password.clone();
    let never = AtomicBool::new(false);
    wait_ready(
        port,
        password.as_deref(),
        Duration::from_millis(200),
        &never,
        ready_wait,
    )?;
    let session_id = ensure_session(port, password.as_deref(), state.session_id.as_deref())?;
    let session_id = store_session(state_file, state, session_id, false)?;
    synthetic(
        port,
        password.as_deref(),
        &session_id,
        message_id,
        text,
        description,
        metadata,
    )
}

/// Whether the session is running a turn (`/api/session/active` lists it as busy).
/// Tolerates both the opencode 2.x `{"data":{...}}` wrapper and the legacy
/// unwrapped map; an entry with `"type":"idle"` is treated as not busy.
pub fn session_busy(port: u16, password: Option<&str>, session_id: &str) -> Result<bool, String> {
    let answer = http(port, "GET", "/api/session/active", None, password)?;
    if answer.status != 200 {
        return Err(format!("session status: status {}", answer.status));
    }
    let value: serde_json::Value =
        serde_json::from_str(&answer.body).map_err(|e| format!("session status: bad JSON: {e}"))?;
    let map = value
        .get("data")
        .and_then(|d| d.as_object())
        .or_else(|| value.as_object());
    let Some(entry) = map.and_then(|m| m.get(session_id)) else {
        return Ok(false);
    };
    let is_idle = entry
        .get("type")
        .and_then(|t| t.as_str())
        .is_some_and(|t| t == "idle");
    Ok(!is_idle)
}

// ---- job-mode serve discovery (a running job, no state file) --------------
//
// A RUNNING `opencode run --standalone` job has no session state file (that is
// sessions-only). The job spawns a private `opencode serve` child process that
// stores the running turn's conversation in opencode's own conversation store,
// and it is that child that can steer a mid-turn message into the model. The
// child generates its own Basic-auth password (an `OPENCODE_PASSWORD` from the
// job environment is ignored by the run process), so the only way to reach it
// is to find the child on /proc, read its password from its environment, and
// discover its loopback listening port from its socket inode.

/// Reads a single `KEY=VALUE` entry from a null-separated `/proc/<pid>/environ`.
pub fn environ_value(environ: &[u8], key: &str) -> Option<String> {
    let prefix = format!("{key}=");
    for entry in environ.split(|&b| b == 0) {
        let Ok(text) = std::str::from_utf8(entry) else {
            continue;
        };
        if let Some(value) = text.strip_prefix(prefix.as_str()) {
            return Some(value.to_string());
        }
    }
    None
}

/// The loopback TCP port a process is listening on, or `None`. Reads
/// `/proc/<pid>/fd/*` for socket inodes and matches them against the listening
/// (`0A`) rows of `/proc/net/tcp` and `/proc/net/tcp6`.
pub fn child_listen_port(pid: i32) -> Option<u16> {
    child_listen_port_at(Path::new("/proc"), pid)
}

/// [`child_listen_port`] over a `/proc`-shaped directory (tests build a fake
/// tree; production passes the real root).
pub fn child_listen_port_at(proc_root: &Path, pid: i32) -> Option<u16> {
    let inodes = socket_inodes_at(proc_root, pid)?;
    for name in ["net/tcp", "net/tcp6"] {
        let path = proc_root.join(name);
        let Ok(content) = std::fs::read_to_string(path) else {
            continue;
        };
        for line in content.lines().skip(1) {
            let fields: Vec<&str> = line.split_whitespace().collect();
            // sl local_address rem_address st ... inode is field 9 (0-based).
            if fields.len() < 10 {
                continue;
            }
            if fields[3] != "0A" {
                continue;
            }
            let Some(inode) = fields[9].parse::<u64>().ok() else {
                continue;
            };
            if !inodes.contains(&inode) {
                continue;
            }
            // local_address is `HEXIP:HEXPORT`; take the port.
            let local = fields[1];
            let hex_port = local.rsplit_once(':').map(|(_, p)| p)?;
            return u16::from_str_radix(hex_port, 16).ok();
        }
    }
    None
}

/// The socket inodes a process has open, as seen through
/// `<proc_root>/<pid>/fd`.
fn socket_inodes_at(proc_root: &Path, pid: i32) -> Option<Vec<u64>> {
    let fd_dir = proc_root.join(pid.to_string()).join("fd");
    let entries = std::fs::read_dir(&fd_dir).ok()?;
    let mut inodes = Vec::new();
    for entry in entries.flatten() {
        let Ok(link) = std::fs::read_link(entry.path()) else {
            continue;
        };
        let Some(target) = link.to_str() else {
            continue;
        };
        let Some(inode) = target
            .strip_prefix("socket:[")
            .and_then(|s| s.strip_suffix(']'))
            .and_then(|s| s.parse::<u64>().ok())
        else {
            continue;
        };
        inodes.push(inode);
    }
    Some(inodes)
}

/// Finds the private `opencode serve` process of a running job and returns its
/// loopback port and Basic-auth password.
///
/// `run_pid` is the process the harness started and tracks. With the sandbox on
/// that is the outer `sandbox-exec`, and the chain down to the server is
/// `sandbox-exec -> sandbox-exec -> opencode run -> opencode serve`, so every
/// descendant counts, not only a direct child. The password is read from the
/// server's own environment (`OPENCODE_PASSWORD`), which the run process
/// generates and which is NOT the value from the job environment.
/// Errors are descriptive so the caller can fall back to queueing.
pub fn discover_job_serve(run_pid: i32) -> Result<(u16, String), String> {
    discover_job_serve_at(Path::new("/proc"), run_pid)
}

/// [`discover_job_serve`] over a `/proc`-shaped directory (tests build a fake
/// tree; production passes the real root).
pub fn discover_job_serve_at(proc_root: &Path, run_pid: i32) -> Result<(u16, String), String> {
    let proc = std::fs::read_dir(proc_root).map_err(|e| format!("read {proc_root:?}: {e}"))?;
    let parents: std::collections::HashMap<i32, i32> = proc
        .flatten()
        .filter_map(|entry| entry.file_name().to_str()?.parse::<i32>().ok())
        .filter_map(|pid| Some((pid, parent_pid_at(proc_root, pid)?)))
        .collect();
    for &pid in parents.keys().filter(|&&p| descends(&parents, p, run_pid)) {
        let dir = proc_root.join(pid.to_string());
        if !std::fs::read(dir.join("cmdline")).is_ok_and(|argv| is_opencode_serve(&argv)) {
            continue;
        }
        let Ok(environ) = std::fs::read(dir.join("environ")) else {
            continue;
        };
        // Without a port the server is up but has not bound it yet.
        if let (Some(password), Some(port)) = (
            environ_value(&environ, "OPENCODE_PASSWORD"),
            child_listen_port_at(proc_root, pid),
        ) {
            return Ok((port, password));
        }
    }
    Err(format!(
        "no `opencode serve` process with a listening port found under pid {run_pid}"
    ))
}

/// The parent of a process. The comm in `stat` is wrapped in parentheses and may
/// contain spaces, so the fields are counted after the last `)`: state, ppid.
fn parent_pid_at(proc_root: &Path, pid: i32) -> Option<i32> {
    let stat = std::fs::read_to_string(proc_root.join(pid.to_string()).join("stat")).ok()?;
    let (_, rest) = stat.rsplit_once(')')?;
    rest.split_whitespace().nth(1)?.parse().ok()
}

/// Whether `pid` is a descendant of `ancestor`. The walk is bounded: the table is
/// read while processes come and go, so it may hold a loop after a pid is reused.
fn descends(parents: &std::collections::HashMap<i32, i32>, pid: i32, ancestor: i32) -> bool {
    let mut at = pid;
    for _ in 0..64 {
        match parents.get(&at) {
            Some(&parent) if parent == ancestor => return true,
            Some(&parent) => at = parent,
            None => return false,
        }
    }
    false
}

/// Whether a null-separated argv is `opencode serve ...` itself. The sandbox
/// wrapper carries the whole command in its own argv and must not match.
fn is_opencode_serve(argv: &[u8]) -> bool {
    let mut args = argv.split(|&b| b == 0);
    let program = args.next().unwrap_or_default();
    program.rsplit(|&b| b == b'/').next() == Some(b"opencode".as_slice())
        && args.next() == Some(b"serve".as_slice())
}

/// The way into the conversation of a running job: port and password of its
/// private server and the id of the conversation. `known` is the id the job
/// recorded; without one the server is asked.
pub fn job_conversation(
    run_pid: i32,
    known: Option<&str>,
) -> Result<(u16, String, String), String> {
    let (port, password) = discover_job_serve(run_pid)?;
    let session = match known.filter(|id| valid_session_id(id)) {
        Some(id) => id.to_string(),
        None => job_session_id(port, Some(password.as_str()))?,
    };
    Ok((port, password, session))
}

/// The id of the running job's conversation from `GET /api/session`. The
/// conversations of sub-agents are listed too; they name their parent.
pub fn job_session_id(port: u16, password: Option<&str>) -> Result<String, String> {
    let answer = http(port, "GET", "/api/session", None, password)?;
    if answer.status != 200 {
        return Err(format!("session list: status {}", answer.status));
    }
    let value: serde_json::Value =
        serde_json::from_str(&answer.body).map_err(|e| format!("session list: bad JSON: {e}"))?;
    let id = value
        .get("data")
        .and_then(|d| d.as_array())
        .and_then(|sessions| {
            sessions.iter().find_map(|s| {
                if s.get("parentID").is_some_and(|p| !p.is_null()) {
                    return None;
                }
                s.get("id")
                    .and_then(|i| i.as_str())
                    .filter(|id| valid_session_id(id))
            })
        })
        .ok_or_else(|| "session list: no session id found".to_string())?;
    Ok(id.to_string())
}

/// Steers `text` into a RUNNING job's conversation through its private serve:
/// stores it as a synthetic message (`delivery: steer`), which the engine keeps
/// in the conversation store (it survives restart and compaction) and the
/// running turn's next model request carries it as the newest message.
/// Returns [`MessageDelivery::Live`] when the session was busy (steered into
/// the running turn) or [`MessageDelivery::Stored`] when idle (it starts the
/// next turn). A 409 for the same `message_id` counts as already delivered.
pub fn job_message(
    port: u16,
    password: Option<&str>,
    session_id: &str,
    message_id: &str,
    text: &str,
    description: &str,
    metadata: &serde_json::Value,
) -> Result<MessageDelivery, String> {
    if !valid_session_id(session_id) {
        return Err(format!("invalid session id: {session_id}"));
    }
    let busy = session_busy(port, password, session_id)?;
    synthetic(
        port,
        password,
        session_id,
        message_id,
        text,
        description,
        metadata,
    )?;
    Ok(if busy {
        MessageDelivery::Live
    } else {
        MessageDelivery::Stored
    })
}

/// Stores every `(message_id, text, description, metadata)` message in a
/// RUNNING job's conversation through its private serve child, oldest first,
/// all-or-nothing: the first failure returns `Err` and the caller holds the
/// whole batch (the next pass retries; a 409 for the same message id counts
/// as already stored, so the retry does not add it twice). The message ids
/// must be stable per source message.
pub fn store_messages(
    run_pid: i32,
    conversation_id: Option<&str>,
    messages: &[(String, String, String, serde_json::Value)],
) -> Result<(), String> {
    let (port, password, session_id) = job_conversation(run_pid, conversation_id)?;
    for (message_id, text, description, metadata) in messages {
        job_message(
            port,
            Some(password.as_str()),
            &session_id,
            message_id,
            text,
            description,
            metadata,
        )?;
    }
    Ok(())
}

/// Queues a real compaction of `session_id` and waits for its outcome.
///
/// `POST /api/session/{session_id}/compact` (delivery `steer`) queues the
/// compaction; opencode answers 200 once it is queued and runs it BY ITSELF on
/// an idle session within about a second. The answer carries the id of the
/// compaction message opencode will post to the session when it settles. The
/// session's message list is then polled (once per second) for that exact
/// message, so an older compaction of the same conversation is never mistaken
/// for this one's outcome. A `completed` compaction reports the input token
/// count, the size of the context BEFORE the compaction; opencode does not
/// report the size after, so `tokens_after` is left unknown. A `failed`
/// compaction returns its error. A response with an unexpected shape is an
/// error immediately, not a wait; a compaction that never settles fails at
/// `limit`.
pub fn compact(
    port: u16,
    password: Option<&str>,
    session_id: &str,
    limit: Duration,
    stop: &AtomicBool,
) -> Result<Compaction, String> {
    if !valid_session_id(session_id) {
        return Err(format!("invalid session id: {session_id}"));
    }

    // Queue the compaction. opencode answers 200 once it is queued.
    let body = serde_json::json!({ "delivery": "steer" }).to_string();
    let queued = http(
        port,
        "POST",
        &format!("/api/session/{session_id}/compact"),
        Some(&body),
        password,
    )?;
    if queued.status == 404 {
        return Err(format!("unknown session: {session_id}"));
    }
    if !(200..300).contains(&queued.status) {
        return Err(format!(
            "compact: status {}: {}",
            queued.status,
            truncate(&queued.body, 300)
        ));
    }
    let message_id = compaction_message_id(&queued.body)?;

    // Poll the session's message list for THIS compaction message (matched by
    // its id). The deadline is honoured at the top of the loop so that a
    // compaction that never settles gives up cleanly at `limit`.
    let deadline = Instant::now() + limit;
    loop {
        if stop.load(Ordering::SeqCst) {
            return Err("the compaction was stopped".to_string());
        }
        if Instant::now() >= deadline {
            return Err(format!(
                "compaction did not finish within {limit:?} (opencode runs it on an idle session)"
            ));
        }
        let messages = http(
            port,
            "GET",
            &format!("/api/session/{session_id}/message"),
            None,
            password,
        )?;
        if messages.status == 404 {
            return Err(format!("unknown session: {session_id}"));
        }
        if !(200..300).contains(&messages.status) {
            return Err(format!(
                "session messages: status {}: {}",
                messages.status,
                truncate(&messages.body, 300)
            ));
        }
        match compaction_message_status(&messages.body, &message_id)? {
            CompactionPoll::Completed { tokens_before } => {
                return Ok(Compaction::Done {
                    tokens_before,
                    tokens_after: None,
                });
            }
            CompactionPoll::Nothing => return Ok(Compaction::NothingToCompact),
            CompactionPoll::Failed(reason) => {
                return Err(format!("compaction failed: {reason}"));
            }
            CompactionPoll::Pending => {}
        }
        std::thread::sleep(Duration::from_secs(1));
    }
}

/// The id of the compaction message a queued `/compact` POST will produce,
/// read from its 200 answer (an object with an `id`, with or without the
/// `{"data": ...}` wrapper). An answer without an id is a malformed response.
fn compaction_message_id(body: &str) -> Result<String, String> {
    let value = serde_json::from_str::<serde_json::Value>(body)
        .map_err(|e| format!("compaction answer is not JSON: {e}"))?;
    let answer = value
        .get("data")
        .filter(|d| d.is_object())
        .unwrap_or(&value);
    let id = answer.get("id").and_then(|i| i.as_str()).ok_or_else(|| {
        format!(
            "compaction answer carries no message id: {}",
            truncate(body, 300)
        )
    })?;
    Ok(id.to_string())
}

/// Whether the compaction message with `id` has settled, read from a
/// `/api/session/{id}/message` response (a JSON list of messages, with or
/// without the `{"data": [...]}` wrapper). The list is scanned for the message
/// with the matching id: `completed` reports the input token count (the size of
/// the context before the compaction), `failed` the error, and any other status
/// or an absent message means the compaction is still running. A response that
/// is not a JSON list of messages is a malformed shape and is an error, not a
/// wait.
fn compaction_message_status(body: &str, id: &str) -> Result<CompactionPoll, String> {
    let value = serde_json::from_str::<serde_json::Value>(body)
        .map_err(|e| format!("session messages are not JSON: {e}"))?;
    let items = value
        .get("data")
        .filter(|d| d.is_array())
        .or_else(|| if value.is_array() { Some(&value) } else { None })
        .ok_or_else(|| {
            format!(
                "session messages have an unexpected shape: {}",
                truncate(body, 300)
            )
        })?;
    let items = items.as_array().expect("checked array");
    for item in items {
        if item.get("id").and_then(|i| i.as_str()) != Some(id) {
            continue;
        }
        return match item.get("status").and_then(|s| s.as_str()) {
            Some("completed") => Ok(CompactionPoll::Completed {
                tokens_before: item
                    .get("tokens")
                    .and_then(|t| t.get("input"))
                    .and_then(|t| t.as_u64()),
            }),
            Some("failed") => {
                let kind = item.get("error").and_then(|e| e.get("type"));
                if kind.and_then(|t| t.as_str()) == Some("compaction.unavailable") {
                    return Ok(CompactionPoll::Nothing);
                }
                let reason = item
                    .get("error")
                    .and_then(|e| e.get("message"))
                    .and_then(|m| m.as_str())
                    .or_else(|| item.get("error").and_then(|e| e.as_str()))
                    .unwrap_or("unknown error");
                Ok(CompactionPoll::Failed(reason.to_string()))
            }
            _ => Ok(CompactionPoll::Pending),
        };
    }
    Ok(CompactionPoll::Pending)
}

/// A `/api/session/{id}/message` compaction entry the caller is waiting on.
enum CompactionPoll {
    Pending,
    Completed {
        tokens_before: Option<u64>,
    },
    /// The conversation is short, or was compacted just before.
    Nothing,
    Failed(String),
}

fn truncate(s: &str, max: usize) -> String {
    if s.len() <= max {
        s.to_string()
    } else {
        let mut end = max;
        while !s.is_char_boundary(end) {
            end -= 1;
        }
        format!("{}...", &s[..end])
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{BufRead, BufReader};
    use std::net::TcpListener;
    use std::sync::{Arc, Mutex};

    /// A tiny canned-answer HTTP server: one answer per accepted connection,
    /// recording every request (request line, body, authorization header).
    struct Canned {
        port: u16,
        seen: Arc<Mutex<Vec<(String, String)>>>,
        auth_headers: Arc<Mutex<Vec<Option<String>>>>,
    }

    fn canned_server(answers: Vec<String>) -> Canned {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
        let port = listener.local_addr().unwrap().port();
        let seen = Arc::new(Mutex::new(Vec::new()));
        let auth_headers = Arc::new(Mutex::new(Vec::new()));
        let seen2 = Arc::clone(&seen);
        let auth2 = Arc::clone(&auth_headers);
        std::thread::spawn(move || {
            let mut unanswered = Vec::new();
            for answer in answers {
                let Ok((stream, _)) = listener.accept() else {
                    return;
                };
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut request_line = String::new();
                reader.read_line(&mut request_line).unwrap();
                let mut content_length = 0usize;
                let mut auth_header = None;
                loop {
                    let mut line = String::new();
                    reader.read_line(&mut line).unwrap();
                    if line == "\r\n" || line.is_empty() {
                        break;
                    }
                    let lower = line.to_ascii_lowercase();
                    if let Some(v) = lower.strip_prefix("content-length:") {
                        content_length = v.trim().parse().unwrap_or(0);
                    } else if lower.starts_with("authorization:") {
                        auth_header = line.split_once(':').map(|(_, v)| v.trim().to_string());
                    }
                }
                let mut body = vec![0u8; content_length];
                reader.read_exact(&mut body).unwrap();
                seen2.lock().unwrap().push((
                    request_line.trim().to_string(),
                    String::from_utf8_lossy(&body).to_string(),
                ));
                auth2.lock().unwrap().push(auth_header);
                let mut s = stream;
                if answer.is_empty() {
                    // A busy server: the request is read and never answered.
                    unanswered.push(s);
                    continue;
                }
                s.write_all(answer.as_bytes()).unwrap();
            }
            // Dropping an unanswered connection would close it, which is an answer.
            while !unanswered.is_empty() {
                std::thread::park();
            }
        });
        Canned {
            port,
            seen,
            auth_headers,
        }
    }

    fn ok_json(body: &str) -> String {
        format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
            body.len()
        )
    }

    #[test]
    fn state_path_cannot_escape_the_directory() {
        let root = Path::new("/state");
        assert_eq!(
            state_path(root, "sess-1"),
            PathBuf::from("/state/opencode-serve/sess-1.json")
        );
        assert_eq!(
            state_path(root, "../../etc/passwd"),
            PathBuf::from("/state/opencode-serve/.._.._etc_passwd.json")
        );
        assert_eq!(
            state_path(root, ""),
            PathBuf::from("/state/opencode-serve/session.json")
        );
        assert_eq!(
            state_path(root, ".."),
            PathBuf::from("/state/opencode-serve/session.json")
        );
    }

    #[test]
    fn state_round_trips_and_keeps_the_session_id() {
        let dir = tempfile::tempdir().unwrap();
        let path = state_path(dir.path(), "s");
        assert!(read_state(&path).is_none());
        write_state(
            &path,
            &ServeState {
                port: 4242,
                session_id: Some("ses_abc".into()),
                ready: false,
                password: Some("per-session-secret".into()),
            },
        )
        .unwrap();
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600, "state file must have mode 0600");
        }
        assert_eq!(
            read_state(&path),
            Some(ServeState {
                port: 4242,
                session_id: Some("ses_abc".into()),
                ready: false,
                password: Some("per-session-secret".into()),
            })
        );
        write_state(
            &path,
            &ServeState {
                port: 4243,
                session_id: None,
                ready: false,
                password: None,
            },
        )
        .unwrap();
        assert_eq!(read_state(&path).unwrap().port, 4243);
        // Legacy state JSON without `password` still parses cleanly.
        std::fs::write(
            &path,
            br#"{"port":4244,"session_id":"ses_old","ready":true}"#,
        )
        .unwrap();
        assert_eq!(
            read_state(&path),
            Some(ServeState {
                port: 4244,
                session_id: Some("ses_old".into()),
                ready: true,
                password: None,
            })
        );
        std::fs::write(&path, b"not json").unwrap();
        assert!(read_state(&path).is_none());
    }

    #[test]
    fn select_password_prefers_configured_else_generates_unique_url_safe() {
        let mut env = std::collections::HashMap::new();
        env.insert(
            "OPENCODE_SERVER_PASSWORD".to_string(),
            "from-server-env".to_string(),
        );
        env.insert(
            "OPENCODE_PASSWORD".to_string(),
            "from-short-env".to_string(),
        );
        assert_eq!(select_password(&env), "from-server-env");

        env.remove("OPENCODE_SERVER_PASSWORD");
        assert_eq!(select_password(&env), "from-short-env");

        env.clear();
        let p1 = select_password(&env);
        let p2 = select_password(&env);
        assert!(p1.len() >= 32, "generated password must be >= 32 chars");
        assert!(
            p1.chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_'),
            "generated password must be URL-safe: {p1}"
        );
        assert_ne!(p1, p2, "generated passwords must be unique per start");
    }

    #[test]
    fn http_sends_basic_auth_header_when_password_is_set() {
        let srv = canned_server(vec![ok_json("{}"), ok_json("{}")]);
        let a1 = http(
            srv.port,
            "GET",
            "/api/session/active",
            None,
            Some("secret-pw"),
        )
        .unwrap();
        assert_eq!(a1.status, 200);
        let a2 = http(srv.port, "GET", "/api/session/active", None, None).unwrap();
        assert_eq!(a2.status, 200);
        let auths = srv.auth_headers.lock().unwrap();
        // base64("opencode:secret-pw") == "b3BlbmNvZGU6c2VjcmV0LXB3"
        assert_eq!(auths[0].as_deref(), Some("Basic b3BlbmNvZGU6c2VjcmV0LXB3"));
        assert_eq!(auths[1], None);
    }

    #[test]
    fn pick_free_port_returns_a_bindable_port() {
        let p = pick_free_port().unwrap();
        assert!(p > 0);
        assert!(TcpListener::bind((Ipv4Addr::LOCALHOST, p)).is_ok());
    }

    #[test]
    fn parses_plain_and_chunked_answers() {
        let a = parse_http_answer(b"HTTP/1.1 204 No Content\r\n\r\n").unwrap();
        assert_eq!((a.status, a.body.as_str()), (204, ""));
        let a = parse_http_answer(b"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}").unwrap();
        assert_eq!((a.status, a.body.as_str()), (200, "{}"));
        let chunked = b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n4;ext=1\r\ndefg\r\n0\r\n\r\n";
        let a = parse_http_answer(chunked).unwrap();
        assert_eq!(a.body, "abcdefg");
        assert!(parse_http_answer(b"garbage").is_err());
        assert!(parse_http_answer(b"HTTP/1.1 xyz\r\n\r\n").is_err());
        assert!(
            parse_http_answer(b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\nzz\r\n")
                .is_err()
        );
    }

    #[test]
    fn session_ids_are_validated() {
        assert!(valid_session_id("ses_de2f5ffceffeDzYn7wrDyMZru4"));
        assert!(!valid_session_id("../etc"));
        assert!(!valid_session_id("ses_a/b"));
        assert!(!valid_session_id("abc"));
        assert!(!valid_session_id(&format!("ses_{}", "a".repeat(80))));
    }

    #[test]
    fn wait_ready_succeeds_when_status_answers_200() {
        let srv = canned_server(vec![ok_json("{}")]);
        let shutdown = AtomicBool::new(false);
        assert!(wait_ready(
            srv.port,
            None,
            Duration::from_millis(50),
            &shutdown,
            Duration::from_secs(5)
        )
        .is_ok());
        assert_eq!(
            srv.seen.lock().unwrap()[0].0,
            "GET /api/session/active HTTP/1.1"
        );
    }

    #[test]
    fn wait_ready_gives_up_and_honours_shutdown() {
        let port = pick_free_port().unwrap(); // nothing listens
        let shutdown = AtomicBool::new(false);
        let err = wait_ready(
            port,
            None,
            Duration::from_millis(20),
            &shutdown,
            Duration::from_millis(200),
        )
        .unwrap_err();
        assert!(err.contains("not ready"), "{err}");
        shutdown.store(true, Ordering::SeqCst);
        let err = wait_ready(
            port,
            None,
            Duration::from_millis(20),
            &shutdown,
            Duration::from_secs(5),
        )
        .unwrap_err();
        assert!(err.contains("shutdown"), "{err}");
    }

    #[test]
    fn ensure_session_creates_with_the_allow_ruleset() {
        let srv = canned_server(vec![ok_json(r#"{"data":{"id":"ses_new1","slug":"x"}}"#)]);
        assert_eq!(ensure_session(srv.port, None, None).unwrap(), "ses_new1");
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "POST /api/session HTTP/1.1");
        assert_eq!(seen[0].1, ALLOW_ALL_SESSION_BODY);
        assert!(
            seen[0]
                .1
                .contains(r#""permissions":[{"action":"*","resource":"*","effect":"allow"}]"#),
            "the ruleset must use the opencode 2.x action/resource/effect shape"
        );
    }

    #[test]
    fn ensure_session_accepts_wrapped_and_legacy_unwrapped_answers() {
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"ses_wrapped","projectID":"proj_1"}}"#),
            ok_json(r#"{"id":"ses_legacy"}"#),
        ]);
        assert_eq!(ensure_session(srv.port, None, None).unwrap(), "ses_wrapped");
        assert_eq!(ensure_session(srv.port, None, None).unwrap(), "ses_legacy");
    }

    #[test]
    fn ensure_session_reuses_a_known_session_and_recreates_a_lost_one() {
        // Known: GET answers 200, no create call.
        let srv = canned_server(vec![ok_json(r#"{"id":"ses_old"}"#)]);
        assert_eq!(
            ensure_session(srv.port, None, Some("ses_old")).unwrap(),
            "ses_old"
        );
        assert_eq!(srv.seen.lock().unwrap().len(), 1);

        // Lost (404 after a server data reset): a new session is created.
        let not_found =
            "HTTP/1.1 404 Not Found\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
                .to_string();
        let srv = canned_server(vec![not_found, ok_json(r#"{"id":"ses_fresh"}"#)]);
        assert_eq!(
            ensure_session(srv.port, None, Some("ses_gone")).unwrap(),
            "ses_fresh"
        );
        assert_eq!(srv.seen.lock().unwrap().len(), 2);
    }

    #[test]
    fn a_slow_server_never_costs_the_conversation() {
        let srv = canned_server(vec![String::new(), ok_json(r#"{"id":"ses_new"}"#)]);
        let err = ensure_session(srv.port, None, Some("ses_old")).unwrap_err();
        assert!(is_not_ready(&err), "{err}");
        assert_eq!(srv.seen.lock().unwrap().len(), 1, "no new session");

        let busy =
            "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
        let srv = canned_server(vec![busy.to_string(), ok_json(r#"{"id":"ses_new"}"#)]);
        assert!(ensure_session(srv.port, None, Some("ses_old"))
            .unwrap_err()
            .contains("503"));
        assert_eq!(srv.seen.lock().unwrap().len(), 1, "no new session");
    }

    #[test]
    fn the_first_stored_session_wins() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "s1");
        let seen = ServeState {
            port: 1,
            session_id: None,
            ready: false,
            password: None,
        };
        write_state(&state_file, &seen).unwrap();
        let store = |id: &str, ready| store_session(&state_file, seen.clone(), id.into(), ready);
        assert_eq!(store("ses_a", false).unwrap(), "ses_a");
        assert_eq!(store("ses_b", true).unwrap(), "ses_a");
        let state = read_state(&state_file).unwrap();
        assert_eq!(state.session_id.as_deref(), Some("ses_a"));
        assert!(state.ready);
    }

    #[test]
    fn a_slow_create_is_not_ready() {
        let srv = canned_server(vec![String::new()]);
        assert!(is_not_ready(
            &ensure_session(srv.port, None, None).unwrap_err()
        ));
    }

    #[test]
    fn an_unanswered_prompt_is_repeated_with_the_same_id() {
        let srv = canned_server(vec![
            String::new(),
            "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n".to_string(),
        ]);
        prompt_async(srv.port, None, "ses_abc", "once").unwrap();
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen.len(), 2);
        assert_eq!(seen[0], seen[1]);
        assert!(seen[0].1.contains(r#""id":"msg_"#), "{}", seen[0].1);
    }

    #[test]
    fn warm_up_continues_after_a_slow_create() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "s1");
        let srv = canned_server(vec![
            ok_json("{}"),
            String::new(),
            ok_json("{}"),
            ok_json(r#"{"id":"ses_made"}"#),
        ]);
        let state = ServeState {
            port: srv.port,
            session_id: None,
            ready: false,
            password: None,
        };
        write_state(&state_file, &state).unwrap();
        let stop = AtomicBool::new(false);
        let wait = Duration::from_secs(20);
        assert!(warm_up(&state_file, &stop, wait, Duration::from_millis(50)).unwrap());
        assert_eq!(
            read_state(&state_file).unwrap().session_id.as_deref(),
            Some("ses_made")
        );
    }

    #[test]
    fn ensure_session_reports_a_rejected_create() {
        let bad = "HTTP/1.1 400 Bad Request\r\nContent-Length: 21\r\nConnection: close\r\n\r\n{\"_tag\":\"BadRequest\"}".to_string();
        let srv = canned_server(vec![bad]);
        let err = ensure_session(srv.port, None, None).unwrap_err();
        assert!(err.contains("400") && err.contains("BadRequest"), "{err}");
    }

    #[test]
    fn prompt_async_posts_text_parts_and_accepts_204() {
        let srv = canned_server(vec![
            "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n".to_string()
        ]);
        prompt_async(srv.port, None, "ses_abc", "hello \"world\"\nline2").unwrap();
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "POST /api/session/ses_abc/prompt HTTP/1.1");
        let v: serde_json::Value = serde_json::from_str(&seen[0].1).unwrap();
        assert_eq!(v["text"], "hello \"world\"\nline2");
    }

    #[test]
    fn ensure_session_and_prompt_async_accept_201_and_202() {
        let srv = canned_server(vec![
            "HTTP/1.1 201 Created\r\nContent-Length: 17\r\nConnection: close\r\n\r\n{\"id\":\"ses_made\"}"
                .to_string(),
            "HTTP/1.1 202 Accepted\r\nConnection: close\r\n\r\n".to_string(),
        ]);
        let id = ensure_session(srv.port, None, None).unwrap();
        assert_eq!(id, "ses_made");
        prompt_async(srv.port, None, &id, "hello").unwrap();
    }

    #[test]
    fn prompt_async_rejects_bad_ids_and_server_errors() {
        assert!(prompt_async(1, None, "../x", "t")
            .unwrap_err()
            .contains("invalid session id"));
        let srv = canned_server(vec!["HTTP/1.1 500 Internal Server Error\r\nContent-Length: 4\r\nConnection: close\r\n\r\nboom".to_string()]);
        let err = prompt_async(srv.port, None, "ses_abc", "t").unwrap_err();
        assert!(err.contains("500") && err.contains("boom"), "{err}");
    }

    #[test]
    fn deliver_creates_the_session_once_persists_it_and_posts_the_message() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "s1");
        let srv = canned_server(vec![
            ok_json("{}"),
            ok_json(r#"{"id":"ses_made"}"#),
            "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n".to_string(),
        ]);
        write_state(
            &state_file,
            &ServeState {
                port: srv.port,
                session_id: None,
                ready: false,
                password: Some("pw-1".into()),
            },
        )
        .unwrap();
        deliver(&state_file, "hi there", Duration::from_secs(5)).unwrap();
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "GET /api/session/active HTTP/1.1");
        assert_eq!(seen[1].0, "POST /api/session HTTP/1.1");
        assert_eq!(seen[2].0, "POST /api/session/ses_made/prompt HTTP/1.1");
        assert!(seen[2].1.contains("hi there"));
        assert_eq!(
            read_state(&state_file).unwrap().session_id.as_deref(),
            Some("ses_made")
        );
    }

    #[test]
    fn deliver_reports_a_missing_state_and_a_dead_server() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "none");
        assert!(deliver(&state_file, "x", Duration::from_millis(100))
            .unwrap_err()
            .contains("not started"));
        write_state(
            &state_file,
            &ServeState {
                port: pick_free_port().unwrap(),
                session_id: None,
                ready: false,
                password: None,
            },
        )
        .unwrap();
        assert!(deliver(&state_file, "x", Duration::from_millis(200))
            .unwrap_err()
            .contains("not ready"));
    }

    #[test]
    fn synthetic_posts_the_message_and_accepts_200() {
        let body = r#"{"data":{"id":"msg_1","type":"synthetic"}}"#;
        let srv = canned_server(vec![ok_json(body)]);
        let metadata = serde_json::json!({"source":"a2a","sender":"peer-a","hop":1});
        synthetic(
            srv.port,
            None,
            "ses_abc",
            "msg_1",
            "text",
            "A2A from peer-a (hop 1)",
            &metadata,
        )
        .unwrap();
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "POST /api/session/ses_abc/synthetic HTTP/1.1");
        let v: serde_json::Value = serde_json::from_str(&seen[0].1).unwrap();
        assert_eq!(v["id"], "msg_1");
        assert_eq!(v["text"], "text");
        assert_eq!(v["description"], "A2A from peer-a (hop 1)");
        assert_eq!(v["metadata"]["source"], "a2a");
        assert_eq!(v["delivery"], "steer");
    }

    #[test]
    fn synthetic_treats_a_duplicate_id_409_as_delivered() {
        let srv = canned_server(vec![
            "HTTP/1.1 409 Conflict\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}".to_string(),
        ]);
        let metadata = serde_json::json!({});
        synthetic(srv.port, None, "ses_abc", "msg_1", "text", "d", &metadata).unwrap();
    }

    #[test]
    fn synthetic_rejects_bad_ids_and_server_errors() {
        assert!(synthetic(
            1,
            None,
            "ses_abc",
            "no-prefix",
            "t",
            "d",
            &serde_json::json!({})
        )
        .unwrap_err()
        .contains("invalid synthetic id"));
        assert!(
            synthetic(1, None, "../x", "msg_1", "t", "d", &serde_json::json!({}))
                .unwrap_err()
                .contains("invalid session id")
        );
        let srv = canned_server(vec!["HTTP/1.1 500 Internal Server Error\r\nContent-Length: 4\r\nConnection: close\r\n\r\nboom".to_string()]);
        let err = synthetic(
            srv.port,
            None,
            "ses_abc",
            "msg_1",
            "t",
            "d",
            &serde_json::json!({}),
        )
        .unwrap_err();
        assert!(err.contains("500") && err.contains("boom"), "{err}");
    }

    #[test]
    fn compact_completed_reports_the_input_tokens_and_requests() {
        let srv = canned_server(vec![
            // POST /compact answers the id of the compaction message it will post.
            ok_json(
                r#"{"data":{"id":"msg_1","sessionID":"ses_abc","type":"compaction","payload":{},"delivery":"steer"}}"#,
            ),
            // The message list now carries the completed compaction message.
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_1","status":"completed","reason":"manual","tokens":{"input":14510,"output":63}}]}"#,
            ),
        ]);
        let outcome = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap();
        assert_eq!(
            outcome,
            Compaction::Done {
                // tokens_before is the input count of the compaction message.
                tokens_before: Some(14510),
                tokens_after: None,
            }
        );
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "POST /api/session/ses_abc/compact HTTP/1.1");
        let v: serde_json::Value = serde_json::from_str(&seen[0].1).unwrap();
        assert_eq!(v["delivery"], "steer");
        assert_eq!(seen[1].0, "GET /api/session/ses_abc/message HTTP/1.1");
    }

    #[test]
    fn compact_reports_no_before_tokens_when_the_message_has_none() {
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_2","type":"compaction"}}"#),
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_2","status":"completed","summary":"..."}]}"#,
            ),
        ]);
        let outcome = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap();
        assert_eq!(
            outcome,
            Compaction::Done {
                tokens_before: None,
                tokens_after: None,
            }
        );
    }

    /// The states of a real server while it starts: no provider, a provider
    /// with some of its methods, the full list.
    #[test]
    fn a_login_waits_for_the_provider_and_its_method() {
        let srv = canned_server(vec![
            ok_json(r#"{"code":"service_starting"}"#),
            ok_json(r#"{"location":{"directory":"/workspace"},"data":[]}"#),
            ok_json(r#"{"data":[{"id":"openai","name":"OpenAI","methods":[{"id":"key"}]}]}"#),
            ok_json(
                r#"{"data":[{"id":"openai","methods":[{"id":"key"},{"id":"chatgpt-headless"}]}]}"#,
            ),
        ]);
        assert!(wait_login_ready(
            srv.port,
            "pw",
            "openai",
            "chatgpt-headless",
            || true
        ));
        assert_eq!(srv.seen.lock().unwrap().len(), 4);
    }

    #[test]
    fn a_login_does_not_wait_for_a_server_that_ended() {
        assert!(!wait_login_ready(1, "pw", "openai", "key", || false));
    }

    #[test]
    fn compact_reports_the_failure_reason() {
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_3","type":"compaction"}}"#),
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_3","status":"failed","error":{"type":"compaction.failed","message":"Compaction summary did not match the required template"}}]}"#,
            ),
        ]);
        let err = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap_err();
        assert!(
            err.contains("Compaction summary did not match the required template"),
            "{err}"
        );
    }

    /// opencode reports a conversation that is short, or was compacted just
    /// before, as a failure of its own type: a retry must start all the same.
    #[test]
    fn compact_of_a_short_conversation_is_not_a_failure() {
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_5","type":"compaction"}}"#),
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_5","status":"failed","error":{"type":"compaction.unavailable","message":"Nothing to compact yet"}}]}"#,
            ),
        ]);
        let outcome = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        );
        assert_eq!(outcome, Ok(Compaction::NothingToCompact));
    }

    #[test]
    fn compact_waits_until_its_own_message_settles() {
        // The first poll shows the compaction still running (a different status,
        // here absent); the second shows it completed with the input tokens.
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_4","type":"compaction"}}"#),
            ok_json(r#"{"data":[{"type":"user","id":"m0"}]}"#),
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_4","status":"completed","tokens":{"input":200}}]}"#,
            ),
        ]);
        let outcome = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap();
        assert_eq!(
            outcome,
            Compaction::Done {
                tokens_before: Some(200),
                tokens_after: None,
            }
        );
    }

    #[test]
    fn compact_ignores_an_older_compaction_with_a_different_id() {
        // The message list has an OLD, already-completed compaction (msg_old)
        // from a previous run AND this run's new failure (msg_new). The poll
        // matches by the id of the POST's answer, so it must report the NEW
        // failure, never the old success.
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_new","type":"compaction"}}"#),
            ok_json(
                r#"{"data":[{"type":"compaction","id":"msg_old","status":"completed","tokens":{"input":100}},{"type":"compaction","id":"msg_new","status":"failed","error":{"message":"cancelled"}}]}"#,
            ),
        ]);
        let err = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap_err();
        assert!(err.contains("cancelled"), "{err}");
    }

    #[test]
    fn compact_rejects_an_unknown_session() {
        let srv = canned_server(vec![
            "HTTP/1.1 404 Not Found\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
                .to_string(),
        ]);
        let err = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap_err();
        assert!(err.contains("unknown session: ses_abc"), "{err}");
    }

    #[test]
    fn compact_rejects_an_unexpected_message_shape_immediately() {
        // An unknown answer shape is an error at once, not a wait: the message
        // list is not a JSON list of messages.
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_5","type":"compaction"}}"#),
            ok_json(r#"{"not":"a message list"}"#),
        ]);
        let err = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_secs(5),
            &AtomicBool::new(false),
        )
        .unwrap_err();
        assert!(
            err.contains("unexpected shape") || err.contains("not JSON"),
            "{err}"
        );
    }

    #[test]
    fn compact_times_out_when_the_message_never_settles() {
        // POST queues, then one pending poll (the compaction is still running);
        // with a 200ms limit and a 1s poll the deadline is passed before the
        // next poll and the compaction gives up cleanly.
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"id":"msg_6","type":"compaction"}}"#),
            ok_json(r#"{"data":[{"type":"compaction","id":"msg_6","status":"started"}]}"#),
        ]);
        let err = compact(
            srv.port,
            None,
            "ses_abc",
            Duration::from_millis(200),
            &AtomicBool::new(false),
        )
        .unwrap_err();
        assert!(err.contains("did not finish"), "{err}");
    }

    #[test]
    fn compact_rejects_an_invalid_session_id() {
        assert!(compact(
            1,
            None,
            "bad",
            Duration::from_secs(5),
            &AtomicBool::new(false)
        )
        .unwrap_err()
        .contains("invalid session id"));
    }

    #[test]
    fn deliver_synthetic_creates_the_session_once_persists_it_and_posts_the_message() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "s1");
        let srv = canned_server(vec![
            ok_json("{}"),
            ok_json(r#"{"id":"ses_made"}"#),
            ok_json(r#"{"data":{"id":"msg_1","type":"synthetic"}}"#),
        ]);
        write_state(
            &state_file,
            &ServeState {
                port: srv.port,
                session_id: None,
                ready: false,
                password: Some("pw-1".into()),
            },
        )
        .unwrap();
        deliver_synthetic(
            &state_file,
            "msg_1",
            "hi there",
            "A2A from peer-a (hop 1)",
            &serde_json::json!({"source":"a2a","sender":"peer-a","message_id":"1","hop":1}),
            Duration::from_secs(5),
        )
        .unwrap();
        let seen = srv.seen.lock().unwrap();
        assert_eq!(seen[0].0, "GET /api/session/active HTTP/1.1");
        assert_eq!(seen[1].0, "POST /api/session HTTP/1.1");
        assert_eq!(seen[2].0, "POST /api/session/ses_made/synthetic HTTP/1.1");
        let v: serde_json::Value = serde_json::from_str(&seen[2].1).unwrap();
        assert_eq!(v["id"], "msg_1");
        assert!(seen[2].1.contains("hi there"));
        assert_eq!(
            read_state(&state_file).unwrap().session_id.as_deref(),
            Some("ses_made")
        );
    }

    #[test]
    fn session_busy_reads_wrapped_and_legacy_status_maps() {
        let srv = canned_server(vec![
            ok_json(r#"{"data":{"ses_a":{"type":"running"}}}"#),
            ok_json(r#"{"data":{"ses_a":{"type":"idle"}}}"#),
            ok_json(r#"{"data":{}}"#),
            ok_json(r#"{"ses_a":{"type":"busy"}}"#),
            ok_json("{}"),
        ]);
        assert!(session_busy(srv.port, None, "ses_a").unwrap());
        assert!(!session_busy(srv.port, None, "ses_a").unwrap());
        assert!(!session_busy(srv.port, None, "ses_a").unwrap());
        assert!(session_busy(srv.port, None, "ses_a").unwrap());
        assert!(!session_busy(srv.port, None, "ses_a").unwrap());
    }

    /// A canned-answer server that sleeps `first_delay` before it answers its
    /// FIRST request and answers every later request immediately: the
    /// cold-start shape of a real `opencode serve` (one slow first request,
    /// instant after).
    fn late_canned_server(first_delay: Duration, answers: Vec<String>) -> u16 {
        let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
        let port = listener.local_addr().unwrap().port();
        std::thread::spawn(move || {
            let mut answers = answers.into_iter();
            let mut first = true;
            for answer in &mut answers {
                let Ok((stream, _)) = listener.accept() else {
                    return;
                };
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut request_line = String::new();
                reader.read_line(&mut request_line).unwrap();
                let mut content_length = 0usize;
                loop {
                    let mut line = String::new();
                    reader.read_line(&mut line).unwrap();
                    if line == "\r\n" || line.is_empty() {
                        break;
                    }
                    if let Some(v) = line.to_ascii_lowercase().strip_prefix("content-length:") {
                        content_length = v.trim().parse().unwrap_or(0);
                    }
                }
                let mut body = vec![0u8; content_length];
                reader.read_exact(&mut body).unwrap();
                if first {
                    first = false;
                    std::thread::sleep(first_delay);
                }
                let mut s = stream;
                s.write_all(answer.as_bytes()).unwrap();
            }
        });
        port
    }

    #[test]
    fn warm_up_waits_for_a_late_server_and_persists_the_session() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "warm");
        let port = late_canned_server(
            Duration::from_millis(1200),
            vec![ok_json("{}"), ok_json(r#"{"id":"ses_late"}"#)],
        );
        write_state(
            &state_file,
            &ServeState {
                port,
                session_id: None,
                ready: false,
                password: None,
            },
        )
        .unwrap();
        let stop = AtomicBool::new(false);
        let started = Instant::now();
        let warmed = warm_up(
            &state_file,
            &stop,
            Duration::from_secs(10),
            Duration::from_millis(100),
        )
        .unwrap();
        assert!(warmed, "warm-up must complete once the server answers");
        assert!(
            started.elapsed() >= Duration::from_millis(1100),
            "warm-up must wait out the cold first request"
        );
        let state = read_state(&state_file).unwrap();
        assert!(state.ready, "the ready flag must be set by the warm-up");
        assert!(
            state.session_id.as_deref() == Some("ses_late"),
            "the opencode session id must be persisted by the warm-up"
        );
    }

    #[test]
    fn warm_up_aborts_on_stop_before_warming() {
        let dir = tempfile::tempdir().unwrap();
        let state_file = state_path(dir.path(), "warm-stop");
        let port = pick_free_port().unwrap(); // nothing listens
        write_state(
            &state_file,
            &ServeState {
                port,
                session_id: None,
                ready: false,
                password: None,
            },
        )
        .unwrap();
        let stop = Arc::new(AtomicBool::new(false));
        let stop2 = Arc::clone(&stop);
        let signaller = std::thread::spawn(move || {
            std::thread::sleep(Duration::from_millis(300));
            stop2.store(true, Ordering::SeqCst);
        });
        let res = warm_up(
            &state_file,
            &stop,
            Duration::from_secs(30),
            Duration::from_millis(50),
        );
        let err = res.unwrap_err();
        assert!(err.contains("shutdown"), "{err}");
        signaller.join().unwrap();
        // A deadline pass (server never answers and no stop) is a plain error.
        let stop3 = AtomicBool::new(false);
        let err = warm_up(
            &state_file,
            &stop3,
            Duration::from_millis(250),
            Duration::from_millis(50),
        )
        .unwrap_err();
        assert!(err.contains("not ready"), "{err}");
        assert!(is_not_ready(&err));
    }

    #[test]
    fn is_not_ready_classifies_only_a_cold_server() {
        assert!(is_not_ready(
            "opencode serve not ready within 30s: read response: Resource temporarily unavailable"
        ));
        assert!(!is_not_ready("connect 127.0.0.1:1: Connection refused"));
        assert!(!is_not_ready(
            "opencode serve state is missing: the session was not started"
        ));
    }

    // --- compact_job_serve launch hygiene ----------------------------------

    fn serve_test_config(dir: &tempfile::TempDir) -> crate::core::config::Config {
        let state_root = dir.path().join("state");
        let sandbox_home = dir.path().join("sbx-home");
        std::fs::create_dir_all(&state_root).unwrap();
        std::fs::create_dir_all(&sandbox_home).unwrap();
        crate::core::config::Config {
            workspace_root: dir.path().join("ws"),
            state_root,
            antigravity_path: dir.path().join("antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: dir.path().join("opencode"),
            sandbox_home,
            ..Default::default()
        }
    }

    fn serve_test_meta(dir: &tempfile::TempDir) -> crate::core::job::JobMetadata {
        let wt = dir.path().join("wt");
        std::fs::create_dir_all(&wt).unwrap();
        crate::core::job::JobMetadata {
            job_id: "compacttest".to_string(),
            project: "project-a".to_string(),
            prompt: "test prompt".to_string(),
            resolved_prompt: "test prompt".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: wt,
            branch: "job/compacttest".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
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
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
            reason: None,
        }
    }

    /// A credential-like name that must never reach the serve command's
    /// environment (the agent's API token, Git credentials, or any provider
    /// key). The two intentional `OPENCODE_*_PASSWORD` server-credential vars
    /// and `OPENCODE_DISABLE_AUTOUPDATE` are the exception.
    fn is_suspicious_env_key(key: &str) -> bool {
        if key == "OPENCODE_PASSWORD" || key == "OPENCODE_SERVER_PASSWORD" {
            return false;
        }
        if key == "OPENCODE_DISABLE_AUTOUPDATE" {
            return false;
        }
        key == "KUBEADP_GIT_CREDENTIALS"
            || key.starts_with("KUBEADP_GIT_TOKEN_")
            || key.starts_with("KUBEADP_GIT")
            || matches!(
                key,
                "KUBEADP_API_TOKEN"
                    | "KUBEADP_WORKER_TOKEN"
                    | "OPENCODE_AUTH"
                    | "ANTHROPIC_API_KEY"
                    | "GEMINI_API_KEY"
                    | "OPENAI_API_KEY"
                    | "OPENCODE_API_KEY"
                    | "AGENT_TOKEN"
            )
            || key.contains("TOKEN")
            || key.contains("SECRET")
            || key.contains("API_KEY")
    }

    #[test]
    fn serve_command_env_holds_no_agent_or_git_tokens() {
        // Plant agent/Git credentials in the process environment first; the
        // serve command built for a job must not carry any of them.
        std::env::set_var("KUBEADP_API_TOKEN", "leaked-api-token");
        std::env::set_var("KUBEADP_GIT_TOKEN_GITHUB", "leaked-git-token");
        std::env::set_var("KUBEADP_GIT_CREDENTIALS", "leaked-git-creds");

        let dir = tempfile::tempdir().unwrap();
        let config = serve_test_config(&dir);
        let meta = serve_test_meta(&dir);
        let (cmd, policy) = build_serve_command(&config, &meta, 39001, "pw").unwrap();

        // The wrapper filters the environment by the policy file: without the
        // password there opencode makes one up and answers every request 401.
        let policy: crate::sandbox::SandboxPolicy =
            serde_json::from_str(&std::fs::read_to_string(&policy).unwrap()).unwrap();
        for name in ["OPENCODE_SERVER_PASSWORD", "OPENCODE_PASSWORD"] {
            assert!(
                policy.is_env_allowed(name, "value"),
                "{name} is filtered out"
            );
        }
        let job = crate::sandbox::SandboxPolicy {
            serve_password: false,
            ..policy
        };
        assert!(!job.is_env_allowed("OPENCODE_SERVER_PASSWORD", "value"));

        let mut keys: Vec<String> = cmd
            .get_envs()
            .map(|(k, _)| k.to_string_lossy().into_owned())
            .collect();
        keys.sort();

        // Positive control: the server credentials must actually be passed.
        let joined = keys.join(",");
        assert!(
            joined.contains("OPENCODE_PASSWORD") || joined.contains("OPENCODE_SERVER_PASSWORD"),
            "the serve command must carry the serve password, got: {joined}"
        );

        // Negative assertion: no credential-like name reaches the command.
        for key in &keys {
            assert!(
                !is_suspicious_env_key(key),
                "serve command must not set the credential-like variable {key} in: {joined}"
            );
        }

        std::env::remove_var("KUBEADP_API_TOKEN");
        std::env::remove_var("KUBEADP_GIT_TOKEN_GITHUB");
        std::env::remove_var("KUBEADP_GIT_CREDENTIALS");
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn serve_command_runs_under_the_sandbox_wrapper() {
        let dir = tempfile::tempdir().unwrap();
        let config = serve_test_config(&dir);
        let meta = serve_test_meta(&dir);
        crate::sandbox::testhook::set_sandbox_passthrough(false);
        let built = build_serve_command(&config, &meta, 39002, "pw");
        crate::sandbox::testhook::set_sandbox_passthrough(true);
        let (cmd, _policy) = built.expect("serve command must build under the sandbox wrapper");
        let program = cmd.get_program().to_string_lossy().into_owned();
        assert_ne!(
            PathBuf::from(&program),
            config.opencode_path,
            "the serve program must be the sandbox wrapper, not opencode itself"
        );
        assert!(
            program.contains("kubeadp-agent") || program.contains("sandbox"),
            "the serve program must be the kubeadp-agent sandbox wrapper, got: {program}"
        );
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn compact_job_serve_guard_reaps_the_whole_process_group() {
        let _lock = crate::core::reaper::lock_proc_child_tests();
        let dir = tempfile::tempdir().unwrap();
        let config = serve_test_config(&dir);
        let meta = serve_test_meta(&dir);

        // Stand-in "opencode": records its own pid and the pid of a child it
        // spawns (a long sleep), then blocks forever. It can only disappear
        // when the whole process group is killed and reaped.
        let standin = dir.path().join("opencode");
        let self_pid = dir.path().join("self.pid");
        let child_pid = dir.path().join("child.pid");
        std::fs::write(
            &standin,
            format!(
                "#!/bin/sh\nsleep 1000 & echo $! > {child}\necho $$ > {self_pid}\nwhile :; do sleep 1; done\n",
                child = child_pid.display(),
                self_pid = self_pid.display(),
            ),
        )
        .unwrap();
        #[cfg(unix)]
        std::fs::set_permissions(
            &standin,
            std::os::unix::fs::PermissionsExt::from_mode(0o755),
        )
        .unwrap();
        let mut config = config;
        config.opencode_path = standin.clone();

        let (mut cmd, policy_path) = build_serve_command(&config, &meta, 39003, "pw").unwrap();
        let child = cmd.spawn().expect("the stand-in serve must spawn");
        // Drop the guard as compact_job_serve does at the end of every path
        // (and as it does on panic via unwinding): the whole group must die.
        let guard = ServeProcessGuard::new(child, policy_path);
        drop(guard);

        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        let leaf_gone = || {
            let self_alive = std::fs::read_to_string(&self_pid)
                .ok()
                .and_then(|p| p.trim().parse::<i32>().ok())
                .map(|pid| std::path::Path::new(&format!("/proc/{pid}")).exists())
                .unwrap_or(false);
            let child_alive = std::fs::read_to_string(&child_pid)
                .ok()
                .and_then(|p| p.trim().parse::<i32>().ok())
                .map(|pid| std::path::Path::new(&format!("/proc/{pid}")).exists())
                .unwrap_or(false);
            !self_alive && !child_alive
        };
        while !leaf_gone() && std::time::Instant::now() < deadline {
            std::thread::sleep(Duration::from_millis(50));
        }
        assert!(
            leaf_gone(),
            "no process of the serve group may remain after the guard drops: \
             self.pid={} child.pid={}",
            std::fs::read_to_string(&self_pid)
                .unwrap_or_default()
                .trim(),
            std::fs::read_to_string(&child_pid)
                .unwrap_or_default()
                .trim(),
        );
    }

    // ---- job serve discovery (fake /proc tree) ---------------------------

    /// Builds a `/proc`-shaped tree: a run process (pid `run_pid`) with a
    /// child `serve` process (pid `child_pid`) that carries the given
    /// `OPENCODE_PASSWORD`, holds a socket with `inode`, and
    /// `<proc_root>/net/tcp` lists that inode as LISTEN on `port_hex`.
    #[cfg(unix)]
    fn fake_proc_tree(
        root: &Path,
        run_pid: i32,
        child_pid: i32,
        password: Option<&str>,
        inode: Option<u64>,
        port_hex: &str,
    ) {
        for pid in [run_pid, child_pid] {
            std::fs::create_dir_all(root.join(pid.to_string())).unwrap();
        }
        std::fs::write(
            root.join(run_pid.to_string()).join("stat"),
            format!("1 (opencode) S {child_pid} 1 1 0 -1 34\n"),
        )
        .unwrap();
        std::fs::write(
            root.join(child_pid.to_string()).join("stat"),
            format!("2 (opencode serve) S {run_pid} 1 1 0 -1 42\n"),
        )
        .unwrap();
        let mut cmdline = String::new();
        for arg in ["opencode", "serve", "--stdio", "--port", "0"] {
            cmdline.push_str(arg);
            cmdline.push('\0');
        }
        std::fs::write(root.join(child_pid.to_string()).join("cmdline"), cmdline).unwrap();
        let environ = match password {
            Some(pw) => format!("PATH=/usr/bin\0OPENCODE_PASSWORD={pw}\0HOME=/home/u\0"),
            None => "PATH=/usr/bin\0HOME=/home/u\0".to_string(),
        };
        std::fs::write(root.join(child_pid.to_string()).join("environ"), environ).unwrap();
        if let Some(inode) = inode {
            let fd_dir = root.join(child_pid.to_string()).join("fd");
            std::fs::create_dir_all(&fd_dir).unwrap();
            std::os::unix::fs::symlink(format!("socket:[{inode}]").as_str(), fd_dir.join("3"))
                .unwrap();
        }
        if let Some(inode) = inode {
            std::fs::create_dir_all(root.join("net")).unwrap();
            std::fs::write(
                root.join("net").join("tcp"),
                format!(
                    "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n\
                     0: 0100007F:{port_hex} 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1000        0 {inode} 1 0000000000000000 100 0 0 10 0\n"
                ),
            )
            .unwrap();
        }
    }

    #[test]
    fn environ_value_reads_null_separated_entries() {
        let environ = b"A=1\0OPENCODE_PASSWORD=secret-pw\0B=2\0";
        assert_eq!(
            environ_value(environ, "OPENCODE_PASSWORD"),
            Some("secret-pw".to_string())
        );
        assert_eq!(environ_value(environ, "A"), Some("1".to_string()));
        assert_eq!(environ_value(environ, "MISSING"), None);
        // A key that is a prefix of another key must not match it.
        let prefix = b"OPENCODE_PASSWORD_X=other\0OPENCODE_PASSWORD=real\0";
        assert_eq!(
            environ_value(prefix, "OPENCODE_PASSWORD"),
            Some("real".to_string())
        );
    }

    #[cfg(unix)]
    #[test]
    fn child_listen_port_finds_the_listen_socket() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, Some("pw"), Some(424242), "1F91");
        // 0x1F91 = 8081
        assert_eq!(child_listen_port_at(root, 11), Some(8081));
        // A pid with no fd directory has no port.
        assert_eq!(child_listen_port_at(root, 10), None);
    }

    #[cfg(unix)]
    #[test]
    fn child_listen_port_ignores_non_listen_states() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, Some("pw"), Some(424242), "1F91");
        // Rewrite the row as ESTABLISHED (01) instead of LISTEN (0A).
        let tcp = root.join("net").join("tcp");
        let content = std::fs::read_to_string(&tcp).unwrap();
        std::fs::write(tcp, content.replace("0A", "01")).unwrap();
        assert_eq!(child_listen_port_at(root, 11), None);
    }

    #[cfg(unix)]
    #[test]
    fn discover_job_serve_reads_password_and_port_of_the_serve_child() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, Some("job-serve-pw"), Some(424242), "1F91");
        let (port, password) = discover_job_serve_at(root, 10).unwrap();
        assert_eq!(port, 8081);
        assert_eq!(password, "job-serve-pw");
    }

    #[cfg(unix)]
    #[test]
    fn discover_job_serve_looks_through_the_sandbox_processes() {
        // 7 (tracked) -> 8 -> 10 (opencode run) -> 11 (opencode serve)
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, Some("job-serve-pw"), Some(424242), "1F91");
        for (pid, parent) in [(7, 1), (8, 7), (10, 8)] {
            let dir = root.join(pid.to_string());
            std::fs::create_dir_all(&dir).unwrap();
            std::fs::write(
                dir.join("stat"),
                format!("{pid} (kubeadp-agent) S {parent} 1"),
            )
            .unwrap();
        }
        // The wrapper names the whole command and is not the server.
        std::fs::write(
            root.join("8/cmdline"),
            "kubeadp-agent\0sandbox-exec\0--\0opencode\0serve\0",
        )
        .unwrap();
        assert_eq!(
            discover_job_serve_at(root, 7).unwrap(),
            (8081, "job-serve-pw".to_string())
        );
        // The server of another job is not found.
        assert!(discover_job_serve_at(root, 11).is_err());
    }

    #[cfg(unix)]
    #[test]
    fn discover_job_serve_skips_unrelated_children_and_reports_missing() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, Some("pw"), Some(424242), "1F91");
        // The child has no listener yet: discovery reports missing, not a port.
        let tcp = root.join("net").join("tcp");
        std::fs::remove_file(&tcp).unwrap();
        let err = discover_job_serve_at(root, 10).unwrap_err();
        assert!(err.contains("pid 10"), "unexpected error: {err}");
        // A pid with no children at all.
        let err = discover_job_serve_at(root, 999).unwrap_err();
        assert!(err.contains("pid 999"), "unexpected error: {err}");
    }

    #[cfg(unix)]
    #[test]
    fn discover_job_serve_requires_the_password_in_the_child_environ() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        fake_proc_tree(root, 10, 11, None, Some(424242), "1F91");
        assert!(discover_job_serve_at(root, 10).is_err());
    }

    // ---- job conversation endpoints (canned server) ----------------------

    #[test]
    fn job_session_id_reads_the_single_session_of_the_job() {
        let server = canned_server(vec![ok_json(
            r#"{"data":[{"id":"ses_job123","time":{"created":1,"updated":1,"busy":null},"title":"job"}]}"#,
        )]);
        assert_eq!(
            job_session_id(server.port, Some("pw")).unwrap(),
            "ses_job123"
        );
    }

    #[test]
    fn job_session_id_skips_the_conversation_of_a_sub_agent() {
        let server = canned_server(vec![ok_json(
            r#"{"data":[{"id":"ses_child1","parentID":"ses_root1"},{"id":"ses_root1","parentID":null}]}"#,
        )]);
        assert_eq!(
            job_session_id(server.port, Some("pw")).unwrap(),
            "ses_root1"
        );
    }

    #[test]
    fn job_session_id_rejects_an_empty_session_list() {
        let server = canned_server(vec![ok_json(r#"{"data":[]}"#)]);
        let err = job_session_id(server.port, Some("pw")).unwrap_err();
        assert!(err.contains("no session id"), "unexpected error: {err}");
    }

    #[test]
    fn job_message_reports_live_when_the_session_is_busy() {
        let server = canned_server(vec![
            ok_json(r#"{"data":{"ses_busy1":{"type":"busy","time":123}}}"#),
            ok_json(
                r#"{"data":{"id":"msg_m1","type":"synthetic","payload":{},"delivery":"steer"}}"#,
            ),
        ]);
        let delivery = job_message(
            server.port,
            Some("pw"),
            "ses_busy1",
            "msg_m1",
            "fix the thing",
            "job message",
            &serde_json::json!({}),
        )
        .unwrap();
        assert_eq!(delivery, MessageDelivery::Live);
        let seen = server.seen.lock().unwrap();
        assert_eq!(seen[0].0, "GET /api/session/active HTTP/1.1");
        assert_eq!(seen[1].0, "POST /api/session/ses_busy1/synthetic HTTP/1.1");
        let body: serde_json::Value = serde_json::from_str(&seen[1].1).unwrap();
        assert_eq!(body["id"], "msg_m1");
        assert_eq!(body["text"], "fix the thing");
        assert_eq!(body["delivery"], "steer");
    }

    #[test]
    fn job_message_reports_stored_when_the_session_is_idle() {
        let server = canned_server(vec![
            ok_json(r#"{"data":{"ses_idle1":{"type":"idle"}}}"#),
            ok_json(
                r#"{"data":{"id":"msg_m2","type":"synthetic","payload":{},"delivery":"steer"}}"#,
            ),
        ]);
        let delivery = job_message(
            server.port,
            Some("pw"),
            "ses_idle1",
            "msg_m2",
            "later",
            "job message",
            &serde_json::json!({}),
        )
        .unwrap();
        assert_eq!(delivery, MessageDelivery::Stored);
    }

    #[test]
    fn job_message_counts_a_conflict_for_the_same_id_as_delivered() {
        let conflict = "HTTP/1.1 409 Conflict\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"
            .to_string();
        let server = canned_server(vec![ok_json(r#"{"data":{}}"#), conflict]);
        let delivery = job_message(
            server.port,
            None,
            "ses_x1",
            "msg_m3",
            "again",
            "job message",
            &serde_json::json!({}),
        )
        .unwrap();
        assert_eq!(delivery, MessageDelivery::Stored);
    }

    #[test]
    fn job_message_rejects_invalid_ids_and_server_errors() {
        let dead = canned_server(vec![
            ok_json(r#"{"data":{}}"#),
            "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
                .to_string(),
        ]);
        assert!(job_message(
            dead.port,
            None,
            "not-a-session",
            "msg_m4",
            "t",
            "d",
            &serde_json::json!({})
        )
        .is_err());
        assert!(job_message(
            dead.port,
            None,
            "ses_ok1",
            "no-msg-prefix",
            "t",
            "d",
            &serde_json::json!({})
        )
        .is_err());
    }
}

/// Returns `true` when `line` is the stock `opencode serve` warning about a
/// missing `OPENCODE_SERVER_PASSWORD` and no password is configured.
pub fn should_drop_unsecured_server_warning(line: &str, has_password: bool) -> bool {
    !has_password
        && line.trim() == "Warning: OPENCODE_SERVER_PASSWORD is not set; server is unsecured."
}

/// Returns `true` when `line` is the `opencode serve` random-password banner
/// (`server password <random>`) that opencode 2.x prints when started without
/// a configured password. Dropped defensively so credentials never reach
/// session logs or the terminal.
pub fn should_drop_server_password_line(line: &str) -> bool {
    line.trim_start().starts_with("server password ")
}

#[cfg(test)]
mod password_warning_filter_tests {
    use super::should_drop_unsecured_server_warning;

    #[test]
    fn drops_warning_only_when_no_password_configured() {
        let warn = "Warning: OPENCODE_SERVER_PASSWORD is not set; server is unsecured.";
        assert!(should_drop_unsecured_server_warning(warn, false));
        assert!(!should_drop_unsecured_server_warning(warn, true));
        assert!(!should_drop_unsecured_server_warning(
            "listening on 127.0.0.1:4096",
            false
        ));
    }

    #[test]
    fn drops_server_password_banner_line() {
        assert!(super::should_drop_server_password_line(
            "server password abcdef123456\n"
        ));
        assert!(super::should_drop_server_password_line(
            "  server password xyz"
        ));
        assert!(!super::should_drop_server_password_line(
            "listening on 127.0.0.1:4096"
        ));
    }
}
