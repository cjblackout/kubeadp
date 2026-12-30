//! A2A sending side: the client context behind the `mcp-a2a` MCP subcommand.
//!
//! This module (behind the crate's `a2a` cargo feature) provides the remote
//! A2A interface for the agent: it discovers peer agents from Kubernetes
//! Services, fetches their agent cards, and speaks the A2A v1 protocol as a
//! *client* through the official `a2a-client-lf` SDK. The MCP tool definitions
//! in [`crate::mcp_a2a`] call into [`A2aClientCtx`] to implement
//! `list_agents`, `send_message` and `get_task`.
//!
//! # Agent registry / discovery
//!
//! Peer agents are discovered from the OPERATOR DIRECTORY (SPEC §7.7/§7.9):
//! an authoritative peer index over Agents, AgentSessions and Jobs that the
//! operator serves at `GET /api/v1/a2a/v1/directory`:
//!
//! - the operator base URL comes from `KUBEADP_A2A_OPERATOR_URL` (injected
//!   into agent and job pods by the controller), overridable via `A2A_KUBE_API`
//!   for tests;
//! - directory requests authenticate with the agent's OWN projected mesh token
//!   from `KUBEADP_A2A_SA_TOKEN_FILE` (audience `kubeadp-mesh`, SPEC §7.3),
//!   falling back to the in-cluster service-account token.
//!
//! Each directory entry (`name`, `namespace`, `url`) becomes one agent entry:
//!
//! - a best-effort fetch of `/.well-known/agent-card.json` (3 s timeout);
//!   a failed or absent card simply leaves the `card` field out of the entry.
//!
//! The `A2A_PEERS` environment variable adds a STATIC peer registry, which
//! works with no network access at all (e.g. a sandboxed job that cannot reach
//! the operator): a comma-separated `name=url` or `namespace/name=url`
//! list merged into the same agent registry (a static entry never overrides a
//! discovered one with the same key). The static registry alone lets the MCP
//! server start even when the directory discovery fails entirely (see
//! [`crate::mcp_a2a::context::build_server`]).
//!
//! The `send_message`/`get_task` tools resolve their `agent` argument by the
//! Service name from the same registry, so a caller can never point the MCP
//! client at an arbitrary URL: the target must be a discovered agent.
//!
//! # Hop counting
//!
//! Messages are tagged with two metadata fields to bound A2A fan-out across
//! agents: `a2a.sender` (from the `A2A_SELF_NAME` environment variable,
//! defaulting to the pod's hostname) and `a2a.hop`. On send, the requested
//! hop is the incoming message's hop + 1; a hop above `MAX_HOP` is refused
//! with a clear error.

use std::collections::{HashMap, HashSet};
use std::sync::Arc;

use a2a::{A2AError, GetTaskRequest, Message, Part, Role, SendMessageRequest, SendMessageResponse};
use a2a_client::middleware::CallInterceptor;
use a2a_client::rest::RestTransport;
use a2a_client::transport::ServiceParams;
use a2a_client::A2AClient;
use async_trait::async_trait;
use futures::StreamExt;
use serde::{Deserialize, Serialize};

/// Maximum forward chain length across agents (`a2a.hop`). A message with a
/// hop above this is refused on send.
pub const MAX_HOP: u32 = 4;
/// Metadata key for the sender identity (value from `A2A_SELF_NAME`).
pub const META_SENDER: &str = "a2a.sender";
/// Metadata key for the hop counter.
pub const META_HOP: &str = "a2a.hop";
/// The peer-side cap on an inline message text (the A2A ingress size limit,
/// derived from the one PTY-delivery cap minus the framing overhead): the
/// client refuses an inline payload above it before the network round trip
/// (never truncates, never a generic failure).
pub use super::ingress::MAX_INGRESS_TEXT_BYTES;
/// Metadata key for the signed one-time HOP TOKEN the sender mints for every
/// outgoing message (the receiver reads the hop ONLY from this verified
/// token; the claimed `a2a.hop` is ignored). Re-exported from [`crate::core::a2a::ingress`].
pub use crate::core::a2a::ingress::META_HOP_TOKEN;
/// Env var naming the static A2A peer registry: a comma-separated
/// `name=url` or `namespace/name=url` list.
pub const A2A_PEERS_ENV: &str = "A2A_PEERS";
/// Env var with the operator control-plane base URL (SPEC §9.2 `a2a.operator_url`).
/// Injected into agent and job pods by the controller; the directory discovery
/// Fetches `GET {base}/api/v1/a2a/v1/directory` against it. Defined in
/// `core::access_token` so the run environment shares one name.
pub const A2A_OPERATOR_URL_ENV: &str = crate::core::access_token::OPERATOR_URL_ENV;
/// Env var with the path to the agent's OWN projected mesh token (SPEC §9.2
/// `a2a.sa_token_path`, audience `kubeadp-mesh`, SPEC §7.3). Directory requests
/// authenticate with this token; falls back to [`SA_TOKEN_PATH`].
pub const A2A_SA_TOKEN_FILE_ENV: &str = "KUBEADP_A2A_SA_TOKEN_FILE";
/// Default in-cluster service-account token path.
pub const SA_TOKEN_PATH: &str = "/var/run/secrets/kubernetes.io/serviceaccount/token";
/// Default in-cluster CA bundle path.
pub const SA_CA_PATH: &str = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt";
/// Default in-cluster namespace file path.
pub const SA_NAMESPACE_PATH: &str = "/var/run/secrets/kubernetes.io/serviceaccount/namespace";
/// Card fetch timeout for discovery.
pub const CARD_FETCH_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(3);
/// Agent cards fetched at the same time.
const CARD_FETCHES_AT_ONCE: usize = 16;
/// Hard size cap on fetched agent cards (64 KB). Bodies exceeding this are rejected.
pub const MAX_CARD_BYTES: usize = 64 * 1024;
/// Connect (TCP/TLS) phase cap of the shared peer HTTP client: an unreachable
/// or hung hub must fail the connect inside this, never hang it.
pub const A2A_CONNECT_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(5);
/// Per-request (connect + write + response body) deadline of the shared peer
/// HTTP client, well below the MCP tool call timeout
/// ([`crate::mcp_a2a::CALL_TIMEOUT`]), so a hung peer always FAILS CLOSED
/// with a clear error inside the tool call instead of hanging it.
pub const A2A_REQUEST_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(30);

/// Path of the operator server CA bundle when the operator serves TLS. When
/// set, every reqwest client this process builds for operator/A2A traffic
/// trusts this CA in addition to the system roots. The value is injected by
/// the operator into every agent pod (see the controller's
/// `KUBEADP_SERVER_CA_FILE` env var, mounted from the per-agent
/// `<agent>-server-ca` ConfigMap); an empty value keeps the plain-HTTP path.
pub const A2A_CA_FILE_ENV: &str = "KUBEADP_SERVER_CA_FILE";

/// Read the operator server CA PEM bundle at `path` and parse every certificate
/// in it as a [`reqwest::Certificate`] (a bundle may chain multiple CA roots).
pub(crate) fn server_ca_certs(path: &str) -> Result<Vec<reqwest::Certificate>, String> {
    let pem = std::fs::read(path).map_err(|e| format!("read operator server CA {path}: {e}"))?;
    reqwest::Certificate::from_pem_bundle(&pem)
        .map_err(|e| format!("parse operator server CA {path}: {e}"))
}

/// Path of the operator server CA bundle, read from [`A2A_CA_FILE_ENV`] when
/// set. Returns `None` when unset or empty (plain HTTP / system roots only).
pub(crate) fn server_ca_path() -> Option<String> {
    let v = std::env::var(A2A_CA_FILE_ENV).ok()?;
    if v.is_empty() {
        None
    } else {
        Some(v)
    }
}

/// A [`reqwest::ClientBuilder`] that, when the operator server CA is
/// configured, trusts it in addition to the system roots. Every
/// operator/A2A-facing reqwest client in this process routes its construction
/// through this so a TLS operator is accepted without disabling verification.
pub(crate) fn builder_with_server_ca() -> Result<reqwest::ClientBuilder, String> {
    let mut builder = reqwest::Client::builder();
    if let Some(path) = server_ca_path() {
        for cert in server_ca_certs(&path)? {
            builder = builder.add_root_certificate(cert);
        }
    }
    Ok(builder)
}

/// Default of the bounded `get_task` result's history: at most the last N
/// history entries are kept. The tool argument `history_length` is clamped
/// into `0..=[GET_TASK_HISTORY_MAX]`.
pub const GET_TASK_HISTORY_DEFAULT: usize = 10;
/// Cap of the bounded `get_task` result's history (the tool argument
/// `history_length` is clamped into `0..=50`).
pub const GET_TASK_HISTORY_MAX: usize = 50;
/// Fixed cap (characters) per message/artifact/status text in a bounded
/// `get_task` result; longer texts are cut with an explicit marker
/// (see [`truncate_text`]).
pub const TASK_TEXT_MAX_CHARS: usize = 500;
/// The explicit truncation marker of a cut text (`...[truncated: N characters
/// omitted]`), so a cut is never silent.
pub const TASK_TEXT_MARKER: &str = "...[truncated:";

/// Truncate a text to `max_chars` characters with an explicit marker naming
/// the omitted remainder (`...[truncated: N characters omitted]`).
pub fn truncate_text(text: &str, max_chars: usize) -> String {
    let count = text.chars().count();
    if count <= max_chars {
        return text.to_string();
    }
    let cut: String = text.chars().take(max_chars).collect();
    format!(
        "{cut} {TASK_TEXT_MARKER} {omitted} characters omitted]",
        omitted = count - max_chars
    )
}

/// Truncate every string in a task response longer than
/// [`TASK_TEXT_MAX_CHARS`] characters (history message parts, artifacts, the
/// status message) with the [`truncate_text`] marker. The top-level `id`
/// stays verbatim: an identifier must never be cut.
fn truncate_task_strings(value: &mut serde_json::Value) {
    match value {
        serde_json::Value::String(s) => {
            if s.chars().count() > TASK_TEXT_MAX_CHARS {
                *s = truncate_text(s, TASK_TEXT_MAX_CHARS);
            }
        }
        serde_json::Value::Array(items) => items.iter_mut().for_each(truncate_task_strings),
        serde_json::Value::Object(map) => {
            for (key, v) in map.iter_mut() {
                if key == "id" && v.is_string() {
                    continue;
                }
                truncate_task_strings(v);
            }
        }
        _ => {}
    }
}

