//! The daemon-side OUTBOUND half of the delivery socket: how the HOST
//! process sends a run's message to the kubeadp server (and lists reachable
//! agents/sessions/jobs) on the run's behalf.
//!
//! # Why this lives in the host, never the sandbox
//!
//! Under the redesigned model (SPEC: "runs never call each other"), a run
//! does NOT hold a server URL, a peer list, or any credential of its own. It
//! writes a `send`/`reply`/`list` request to its per-agent delivery socket;
//! the host process fills in the SENDER (the socket owns the identity, so a
//! run can never send as another run), authenticates to the kubeadp server
//! with the AGENT's own bearer token (the same token the worker/orchestrator
//! already uses for the worker API), and routes the message through the
//! server's central authority (`POST /api/v1/a2a/v1/messages`), which applies
//! A2A policy, stamps the verified sender, and delivers it to the receiving
//! agent over its own worker API (`POST /api/v1/a2a/deliver`, feature
//! `a2a.deliver`).
//!
//! [`OutboundSender`] implements the delivery socket's [`LocalSink`]: it is
//! constructed once by the launcher (which knows whether it is launching a
//! job or a session and what name it has) and handed to the [`DeliverySocket`]
//! via [`DeliverySocket::bind_with_sink`]. The credential and operator URL are
//! read from the HOST environment only and never exported into the sandbox, so
//! a run never sees them.
//!
//! # Error surface
//!
//! The server answers with a stable `{"code","message"}` error envelope. The
//! mapping to the delivery-socket [`SendError`] keeps the server's `code`
//! verbatim (`policy_denied`, `unknown_target`, `duplicate`, `too_large`,
//! `rate_limited`, `target_unreachable`, ...), falling back to a
//! `server_unreachable` for a transport failure so the tool can surface a
//! clear reason (policy denied, unknown target, receiver not reachable, server
//! not reachable). Retrying a `send` with the same `messageId` is safe: the
//! server deduplicates by message id.

use std::sync::OnceLock;

use super::client::{
    A2A_CONNECT_TIMEOUT, A2A_OPERATOR_URL_ENV, A2A_REQUEST_TIMEOUT, A2A_SA_TOKEN_FILE_ENV,
    SA_TOKEN_PATH,
};
use super::local_api::{LocalSink, SendError, SendOutcome};

/// The server route that receives a run's message `POST`ed by its agent
/// (SPEC: `POST /api/v1/a2a/v1/messages`).
pub const MESSAGES_PATH: &str = "/api/v1/a2a/v1/messages";
/// The server route that lists reachable agents, sessions and running jobs
/// (`GET /api/v1/a2a/v1/directory`).
pub const DIRECTORY_PATH: &str = "/api/v1/a2a/v1/directory";
/// The server route that authorizes and fulfils a run's read of a job
/// worktree (`POST /api/v1/a2a/v1/read`). The server applies the A2A
/// `read-task` policy, audits the read, and calls the target agent's worker.
pub const READ_PATH: &str = "/api/v1/a2a/v1/read";

/// The kind of the socket owner stamped as the message sender.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum SenderKind {
    /// A job (`spec.role: worker` -- an `AgentRun`).
    Job,
    /// A session on an orchestrator agent (`AgentSession`).
    Session,
}

impl SenderKind {
    fn as_str(self) -> &'static str {
        match self {
            SenderKind::Job => "job",
            SenderKind::Session => "session",
        }
    }
}

/// The source of the agent's own bearer token. ServiceAccount tokens are
/// short-lived and replaced roughly hourly, so when the token comes from a
/// file it is re-read on EVERY request (never cached in memory), while an
/// explicit literal token (tests) stays fixed.
#[derive(Clone)]
enum TokenSource {
    /// A fixed token value (used by tests that construct a sender directly).
    Literal(String),
    /// A path whose contents are re-read on every request.
    File(String),
}

/// The daemon-side [`LocalSink`] that routes a run's outbound message to the
/// kubeadp server with the agent's own token. Constructed by the launcher in
/// the HOST process; never serialized into or reachable from a sandbox.
pub struct OutboundSender {
    /// The kubeadp server base URL (no trailing slash).
    base_url: String,
    /// The source of the agent's OWN bearer token (the same one the
    /// worker/orchestrator uses for the worker API). Held only in the host
    /// process; a file-backed token is re-read on every request so a rotated
    /// token keeps working.
    token: TokenSource,
    /// The socket owner's kind (`job` | `session`).
    kind: SenderKind,
    /// The socket owner's name (the Job or AgentSession object name).
    name: String,
}

