//! The wire protocol of the per-agent A2A delivery socket (design
//! stream 3 C4b, SPEC §6.9 / §7.14): a JSON-over-UnixStream request/response
//! API through which the SANDBOXED receive side (`a2a-hook`, `mcp-a2a`,
//! separate processes with NO database grant) reaches its run's inbox, just
//! as the pod-local HTTP API does today but over a per-agent Unix socket that
//! is reachable in EVERY network mode (`host` and `relay` alike -- a pathname
//! socket is not namespaced by a loopback-only netns, so the relay of §6.9
//! has no effect on it). The host process owns the shared database and serves
//! this socket; the socket addresses ONE agent's inbox and nothing else.
//!
//! # Framing
//!
//! Each message is a single line: one JSON object serialized compactly
//! (`serde_json::to_string` never emits a raw newline inside a string --
//! control characters are JSON-escaped), terminated by `\n`. A reader never
//! has to disambiguate framing from content. A request line is bounded
//! ([`MAX_REQUEST_BYTES`]); a client that exceeds it or sends bytes that are
//! not valid UTF-8/JSON fails closed with a clear error response.
//!
//! # Value-level protocol (mirrors the pod-local HTTP API of §7.14)
//!
//! Request (one `method`, plus the optional arguments that method uses):
//!
//! ```text
//! {"method":"peek"}
//! {"method":"claim","max_bytes":<optional>}
//! {"method":"drain","channel":"<name>","max_bytes":<optional>}
//! {"method":"ack","message_id":"<id>","channel":"<name>"}
//! {"method":"send","target":{...},"text":"<text>","context_id":<optional>}
//! {"method":"files","job":"<job_id>","path":<optional>}
//! {"method":"cat","job":"<job_id>","path":"<path>"}
//! {"method":"fetch","job":"<job_id>","paths":<optional>}
//! {"method":"memory_turn_start","turn_key":<optional>,"text":"<user text>"}
//! {"method":"memory_turn_end","turn_key":<optional>,"text":"<assistant text>"}
//! {"method":"memory_compact"}
//! ```
//!
//! Response:
//!
//! ```text
//! {"ok":true,"messages":[...],"count":<n>}        // peek / claim / drain
//! {"ok":true,"marked":<bool>}                     // ack
//! {"ok":true,"delivered":<bool>,"delivery":"<s>"} // send / reply
//! {"ok":true,"entries":[...]}                     // list
//! {"ok":true,"content":{...}}                     // files / cat / fetch
//! {"ok":true}                                     // memory_turn_start / memory_turn_end / memory_compact
//! {"ok":false,"error":"<reason>"}                 // unknown method / bad args
//! ```
//!
//! - `peek` -- reports the pending messages a `claim` would return WITHOUT
//!   claiming or acknowledging (the sandboxed `wait_message` polls it).
//! - `claim` -- claims (LEASES, [`CLAIM_LEASE_SECS`]) the oldest pending
//!   messages up to the byte budget; the caller must `ack` each one it
//!   actually delivers.
//! - `drain` -- claim + `ack` (through `channel`) in one round trip: the
//!   messages returned are exactly the ones this call acknowledged (the
//!   injection is the acknowledgement, §7.14).
//! - `ack` -- the idempotent acknowledgement (`Ok(false)` when the message
//!   was already injected or is unknown -- a no-op).
//!
//! The byte budget counts the framed text plus one separator (`\n\n`,
//! 2 bytes) between messages, matching [`crate::core::a2a::inbox::Inbox`]'s
//! own budget accounting, so a `drain` never marks a message it could not
//! also return.
//!
//! # Isolation
//!
//! There is no bearer token and no run selection here: the socket lives in a
//! 0700 owner-checked per-agent directory ([`crate::core::a2a::delivery_sock`]),
//! only the addressing agent can reach it (its sandbox grants exactly its own
//! socket path, never a sibling's, R12), and the server is bound to ONE
//! inbox chosen by the launcher at bind time. The content of a message is
//! still untrusted DATA (framed by the ingress) and the client's request
//! values are bounded, but no client-selected path ever addresses a database:
//! the store is fixed at bind.

use std::io::{Read, Write};
use std::os::unix::net::UnixStream;

use serde::{Deserialize, Serialize};

use super::http::ClaimedMessage;
use super::inbox::{Inbox, QueuedMessage};

/// Upper bound of one request line, large enough to carry a JSON-escaped
/// maximum-length hook text payload ([`MAX_HOOK_TEXT_CHARS`]) and small enough
/// that a broken client cannot make the server buffer unbounded data.
pub const MAX_REQUEST_BYTES: usize = 512 * 1024;

/// Maximum number of Unicode scalar values accepted for a single memory turn
/// text payload on the delivery socket.
pub const MAX_MEMORY_TEXT_CHARS: usize = 64 * 1024;