/// Bound a peer task response for the `get_task` tool: the task state plus at
/// most the last `history_length` history entries (A2A history is ordered,
/// the last entries are the most recent; 0 = none), every message/artifact/
/// status text truncated to [`TASK_TEXT_MAX_CHARS`] characters with an
/// explicit marker, and `history_truncated: true` plus `history_total` when
/// entries were cut. The result never depends on the history size; the
/// response cap is applied by the MCP layer on top.
pub fn bound_task(value: serde_json::Value, history_length: usize) -> serde_json::Value {
    let mut value = value;
    if let Some(obj) = value.as_object_mut() {
        if let Some(history) = obj.get("history").and_then(|h| h.as_array()).cloned() {
            let total = history.len();
            if total > history_length {
                let kept: Vec<serde_json::Value> = history[total - history_length..].to_vec();
                obj.insert("history".to_string(), serde_json::json!(kept));
                obj.insert("history_truncated".to_string(), serde_json::json!(true));
                obj.insert("history_total".to_string(), serde_json::json!(total));
            }
        }
    }
    truncate_task_strings(&mut value);
    value
}

/// Validate a Kubernetes name / namespace as an RFC 1123 label.
/// Must be 1-63 lowercase alphanumeric characters or '-', starting and ending
/// with an alphanumeric character.
pub fn is_valid_rfc1123_label(s: &str) -> bool {
    if s.is_empty() || s.len() > 63 {
        return false;
    }
    let bytes = s.as_bytes();
    let is_alphanumeric = |b: u8| b.is_ascii_lowercase() || b.is_ascii_digit();
    if !is_alphanumeric(bytes[0]) || !is_alphanumeric(bytes[bytes.len() - 1]) {
        return false;
    }
    bytes.iter().all(|&b| is_alphanumeric(b) || b == b'-')
}

/// A discovered peer agent.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AgentEntry {
    /// The Kubernetes Service name.
    pub name: String,
    /// The namespace the Service lives in.
    pub namespace: String,
    /// The base URL of the agent's A2A REST endpoint
    /// (`http://<service>.<namespace>.svc:<port>`).
    pub url: String,
    /// The fetched agent card (best-effort; absent when the fetch failed).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub card: Option<serde_json::Value>,
}

/// The A2A sending-side client context shared by the MCP tools.
#[derive(Clone)]
pub struct A2aClientCtx {
    /// The discovered agent registry keyed by (namespace, name).
    agents: Arc<HashMap<(String, String), AgentEntry>>,
    /// Sender self-name carried in message metadata (`a2a.sender`).
    self_name: Arc<str>,
    /// Default namespace for unadorned agent lookup (e.g. the pod's namespace).
    default_namespace: Option<String>,
    /// Interceptors applied to every outgoing request: any bearer credential.
    /// Built once at construction, not per request. The per-jobset credential
    /// is held separately (see [`A2aClientCtx::jobset_interceptor`]): it is
    /// attached only to the peers it may go to.
    interceptors: Vec<Arc<dyn CallInterceptor>>,
    /// This process's own jobset credential, when it is a jobset member.
    /// Signs the outgoing hop token (`a2a.hop_token`) so the receiver can
    /// verify the hop count instead of trusting the claimed `a2a.hop`.
    /// The jobset credential interceptor, attached to an outgoing request
    /// ONLY when the target qualifies (N9): an explicitly configured peer
    /// (`A2A_PEERS` or a `A2A_URL_OVERRIDES` entry) or an HTTPS endpoint.
    /// Never to a peer merely discovered by Service label over plain HTTP.
    /// The explicitly configured static peer keys (`A2A_PEERS`), computed at
    /// construction: a target matching one of these is an explicitly
    /// configured peer.
    static_peer_keys: StaticPeerKeys,
}

impl A2aClientCtx {
    /// List the discovered agents (stable order by namespace, then name).
    pub fn list_agents(&self) -> Vec<AgentEntry> {
        let mut agents: Vec<AgentEntry> = self.agents.values().cloned().collect();
        agents.sort_by(|a, b| {
            a.namespace
                .cmp(&b.namespace)
                .then_with(|| a.name.cmp(&b.name))
        });
        agents
    }

    /// Resolve an agent by name or "namespace/name" reference.
    ///
    /// If target contains a '/', it is treated as an exact (namespace, name) pair.
    /// Otherwise, if a default namespace is set, (default_namespace, target) is
    /// tried first. If not found or no default namespace, matching across all
    /// namespaces is checked: if exactly one agent matches `target`, it is returned;
    /// if multiple namespaces have an agent with that name, resolution returns `None`
    /// to avoid ambiguity and shadowing.
    pub fn agent(&self, target: &str) -> Option<&AgentEntry> {
        if let Some((ns, name)) = target.split_once('/') {
            return self.agents.get(&(ns.to_string(), name.to_string()));
        }
        if let Some(ref def_ns) = self.default_namespace {
            if let Some(entry) = self.agents.get(&(def_ns.clone(), target.to_string())) {
                return Some(entry);
            }
        }
        let matches: Vec<&AgentEntry> = self
            .agents
            .iter()
            .filter(|((_, name), _)| name == target)
            .map(|(_, entry)| entry)
            .collect();
        if matches.len() == 1 {
            Some(matches[0])
        } else {
            None
        }
    }

    /// Resolve a send/reply target of the per-job self-name form
    /// `<agent>[/<task_id>]` (e.g. `kubeadp-agent-worker-service/<job_id>` or
    /// `opencode/another-agent/<job_id>`).
    ///
    /// Target resolution order:
    /// 1. exact registry match on the full target (a real `namespace/name` pair
    ///    or a bare name), which wins -- the target names a discovered agent
    ///    verbatim;
    /// 2. otherwise, if the target is `<name>/<rest>` (with a single `/`), try
    ///    `<name>` as the agent (in the default namespace, else unique) and the
    ///    `<rest>` as the task id;
    /// 3. otherwise `None` (the target names no agent).
    ///
    /// The split keeps replies to the per-job self-name ADDressing the right
    /// agent while carrying the job id as the A2A `task_id`.
    pub fn resolve_agent_task(&self, target: &str) -> Option<(&AgentEntry, Option<String>)> {
        if let Some(entry) = self.agent(target) {
            return Some((entry, None));
        }
        // A trailing task-id segment: `<name>/<rest>` with exactly one '/'.
        if target.bytes().filter(|&b| b == b'/').count() == 1 {
            if let Some((name, rest)) = target.split_once('/') {
                if !rest.is_empty() {
                    if let Some(entry) = self.agent(name) {
                        return Some((entry, Some(rest.to_string())));
                    }
                }
            }
        }
        None
    }

    /// The configured sender self-name.
    pub fn self_name(&self) -> &str {
        &self.self_name
    }

    /// Build a client for the agent's endpoint.
    ///
    /// The connection base is the cluster-internal Service URL, unless the
    /// `A2A_URL_OVERRIDES` test/development seam (`name=url,...` or
    /// `namespace/name=url,...`) maps this agent to another base (e.g. an
    /// in-process server on 127.0.0.1).
    ///
    /// Interceptors for `entry`, honoring the N9 secret-header guard:
    /// authentication interceptors are attached ONLY when `base` is an
    /// explicitly configured peer (`A2A_PEERS` or `A2A_URL_OVERRIDES`) or an
    /// HTTPS endpoint, never when `entry` was merely discovered over plain HTTP.
    fn interceptors_for(
        &self,
        entry: &AgentEntry,
        base: &str,
        override_configured: bool,
    ) -> Vec<Arc<dyn CallInterceptor>> {
        let is_static = self
            .static_peer_keys
            .contains(&(entry.namespace.clone(), entry.name.clone()));
        // A peer discovered as an in-cluster Service keeps the exact URL built
        // from its own name and namespace (`http://<name>.<ns>.svc:<port>`);
        // the mesh bearer is audience-scoped and short-lived, so it is
        // attached there too. Without it every discovered peer would refuse
        // the call (default deny) and the mesh would be inert.
        let in_cluster_service =
            base == entry.url && is_exact_service_url(base, &entry.name, &entry.namespace);
        if secret_header_allowed(base, override_configured, is_static || in_cluster_service) {
            self.interceptors.clone()
        } else {
            Vec::new()
        }
    }

    fn client_for(&self, entry: &AgentEntry) -> Result<A2AClient<RestTransport>, String> {
        let override_base = url_override(&entry.name, &entry.namespace);
        let base = override_base.clone().unwrap_or_else(|| entry.url.clone());
        let http = shared_peer_client()?;
        let transport = RestTransport::new(http, base.trim_end_matches('/').to_string());
        let interceptors = self.interceptors_for(entry, &base, override_base.is_some());
        Ok(A2AClient::new(transport).with_interceptors(interceptors))
    }

    /// Compute the outgoing hop and refuse when it exceeds [`MAX_HOP`].
    ///
    /// The incoming hop (from the forwarded message's metadata) is
    /// incremented for the hop this message will carry.
    fn next_hop(&self, incoming_hop: Option<u32>) -> Result<u32, String> {
        let hop = incoming_hop.unwrap_or(0) + 1;
        if hop > MAX_HOP {
            return Err(format!(
                "hop limit reached: this message is at hop {hop} (max {MAX_HOP}); refusing to forward further"
            ));
        }
        Ok(hop)
    }

    /// Build the tagged A2A message for `send_message` (pure, so tests can
    /// inspect the metadata without a network round trip).
    fn build_send_message(
        &self,
        text: &str,
        context_id: Option<String>,
        task_id: Option<String>,
        incoming_hop: Option<u32>,
    ) -> Result<Message, String> {
        let text = text.trim();
        if text.is_empty() {
            return Err("message text must not be empty".to_string());
        }
        // The peer's A2A ingress refuses text above the cap (it never
        // truncates), so refuse here with the limit named: an inline payload
        // above the cap must be split into smaller messages or handed over by
        // the orchestrator (see DOCS.md 4.5). The error names the byte limit.
        if text.len() > super::ingress::MAX_INGRESS_TEXT_BYTES {
            return Err(format!(
                "message text too large: {} bytes; the A2A ingress cap is {} bytes -- split the content across smaller messages or let the orchestrator collect the work",
                text.len(),
                super::ingress::MAX_INGRESS_TEXT_BYTES
            ));
        }
        let hop = self.next_hop(incoming_hop)?;
        let mut message = Message::new(Role::User, vec![Part::text(text)]);
        // The hop token binds the message id the receiver replays against;
        // an SDK Message always carries one, but a fresh id is minted when
        // it is somehow absent so the token can never bind an empty key.
        if message.message_id.trim().is_empty() {
            message.message_id = crate::core::a2a::ingress::fresh_message_id();
        }
        message.context_id = context_id;
        message.task_id = task_id;
        let mut metadata = HashMap::new();
        metadata.insert(
            META_SENDER.to_string(),
            serde_json::json!(self.self_name.as_ref()),
        );
        metadata.insert(META_HOP.to_string(), serde_json::json!(hop));
        // The receiver no longer trusts the sender's `a2a.hop` integer: when
        message.metadata = Some(metadata);
        Ok(message)
    }