impl OutboundSender {
    /// Builds a sender from an explicit server base URL and token (used by
    /// tests). The `kind`/`name` identify the socket owner, stamped as the
    /// message sender.
    pub fn new(
        base_url: impl Into<String>,
        token: impl Into<String>,
        kind: SenderKind,
        name: impl Into<String>,
    ) -> Self {
        Self {
            base_url: base_url.into().trim_end_matches('/').to_string(),
            token: TokenSource::Literal(token.into()),
            kind,
            name: name.into(),
        }
    }

    /// Resolves the server URL (`KUBEADP_A2A_OPERATOR_URL`) and the agent's own
    /// token from the host environment: `KUBEADP_A2A_SA_TOKEN_FILE`, or else the
    /// projected ServiceAccount token of the pod. The token file is read again
    /// for every request, so a rotated token keeps working. Returns `None` when
    /// the URL is missing or the token is unreadable; the delivery socket then
    /// receives but cannot send.
    pub fn from_env(kind: SenderKind, name: &str) -> Option<Self> {
        let base_url = std::env::var(A2A_OPERATOR_URL_ENV)
            .ok()
            .map(|u| u.trim().trim_end_matches('/').to_string())
            .filter(|u| !u.is_empty())?;
        let path = Self::token_path();
        // Read once at construction to fail closed when nothing can ever be sent.
        if !Self::read_token(&path)?.is_empty() {
            return Some(Self {
                base_url,
                token: TokenSource::File(path),
                kind,
                name: name.into(),
            });
        }
        None
    }

    /// Resolves the token-file path: `KUBEADP_A2A_SA_TOKEN_FILE` else the pod's
    /// projected ServiceAccount token path.
    fn token_path() -> String {
        std::env::var(A2A_SA_TOKEN_FILE_ENV)
            .ok()
            .map(|p| p.trim().to_string())
            .filter(|p| !p.is_empty())
            .unwrap_or_else(|| SA_TOKEN_PATH.to_string())
    }

    /// Reads the bearer token from a file path, trimming and ignoring empty
    /// answers. `None` when the file is unreadable or blank (fail closed).
    fn read_token(path: &str) -> Option<String> {
        std::fs::read_to_string(path)
            .ok()
            .map(|t| t.trim().to_string())
            .filter(|t| !t.is_empty())
    }

    /// The current bearer token to present on THIS request. For a file-backed
    /// source the file is re-read every call (rotated tokens keep working); a
    /// literal token is returned as-is. `None` if unreadable/blank -> the
    /// request fails closed with an authentication error.
    fn current_token(&self) -> Option<String> {
        match &self.token {
            TokenSource::Literal(t) => Some(t.clone()),
            TokenSource::File(path) => Self::read_token(path),
        }
    }

    /// The shared blocking HTTP client (built once; the sender runs on the
    /// host's per-connection delivery socket threads).
    fn http_client() -> Option<&'static reqwest::blocking::Client> {
        static CLIENT: OnceLock<Option<reqwest::blocking::Client>> = OnceLock::new();
        CLIENT
            .get_or_init(|| {
                reqwest::blocking::Client::builder()
                    .connect_timeout(A2A_CONNECT_TIMEOUT)
                    .timeout(A2A_REQUEST_TIMEOUT)
                    .build()
                    .ok()
            })
            .as_ref()
    }

    /// Builds the `from` object the server validates: the socket owner's
    /// kind + name only. The run names the TARGET; the sender is always the
    /// host's own identity (a run can never send as another run).
    fn sender_identity(&self) -> serde_json::Value {
        serde_json::json!({ "kind": self.kind.as_str(), "name": self.name })
    }
}