/// The method names of the delivery socket protocol (§7.14).
pub const METH_PEEK: &str = "peek";
pub const METH_CLAIM: &str = "claim";
pub const METH_DRAIN: &str = "drain";
pub const METH_ACK: &str = "ack";
/// `send` -- route an OUTBOUND message from this run to a target through the
/// kubeadp server on the run's behalf. The run cannot name its own sender:
/// the daemon fills the sender from the socket context and ignores any
/// client-supplied `sender` field (a run can never send as another run).
pub const METH_SEND: &str = "send";
/// `reply` -- like [`METH_SEND`] but addressed back to the sender of a
/// message this run received (same server-routed path, reply semantics).
pub const METH_REPLY: &str = "reply";
/// `list` -- one compact line per reachable agent, session and running job
/// (resolved by the daemon against the server directory, never by the run).
pub const METH_LIST: &str = "list";
/// `files` -- list the files of a job worktree. The daemon forwards the read
/// to the kubeadp server (which applies `read-task` policy, audits it, and
/// serves it from the target job's worktree).
pub const METH_FILES: &str = "files";
/// `cat` -- read a file of a job worktree. Bounded by the same size cap as the
/// HTTP route; the daemon forwards the read to the server.
pub const METH_CAT: &str = "cat";
/// `fetch` -- build a read-only tar of a job worktree (or selected paths). The
/// response carries the archive content (bounded by the same cap as the HTTP
/// route) and the tool writes it out; the host never writes into a run's
/// directory. The daemon forwards the read to the server.
pub const METH_FETCH: &str = "fetch";
/// `memory_turn_start` -- record the user text of a session turn in the host's
/// open segment. Sessions never recall memory for themselves; the host supplies
/// run identity, bank, URL and API key, and the request may never choose a bank.
pub const METH_MEMORY_TURN_START: &str = "memory_turn_start";
/// `memory_turn_end` -- record the final assistant answer for a session turn in
/// the host's open segment and flush when due.
pub const METH_MEMORY_TURN_END: &str = "memory_turn_end";
/// `memory_compact` -- the run has compacted the session's conversation and asks
/// the host's [`LocalMemorySink`] to finalise session memory: enqueue and close
/// the still-open segment (keeping it under the stable `<session>:<segment>`
/// document id) and clear the injected-memory IDs, exactly once.
pub const METH_MEMORY_COMPACT: &str = "memory_compact";

/// One request on the delivery socket.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct LocalRequest {
    /// The method: `peek`, `claim`, `drain` or `ack`.
    pub method: String,
    /// Optional byte budget (like `drain_capped`); counts the framed text
    /// plus one separator between messages. Omitted = drain everything.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub max_bytes: Option<usize>,
    /// The injection channel (`drain` and `ack`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub channel: Option<String>,
    /// The message id to acknowledge (`ack`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub message_id: Option<String>,
    /// The target of a `send`/`reply`: `{namespace, agent, kind, name}`.
    /// The run names the TARGET; the daemon stamps the SENDER.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub target: Option<serde_json::Value>,
    /// A client-supplied sender of a `send`. The daemon ALWAYS ignores it (the
    /// socket address's owner is the sender); accepted only so a run that
    /// copies its received sender is not rejected for trying.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub from: Option<serde_json::Value>,
    /// The context id and text of a `send`/`reply`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub context_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub text: Option<String>,
    /// The job id whose worktree a `files`/`cat`/`fetch` reads (THIS agent
    /// only). Absent/other-agent jobs and session hosts are refused.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job: Option<String>,
    /// The relative worktree path of a `files`/`cat` (`None`/`.`) for `files`
    /// means the worktree root.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub path: Option<String>,
    /// The relative worktree paths of a `fetch` (empty = the whole worktree).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub paths: Option<Vec<String>>,
    /// Optional deduplication key for `memory_turn_start` / `memory_turn_end`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub turn_key: Option<String>,
}

impl LocalRequest {
    /// A build-with-defaults helper for the receive side and tests.
    pub fn new(method: impl Into<String>) -> Self {
        Self {
            method: method.into(),
            max_bytes: None,
            channel: None,
            message_id: None,
            target: None,
            from: None,
            context_id: None,
            text: None,
            job: None,
            path: None,
            paths: None,
            turn_key: None,
        }
    }
}

/// The response to one delivery-socket request. The `ok`/`error` shape makes
/// the receive side fail closed on a bad answer exactly like the HTTP API.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LocalResponse {
    pub ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub messages: Option<Vec<ClaimedMessage>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub count: Option<usize>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub marked: Option<bool>,
    /// `send`/`reply`: whether the message was delivered end-to-end
    /// (when `delivery` is `injected`).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub delivered: Option<bool>,
    /// `send`/`reply`: the delivery sink status (`queued` | `injected`).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub delivery: Option<String>,
    /// `list`: one compact line per reachable agent, session and running job.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub entries: Option<Vec<String>>,
    /// `files`/`cat`/`fetch`: the content the host served (a JSON payload; a
    /// `fetch` carries the archive content). Bounded by the same size caps as
    /// the HTTP routes.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub content: Option<serde_json::Value>,
}

impl LocalResponse {
    fn ok_messages(messages: Vec<ClaimedMessage>) -> Self {
        let count = messages.len();
        Self {
            ok: true,
            error: None,
            messages: Some(messages),
            count: Some(count),
            marked: None,
            delivered: None,
            delivery: None,
            entries: None,
            content: None,
        }
    }

    fn ok_marked(marked: bool) -> Self {
        Self {
            ok: true,
            error: None,
            messages: None,
            count: None,
            marked: Some(marked),
            delivered: None,
            delivery: None,
            entries: None,
            content: None,
        }
    }

    fn ok_sent(delivered: bool, delivery: String) -> Self {
        Self {
            ok: true,
            error: None,
            messages: None,
            count: None,
            marked: None,
            delivered: Some(delivered),
            delivery: Some(delivery),
            entries: None,
            content: None,
        }
    }