    /// Send a text message to the given agent (by name or namespace/name),
    /// tagging it with the sender name and the next hop.
    ///
    /// The target may also be the per-job self-name form `<name>/<task_id>`
    /// (e.g. the `claimed sender` of a message from a job): the `<name>` is
    /// resolved as the agent and, when the caller passes no explicit
    /// `task_id`, the `<task_id>` becomes the message's A2A task id.
    pub async fn send_message(
        &self,
        agent: &str,
        text: &str,
        context_id: Option<String>,
        task_id: Option<String>,
        incoming_hop: Option<u32>,
    ) -> Result<serde_json::Value, String> {
        let (entry, suffix_task) = self
            .resolve_agent_task(agent)
            .ok_or_else(|| format!("no A2A agent named '{agent}' in the registry"))?;
        // An explicit task_id wins; otherwise the suffix of a per-job self-name
        // target fills it (so a reply to `<worker>/<job>` addresses that job).
        let task_id = task_id.or(suffix_task);

        let message = self.build_send_message(text, context_id, task_id, incoming_hop)?;
        // The outgoing hop the message carries (the sender's summary).
        let hop = message
            .metadata
            .as_ref()
            .and_then(|m| m.get(META_HOP))
            .and_then(|h| h.as_u64())
            .unwrap_or(0) as u32;

        // A member of several jobsets (an agent started by another agent holds its own default jobset
        let client = self.client_for(entry)?;
        let req = SendMessageRequest {
            message,
            configuration: None,
            metadata: None,
            tenant: None,
        };
        let resp = client
            .send_message(&req)
            .await
            .map_err(|e| format!("send_message to {agent}: {e}"))?;
        // The fixed-shape success summary: the message WAS delivered, so the
        // result must never depend on the peer task's history/artifact size
        // (an oversized full task once replaced a delivered message with the
        // response-cap error). Fields: id, contextId, status.state, hop,
        // delivered, delivery.
        Ok(send_summary(&resp, hop))
    }

    /// Fetch the current state of a task from the given agent (by name or
    /// namespace/name). `agent` may also be `<name>/<task_id>`, in which case
    /// the suffix is the task id (and an empty `task_id` argument is filled
    /// from it). `history_length` (optional) is the number of history entries
    /// the bounded result keeps (`0..=GET_TASK_HISTORY_MAX`, default
    /// [`GET_TASK_HISTORY_DEFAULT`]); the result is bounded by [`bound_task`]
    /// and never depends on the peer task's history size.
    pub async fn get_task(
        &self,
        agent: &str,
        task_id: &str,
        history_length: Option<usize>,
    ) -> Result<serde_json::Value, String> {
        let (entry, suffix_task) = self
            .resolve_agent_task(agent)
            .ok_or_else(|| format!("no A2A agent named '{agent}' in the registry"))?;
        let task_id = if !task_id.trim().is_empty() {
            task_id.trim().to_string()
        } else {
            suffix_task.ok_or_else(|| "task_id must not be empty".to_string())?
        };

        let req = GetTaskRequest {
            id: task_id,
            history_length: None,
            tenant: None,
        };
        let client = self.client_for(entry)?;
        let task = client
            .get_task(&req)
            .await
            .map_err(|e| format!("get_task on {agent}: {e}"))?;
        // The bounded result: task state plus at most the last N history
        // entries, every text truncated with an explicit marker (never the
        // response-cap error for a valid task).
        let history_length = history_length
            .unwrap_or(GET_TASK_HISTORY_DEFAULT)
            .min(GET_TASK_HISTORY_MAX);
        let value =
            serde_json::to_value(task).map_err(|e| format!("failed to encode task: {e}"))?;
        Ok(bound_task(value, history_length))
    }
}

/// The process-wide shared HTTP client for peer A2A traffic (`mcp-a2a`).
///
/// Built ONCE per process (a `OnceLock`) with bounded connect and per-request
/// timeouts and reused by every `client_for` call: the old code constructed a
/// fresh client (and with it a fresh connection pool) for every
/// `send_message`/`get_task`/`reply` call. Sharing the client reuses the
/// connection pool across calls and, crucially, means the bounded timeouts on
/// a single shared client apply to EVERY A2A HTTP call, so a hung or
/// unreachable hub/peer always fails closed with a clear error within the
/// deadline.
pub(crate) fn shared_peer_client() -> Result<reqwest::Client, String> {
    static CLIENT: std::sync::OnceLock<Result<reqwest::Client, String>> =
        std::sync::OnceLock::new();
    CLIENT
        .get_or_init(|| {
            builder_with_server_ca()?
                .connect_timeout(A2A_CONNECT_TIMEOUT)
                .timeout(A2A_REQUEST_TIMEOUT)
                .build()
                .map_err(|e| format!("failed to build HTTP client: {e}"))
        })
        .clone()
}

/// The delivery a successful send can tell from the peer's response: a task
/// state `submitted` (the message sits in the peer's durable A2A inbox, the
/// escalation ladder picks the transport) is `queued`; anything else (the
/// peer accepted the message into its live input channel) is `injected`.
/// `resume_after_ack` is not knowable at send time (the ladder picks it after
/// the ack window); a terminal/unknown target refuses the send (the tool
/// error).
fn delivery_of_response(resp: &SendMessageResponse) -> &'static str {
    if let SendMessageResponse::Task(t) = resp {
        if let Some(meta) = &t.metadata {
            if let Some(d) = meta.get("delivery").and_then(|v| v.as_str()) {
                return match d {
                    "queued" => "queued",
                    "claimed" => "claimed",
                    "injected" => "injected",
                    _ => "injected",
                };
            }
        }
    }
    let state = match resp {
        SendMessageResponse::Task(t) => {
            serde_json::to_value(&t.status.state).unwrap_or(serde_json::Value::Null)
        }
        SendMessageResponse::Message(_) => serde_json::Value::Null,
    };
    if state == serde_json::json!("TASK_STATE_SUBMITTED") {
        "queued"
    } else {
        "injected"
    }
}

/// The fixed-shape result of a successful `send_message`/`reply`:
/// `{id, contextId, status: {state}, hop, delivered, delivery}` -- small,
/// fixed, never dependent on the peer task's history/artifact size.
fn send_summary(resp: &SendMessageResponse, hop: u32) -> serde_json::Value {
    let (id, context_id, state) = match resp {
        SendMessageResponse::Task(t) => (
            serde_json::json!(t.id),
            if t.context_id.is_empty() {
                serde_json::Value::Null
            } else {
                serde_json::json!(t.context_id)
            },
            serde_json::to_value(&t.status.state).unwrap_or(serde_json::Value::Null),
        ),
        SendMessageResponse::Message(m) => (
            serde_json::json!(m.message_id),
            m.context_id
                .as_ref()
                .map(|c| serde_json::json!(c))
                .unwrap_or(serde_json::Value::Null),
            serde_json::Value::Null,
        ),
    };
    serde_json::json!({
        "id": id,
        "contextId": context_id,
        "status": { "state": state },
        "hop": hop,
        "delivered": true,
        "delivery": delivery_of_response(resp),
    })
}

/// Error returned when building the client context / discovery fails.
#[derive(Debug, thiserror::Error)]
pub enum DiscoveryError {
    #[error("kubernetes API error: {0}")]
    KubeApi(String),
    #[error("service-account token error: {0}")]
    Token(String),
    #[error("invalid response from kubernetes API: {0}")]
    InvalidResponse(String),
    #[error("operator directory error: {0}")]
    Directory(String),
}