/// Maps one server error status + optional body to a [`SendError`], preferring
/// the server-provided `code`/`message` and falling back to the status code.
fn map_error(status: u16, body: &str) -> SendError {
    // Prefer the server's stable error envelope {"code","message"}.
    if let Ok(value) = serde_json::from_str::<serde_json::Value>(body) {
        if let Some(code) = value.get("code").and_then(|c| c.as_str()) {
            if !code.is_empty() {
                let message = value
                    .get("message")
                    .and_then(|m| m.as_str())
                    .unwrap_or_default()
                    .to_string();
                return SendError::new(code.to_string(), message);
            }
        }
    }
    let fallback = match status {
        403 => "policy_denied",
        404 => "unknown_target",
        409 => "duplicate",
        413 => "too_large",
        429 => "rate_limited",
        503 => "target_unreachable",
        _ => "request_failed",
    };
    SendError::new(
        fallback,
        format!("the kubeadp server answered HTTP {status}"),
    )
}

/// The body shape the server expects for a run's message (SPEC contract).
/// `to` is passed through from the run's target; `from`/`hop` are the host's.
fn send_body(
    self_obj: &serde_json::Value,
    target: &serde_json::Value,
    context_id: Option<&str>,
    text: &str,
    message_id: &str,
    hop: u32,
) -> serde_json::Value {
    // Normalize the target: accept either a flat object or a `{"kind","name"}`
    // reference, keeping any namespace/agent fields the run supplied.
    let mut to = match target.as_object() {
        Some(map) => map.clone(),
        None => {
            let mut m = serde_json::Map::new();
            if let Some(s) = target.as_str() {
                m.insert("name".to_string(), serde_json::Value::String(s.to_string()));
            }
            m
        }
    };
    // The target must carry at least a `name` (the kind defaults to `job` when
    // the run did not disambiguate; the server resolves the rest).
    if !to.contains_key("name") {
        to.insert("name".to_string(), serde_json::Value::String(String::new()));
    }
    if !to.contains_key("kind") {
        to.insert(
            "kind".to_string(),
            serde_json::Value::String("job".to_string()),
        );
    }
    serde_json::json!({
        "messageId": message_id,
        "from": self_obj,
        "to": to,
        "contextId": context_id,
        "text": text,
        "hop": hop,
    })
}

impl LocalSink for OutboundSender {
    fn send(
        &self,
        target: &serde_json::Value,
        context_id: Option<&str>,
        text: &str,
        message_id: &str,
        hop: u32,
    ) -> Result<SendOutcome, SendError> {
        // The daemon fills the sender from the socket context and computes the
        // hop; the OutboundSender was constructed with the host identity, so
        // only `to`/`hop` come from the caller (see LocalSink).
        let self_obj = self.sender_identity();
        let body = send_body(&self_obj, target, context_id, text, message_id, hop);
        let url = format!("{}{}", self.base_url, MESSAGES_PATH);
        let client = Self::http_client()
            .ok_or_else(|| SendError::new("server_unreachable", "no HTTP client available"))?;
        let token = self.current_token().ok_or_else(|| {
            SendError::new(
                "server_unreachable",
                "cannot read the agent's token for this request",
            )
        })?;
        let body_bytes = serde_json::to_vec(&body).map_err(|e| {
            SendError::new("invalid", format!("failed to serialize the message: {e}"))
        })?;
        let resp = match client
            .post(&url)
            .header("content-type", "application/json")
            .bearer_auth(&token)
            .body(body_bytes)
            .send()
        {
            Ok(r) => r,
            Err(e) => {
                return Err(SendError::new(
                    "server_unreachable",
                    format!("the kubeadp server at {url} is not reachable: {e}"),
                ));
            }
        };
        let status = resp.status().as_u16();
        let text = resp.text().unwrap_or_default();
        if !(200..300).contains(&status) {
            return Err(map_error(status, &text));
        }
        // 2xx: {"delivered":bool,"delivery":"queued"|"injected"}
        let delivery = serde_json::from_str::<serde_json::Value>(&text)
            .ok()
            .and_then(|v| {
                v.get("delivery")
                    .and_then(|d| d.as_str())
                    .map(str::to_string)
            })
            .unwrap_or_else(|| "queued".to_string());
        Ok(SendOutcome { delivery })
    }