    fn ok_list(entries: Vec<String>) -> Self {
        Self {
            ok: true,
            error: None,
            messages: None,
            count: None,
            marked: None,
            delivered: None,
            delivery: None,
            entries: Some(entries),
            content: None,
        }
    }

    fn ok_content(content: serde_json::Value) -> Self {
        Self {
            ok: true,
            error: None,
            messages: None,
            count: None,
            marked: None,
            delivered: None,
            delivery: None,
            entries: None,
            content: Some(content),
        }
    }

    fn ok() -> Self {
        Self {
            ok: true,
            error: None,
            messages: None,
            count: None,
            marked: None,
            delivered: None,
            delivery: None,
            entries: None,
            content: None,
        }
    }

    /// A bad request (unknown method, missing/invalid arguments): a clear
    /// fail-closed error, never a guessed answer.
    fn error(reason: impl Into<String>) -> Self {
        Self {
            ok: false,
            error: Some(reason.into()),
            messages: None,
            count: None,
            marked: None,
            delivered: None,
            delivery: None,
            entries: None,
            content: None,
        }
    }
}

/// The result of one outbound `send`/`reply` as performed by the daemon
/// against the kubeadp server. The receiver's sink answers `queued` when the
/// message was accepted for later delivery (the receiving run is idle) or
/// `injected` when it was delivered into a running run's conversation.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SendOutcome {
    pub delivery: String,
}

/// A structured outbound error: a stable `code` (as the server returns:
/// `policy_denied`, `unknown_target`, `target_unreachable`, `duplicate`,
/// `rate_limited`, `server_unreachable`, `invalid`, `too_large`) plus a
/// human-readable `message`. The tool surfaces both.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SendError {
    pub code: String,
    pub message: String,
}

impl SendError {
    pub fn new(code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            code: code.into(),
            message: message.into(),
        }
    }
}

/// The OUTBOUND side of the delivery socket: what the daemon provides so a
/// sandboxed run can send/reply/list WITHOUT any server URL, peer list or
/// token of its own. The daemon stamps the sender from the socket context
/// and ignores anything the run claims ([`LocalRequest::from`] is never
/// trusted), so a run can never send as another run.
pub trait LocalSink: Send + Sync {
    /// Sends one message from THIS run to `target` through the kubeadp server.
    /// `target` is `{namespace, agent, kind, name}`. The daemon fills the
    /// sender from the socket address's owner (the run's own identity), never
    /// anything the client claims, so a run cannot send as another run.
    /// `hop` is the message's hop count: the daemon derives it from the inbox
    /// (a reply, or a send within a context that came from a received message,
    /// carries that message's hop plus one); a run never sets it.
    fn send(
        &self,
        target: &serde_json::Value,
        context_id: Option<&str>,
        text: &str,
        message_id: &str,
        hop: u32,
    ) -> Result<SendOutcome, SendError>;

    /// Lists one compact line per reachable agent, session and running job,
    /// resolved by the daemon (the run never sees the server directory URL).
    fn list(&self) -> Result<Vec<String>, SendError>;

    /// Lists the files of a job worktree, authorised and fulfilled by the
    /// kubeadp server (which applies the `read-task` policy, audits the read,
    /// and serves it from the target job's worktree). The sink forwards the
    /// request; a sink without a server route (eg a test double) answers
    /// `unsupported`.
    fn files(&self, _job: &str, _path: Option<&str>) -> Result<serde_json::Value, SendError> {
        Err(SendError::new(
            "unsupported",
            "this sink does not serve job worktree reads",
        ))
    }

    /// Reads one file of a job worktree, authorised and fulfilled by the
    /// server, bounded by the same size cap as the HTTP route. The sink
    /// forwards the request.
    fn cat(&self, _job: &str, _path: &str) -> Result<serde_json::Value, SendError> {
        Err(SendError::new(
            "unsupported",
            "this sink does not serve job worktree reads",
        ))
    }

    /// Builds a read-only archive of a job worktree (or selected paths) on the
    /// target job, authorised and fulfilled by the server. Returns the archive
    /// content (bounded by the same cap as the HTTP route); the caller writes
    /// it out. The sink forwards the request.
    fn fetch(&self, _job: &str, _paths: &[String]) -> Result<serde_json::Value, SendError> {
        Err(SendError::new(
            "unsupported",
            "this sink does not serve job worktree reads",
        ))
    }
}

/// Maps a stored message to its wire identity (the senders/acks see the same
/// fields the pod-local HTTP API returns).
fn claimed(msg: &QueuedMessage) -> ClaimedMessage {
    ClaimedMessage {
        message_id: msg.message_id.clone(),
        sender: msg.sender.clone(),
        framed: msg.framed.clone(),
        hop: msg.hop,
        context_id: msg.context_id.clone(),
        task_id: msg.task_id.clone(),
        queued_at: msg.queued_at,
    }
}

/// The pending messages a `claim` would return (oldest first), up to the byte
/// budget, WITHOUT claiming or acknowledging anything. Read-only.
fn peek_budgeted(inbox: &Inbox, max_bytes: usize) -> Vec<ClaimedMessage> {
    let mut out = Vec::new();
    let mut budget = max_bytes;
    for msg in inbox.pending() {
        let sep = if out.is_empty() { 0 } else { 2 };
        if msg.framed.len() + sep > budget {
            break;
        }
        budget -= msg.framed.len() + sep;
        out.push(claimed(&msg));
    }
    out
}