/// Read a file's contents trimmed, from a path or a literal override.
fn read_optional(path: &str) -> Option<String> {
    std::fs::read_to_string(path)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

/// Fetch an agent card from `<base_url>/.well-known/agent-card.json`.
/// Rejects bodies larger than [`MAX_CARD_BYTES`] before or during reading.
async fn fetch_agent_card(client: &reqwest::Client, base_url: &str) -> Option<serde_json::Value> {
    let url = format!(
        "{}/.well-known/agent-card.json",
        base_url.trim_end_matches('/')
    );
    let resp = client.get(&url).send().await.ok()?;
    if !resp.status().is_success() {
        return None;
    }
    if let Some(len) = resp.content_length() {
        if len > MAX_CARD_BYTES as u64 {
            return None;
        }
    }
    // Stream up to MAX_CARD_BYTES + 1 to detect oversized bodies without content-length header
    let mut stream = resp.bytes_stream();
    let mut buf = Vec::new();
    while let Some(chunk) = stream.next().await {
        let chunk = chunk.ok()?;
        if buf.len() + chunk.len() > MAX_CARD_BYTES {
            return None;
        }
        buf.extend_from_slice(&chunk);
    }
    serde_json::from_slice(&buf).ok()
}

/// Build the client context by discovering peer agents.
///
/// The discovery source is injectable for tests: `list_services` is called
/// with the resolved API base and the (possibly `None`) bearer token, and
/// must return the already label-filtered Services as `items` JSON values.
/// This path is kept for tests; production discovery uses the operator
/// directory via [`build_ctx_from_directory`]. When running inside a pod the
/// service-account token is read lazily.
pub async fn build_ctx<F, Fut>(
    kube_api: Option<String>,
    list_services: F,
) -> Result<A2aClientCtx, DiscoveryError>
where
    F: Fn(&str, Option<&str>) -> Fut,
    Fut: std::future::Future<Output = Result<Vec<serde_json::Value>, String>>,
{
    let (token, _ca, namespace) = read_incluster_creds();
    // Validate incluster namespace if present
    let own_ns = namespace.filter(|ns| is_valid_rfc1123_label(ns));

    // Under production builds, kube_api overrides are ignored.
    #[cfg(feature = "test-hooks")]
    let api_override = kube_api;
    #[cfg(not(feature = "test-hooks"))]
    let api_override: Option<String> = {
        let _ = kube_api;
        None
    };

    let api_base = api_override
        .map(|s| s.trim_end_matches('/').to_string())
        .unwrap_or_else(|| "https://kubernetes.default.svc".to_string());

    let services = list_services(&api_base, token.as_deref())
        .await
        .map_err(DiscoveryError::KubeApi)?;

    // Normalize Services to (name, namespace, url) peers. The port selection
    // is the Service port named `a2a`, else the first port.
    let mut entries = Vec::new();
    for svc in services {
        let name = svc
            .get("metadata")
            .and_then(|m| m.get("name"))
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        let svc_ns = svc
            .get("metadata")
            .and_then(|m| m.get("namespace"))
            .and_then(|v| v.as_str())
            .map(|s| s.to_string())
            .or_else(|| own_ns.clone())
            .unwrap_or_default();
        let port = svc
            .get("spec")
            .and_then(|s| s.get("ports"))
            .and_then(|p| p.as_array())
            .and_then(|ports| {
                ports
                    .iter()
                    .find(|p| p.get("name").and_then(|n| n.as_str()) == Some("a2a"))
                    .or_else(|| ports.first())
            })
            .and_then(|p| p.get("port"))
            .and_then(|v| v.as_u64());
        let Some(port) = port else {
            continue;
        };
        let url = format!("http://{name}.{svc_ns}.svc:{port}");
        entries.push((name, svc_ns, url));
    }

    let http_client = builder_with_server_ca().ok().and_then(|b| {
        b.connect_timeout(A2A_CONNECT_TIMEOUT)
            .timeout(CARD_FETCH_TIMEOUT)
            .build()
            .ok()
    });

    let agents = agents_from_entries(entries, own_ns.as_deref(), &http_client).await;
    Ok(finish_ctx(agents, own_ns))
}

/// Build the client context from the OPERATOR DIRECTORY (SPEC §7.7/§7.9).
///
/// Fetches `GET {operator_url}/api/v1/a2a/v1/directory` — the operator's
/// authoritative peer index over Agents, AgentSessions and Jobs — and turns
/// each entry (`name`, `namespace`, `url`) into an agent entry. Directory
/// requests authenticate with the caller's own mesh token (audience
/// `kubeadp-mesh`, SPEC §7.3); no Kubernetes API client is involved. The
/// static `A2A_PEERS` registry is still merged in for bootstrap, and a failed
/// directory fetch is a hard [`DiscoveryError`] the caller may fall back from.
pub async fn build_ctx_from_directory(
    operator_url: &str,
    token: Option<&str>,
) -> Result<A2aClientCtx, DiscoveryError> {
    let (_tok, _ca, namespace) = read_incluster_creds();
    // Validate incluster namespace if present
    let own_ns = namespace.filter(|ns| is_valid_rfc1123_label(ns));

    let url = format!(
        "{}/api/v1/a2a/v1/directory",
        operator_url.trim_end_matches('/')
    );
    let client = builder_with_server_ca()
        .map_err(DiscoveryError::Directory)?
        .connect_timeout(A2A_CONNECT_TIMEOUT)
        // Bound the whole directory request well below the MCP tool timeout.
        .timeout(A2A_REQUEST_TIMEOUT)
        .build()
        .map_err(|e| DiscoveryError::Directory(format!("failed to build HTTP client: {e}")))?;

    let mut req = client.get(&url);
    if let Some(tok) = token {
        if let Ok(v) = reqwest::header::HeaderValue::from_str(&format!("Bearer {tok}")) {
            req = req.header(reqwest::header::AUTHORIZATION, v);
        }
    }
    let resp = req
        .send()
        .await
        .map_err(|e| DiscoveryError::Directory(format!("request {url}: {e}")))?;
    if !resp.status().is_success() {
        let status = resp.status();
        let body = resp.text().await.unwrap_or_default();
        return Err(DiscoveryError::Directory(format!(
            "operator directory returned {status}: {body}"
        )));
    }
    let json: serde_json::Value = resp
        .json()
        .await
        .map_err(|e| DiscoveryError::Directory(format!("invalid directory response: {e}")))?;

    let mut entries = Vec::new();
    let items = json
        .get("entries")
        .and_then(|e| e.as_array())
        .cloned()
        .unwrap_or_default();
    for entry in items {
        let name = entry
            .get("name")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        let ns = entry
            .get("namespace")
            .and_then(|v| v.as_str())
            .map(|s| s.to_string())
            .or_else(|| own_ns.clone())
            .unwrap_or_default();
        let url = entry
            .get("url")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string();
        if name.is_empty() || url.is_empty() {
            continue;
        }
        entries.push((name, ns, url));
    }

    let http_client = builder_with_server_ca().ok().and_then(|b| {
        b.connect_timeout(A2A_CONNECT_TIMEOUT)
            .timeout(CARD_FETCH_TIMEOUT)
            .build()
            .ok()
    });

    let agents = agents_from_entries(entries, own_ns.as_deref(), &http_client).await;

    // M3 (SPEC §7.9 `GET /a2a/v1/policy`): the data plane's policy bundle is
    // fetched alongside the directory and installed into the process-wide
    // enforcer (the PEP the auth layers consult; a failed or stale bundle is
    // only a hard failure once the operator has published A2APolicy objects).
    // A fetch failure is NOT a directory error: mixed behaviour (no A2APolicy
    // objects) must keep today's data plane running even if the operator is
    // temporarily unreachable here.
    crate::core::a2a::policy::set_bootstrap(operator_url.to_string(), token.map(str::to_string));
    crate::core::a2a::policy::spawn_refresh_loop();
    if let Ok(Some(bundle)) = crate::core::a2a::policy::fetch_policy_bundle(
        operator_url,
        token,
        crate::core::a2a::policy::global_enforcer()
            .bundle()
            .map(|b| b.revision),
    )
    .await
    {
        crate::core::a2a::policy::install_global(bundle);
    }

    Ok(finish_ctx(agents, own_ns))
}

/// Build the [`AgentEntry`] registry from normalized `(name, namespace, url)`
/// peers: RFC 1123 validation, a best-effort card fetch, and the static
/// `A2A_PEERS` merge (discovered entries win, `or_insert`). Shared by every
/// discovery source.
async fn agents_from_entries(
    entries: Vec<(String, String, String)>,
    own_ns: Option<&str>,
    http_client: &Option<reqwest::Client>,
) -> HashMap<(String, String), AgentEntry> {
    let mut agents = HashMap::new();
    // Enforce RFC 1123 validation on discovered name and namespace
    let valid = entries
        .into_iter()
        .filter(|(name, ns, _)| is_valid_rfc1123_label(name) && is_valid_rfc1123_label(ns));
    // Several at a time: a peer that does not answer costs its full timeout.
    // `buffered` keeps the order, the first entry of a name wins.
    let mut with_cards = futures::stream::iter(valid)
        .map(|(name, ns, url)| async move {
            let card = if let Some(client) = http_client {
                let fetch_url = url_override(&name, &ns).unwrap_or_else(|| url.clone());
                tokio::time::timeout(CARD_FETCH_TIMEOUT, fetch_agent_card(client, &fetch_url))
                    .await
                    .ok()
                    .flatten()
            } else {
                None
            };
            (name, ns, url, card)
        })
        .buffered(CARD_FETCHES_AT_ONCE);
    while let Some((name, ns, url, card)) = with_cards.next().await {
        // Agents are keyed by (namespace, name). Locally discovered/existing entries are preserved
        // and cannot be overwritten by conflicting peers.
        agents
            .entry((ns.clone(), name.clone()))
            .or_insert(AgentEntry {
                name,
                namespace: ns,
                url,
                card,
            });
    }

    drop(with_cards);

    // Static peer registry (`A2A_PEERS`): merges into the same registry.
    // Discovered entries win (or_insert): a static entry only fills a name the
    // directory discovery did not return. This is what keeps the MCP server
    // usable WITHOUT operator access.
    for (ns, name, url) in static_peers(own_ns) {
        agents
            .entry((ns.clone(), name.clone()))
            .or_insert(AgentEntry {
                name: name.clone(),
                namespace: ns,
                url,
                card: None,
            });
    }
    agents
}

/// Finish a client context around an already-built agent registry: resolve the
/// self-name and attach the interceptors and the static
/// peer keys. Shared by every discovery source.
fn finish_ctx(
    agents: HashMap<(String, String), AgentEntry>,
    own_ns: Option<String>,
) -> A2aClientCtx {
    let self_name: Arc<str> = std::env::var("A2A_SELF_NAME")
        .ok()
        .filter(|s| is_valid_self_name(s))
        .or_else(|| {
            // The banner hostname is the closest in-pod identity available.
            std::fs::read_to_string("/proc/self/comm")
                .ok()
                .map(|s| s.trim().to_string())
                .filter(|s| is_valid_rfc1123_label(s))
        })
        .unwrap_or_else(|| "kubeadp-agent".to_string())
        .into();

    let (interceptors, static_peer_keys) = client_ctx_parts(own_ns.as_deref());
    A2aClientCtx {
        agents: Arc::new(agents),
        self_name,
        default_namespace: own_ns,
        interceptors,
        static_peer_keys,
    }
}

/// The explicitly configured static peer keys (`A2A_PEERS`), keyed by
/// (namespace, name).
type StaticPeerKeys = Arc<HashSet<(String, String)>>;

/// The shared construction pieces of a client context: the always-on
/// interceptors and the explicitly configured static peer keys.
type ClientCtxParts = (Vec<Arc<dyn CallInterceptor>>, StaticPeerKeys);

fn client_ctx_parts(default_namespace: Option<&str>) -> ClientCtxParts {
    let keys: HashSet<(String, String)> = static_peers(default_namespace)
        .into_iter()
        .map(|(ns, name, _)| (ns, name))
        .collect();
    (interceptors_from_env(), Arc::new(keys))
}

/// An empty client context (no discovered agents). Used by the MCP server when
/// startup discovery fails, so the stdio server still starts and every tool
/// reports a clear error instead of the process exiting.
pub fn empty_ctx() -> A2aClientCtx {
    let (interceptors, static_peer_keys) = client_ctx_parts(None);
    A2aClientCtx {
        agents: Arc::new(HashMap::new()),
        self_name: "kubeadp-agent".into(),
        default_namespace: None,
        interceptors,
        static_peer_keys,
    }
}

/// A client context built purely from the static `A2A_PEERS` registry (used
/// when the Kubernetes discovery fails or is unavailable, e.g. a sandboxed
/// job with no service-account token). Same self-name handling as
/// [`build_ctx`]; no cards are fetched (no cluster).
pub fn static_peers_ctx() -> A2aClientCtx {
    let (_token, _ca, namespace) = read_incluster_creds();
    let own_ns = namespace.filter(|ns| is_valid_rfc1123_label(ns));
    let mut agents = HashMap::new();
    for (ns, name, url) in static_peers(own_ns.as_deref()) {
        agents.insert(
            (ns.clone(), name.clone()),
            AgentEntry {
                name: name.clone(),
                namespace: ns,
                url,
                card: None,
            },
        );
    }
    let self_name: Arc<str> = std::env::var("A2A_SELF_NAME")
        .ok()
        .filter(|s| is_valid_self_name(s))
        .unwrap_or_else(|| "kubeadp-agent".to_string())
        .into();
    let (interceptors, static_peer_keys) = client_ctx_parts(own_ns.as_deref());
    A2aClientCtx {
        agents: Arc::new(agents),
        self_name,
        default_namespace: own_ns,
        interceptors,
        static_peer_keys,
    }
}

/// Whether `s` is a usable `A2A_SELF_NAME`. Accepts either a bare RFC 1123
/// label (the pod/Service name) or the per-job form `<label>/<segment>` (the
/// agent prefix plus a task/job-id suffix, e.g.
/// `kubeadp-agent-worker-service/<job_id>`). The `/`-suffix must not conflict
/// with the `namespace/name` agent syntax, so only ONE `/` is allowed and both
/// halves must be valid RFC 1123 segments.
pub fn is_valid_self_name(s: &str) -> bool {
    match s.split_once('/') {
        None => is_valid_rfc1123_label(s),
        Some((prefix, suffix)) => {
            !prefix.is_empty()
                && !suffix.is_empty()
                && s.bytes().filter(|&b| b == b'/').count() == 1
                && is_valid_rfc1123_label(prefix)
                && is_valid_rfc1123_label(suffix)
        }
    }
}

/// A [`CallInterceptor`] that attaches the agent's projected mesh ServiceAccount
/// token (`KUBEADP_A2A_SA_TOKEN_FILE`, falling back to the pod SA token) as an
/// `Authorization: Bearer <token>` header on every outgoing A2A request.
/// Reading the token on each call ensures renewed tokens take effect immediately.
struct MeshBearerInterceptor;

#[async_trait]
impl CallInterceptor for MeshBearerInterceptor {
    async fn before(&self, _method: &str, params: &mut ServiceParams) -> Result<(), A2AError> {
        if let Some(tok) = crate::core::a2a::stream::mesh_token() {
            params
                .entry("authorization".to_string())
                .or_default()
                .push(format!("Bearer {tok}"));
        }
        Ok(())
    }
}

/// The interceptors to attach to outgoing requests, built once. They are
/// attached by [`A2aClientCtx::interceptors_for`] only when
/// [`secret_header_allowed`] permits it.
fn interceptors_from_env() -> Vec<Arc<dyn CallInterceptor>> {
    vec![Arc::new(MeshBearerInterceptor)]
}

fn read_incluster_creds() -> (Option<String>, Option<String>, Option<String>) {
    (
        read_optional(SA_TOKEN_PATH),
        read_optional(SA_CA_PATH),
        read_optional(SA_NAMESPACE_PATH),
    )
}

/// Whether authentication headers may be attached to a request toward
/// `base` (N9): only to an HTTPS endpoint or to an explicitly configured peer
/// (a static `A2A_PEERS` entry or an `A2A_URL_OVERRIDES` mapping). Never to a
/// peer merely discovered over plain HTTP.
/// Whether `url` is exactly `http://<name>.<namespace>.svc:<port>` (optional
/// trailing `/`) with a numeric port: no userinfo, path, query or other host.
fn is_exact_service_url(url: &str, name: &str, namespace: &str) -> bool {
    let prefix = format!("http://{name}.{namespace}.svc:");
    let Some(rest) = url.strip_prefix(&prefix) else {
        return false;
    };
    let port = rest.strip_suffix('/').unwrap_or(rest);
    !port.is_empty() && port.len() <= 5 && port.bytes().all(|b| b.is_ascii_digit())
}

fn secret_header_allowed(base: &str, override_configured: bool, static_peer: bool) -> bool {
    base.trim_end_matches('/').starts_with("https://") || override_configured || static_peer
}

/// Resolve a service-name -> base-URL override for tests.
///
/// Under production builds, URL overrides are disabled. In `test-hooks` builds,
/// `A2A_URL_OVERRIDES` is a comma-separated `name=url` or
/// `namespace/name=url` list (also accepting whitespace around separators).
/// A `namespace/name` override matches only the agent in that namespace and
/// wins over a bare-name override; a bare `name` applies to every agent with
/// that name (used by the single-peer tests). Returns `None` when unset or the
/// key does not match.
fn url_override(name: &str, namespace: &str) -> Option<String> {
    #[cfg(feature = "test-hooks")]
    {
        let Ok(overrides) = std::env::var("A2A_URL_OVERRIDES") else {
            return None;
        };
        let mut fallback: Option<String> = None;
        for pair in overrides.split(',') {
            let Some((key, url)) = pair.split_once('=') else {
                continue;
            };
            let key = key.trim();
            let url = url.trim().to_string();
            if key == format!("{namespace}/{name}") {
                return Some(url);
            }
            if key == name {
                fallback = Some(url);
            }
        }
        fallback
    }
    #[cfg(not(feature = "test-hooks"))]
    {
        let _ = (name, namespace);
        None
    }
}

/// The base URLs of the statically configured peers (`A2A_PEERS`), for the
/// jobset end propagation (SPEC §7.16).
pub fn static_peer_urls() -> Vec<String> {
    static_peers(None)
        .into_iter()
        .map(|(_, _, url)| url)
        .collect()
}

/// Parse the `A2A_PEERS` static peer registry into (namespace, name) -> URL
/// entries.
///
/// The format is a comma-separated list of `name=url` or `namespace/name=url`
/// pairs (whitespace around separators is accepted). A bare `name` is placed
/// in the DEFAULT namespace (the pod's own namespace, when known, else `""`).
/// Malformed pairs (no `=`, empty name/url) and non-RFC1123 names/namespaces
/// are skipped, never fatal -- a typo in one entry must not kill the whole
/// registry.
fn static_peers(default_namespace: Option<&str>) -> Vec<(String, String, String)> {
    let Ok(peers) = std::env::var(A2A_PEERS_ENV) else {
        return Vec::new();
    };
    let default = default_namespace.unwrap_or("").to_string();
    let mut out = Vec::new();
    for pair in peers.split(',') {
        let Some((key, url)) = pair.split_once('=') else {
            continue;
        };
        let key = key.trim();
        let url = url.trim();
        if key.is_empty() || url.trim().is_empty() {
            continue;
        }
        let (ns, name) = match key.split_once('/') {
            Some((ns, name)) => (ns.trim().to_string(), name.trim().to_string()),
            None => (default.clone(), key.to_string()),
        };
        // The name must always be a valid RFC 1123 label; the namespace too,
        // EXCEPT the `""` sentinel (no known namespace): a bare `name` with an
        // unknown pod namespace is still a usable entry (resolved later by the
        // discovery context that knows the default namespace).
        if !is_valid_rfc1123_label(&name) || (!ns.is_empty() && !is_valid_rfc1123_label(&ns)) {
            continue;
        }
        out.push((ns, name, url.to_string()));
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn ctx_with(agents: Vec<(&str, &str, &str)>) -> A2aClientCtx {
        let mut map = HashMap::new();
        for (name, ns, url) in agents {
            map.insert(
                (ns.to_string(), name.to_string()),
                AgentEntry {
                    name: name.to_string(),
                    namespace: ns.to_string(),
                    url: url.to_string(),
                    card: None,
                },
            );
        }
        A2aClientCtx {
            agents: Arc::new(map),
            self_name: "test-self".into(),
            default_namespace: None,
            interceptors: Vec::new(),
            static_peer_keys: Arc::new(HashSet::new()),
        }
    }

    #[test]
    fn hop_increments_and_bounds() {
        let ctx = ctx_with(vec![("alpha", "ops", "http://alpha.ops.svc:8080")]);
        assert_eq!(MAX_HOP, 4);
        // Incoming hop 0 -> outgoing hop 1 (allowed).
        let msg = ctx
            .build_send_message("hello", None, None, Some(0))
            .unwrap();
        assert_eq!(
            msg.metadata.as_ref().unwrap()[META_HOP],
            serde_json::json!(1)
        );
        assert_eq!(
            msg.metadata.as_ref().unwrap()[META_SENDER],
            serde_json::json!("test-self")
        );
        // No incoming hop -> outgoing hop 1.
        let msg2 = ctx.build_send_message("hi", None, None, None).unwrap();
        assert_eq!(
            msg2.metadata.as_ref().unwrap()[META_HOP],
            serde_json::json!(1)
        );
        // Incoming hop 4 -> outgoing hop 5 -> refused.
        assert!(ctx.build_send_message("x", None, None, Some(4)).is_err());
        assert!(ctx.next_hop(Some(3)).unwrap() == 4);
        assert!(ctx.next_hop(Some(4)).is_err());
    }

    #[test]
    fn empty_text_is_refused() {
        let ctx = ctx_with(vec![("alpha", "ops", "http://alpha.ops.svc:8080")]);
        assert!(ctx.build_send_message("   ", None, None, None).is_err());
    }

    #[test]
    fn exact_service_url_rule() {
        assert!(is_exact_service_url("http://a.ops.svc:8080", "a", "ops"));
        assert!(is_exact_service_url("http://a.ops.svc:8080/", "a", "ops"));
        assert!(!is_exact_service_url("http://a.ops.svc:8080", "b", "ops"));
        assert!(!is_exact_service_url("http://a.ops.svc:8080", "a", "other"));
        assert!(!is_exact_service_url(
            "http://a.ops.svc:80@evil.example.org",
            "a",
            "ops"
        ));
        assert!(!is_exact_service_url(
            "http://a.ops.svc:80@evil.example.org:80",
            "a",
            "ops"
        ));
        assert!(!is_exact_service_url("http://a.ops.svc:8080/x", "a", "ops"));
        assert!(!is_exact_service_url(
            "http://a.ops.svc:80.evil.example.org",
            "a",
            "ops"
        ));
        assert!(!is_exact_service_url("http://a.ops.svc:", "a", "ops"));
        assert!(!is_exact_service_url("https://a.ops.svc:8080", "a", "ops"));
        assert!(!is_exact_service_url(
            "http://a.ops.svc.evil.example.org:80",
            "a",
            "ops"
        ));
    }

    #[test]
    fn mesh_bearer_attached_to_discovered_service_peer() {
        let ctx = ctx_with(vec![("alpha", "ops", "http://alpha.ops.svc:8080")]);
        let entry = ctx
            .agents
            .get(&("ops".to_string(), "alpha".to_string()))
            .unwrap()
            .clone();
        let mut ctx2 = ctx.clone();
        ctx2.interceptors = vec![Arc::new(MeshBearerInterceptor)];
        assert_eq!(ctx2.interceptors_for(&entry, &entry.url, false).len(), 1);
        assert_eq!(
            ctx2.interceptors_for(&entry, "http://alpha.ops.svc:8080@evil.example.org", false)
                .len(),
            0
        );
    }

    #[test]
    fn secret_header_only_to_explicit_or_https_peers() {
        // N9: the secret header goes only to an explicitly configured peer
        // (A2A_PEERS / URL overrides) or an HTTPS endpoint, never to a peer
        // merely discovered by Service label over plain HTTP.
        assert!(!secret_header_allowed(
            "http://svc.ns.svc:8080",
            false,
            false
        ));
        assert!(secret_header_allowed(
            "https://svc.ns.svc:8080",
            false,
            false
        ));
        assert!(secret_header_allowed("http://127.0.0.1:8080", true, false));
        assert!(secret_header_allowed("http://svc.ns.svc:8080", false, true));
        // An HTTPS override is allowed either way.
        assert!(secret_header_allowed("https://x", true, false));
    }

    #[tokio::test]
    async fn unknown_agent_is_refused() {
        let ctx = ctx_with(vec![]);
        let result = ctx.send_message("ghost", "hi", None, None, None).await;
        assert!(result.is_err());
        assert!(result.unwrap_err().contains("ghost"));
    }

    #[test]
    fn list_agents_sorts_by_namespace_then_name() {
        let ctx = ctx_with(vec![
            ("b", "ns2", "http://b.ns2.svc:1"),
            ("a", "ns1", "http://a.ns1.svc:1"),
            ("a2", "ns1", "http://a2.ns1.svc:1"),
        ]);
        let all = ctx.list_agents();
        let names: Vec<&str> = all.iter().map(|a| a.name.as_str()).collect();
        assert_eq!(names, vec!["a", "a2", "b"]);
    }

    #[test]
    fn self_name_validation_accepts_bare_and_per_job_forms() {
        assert!(is_valid_self_name("kubeadp-agent-worker-service"));
        assert!(is_valid_self_name("kubeadp-agent-worker-service/abc123def"));
        assert!(is_valid_self_name("a/b"));
        assert!(!is_valid_self_name(""));
        assert!(!is_valid_self_name("/job-id"));
        assert!(!is_valid_self_name("prefix/"));
        assert!(!is_valid_self_name("a/b/c"));
        assert!(!is_valid_self_name("Upper/Job"));
        assert!(!is_valid_self_name(&"a".repeat(64)));
        assert!(!is_valid_self_name("has:colon"));
        assert!(!is_valid_self_name("has space"));
    }

    /// `A2A_PEERS` parsing: bare names default to the pod namespace;
    /// `namespace/name` entries keep their namespace; malformed and invalid
    /// entries are skipped.
    #[test]
    fn static_peers_parses_and_filters() {
        // Serialize env mutation.
        let _g = crate::test_env_lock();

        std::env::set_var(
            A2A_PEERS_ENV,
            "worker=http://w:1, ops/peer=http://p:2, Bad-Name=http://x, has:colon=http://y, nodev=",
        );
        let peers = static_peers(Some("opencode"));
        assert!(peers.contains(&(
            "opencode".to_string(),
            "worker".to_string(),
            "http://w:1".to_string()
        )));
        assert!(peers.contains(&(
            "ops".to_string(),
            "peer".to_string(),
            "http://p:2".to_string()
        )));
        assert_eq!(
            peers.len(),
            2,
            "invalid entries are skipped: {peers:?} (Bad-Name: bad label, has:colon: bad label, nodev: empty URL)"
        );
        std::env::remove_var(A2A_PEERS_ENV);

        // Bare names with no known namespace land in "".
        std::env::set_var(A2A_PEERS_ENV, "worker=http://w:1");
        let peers = static_peers(None);
        assert_eq!(
            peers,
            vec![(
                "".to_string(),
                "worker".to_string(),
                "http://w:1".to_string()
            )]
        );
        std::env::remove_var(A2A_PEERS_ENV);
    }

    #[test]
    fn resolve_agent_task_handles_self_name_suffix() {
        let ctx = ctx_with(vec![(
            "kubeadp-agent-worker-service",
            "opencode",
            "http://kubeadp-agent-worker.default.svc:8002",
        )]);
        // Exact bare agent name -> agent, no task.
        let (entry, task) = ctx
            .resolve_agent_task("kubeadp-agent-worker-service")
            .unwrap();
        assert_eq!(entry.name, "kubeadp-agent-worker-service");
        assert!(task.is_none());

        // Per-job self name `<agent>/<job>` -> the agent + the job as the task.
        let (entry, task) = ctx
            .resolve_agent_task("kubeadp-agent-worker-service/abc123def")
            .unwrap();
        assert_eq!(entry.name, "kubeadp-agent-worker-service");
        assert_eq!(task.as_deref(), Some("abc123def"));

        // Unknown name -> None.
        assert!(ctx.resolve_agent_task("ghost").is_none());
        assert!(ctx.resolve_agent_task("ghost/task").is_none());
    }

    #[test]
    fn send_message_to_self_name_suffix_resolves_agent_and_sets_task_id() {
        // A per-job self-name target resolves to the host agent and fills the
        // message task_id from the suffix when no explicit task_id is given.
        let ctx = ctx_with(vec![(
            "kubeadp-agent-worker-service",
            "opencode",
            "http://kubeadp-agent-worker.default.svc:8002",
        )]);
        // The target `<agent>/<job>` resolves to the host agent with the job as
        // the suffix task (the resolution send_message uses).
        let (entry, suffix_task) = ctx
            .resolve_agent_task("kubeadp-agent-worker-service/job-123")
            .unwrap();
        assert_eq!(entry.name, "kubeadp-agent-worker-service");
        let suffix_task = suffix_task.expect("suffix is the task id");

        // The resolved suffix becomes the message task id (send_message's
        // `task_id.or(suffix)`).
        let msg = ctx
            .build_send_message("hi", None, Some(suffix_task), None)
            .unwrap();
        assert_eq!(
            msg.task_id.as_deref(),
            Some("job-123"),
            "suffix task id becomes the message task id"
        );

        // An explicit task_id in the tool args wins over the suffix (the
        // send_message implementation prefers the explicit argument).
        let msg = ctx
            .build_send_message("hi", None, Some("explicit".to_string()), None)
            .unwrap();
        assert_eq!(msg.task_id.as_deref(), Some("explicit"));
    }

    #[test]
    fn rfc1123_label_validation() {
        assert!(is_valid_rfc1123_label("default"));
        assert!(is_valid_rfc1123_label("my-agent-1"));
        assert!(is_valid_rfc1123_label("a"));
        assert!(!is_valid_rfc1123_label(""));
        assert!(!is_valid_rfc1123_label("-leading-dash"));
        assert!(!is_valid_rfc1123_label("trailing-dash-"));
        assert!(!is_valid_rfc1123_label("Upper-Case"));
        assert!(!is_valid_rfc1123_label("has.dots"));
        assert!(!is_valid_rfc1123_label("has/slashes"));
        assert!(!is_valid_rfc1123_label("has_underscores"));
        assert!(!is_valid_rfc1123_label(&"a".repeat(64)));
        assert!(is_valid_rfc1123_label(&"a".repeat(63)));
    }

    #[test]
    fn multi_namespace_same_name_avoids_shadowing() {
        let ctx = ctx_with(vec![
            ("worker", "team-a", "http://worker.team-a.svc:8080"),
            ("worker", "team-b", "http://worker.team-b.svc:8080"),
            ("unique", "team-a", "http://unique.team-a.svc:8080"),
        ]);
        // Unqualified "worker" is ambiguous across team-a and team-b -> None
        assert!(ctx.agent("worker").is_none());
        // Fully qualified "team-a/worker" and "team-b/worker" resolve correctly
        let a = ctx.agent("team-a/worker").expect("resolve team-a/worker");
        assert_eq!(a.namespace, "team-a");
        let b = ctx.agent("team-b/worker").expect("resolve team-b/worker");
        assert_eq!(b.namespace, "team-b");
        // Unique agent name without '/' resolves cleanly
        let u = ctx.agent("unique").expect("resolve unique");
        assert_eq!(u.namespace, "team-a");
    }

    #[tokio::test]
    async fn agent_card_size_cap_and_peer_override() {
        use tokio::io::AsyncWriteExt;
        use tokio::net::TcpListener;

        // 1. Oversized card server (> 64 KB)
        let listener_big = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr_big = listener_big.local_addr().unwrap();
        tokio::spawn(async move {
            use tokio::io::AsyncReadExt;
            if let Ok((mut sock, _)) = listener_big.accept().await {
                let mut req_buf = [0u8; 1024];
                let _ = sock.read(&mut req_buf).await;
                let big_body = format!(
                    r#"{{"name":"{}", "data":"{}"}}"#,
                    "big",
                    "x".repeat(70 * 1024)
                );
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    big_body.len(),
                    big_body
                );
                let _ = sock.write_all(resp.as_bytes()).await;
                let _ = sock.flush().await;
            }
        });

        // 2. Normal card server (< 64 KB)
        let listener_ok = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr_ok = listener_ok.local_addr().unwrap();
        tokio::spawn(async move {
            use tokio::io::AsyncReadExt;
            if let Ok((mut sock, _)) = listener_ok.accept().await {
                let mut req_buf = [0u8; 1024];
                let _ = sock.read(&mut req_buf).await;
                let ok_body = r#"{"name":"normal","version":"1.0"}"#;
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    ok_body.len(),
                    ok_body
                );
                let _ = sock.write_all(resp.as_bytes()).await;
                let _ = sock.flush().await;
            }
        });

        let client = reqwest::Client::new();
        // Oversized card rejected (returns None)
        let big_res = fetch_agent_card(&client, &format!("http://{addr_big}")).await;
        assert!(big_res.is_none());

        // Normal card accepted
        let ok_res = fetch_agent_card(&client, &format!("http://{addr_ok}")).await;
        assert!(ok_res.is_some());
        assert_eq!(ok_res.unwrap()["name"], "normal");
    }

    #[test]
    fn label_constants_are_sane() {
        assert_eq!(MAX_HOP, 4);
    }

    /// A never-answering peer hub (accepts the connection, then never
    /// responds) must fail a `send_message` CLOSED with a clear error within
    /// the shared client's request deadline -- never hang the tool call.
    #[tokio::test(flavor = "multi_thread")]
    async fn send_message_fails_closed_on_a_never_answering_peer_within_the_deadline() {
        // A listener that accepts and holds every connection without ever
        // answering (a STUCK hub, not just an unreachable one).
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let holder = tokio::spawn(async move {
            // Accept and hold each connection; never read or respond.
            for _ in 0..8 {
                let _ = listener.accept().await.ok();
            }
            tokio::time::sleep(std::time::Duration::from_secs(3600)).await;
        });

        // A context whose only agent points at the stuck listener. The
        // `A2A_URL_OVERRIDES` seam maps the peer base there.
        let mut ctx = ctx_with(vec![("stuck", "ops", "http://stuck.ops.svc:8080")]);
        let url = format!("http://{addr}");
        ctx.agents = Arc::new({
            let mut map = HashMap::new();
            map.insert(
                ("ops".to_string(), "stuck".to_string()),
                AgentEntry {
                    name: "stuck".to_string(),
                    namespace: "ops".to_string(),
                    url: url.clone(),
                    card: None,
                },
            );
            map
        });

        let start = tokio::time::Instant::now();
        let err = ctx
            .send_message("stuck", "hello", None, None, None)
            .await
            .expect_err("a stuck hub fails the send closed, it never hangs");
        let elapsed = start.elapsed();
        assert!(
            elapsed < A2A_REQUEST_TIMEOUT + std::time::Duration::from_secs(2),
            "failed closed within the request deadline: {elapsed:?}"
        );
        assert!(err.contains("send_message to stuck"), "{err}");
        holder.abort();
    }

    /// An inline message text above the A2A ingress cap is refused with the
    /// limit named (never silently truncated), before any network round trip.
    #[test]
    fn oversize_inline_text_is_refused_with_the_limit_named() {
        let ctx = ctx_with(vec![("alpha", "ops", "http://alpha.ops.svc:8080")]);
        let cap = super::super::ingress::MAX_INGRESS_TEXT_BYTES;
        let over = "x".repeat(cap + 1);
        let err = ctx.build_send_message(&over, None, None, None).unwrap_err();
        assert!(
            err.contains("too large"),
            "the refusal names the size: {err}"
        );
        assert!(
            err.contains(&cap.to_string()),
            "the error names the limit: {err}"
        );
        // A text at the cap passes the pre-send check.
        let at_cap = "x".repeat(cap);
        assert!(ctx.build_send_message(&at_cap, None, None, None).is_ok());
    }

    /// truncate_text cuts with an explicit marker naming the omitted
    /// remainder.
    #[test]
    fn truncate_text_marks_the_cut() {
        assert_eq!(truncate_text("short", 100), "short");
        let cut = truncate_text(&"a".repeat(600), 500);
        assert!(cut.starts_with(&"a".repeat(500)));
        assert!(cut.contains(TASK_TEXT_MARKER));
        assert!(cut.contains("100 characters omitted"));
    }

    /// The bounded `get_task` result: at most the last N history entries
    /// (0 = none), the cut marked with history_truncated/history_total.
    #[test]
    fn bound_task_keeps_the_last_history_entries_and_marks_the_cut() {
        let history: Vec<serde_json::Value> = (0..25)
            .map(|i| {
                serde_json::json!({
                    "message_id": format!("m{i}"),
                    "parts": [{ "text": format!("text {i}") }],
                })
            })
            .collect();
        let task = serde_json::json!({
            "id": "t-1",
            "contextId": "ctx-1",
            "status": { "state": "TASK_STATE_WORKING" },
            "history": history,
        });
        // Default N = 10: the LAST 10 entries kept (m15..m24), the cut marked.
        let bounded = bound_task(task.clone(), GET_TASK_HISTORY_DEFAULT);
        let kept = bounded["history"].as_array().unwrap();
        assert_eq!(kept.len(), 10);
        assert_eq!(kept[0]["message_id"], "m15", "the LAST entries are kept");
        assert_eq!(kept[9]["message_id"], "m24");
        assert_eq!(bounded["history_truncated"], true);
        assert_eq!(bounded["history_total"], 25);

        // history_length 0: no history at all, the cut marked.
        let bounded = bound_task(task.clone(), 0);
        assert_eq!(bounded["history"].as_array().unwrap().len(), 0);
        assert_eq!(bounded["history_truncated"], true);
        assert_eq!(bounded["history_total"], 25);

        // A history that fits is served verbatim without the cut fields.
        let bounded = bound_task(task, GET_TASK_HISTORY_MAX);
        assert_eq!(bounded["history"].as_array().unwrap().len(), 25);
        assert!(bounded.get("history_truncated").is_none());
        assert!(bounded.get("history_total").is_none());
    }

    /// Long texts (message parts, artifacts, the status message) are
    /// truncated to the fixed length with the explicit marker; identifiers
    /// stay verbatim.
    #[test]
    fn bound_task_truncates_long_texts_with_the_marker() {
        let long = "x".repeat(2000);
        let task = serde_json::json!({
            "id": "t-1",
            "metadata": { "statusMessage": long },
            "artifacts": [{ "parts": [{ "text": long }] }],
            "history": [{ "parts": [{ "text": long }] }],
        });
        let bounded = bound_task(task, 10);
        let text = serde_json::to_string(&bounded).unwrap();
        assert!(text.contains(TASK_TEXT_MARKER), "marker: {text}");
        assert!(text.len() < 4096, "bounded: {}", text.len());
        assert_eq!(bounded["id"], "t-1", "the id stays verbatim");
        let artifact_text = bounded["artifacts"][0]["parts"][0]["text"]
            .as_str()
            .unwrap();
        assert!(artifact_text.contains(TASK_TEXT_MARKER));
        assert!(
            artifact_text.chars().count() < TASK_TEXT_MAX_CHARS + 100,
            "fixed length: {} chars",
            artifact_text.chars().count()
        );
    }

    #[test]
    fn server_ca_certs_parses_bundle_from_path() {
        let dir = std::env::temp_dir().join(format!("kubeadp-ca-parse-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("ca.crt");
        std::fs::write(&path, SERVER_CA_FIXTURE_PEM).unwrap();

        let certs = server_ca_certs(path.to_str().unwrap()).expect("valid PEM bundle should parse");
        assert!(!certs.is_empty(), "at least one certificate is parsed");

        // A bundle may chain several root certs; every one of them is trusted.
        let chain = format!("{SERVER_CA_FIXTURE_PEM}\n{SERVER_CA_FIXTURE_PEM}");
        let chain_path = dir.join("chain.crt");
        std::fs::write(&chain_path, chain).unwrap();
        let many =
            server_ca_certs(chain_path.to_str().unwrap()).expect("multi-cert bundle should parse");
        assert_eq!(many.len(), 2, "every certificate in the bundle is parsed");

        // A missing file is an error, never a silent empty trust set.
        assert!(server_ca_certs(dir.join("missing.crt").to_str().unwrap()).is_err());

        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn operator_ca_reads_local_tls_listener_and_refuses_without_it() {
        use std::io::{Read, Write};

        let dir = std::env::temp_dir().join(format!("kubeadp-ca-live-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let ca_path = dir.join("ca.crt");
        std::fs::write(&ca_path, TLS_CA_PEM).unwrap();

        // Serve HTTPS with a leaf signed by TLS_CA_PEM. Pick the ring provider
        // explicitly, like the CLI does: the test binary links both the ring
        // and aws-lc-rs providers, so rustls cannot auto-detect one.
        let provider = std::sync::Arc::new(rustls::crypto::ring::default_provider());
        let config = rustls::ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()
            .expect("safe default protocol versions")
            .with_no_client_auth()
            .with_single_cert(
                vec![rustls::pki_types::CertificateDer::from(
                    TLS_LEAF_DER.to_vec(),
                )],
                rustls::pki_types::PrivatePkcs8KeyDer::from(TLS_LEAF_KEY_DER.to_vec()).into(),
            )
            .expect("leaf cert and key should form a server config");
        let config = std::sync::Arc::new(config);
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let port = listener.local_addr().unwrap().port();
        let server = std::thread::spawn(move || {
            // One connection for the trusting client, one for the refusing one.
            for _ in 0..2 {
                let Ok((stream, _)) = listener.accept() else {
                    continue;
                };
                let Ok(conn) = rustls::ServerConnection::new(config.clone()) else {
                    continue;
                };
                let mut tls = rustls::StreamOwned::new(conn, stream);
                let mut buf = [0u8; 1024];
                if tls.read(&mut buf).is_ok() {
                    let _ = tls.write_all(
                        b"HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok",
                    );
                }
            }
        });

        let url = format!("https://127.0.0.1:{port}/health");

        // A client that trusts the CA read from the file reaches the listener.
        let certs = server_ca_certs(ca_path.to_str().unwrap()).expect("test CA should parse");
        let mut builder = reqwest::blocking::Client::builder();
        for cert in certs {
            builder = builder.add_root_certificate(cert);
        }
        let trusted = builder.build().unwrap();
        let resp = trusted
            .get(&url)
            .send()
            .expect("CA-trusting client must reach the TLS listener");
        assert!(
            resp.status().is_success(),
            "server answers the CA-trusting client"
        );

        // Without that CA the very same server is refused (certificate untrusted).
        let plain = reqwest::blocking::Client::builder().build().unwrap();
        assert!(
            plain.get(&url).send().is_err(),
            "client without the CA must refuse the server certificate"
        );

        server.join().unwrap();
        std::fs::remove_dir_all(&dir).ok();
    }

    const SERVER_CA_FIXTURE_PEM: &str = "-----BEGIN CERTIFICATE-----
MIIByTCCAW+gAwIBAgIUY/3SRnBOU3Abz8qJW9Imb0H4uL0wCgYIKoZIzj0EAwIw
OjE4MDYGA1UEAwwva3ViZWFkcC1zZXJ2ZXIua3ViZWFkcC1zeXN0ZW0uc3ZjLmNs
dXN0ZXIubG9jYWwwHhcNMjYxMjI0MDYwOTUyWhcNMzYxMjIxMDYwOTUyWjA6MTgw
NgYDVQQDDC9rdWJlYWRwLXNlcnZlci5rdWJlYWRwLXN5c3RlbS5zdmMuY2x1c3Rl
ci5sb2NhbDBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABFEZShEfQg62HX5i3EXA
LJX9prgApP7/GPy3ay2Cgt2ZdHYqjvkgXYrUmWVBT1q5fZeGOjFiiVEJBv+BUjEC
oXCjUzBRMB0GA1UdDgQWBBTtbZcBEM4vrdzTcKl67I9HPIsKvzAfBgNVHSMEGDAW
gBTtbZcBEM4vrdzTcKl67I9HPIsKvzAPBgNVHRMBAf8EBTADAQH/MAoGCCqGSM49
BAMCA0gAMEUCIAXUWtbFiwJwVq1sV+wMrbrrV8pGZ2lYwqjCnnkqO7YVAiEAtt+O
dSAguRzIpTfcHeUOtYyRAcdO5A6DHnZu6jNqGMo=
-----END CERTIFICATE-----
";

    // Self-signed CA plus a server leaf signed by it (SAN IP:127.0.0.1), long
    // validity (2026-12-24 .. 2054-05-11), used by
    // `operator_ca_reads_local_tls_listener_and_refuses_without_it` to stand up
    // a local HTTPS listener without generating certificates at test time. The
    // leaf cert and key are embedded as raw DER (rustls wants DER, not PEM).
    const TLS_CA_PEM: &str = "-----BEGIN CERTIFICATE-----
MIIBizCCATGgAwIBAgIUQbDvufgwpHOvMfOxgg9px67vrIwwCgYIKoZIzj0EAwIw
GjEYMBYGA1UEAwwPa3ViZWFkcC10ZXN0LWNhMCAXDTI2MTIyNDA4NDEzN1oYDzIw
NTQwNTExMDg0MTM3WjAaMRgwFgYDVQQDDA9rdWJlYWRwLXRlc3QtY2EwWTATBgcq
hkjOPQIBBggqhkjOPQMBBwNCAASpn75uLXteSlWTqk4Wr+QHunSkPtfmnC9clRD3
CBSLChZzPc6pfQZqjdTs4zPwtXmJStOshHNfYhhCLOVY1NmRo1MwUTAdBgNVHQ4E
FgQUMUVu8FoEssq80Fu75QYL/7rRE3YwHwYDVR0jBBgwFoAUMUVu8FoEssq80Fu7
5QYL/7rRE3YwDwYDVR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNIADBFAiAHeVzH
b7ChNIgS/v5ks7YlJ52ay8jAardlqu4AINJ/AQIhANPtkRFAvJXDtq00O03tVNac
49D5rMe6n6Bu6N8L77cd
-----END CERTIFICATE-----
";

    const TLS_LEAF_DER: &[u8] = &[
        0x30, 0x82, 0x01, 0x85, 0x30, 0x82, 0x01, 0x2b, 0xa0, 0x03, 0x02, 0x01, 0x02, 0x02, 0x14,
        0x70, 0xe7, 0x64, 0x6b, 0x1a, 0xe5, 0xe0, 0x55, 0xfb, 0xe6, 0x92, 0xa7, 0xb2, 0x88, 0x49,
        0x1a, 0xc1, 0xd0, 0x75, 0xd0, 0x30, 0x0a, 0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04,
        0x03, 0x02, 0x30, 0x1a, 0x31, 0x18, 0x30, 0x16, 0x06, 0x03, 0x55, 0x04, 0x03, 0x0c, 0x0f,
        0x6b, 0x75, 0x62, 0x65, 0x61, 0x64, 0x70, 0x2d, 0x74, 0x65, 0x73, 0x74, 0x2d, 0x63, 0x61,
        0x30, 0x20, 0x17, 0x0d, 0x32, 0x36, 0x31, 0x32, 0x32, 0x34, 0x30, 0x38, 0x34, 0x31, 0x33,
        0x37, 0x5a, 0x18, 0x0f, 0x32, 0x30, 0x35, 0x34, 0x30, 0x35, 0x31, 0x31, 0x30, 0x38, 0x34,
        0x31, 0x33, 0x37, 0x5a, 0x30, 0x14, 0x31, 0x12, 0x30, 0x10, 0x06, 0x03, 0x55, 0x04, 0x03,
        0x0c, 0x09, 0x6c, 0x6f, 0x63, 0x61, 0x6c, 0x68, 0x6f, 0x73, 0x74, 0x30, 0x59, 0x30, 0x13,
        0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01, 0x06, 0x08, 0x2a, 0x86, 0x48, 0xce,
        0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00, 0x04, 0x5e, 0x70, 0xf1, 0x4d, 0xe4, 0x46, 0x51,
        0x58, 0x13, 0x01, 0x2c, 0x35, 0x35, 0x0a, 0xb4, 0x66, 0xdf, 0xac, 0xd0, 0xcb, 0x17, 0x41,
        0x5f, 0x81, 0x2f, 0x91, 0xc2, 0x71, 0x19, 0x1a, 0x81, 0xfb, 0x30, 0xec, 0x42, 0xb9, 0x47,
        0xd4, 0x8f, 0x56, 0xf5, 0x9a, 0xf7, 0xfe, 0xf3, 0x88, 0x73, 0xc7, 0xe0, 0xb2, 0xa3, 0x97,
        0xf0, 0x75, 0x46, 0xb9, 0x16, 0xd1, 0xde, 0xbf, 0xfe, 0xb3, 0x2d, 0x5b, 0xa3, 0x53, 0x30,
        0x51, 0x30, 0x0f, 0x06, 0x03, 0x55, 0x1d, 0x11, 0x04, 0x08, 0x30, 0x06, 0x87, 0x04, 0x7f,
        0x00, 0x00, 0x01, 0x30, 0x1d, 0x06, 0x03, 0x55, 0x1d, 0x0e, 0x04, 0x16, 0x04, 0x14, 0x3a,
        0xb9, 0x8d, 0x68, 0xe5, 0x57, 0x84, 0x05, 0x42, 0xac, 0x36, 0xa2, 0x20, 0x31, 0xf1, 0x1d,
        0x06, 0x4d, 0x37, 0x17, 0x30, 0x1f, 0x06, 0x03, 0x55, 0x1d, 0x23, 0x04, 0x18, 0x30, 0x16,
        0x80, 0x14, 0x31, 0x45, 0x6e, 0xf0, 0x5a, 0x04, 0xb2, 0xca, 0xbc, 0xd0, 0x5b, 0xbb, 0xe5,
        0x06, 0x0b, 0xff, 0xba, 0xd1, 0x13, 0x76, 0x30, 0x0a, 0x06, 0x08, 0x2a, 0x86, 0x48, 0xce,
        0x3d, 0x04, 0x03, 0x02, 0x03, 0x48, 0x00, 0x30, 0x45, 0x02, 0x21, 0x00, 0xdc, 0xc1, 0x7c,
        0x10, 0x1b, 0xc3, 0x12, 0x7c, 0xeb, 0xc4, 0xe8, 0xd3, 0x8e, 0x67, 0x12, 0xe3, 0x7f, 0x07,
        0xeb, 0xcb, 0xef, 0x70, 0x09, 0x95, 0xf2, 0x74, 0x29, 0x55, 0x61, 0x6e, 0x71, 0xbe, 0x02,
        0x20, 0x23, 0xbb, 0x8a, 0xd8, 0x87, 0x71, 0x44, 0x3e, 0x13, 0xa2, 0x2a, 0x39, 0xba, 0x4b,
        0x08, 0xef, 0x03, 0xc3, 0x53, 0x47, 0x7d, 0x6a, 0x37, 0xf5, 0x28, 0x50, 0x19, 0xe6, 0xc5,
        0x74, 0x77, 0xd0,
    ];

    const TLS_LEAF_KEY_DER: &[u8] = &[
        0x30, 0x81, 0x87, 0x02, 0x01, 0x00, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d,
        0x02, 0x01, 0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x04, 0x6d, 0x30,
        0x6b, 0x02, 0x01, 0x01, 0x04, 0x20, 0x12, 0x06, 0xc7, 0xa5, 0x61, 0x23, 0x09, 0x65, 0xf9,
        0x25, 0xc8, 0xf1, 0x2c, 0xd8, 0xe9, 0x34, 0xfd, 0xb4, 0x47, 0x9f, 0xdf, 0x0e, 0x03, 0x29,
        0xa3, 0xb0, 0x8e, 0xb0, 0x52, 0x1c, 0x12, 0x21, 0xa1, 0x44, 0x03, 0x42, 0x00, 0x04, 0x5e,
        0x70, 0xf1, 0x4d, 0xe4, 0x46, 0x51, 0x58, 0x13, 0x01, 0x2c, 0x35, 0x35, 0x0a, 0xb4, 0x66,
        0xdf, 0xac, 0xd0, 0xcb, 0x17, 0x41, 0x5f, 0x81, 0x2f, 0x91, 0xc2, 0x71, 0x19, 0x1a, 0x81,
        0xfb, 0x30, 0xec, 0x42, 0xb9, 0x47, 0xd4, 0x8f, 0x56, 0xf5, 0x9a, 0xf7, 0xfe, 0xf3, 0x88,
        0x73, 0xc7, 0xe0, 0xb2, 0xa3, 0x97, 0xf0, 0x75, 0x46, 0xb9, 0x16, 0xd1, 0xde, 0xbf, 0xfe,
        0xb3, 0x2d, 0x5b,
    ];
}