    fn list(&self) -> Result<Vec<String>, SendError> {
        let url = format!("{}{}", self.base_url, DIRECTORY_PATH);
        let client = Self::http_client()
            .ok_or_else(|| SendError::new("server_unreachable", "no HTTP client available"))?;
        let token = self.current_token().ok_or_else(|| {
            SendError::new(
                "server_unreachable",
                "cannot read the agent's token for this request",
            )
        })?;
        let resp = match client.get(&url).bearer_auth(&token).send() {
            Ok(r) => r,
            Err(e) => {
                return Err(SendError::new(
                    "server_unreachable",
                    format!("the kubeadp server at {url} is not reachable: {e}"),
                ));
            }
        };
        let status = resp.status().as_u16();
        let text = resp.text().unwrap_or_default();
        if !(200..300).contains(&status) {
            return Err(map_error(status, &text));
        }
        let json = serde_json::from_str::<serde_json::Value>(&text)
            .map_err(|e| SendError::new("invalid", format!("invalid directory response: {e}")))?;
        let items = json
            .get("entries")
            .and_then(|e| e.as_array())
            .cloned()
            .unwrap_or_default();
        let mut lines = Vec::with_capacity(items.len());
        for entry in items {
            let ns = entry
                .get("namespace")
                .and_then(|v| v.as_str())
                .unwrap_or_default()
                .to_string();
            let name = entry
                .get("name")
                .and_then(|v| v.as_str())
                .unwrap_or_default()
                .to_string();
            if name.is_empty() {
                continue;
            }
            // The agent hosting the entry: for a session/job the directory
            // carries the hosting agent name; for an agent entry it is the
            // entry itself.
            let agent = entry
                .get("agent")
                .and_then(|v| v.as_str())
                .filter(|a| !a.is_empty())
                .unwrap_or(&name);
            let kind = entry
                .get("kind")
                .and_then(|v| v.as_str())
                .filter(|k| !k.is_empty())
                .unwrap_or("agent");
            let state = entry
                .get("state")
                .and_then(|v| v.as_str())
                .filter(|s| !s.is_empty())
                .unwrap_or("running");
            // Sessions and running jobs only: the server cannot deliver to an
            // agent as such, and a finished job is no longer reachable. Skip
            // entries matching this sink's own run, which cannot deliver to
            // itself.
            if kind == "agent" {
                continue;
            }
            if state == "completed" || state == "failed" {
                continue;
            }
            if kind == self.kind.as_str() && name == self.name {
                continue;
            }
            // One line per reachable session/job so a run can copy a target:
            // "{namespace}/{agent}/{kind}/{name} {state}".
            let line = format!("{ns}/{agent}/{kind}/{name} {state}");
            lines.push(line);
        }
        lines.sort();
        Ok(lines)
    }

    /// Forwards a job-worktree read to the kubeadp server, which applies the
    /// A2A `read-task` policy, audits the read, and fulfils it on the target
    /// agent's worker. `address` is the full `namespace/agent/kind/name`
    /// address of the target job (the same address the message tools take).
    fn files(&self, address: &str, path: Option<&str>) -> Result<serde_json::Value, SendError> {
        self.read_forward(address, "files", path, &[])
    }

    fn cat(&self, address: &str, path: &str) -> Result<serde_json::Value, SendError> {
        self.read_forward(address, "cat", Some(path), &[])
    }

    fn fetch(&self, address: &str, paths: &[String]) -> Result<serde_json::Value, SendError> {
        self.read_forward(address, "fetch", None, paths)
    }
}