/// Host-side handler for per-turn session memory operations over the delivery
/// socket. The host supplies run identity, bank, server URL, API key and state
/// root; the sandboxed request only carries an optional `turn_key` and bounded
/// turn text.
pub trait LocalMemorySink: Send + Sync {
    /// Records `user_text` for the start of a user turn in the host's open
    /// segment. Sessions never recall memory for themselves.
    fn turn_start(&self, turn_key: Option<&str>, user_text: &str) -> Result<(), String>;

    /// Records the final `assistant_text` for a turn in the host's open segment
    /// and flushes when due.
    fn turn_end(&self, turn_key: Option<&str>, assistant_text: &str) -> Result<(), String>;

    /// Finalises session memory because the session's conversation was
    /// compacted (user-initiated or program-initiated): the host's open segment
    /// is enqueued and closed under the stable `<session>:<segment>` document id
    /// and the injected-memory IDs are cleared. Engines that do not track
    /// compaction simply accept the notification.
    fn compaction(&self) -> Result<(), String> {
        Ok(())
    }
}

/// Dispatches one delivery-socket request against the server's inbox,
/// optional outbound [`LocalSink`], and optional [`LocalMemorySink`].
///
/// The store operations are the same public [`Inbox`] calls the host's own
/// delivery uses, so the claim/ack semantics (`claimed_at` lease, exactly
/// once by message id across all channels) hold identically for the socket
/// and the HTTP API. An unknown method or a missing/invalid argument fails
/// closed with a clear error instead of guessing.
pub fn dispatch(
    inbox: &Inbox,
    req: &LocalRequest,
    sink: Option<&dyn LocalSink>,
    sender: &str,
    memory: Option<&dyn LocalMemorySink>,
) -> LocalResponse {
    match req.method.as_str() {
        METH_PEEK => {
            let budget = req.max_bytes.unwrap_or(usize::MAX);
            LocalResponse::ok_messages(peek_budgeted(inbox, budget))
        }
        METH_CLAIM => {
            let budget = req.max_bytes.unwrap_or(usize::MAX);
            let messages = inbox
                .claim_capped(budget)
                .iter()
                .map(claimed)
                .collect::<Vec<_>>();
            LocalResponse::ok_messages(messages)
        }
        METH_DRAIN => {
            let Some(channel) = req.channel.as_deref() else {
                return LocalResponse::error("drain requires a `channel` argument");
            };
            if channel.is_empty() {
                return LocalResponse::error("drain requires a non-empty `channel` argument");
            }
            let budget = req.max_bytes.unwrap_or(usize::MAX);
            let messages = inbox
                .drain_capped(channel, budget)
                .iter()
                .map(claimed)
                .collect::<Vec<_>>();
            LocalResponse::ok_messages(messages)
        }
        METH_ACK => {
            let (Some(message_id), Some(channel)) =
                (req.message_id.as_deref(), req.channel.as_deref())
            else {
                return LocalResponse::error("ack requires `message_id` and `channel` arguments");
            };
            if message_id.is_empty() || channel.is_empty() {
                return LocalResponse::error(
                    "ack requires non-empty `message_id` and `channel` arguments",
                );
            }
            LocalResponse::ok_marked(inbox.mark_injected(message_id, channel))
        }
        METH_SEND | METH_REPLY => dispatch_send(inbox, req, sink, sender, req.method == METH_REPLY),
        METH_LIST => dispatch_list(sink),
        METH_FILES => dispatch_files(sink, req),
        METH_CAT => dispatch_cat(sink, req),
        METH_FETCH => dispatch_fetch(sink, req),
        METH_MEMORY_TURN_START => dispatch_memory_turn_start(memory, req),
        METH_MEMORY_TURN_END => dispatch_memory_turn_end(memory, req),
        METH_MEMORY_COMPACT => dispatch_memory_compact(memory, req),
        other => LocalResponse::error(format!(
            "unknown delivery socket method '{other}' (accepted: {METH_PEEK}, {METH_CLAIM}, \
             {METH_DRAIN}, {METH_ACK}, {METH_SEND}, {METH_REPLY}, {METH_LIST}, {METH_FILES}, \
             {METH_CAT}, {METH_FETCH}, {METH_MEMORY_TURN_START}, {METH_MEMORY_TURN_END}, \
             {METH_MEMORY_COMPACT})"
        )),
    }
}

fn bound_memory_text(text: &str) -> String {
    text.chars().take(MAX_MEMORY_TEXT_CHARS).collect()
}

fn normalized_turn_key(turn_key: Option<&str>) -> Option<&str> {
    turn_key.map(str::trim).filter(|s| !s.is_empty())
}

fn dispatch_memory_turn_start(
    memory: Option<&dyn LocalMemorySink>,
    req: &LocalRequest,
) -> LocalResponse {
    let Some(memory) = memory else {
        return LocalResponse::error("this delivery socket has no session memory capability");
    };
    let Some(raw_text) = req.text.as_deref() else {
        return LocalResponse::error("memory_turn_start requires a `text` argument");
    };
    let bounded = bound_memory_text(raw_text);
    let key = normalized_turn_key(req.turn_key.as_deref());
    match memory.turn_start(key, &bounded) {
        Ok(()) => LocalResponse::ok(),
        Err(e) => LocalResponse::error(e),
    }
}

