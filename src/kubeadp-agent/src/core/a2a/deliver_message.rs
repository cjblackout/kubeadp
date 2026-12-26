//! The server-routed A2A delivery wire contract (`POST /api/v1/a2a/deliver`).
//!
//! The kubeadp server is the central authority for A2A: it STAMPS the
//! verified `from` sender and POSTs one [`DeliverMessage`] to the receiving
//! agent's worker or orchestrator API at `POST /api/v1/a2a/deliver`. Both
//! roles deserialize the SAME body (one shared struct), so the wire shape is
//! identical whichever side receives it:
//!
//! ```json
//! {
//!   "messageId": "m-1",
//!   "from": {"namespace":"default","agent":"ag-1","kind":"session","name":"s-1"},
//!   "to":   {"namespace":"default","agent":"worker-a","kind":"job","name":"job-1"},
//!   "contextId": "ctx-1",
//!   "text": "hello",
//!   "hop": 0
//! }
//! ```
//!
//! The receiving side treats `from` as server-stamped verified identity (it
//! never re-derives a sender from the framed content) and re-encodes it as
//! `{namespace}/{agent}/{kind}/{name}` for its sink. Fields the server always sends are still
//! `#[serde(default)]` here: a malformed or partially-filled body must never
//! fail with a 400 for an internal/server failure (the review requires
//! stability against 400 inside the agent), only the kind/name addressing and
//! the sink outcome decide the HTTP answer.

use serde::Deserialize;

/// A server-stamped `from`/`to` target: one of a job (on a worker) or a
/// session (on an orchestrator). `namespace`/`agent` are present on the wire
/// but not needed by the receiving sink (it addresses local runs by name), so
/// they are tolerated via `#[serde(default)]` rather than required.
#[derive(Debug, Default, Deserialize)]
pub struct DeliverTarget {
    #[serde(default)]
    pub namespace: Option<String>,
    #[serde(default)]
    pub agent: Option<String>,
    /// The target role: `"job"` (worker) or `"session"` (orchestrator).
    #[serde(default)]
    pub kind: String,
    /// The addressed run name: for `kind == "job"` the worker job id; for
    /// `kind == "session"` the session name.
    #[serde(default)]
    pub name: String,
}

impl DeliverTarget {
    /// The full address, `{namespace}/{agent}/{kind}/{name}`.
    pub fn address(&self) -> String {
        format!(
            "{}/{}/{}/{}",
            self.namespace.as_deref().unwrap_or_default(),
            self.agent.as_deref().unwrap_or_default(),
            self.kind,
            self.name
        )
    }
}

/// The `A2ADelivery` body the kubeadp server POSTs to a receiving agent.
#[derive(Debug, Deserialize)]
pub struct DeliverMessage {
    /// Unique A2A message id (idempotent: a repeated id on the same target is
    /// applied at most once).
    #[serde(rename = "messageId", default)]
    pub message_id: String,
    /// The server-stamped sender (never trusted from the wire beyond this).
    #[serde(default)]
    pub from: DeliverTarget,
    /// The addressed local run.
    #[serde(default)]
    pub to: DeliverTarget,
    /// Optional context id (carried but not used by the sink).
    #[serde(rename = "contextId", default)]
    pub context_id: Option<String>,
    /// The plain message text; [`DeliverMessage::framed`] is what a run gets.
    #[serde(default)]
    pub text: String,
    /// Trusted hop count (0 for a direct server route).
    #[serde(default)]
    pub hop: u32,
}

impl DeliverMessage {
    /// The text as untrusted data with its sender (SPEC §7.12): the only form
    /// in which a message reaches a run.
    pub fn framed(&self) -> String {
        super::ingress::frame_delivery(&self.from.address(), self.hop, &self.text)
    }
}