impl OutboundSender {
    /// The shared `files`/`cat`/`fetch` forwarder: builds the server read
    /// request from a full target address and posts it to [`READ_PATH`],
    /// returning the server's computed `content`. The sender is always this
    /// host's own identity; a run never supplies it.
    fn read_forward(
        &self,
        address: &str,
        operation: &str,
        path: Option<&str>,
        paths: &[String],
    ) -> Result<serde_json::Value, SendError> {
        let target = split_address(address)?;
        let mut body = serde_json::json!({
            "from": self.sender_identity(),
            "target": target,
            "operation": operation,
        });
        if let Some(p) = path {
            body["path"] = serde_json::Value::String(p.to_string());
        }
        if !paths.is_empty() {
            body["paths"] = serde_json::Value::Array(
                paths
                    .iter()
                    .map(|p| serde_json::Value::String(p.clone()))
                    .collect(),
            );
        }
        let url = format!("{}{}", self.base_url, READ_PATH);
        let client = Self::http_client()
            .ok_or_else(|| SendError::new("server_unreachable", "no HTTP client available"))?;
        let token = self.current_token().ok_or_else(|| {
            SendError::new(
                "server_unreachable",
                "cannot read the agent's token for this request",
            )
        })?;
        let body_bytes = serde_json::to_vec(&body).map_err(|e| {
            SendError::new(
                "invalid",
                format!("failed to serialize the read request: {e}"),
            )
        })?;
        let resp = match client
            .post(&url)
            .header("content-type", "application/json")
            .bearer_auth(&token)
            .body(body_bytes)
            .send()
        {
            Ok(r) => r,
            Err(e) => {
                return Err(SendError::new(
                    "server_unreachable",
                    format!("the kubeadp server at {url} is not reachable: {e}"),
                ));
            }
        };
        let status = resp.status().as_u16();
        // Bound the HTTP response body before parsing so an oversized peer
        // archive cannot exhaust memory before extract_tar_safely runs.
        const MAX_READ_RESPONSE_BYTES: usize = 16 * 1024 * 1024;
        let mut raw = Vec::new();
        use std::io::Read;
        if let Err(e) = resp
            .take((MAX_READ_RESPONSE_BYTES + 1) as u64)
            .read_to_end(&mut raw)
        {
            return Err(SendError::new(
                "invalid",
                format!("failed to read response body: {e}"),
            ));
        }
        if raw.len() > MAX_READ_RESPONSE_BYTES {
            return Err(SendError::new(
                "archive_too_large",
                format!("read response exceeds cap ({MAX_READ_RESPONSE_BYTES} bytes)"),
            ));
        }
        let text = String::from_utf8_lossy(&raw);
        if !(200..300).contains(&status) {
            return Err(map_error(status, &text));
        }
        let json = serde_json::from_str::<serde_json::Value>(&text)
            .map_err(|e| SendError::new("invalid", format!("invalid read response: {e}")))?;
        json.get("content")
            .cloned()
            .ok_or_else(|| SendError::new("invalid", "the server read response had no content"))
    }
}