fn dispatch_memory_turn_end(
    memory: Option<&dyn LocalMemorySink>,
    req: &LocalRequest,
) -> LocalResponse {
    let Some(memory) = memory else {
        return LocalResponse::error("this delivery socket has no session memory capability");
    };
    let Some(raw_text) = req.text.as_deref() else {
        return LocalResponse::error("memory_turn_end requires a `text` argument");
    };
    let bounded = bound_memory_text(raw_text);
    let key = normalized_turn_key(req.turn_key.as_deref());
    match memory.turn_end(key, &bounded) {
        Ok(()) => LocalResponse::ok(),
        Err(e) => LocalResponse::error(e),
    }
}

fn dispatch_memory_compact(
    memory: Option<&dyn LocalMemorySink>,
    _req: &LocalRequest,
) -> LocalResponse {
    let Some(memory) = memory else {
        return LocalResponse::error("this delivery socket has no session memory capability");
    };
    match memory.compaction() {
        Ok(()) => LocalResponse::ok(),
        Err(e) => LocalResponse::error(e),
    }
}

/// The shared `send`/`reply` handler: validates the target + text, then hands
/// the message to the daemon's [`LocalSink`], which routes it through the
/// kubeadp server with the socket owner as sender.
///
/// `inbox` is the run's own inbox: the daemon derives the message's `hop` from
/// it (a reply, or a send within a context that came from a received message,
/// carries that message's hop plus one; a fresh send is hop 0). A run can
/// never set the hop itself.
fn dispatch_send(
    inbox: &Inbox,
    req: &LocalRequest,
    sink: Option<&dyn LocalSink>,
    _sender: &str,
    reply: bool,
) -> LocalResponse {
    let Some(sink) = sink else {
        return LocalResponse::error(
            "this delivery socket has no outbound send capability (receive-only)",
        );
    };
    let Some(target) = req.target.as_ref() else {
        return LocalResponse::error("send/reply requires a `target` argument");
    };
    let Some(text) = req.text.as_deref() else {
        return LocalResponse::error("send/reply requires a `text` argument");
    };
    if text.is_empty() {
        return LocalResponse::error("send/reply requires a non-empty `text` argument");
    }
    // A size limit on the text before it is handed to the outbound sender: a
    // run must never be able to push an unbounded payload at the server.
    if text.len() > crate::core::a2a::ingress::MAX_INGRESS_TEXT_BYTES {
        return LocalResponse::error(format!(
            "message text is too large ({} bytes; limit {})",
            text.len(),
            crate::core::a2a::ingress::MAX_INGRESS_TEXT_BYTES
        ));
    }
    // The run may generate the message id; the daemon derives a fresh one when
    // it is absent so a retry carries an explicit id. Owned so the borrow does
    // not dangle across the sink call.
    let generated = crate::core::a2a::ingress::fresh_message_id();
    let message_id = req.message_id.as_deref().unwrap_or(&generated);
    // The hop is derived from the run's own inbox, never the client. A reply
    // (or a send within a context that came from a received message) carries
    // that message's hop plus one; anything else starts at hop 0.
    let hop = incoming_hop_for(inbox, req, reply)
        .map(|h| h + 1)
        .unwrap_or(0);
    match sink.send(target, req.context_id.as_deref(), text, message_id, hop) {
        Ok(outcome) => {
            let injected = outcome.delivery == "injected";
            LocalResponse::ok_sent(injected, outcome.delivery)
        }
        Err(e) => {
            let message = if e.message.is_empty() {
                e.code.clone()
            } else {
                format!("{}: {}", e.code, e.message)
            };
            LocalResponse::error(message)
        }
    }
}

/// Resolves the incoming hop for a `send`/`reply` from the run's inbox: an
/// incoming message with the same `context_id` (or, for a reply, the same
/// `message_id`) anchors the chain. Returns `None` for a fresh send.
fn incoming_hop_for(inbox: &Inbox, req: &LocalRequest, reply: bool) -> Option<u32> {
    if reply {
        inbox.incoming_hop(req.context_id.as_deref(), req.message_id.as_deref())
    } else {
        inbox.incoming_hop(req.context_id.as_deref(), None)
    }
}

/// The `list` handler: asks the daemon's [`LocalSink`] for the current
/// reachable agents/sessions/jobs (one compact line each).
fn dispatch_list(sink: Option<&dyn LocalSink>) -> LocalResponse {
    let Some(sink) = sink else {
        return LocalResponse::error(
            "this delivery socket has no outbound list capability (receive-only)",
        );
    };
    match sink.list() {
        Ok(entries) => LocalResponse::ok_list(entries),
        Err(e) => LocalResponse::error(format!(
            "{}: {}",
            e.code,
            if e.message.is_empty() {
                "list failed".to_string()
            } else {
                e.message
            }
        )),
    }
}

/// The `files` handler: asks the daemon's [`LocalSink`] to list a job worktree
/// on THIS agent. Requires a `job`; the path is optional.
fn dispatch_files(sink: Option<&dyn LocalSink>, req: &LocalRequest) -> LocalResponse {
    let Some(sink) = sink else {
        return LocalResponse::error(
            "this delivery socket has no outbound files capability (receive-only)",
        );
    };
    let Some(job) = req.job.as_deref() else {
        return LocalResponse::error("files requires a `job` argument");
    };
    if job.is_empty() {
        return LocalResponse::error("files requires a non-empty `job` argument");
    }
    match sink.files(job, req.path.as_deref()) {
        Ok(content) => LocalResponse::ok_content(content),
        Err(e) => LocalResponse::error(format!(
            "{}: {}",
            e.code,
            if e.message.is_empty() {
                "files failed".to_string()
            } else {
                e.message
            }
        )),
    }
}

/// The `cat` handler: asks the daemon's [`LocalSink`] to read one file of a
/// job worktree on THIS agent. Requires `job` and `path`.
fn dispatch_cat(sink: Option<&dyn LocalSink>, req: &LocalRequest) -> LocalResponse {
    let Some(sink) = sink else {
        return LocalResponse::error(
            "this delivery socket has no outbound cat capability (receive-only)",
        );
    };
    let (Some(job), Some(path)) = (req.job.as_deref(), req.path.as_deref()) else {
        return LocalResponse::error("cat requires `job` and `path` arguments");
    };
    if job.is_empty() || path.is_empty() {
        return LocalResponse::error("cat requires non-empty `job` and `path` arguments");
    }
    match sink.cat(job, path) {
        Ok(content) => LocalResponse::ok_content(content),
        Err(e) => LocalResponse::error(format!(
            "{}: {}",
            e.code,
            if e.message.is_empty() {
                "cat failed".to_string()
            } else {
                e.message
            }
        )),
    }
}

/// The `fetch` handler: asks the daemon's [`LocalSink`] to build a read-only
/// archive of a job worktree on THIS agent. Requires `job`; paths optional.
fn dispatch_fetch(sink: Option<&dyn LocalSink>, req: &LocalRequest) -> LocalResponse {
    let Some(sink) = sink else {
        return LocalResponse::error(
            "this delivery socket has no outbound fetch capability (receive-only)",
        );
    };
    let Some(job) = req.job.as_deref() else {
        return LocalResponse::error("fetch requires a `job` argument");
    };
    if job.is_empty() {
        return LocalResponse::error("fetch requires a non-empty `job` argument");
    }
    let paths = req.paths.as_deref().unwrap_or_default();
    match sink.fetch(job, paths) {
        Ok(content) => LocalResponse::ok_content(content),
        Err(e) => LocalResponse::error(format!(
            "{}: {}",
            e.code,
            if e.message.is_empty() {
                "fetch failed".to_string()
            } else {
                e.message
            }
        )),
    }
}

/// Reads one request line from the stream, bounded by [`MAX_REQUEST_BYTES`].
///
/// `Ok(None)` on a clean EOF before any byte (the peer closed an idle
/// connection). A framing violation (EOF mid-line, an over-long line, invalid
/// UTF-8 or invalid JSON) is an `Err` with the reason, which the caller
/// answers with a fail-closed error response.
fn read_request_line(stream: &mut UnixStream) -> Result<Option<LocalRequest>, String> {
    let mut buf: Vec<u8> = Vec::new();
    let mut byte = [0u8; 1];
    loop {
        let n = stream
            .read(&mut byte)
            .map_err(|e| format!("delivery socket read failed: {e}"))?;
        if n == 0 {
            if buf.is_empty() {
                return Ok(None);
            }
            return Err("delivery socket: unexpected EOF inside a request".to_string());
        }
        if byte[0] == b'\n' {
            break;
        }
        buf.push(byte[0]);
        if buf.len() > MAX_REQUEST_BYTES {
            return Err(format!(
                "delivery socket: request exceeds {MAX_REQUEST_BYTES} bytes"
            ));
        }
    }
    // Strip a trailing CR ('\r\n' line endings are tolerated).
    while buf.last() == Some(&b'\r') {
        buf.pop();
    }
    let text = std::str::from_utf8(&buf)
        .map_err(|_| "delivery socket: request is not valid UTF-8".to_string())?;
    let req = serde_json::from_str::<LocalRequest>(text)
        .map_err(|e| format!("delivery socket: invalid request JSON: {e}"))?;
    Ok(Some(req))
}

/// Serves ONE request on `stream` with optional outbound and session memory
/// sinks, writes the response, and returns.
///
/// A client that disconnects before writing anything (clean EOF) is ignored.
/// A client that sends a malformed request (over-long line, non-UTF-8,
/// invalid JSON, unknown method) FAILS CLOSED with a JSON error response, so
/// a broken or hostile sandboxed process can never make the server silently
/// guess or buffer unbounded data. The connection is not kept open across
/// requests: the receive side makes one connection per call, so a stuck
/// client can never hold a server thread.
pub fn serve_connection(
    stream: &mut UnixStream,
    inbox: &Inbox,
    sink: Option<&dyn LocalSink>,
    sender: &str,
    memory: Option<&dyn LocalMemorySink>,
) {
    let req = match read_request_line(stream) {
        Ok(Some(req)) => req,
        Ok(None) => return, // clean EOF: nothing to answer
        Err(e) => {
            let _ = write_response(stream, &LocalResponse::error(e));
            return;
        }
    };
    let resp = dispatch(inbox, &req, sink, sender, memory);
    let _ = write_response(stream, &resp);
}