/// Parses a full `namespace/agent/kind/name` address into the object the
/// server `read` route expects. Only `job` targets are readable (a run reads a
/// job's worktree); anything else is refused with a clear error.
fn split_address(address: &str) -> Result<serde_json::Value, SendError> {
    let parts: Vec<&str> = address.split('/').collect();
    if parts.len() != 4 {
        return Err(SendError::new(
            "invalid_address",
            format!(
                "a job read target must be a full address `namespace/agent/kind/name`, got {address:?}"
            ),
        ));
    }
    let kind = parts[2];
    if kind != "job" {
        return Err(SendError::new(
            "invalid_address",
            format!("only a `job` target can be read (got kind `{kind}`)"),
        ));
    }
    Ok(serde_json::json!({
        "namespace": parts[0],
        "agent": parts[1],
        "kind": kind,
        "name": parts[3],
    }))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Read as _, Write};
    use std::sync::{Arc, Mutex};

    fn tempdir() -> std::path::PathBuf {
        static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
        let dir = std::env::temp_dir().join(format!(
            "a2a-outbound-test-{}-{}-{}",
            std::process::id(),
            super::super::inbox::now_unix(),
            NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
        ));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn find(hay: &[u8], needle: &[u8]) -> Option<usize> {
        hay.windows(needle.len()).position(|w| w == needle)
    }

    /// Reads one full HTTP request (headers + Content-Length body).
    fn read_request(stream: &mut std::net::TcpStream) -> Option<String> {
        let mut buf = Vec::new();
        let mut chunk = [0u8; 4096];
        loop {
            if let Some(pos) = find(&buf, b"\r\n\r\n") {
                let head = String::from_utf8_lossy(&buf[..pos]).to_string();
                let clen = head
                    .lines()
                    .find_map(|l| {
                        let (k, v) = l.split_once(':')?;
                        if k.trim().eq_ignore_ascii_case("content-length") {
                            v.trim().parse::<usize>().ok()
                        } else {
                            None
                        }
                    })
                    .unwrap_or(0);
                let total = pos + 4 + clen;
                while buf.len() < total {
                    let n = stream.read(&mut chunk).ok()?;
                    if n == 0 {
                        break;
                    }
                    buf.extend_from_slice(&chunk[..n]);
                }
                return Some(String::from_utf8_lossy(&buf[..total]).to_string());
            }
            let n = stream.read(&mut chunk).ok()?;
            if n == 0 {
                return None;
            }
            buf.extend_from_slice(&chunk[..n]);
        }
    }

    enum Answer {
        Ok,
        Status(u16, &'static str),
    }

    /// A fake kubeadp server: records every request and answers with the
    /// given response for ANY path.
    fn fake_server(an: Answer) -> (String, Arc<Mutex<Vec<String>>>) {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let requests = Arc::new(Mutex::new(Vec::new()));
        let requests_cl = requests.clone();
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let mut stream = match stream {
                    Ok(s) => s,
                    Err(_) => break,
                };
                let requests = requests_cl.clone();
                let an = match &an {
                    Answer::Ok => Answer::Ok,
                    Answer::Status(s, b) => Answer::Status(*s, b),
                };
                std::thread::spawn(move || {
                    if let Some(req) = read_request(&mut stream) {
                        requests.lock().unwrap().push(req);
                    }
                    let (status, body) = match an {
                        Answer::Ok => (200u16, r#"{"delivered":true,"delivery":"queued"}"#),
                        Answer::Status(s, b) => (s, b),
                    };
                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    let _ = stream.flush();
                });
            }
        });
        (format!("http://{addr}"), requests)
    }

    #[test]
    fn send_posts_to_the_server_with_the_agents_own_token_and_a_stamped_sender() {
        let (base, requests) = fake_server(Answer::Ok);
        let sink = OutboundSender::new(base, "agent-token", SenderKind::Job, "job-abc");
        let target = serde_json::json!({
            "namespace": "default",
            "agent": "other-agent",
            "kind": "job",
            "name": "job-xyz",
        });
        let out = sink
            .send(&target, Some("ctx-1"), "hello from abc", "m-1", 0)
            .unwrap();
        assert_eq!(out.delivery, "queued");

        let req = requests.lock().unwrap();
        assert_eq!(req.len(), 1);
        assert!(req[0].starts_with("POST /api/v1/a2a/v1/messages "));
        assert!(
            req[0].contains("authorization: Bearer agent-token"),
            "the agent's own token: {}",
            req[0]
        );
        // The sender is stamped from the socket owner, NOT the client's
        // `sender="job/ignored-by-client"` claim.
        assert!(
            req[0].contains("\"from\":{\"kind\":\"job\",\"name\":\"job-abc\"}"),
            "stamped sender: {}",
            req[0]
        );
        assert!(
            req[0].contains("\"to\":{\"namespace\":\"default\",\"agent\":\"other-agent\",\"kind\":\"job\",\"name\":\"job-xyz\"}"),
            "target: {}",
            req[0]
        );
        assert!(req[0].contains("\"messageId\":\"m-1\""));
        assert!(req[0].contains("\"contextId\":\"ctx-1\""));
        assert!(req[0].contains("\"text\":\"hello from abc\""));
    }

    #[test]
    fn a_session_uses_its_own_identity() {
        let (base, requests) = fake_server(Answer::Ok);
        let sink = OutboundSender::new(base, "t", SenderKind::Session, "sess-1");
        let target = serde_json::json!({"kind":"job","name":"job-x"});
        sink.send(&target, None, "hi", "m-2", 0).unwrap();
        let req = requests.lock().unwrap();
        assert!(
            req[0].contains("\"from\":{\"kind\":\"session\",\"name\":\"sess-1\"}"),
            "session identity: {}",
            req[0]
        );
    }

    #[test]
    fn server_errors_are_mapped_to_stable_codes() {
        // policy_denied (403)
        let (base, _) = fake_server(Answer::Status(
            403,
            r#"{"code":"policy_denied","message":"rule R42 denies"}"#,
        ));
        let sink = OutboundSender::new(base, "t", SenderKind::Job, "j1");
        let target = serde_json::json!({"kind":"job","name":"j2"});
        let err = sink.send(&target, None, "x", "m", 0).unwrap_err();
        assert_eq!(err.code, "policy_denied");
        assert!(err.message.contains("R42"), "message: {}", err.message);

        // unknown_target (404)
        let (base, _) = fake_server(Answer::Status(
            404,
            r#"{"code":"unknown_target","message":"no agent named x"}"#,
        ));
        let sink = OutboundSender::new(base, "t", SenderKind::Job, "j1");
        let err = sink.send(&target, None, "x", "m", 0).unwrap_err();
        assert_eq!(err.code, "unknown_target");

        // duplicate (409)
        let (base, _) = fake_server(Answer::Status(
            409,
            r#"{"code":"duplicate","message":"already seen m"}"#,
        ));
        let sink = OutboundSender::new(base, "t", SenderKind::Job, "j1");
        let err = sink.send(&target, None, "x", "m", 0).unwrap_err();
        assert_eq!(err.code, "duplicate");

        // target_unreachable (503)
        let (base, _) = fake_server(Answer::Status(
            503,
            r#"{"code":"target_unreachable","message":"receiver down"}"#,
        ));
        let sink = OutboundSender::new(base, "t", SenderKind::Job, "j1");
        let err = sink.send(&target, None, "x", "m", 0).unwrap_err();
        assert_eq!(err.code, "target_unreachable");
    }

    #[test]
    fn a_transport_failure_is_server_unreachable() {
        // A base URL pointing at a closed port: the POST cannot connect.
        let sink = OutboundSender::new("http://127.0.0.1:1", "t", SenderKind::Job, "j1");
        let target = serde_json::json!({"kind":"job","name":"j2"});
        let err = sink.send(&target, None, "x", "m", 0).unwrap_err();
        assert_eq!(err.code, "server_unreachable");
    }

    #[test]
    fn list_returns_one_compact_reachable_address_per_directory_entry() {
        let (base, requests) = fake_server(Answer::Status(
            200,
            r#"{"entries":[
                {"kind":"agent","namespace":"default","name":"alpha"},
                {"kind":"session","namespace":"default","agent":"orch","name":"sess-a"},
                {"kind":"job","namespace":"default","agent":"alpha","name":"job-b","state":"queued"},
                {"kind":"job","namespace":"default","agent":"alpha","name":"job-done","state":"completed"},
                {"kind":"job","namespace":"default","agent":"alpha","name":"job-self","state":"running"}
            ]}"#,
        ));
        // The sink is the running job `job-self`; it must not list itself.
        let sink = OutboundSender::new(base, "t", SenderKind::Job, "job-self");
        let lines = sink.list().unwrap();
        // The agent entry (kind=agent), the finished job (completed) and the
        // caller itself (job-self) are all skipped.
        assert_eq!(lines.len(), 2);
        assert!(lines.contains(&"default/orch/session/sess-a running".to_string()));
        assert!(lines.contains(&"default/alpha/job/job-b queued".to_string()));
        // A `GET` was issued against the directory path.
        assert!(requests.lock().unwrap()[0].starts_with("GET /api/v1/a2a/v1/directory "));
    }

    #[test]
    fn no_token_and_no_operator_url_fail_closed_at_construction() {
        // Point the token file at a nonexistent path and clear the operator
        // URL: from_env returns None (no outbound capability), never a token
        // leak or an unauthenticated send.
        let dir = tempdir();
        let _g = crate::test_env_lock();
        std::env::set_var(
            A2A_SA_TOKEN_FILE_ENV,
            dir.join("no-such-token").display().to_string(),
        );
        std::env::remove_var(A2A_OPERATOR_URL_ENV);
        assert!(OutboundSender::from_env(SenderKind::Job, "j1").is_none());
        std::env::remove_var(A2A_SA_TOKEN_FILE_ENV);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn a_token_file_is_trimmed_and_a_blank_one_is_no_token() {
        let dir = tempdir();
        let token_file = dir.join("token").display().to_string();
        std::fs::write(&token_file, "  my-token  \n").unwrap();
        assert_eq!(
            OutboundSender::read_token(&token_file).as_deref(),
            Some("my-token")
        );
        std::fs::write(&token_file, "   ").unwrap();
        assert!(OutboundSender::read_token(&token_file).is_none());
        std::fs::remove_dir_all(&dir).ok();
    }
}