/// Serializes `resp` as one newline-terminated JSON line. Best effort on the
/// write: a failed write only means the answering peer is gone; the server
/// has already done its work (including any acknowledgement the request
/// asked for -- injection already happened, so a lost response is re-delivery
/// semantics, not lost state).
fn write_response(stream: &mut UnixStream, resp: &LocalResponse) -> std::io::Result<()> {
    let line = serde_json::to_string(resp).unwrap_or_else(|_| {
        serde_json::json!({ "ok": false, "error": "failed to serialize the delivery socket response" })
            .to_string()
    });
    stream.write_all(line.as_bytes())?;
    stream.write_all(b"\n")?;
    stream.flush()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::inbox::{now_unix, Inbox};
    use tempfile::tempdir;

    /// An in-memory inbox at a fresh temp dir with one queued message.
    fn seeded_inbox(id: &str, text: &str) -> (tempfile::TempDir, Inbox, QueuedMessage) {
        let tmp = tempdir().unwrap();
        let inbox = Inbox::new(tmp.path());
        let msg = QueuedMessage {
            message_id: id.to_string(),
            sender: "peer-agent".to_string(),
            hop: 2,
            context_id: Some("ctx-1".to_string()),
            task_id: Some("task-1".to_string()),
            framed: format!("--- A2A INCOMING MESSAGE ---\n{text}"),
            queued_at: now_unix(),
        };
        inbox.enqueue(msg.clone()).unwrap();
        (tmp, inbox, msg)
    }

    #[test]
    fn peek_reports_pending_without_claiming_or_acking() {
        let (_tmp, inbox, _) = seeded_inbox("m1", "hello");
        // A peek returns the message but never claims or acknowledges it: the
        // message stays pending and claimable afterwards.
        let resp = dispatch(&inbox, &LocalRequest::new(METH_PEEK), None, "", None);
        assert!(resp.ok, "peek answers ok: {resp:?}");
        assert_eq!(resp.count, Some(1));
        assert_eq!(resp.messages.as_ref().unwrap()[0].message_id, "m1");
        assert!(resp.messages.as_ref().unwrap()[0].framed.contains("hello"));
        // Still pending, still claimable, not injected.
        assert_eq!(inbox.pending_count(), 1);
        let claim = dispatch(&inbox, &LocalRequest::new(METH_CLAIM), None, "", None);
        assert_eq!(claim.messages.as_ref().unwrap().len(), 1);
    }

    #[test]
    fn drain_claims_and_acks_in_one_round_trip() {
        let (_tmp, inbox, msg) = seeded_inbox("m1", "hello");
        let mut req = LocalRequest::new(METH_DRAIN);
        req.channel = Some("tool_result".to_string());
        let resp = dispatch(&inbox, &req, None, "", None);
        assert!(resp.ok, "drain answers ok: {resp:?}");
        assert_eq!(resp.count, Some(1));
        assert_eq!(resp.messages.as_ref().unwrap()[0].message_id, "m1");
        // The message was acknowledged through the channel: injected, no
        // longer pending.
        assert!(inbox.injected("m1"));
        assert_eq!(inbox.pending_count(), 0);
        let _ = msg;
    }

    #[test]
    fn claim_leases_without_ack_then_releases_after_a_lease() {
        // Claim leases but does NOT acknowledge: the message stops being
        // pending/claimable for the lease, and a second claim (same or
        // another claimer) cannot take it. The lease is clamped to at least
        // one second ([`Inbox`]'s `claim_one`), so an immediate re-claim takes
        // nothing -- that is the point: a crashed claimer cannot double-take.
        let (_tmp, inbox, _) = seeded_inbox("m1", "hello");
        let c1 = dispatch(&inbox, &LocalRequest::new(METH_CLAIM), None, "", None);
        assert_eq!(c1.messages.as_ref().unwrap().len(), 1);
        let c2 = dispatch(&inbox, &LocalRequest::new(METH_CLAIM), None, "", None);
        assert_eq!(
            c2.messages.as_ref().unwrap().len(),
            0,
            "leased, not claimable"
        );
        // The claimer that leased the message can still ack it (mark it
        // injected through a channel), which is what the delivery drain
        // performs after the claim.
        let mut ack = LocalRequest::new(METH_ACK);
        ack.message_id = Some("m1".to_string());
        ack.channel = Some("hook".to_string());
        assert_eq!(dispatch(&inbox, &ack, None, "", None).marked, Some(true));
        assert_eq!(inbox.pending_count(), 0, "acknowledged, no longer pending");
    }

    #[test]
    fn ack_is_idempotent_and_reports_when_it_won() {
        let (_tmp, inbox, _) = seeded_inbox("m1", "hello");
        let mut ack = LocalRequest::new(METH_ACK);
        ack.message_id = Some("m1".to_string());
        ack.channel = Some("hook".to_string());
        assert_eq!(dispatch(&inbox, &ack, None, "", None).marked, Some(true));
        // A second ack is a no-op (another channel won / already injected).
        assert_eq!(dispatch(&inbox, &ack, None, "", None).marked, Some(false));
        // An unknown message id is a no-op, never an error.
        let mut unknown = LocalRequest::new(METH_ACK);
        unknown.message_id = Some("nope".to_string());
        unknown.channel = Some("hook".to_string());
        assert_eq!(
            dispatch(&inbox, &unknown, None, "", None).marked,
            Some(false)
        );
    }

    #[test]
    fn byte_budget_stops_before_a_message_that_does_not_fit() {
        let tmp = tempdir().unwrap();
        let inbox = Inbox::new(tmp.path());
        for (i, text) in ["aa", "bbbb"].iter().enumerate() {
            inbox
                .enqueue(QueuedMessage {
                    message_id: format!("m{i}"),
                    sender: "peer".to_string(),
                    hop: 1,
                    context_id: None,
                    task_id: None,
                    framed: (*text).to_string(),
                    queued_at: now_unix(),
                })
                .unwrap();
        }
        // Budget 2 fits only "aa" (the separator counts 0 before the first).
        let mut req = LocalRequest::new(METH_PEEK);
        req.max_bytes = Some(2);
        let resp = dispatch(&inbox, &req, None, "", None);
        let ids = resp
            .messages
            .as_ref()
            .unwrap()
            .iter()
            .map(|m| m.message_id.clone())
            .collect::<Vec<_>>();
        assert_eq!(ids, vec!["m0".to_string()]);
        // A claim with the same budget returns (leases) the same single one.
        let mut claim = LocalRequest::new(METH_CLAIM);
        claim.max_bytes = Some(2);
        let resp = dispatch(&inbox, &claim, None, "", None);
        assert_eq!(resp.messages.as_ref().unwrap().len(), 1);
    }

    #[test]
    fn unknown_method_and_missing_arguments_fail_closed() {
        let (_tmp, inbox, _) = seeded_inbox("m1", "hello");
        let resp = dispatch(&inbox, &LocalRequest::new("bogus"), None, "", None);
        assert!(!resp.ok);
        assert!(resp
            .error
            .as_deref()
            .unwrap()
            .contains("unknown delivery socket method"));
        // drain without a channel is an error, never a guess.
        let resp = dispatch(&inbox, &LocalRequest::new(METH_DRAIN), None, "", None);
        assert!(!resp.ok);
        assert!(resp.error.as_deref().unwrap().contains("channel"));
        // ack without message_id / channel is an error.
        let resp = dispatch(&inbox, &LocalRequest::new(METH_ACK), None, "", None);
        assert!(!resp.ok);
        assert!(resp.error.as_deref().unwrap().contains("message_id"));
    }

    #[test]
    fn request_parsing_tolerates_crlf_and_rejects_garbage() {
        let tmp = tempdir().unwrap();
        let inbox = Inbox::new(tmp.path());
        let sock = tmp.path().join("t.sock");
        let listener = std::os::unix::net::UnixListener::bind(&sock).unwrap();

        // Read one response line from a stream.
        fn read_line(stream: &mut UnixStream) -> String {
            let mut byte = [0u8; 1];
            let mut buf = Vec::new();
            loop {
                let n = stream.read(&mut byte).unwrap();
                if n == 0 {
                    break;
                }
                if byte[0] == b'\n' {
                    break;
                }
                buf.push(byte[0]);
            }
            String::from_utf8(buf).unwrap()
        }

        // CRLF request line is parsed (the trailing CR is stripped).
        let mut client = std::os::unix::net::UnixStream::connect(&sock).unwrap();
        let mut server = listener.accept().unwrap().0;
        client.write_all(b"{\"method\":\"peek\"}\r\n").unwrap();
        serve_connection(&mut server, &inbox, None, "", None);
        let text = read_line(&mut client);
        let resp: LocalResponse = serde_json::from_str(&text).unwrap();
        assert!(resp.ok, "the CRLF request parses: {resp:?}");
        drop(client);

        // Invalid JSON fails closed with a JSON error response.
        let mut client = std::os::unix::net::UnixStream::connect(&sock).unwrap();
        let mut server = listener.accept().unwrap().0;
        client.write_all(b"{not-json}\n").unwrap();
        serve_connection(&mut server, &inbox, None, "", None);
        let text = read_line(&mut client);
        let resp: LocalResponse = serde_json::from_str(&text).unwrap();
        assert!(!resp.ok);
        assert!(resp
            .error
            .as_deref()
            .unwrap()
            .contains("invalid request JSON"));
        drop(client);
    }

    #[test]
    fn overlong_request_fails_closed() {
        let tmp = tempdir().unwrap();
        let inbox = Inbox::new(tmp.path());
        let sock = tmp.path().join("t.sock");
        let listener = std::os::unix::net::UnixListener::bind(&sock).unwrap();
        let mut client = std::os::unix::net::UnixStream::connect(&sock).unwrap();
        let mut server = listener.accept().unwrap().0;
        // A request line far beyond the bound. Run the writer on a separate
        // thread so payloads larger than the kernel Unix socket buffer do not
        // deadlock waiting for the server to read.
        let big = format!("{{\"method\":\"{}\"\n", "x".repeat(MAX_REQUEST_BYTES * 2));
        let writer = std::thread::spawn(move || {
            let _ = client.write_all(big.as_bytes());
            client
        });
        serve_connection(&mut server, &inbox, None, "", None);
        // Shut down the server's read half so the writer thread receives EPIPE
        // instead of blocking on a full socket buffer; the response written by
        // `serve_connection` remains buffered for `client` to read.
        let _ = server.shutdown(std::net::Shutdown::Read);
        let mut client = writer.join().unwrap();
        drop(server);
        let mut byte = [0u8; 1];
        let mut buf = Vec::new();
        client
            .set_read_timeout(Some(std::time::Duration::from_secs(5)))
            .unwrap();
        loop {
            let n = client.read(&mut byte).unwrap();
            if n == 0 {
                break;
            }
            if byte[0] == b'\n' {
                break;
            }
            buf.push(byte[0]);
        }
        let resp: LocalResponse = serde_json::from_str(&String::from_utf8(buf).unwrap()).unwrap();
        assert!(!resp.ok);
        assert!(resp.error.as_deref().unwrap().contains("exceeds"));
    }
}
