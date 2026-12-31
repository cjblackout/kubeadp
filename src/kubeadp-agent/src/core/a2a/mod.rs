//! A2A v1 agent protocol surface (agent card + HTTP+JSON REST binding),
//! served by the official `a2a-server-lf` SDK.
//!
//! This module (behind the crate's `a2a` cargo feature, which itself depends
//! on the `server` feature) provides the server side of the A2A v1 protocol
//! for the agent wrappers. It is mounted by the wrapper roles: the
//! orchestrator merges it into its HTTP server in
//! [`crate::orchestrate::http_server::build_router`], the worker in
//! [`crate::worker::entry`].
//!
//! # SDK decision
//!
//! Since the A2A plan  was written, the official
//! [`a2a-server-lf`](https://docs.rs/a2a-server-lf) SDK
//! (`a2aproject/a2a-rs`, Apache-2.0) has matured past the "not a server
//! framework" caveat: its `rest_router`/`agent_card_router`
//! are plain axum 0.8 routers that merge into ours, and its REST error
//! envelope is the A2A-spec shape (`{"error":{"code","status","message",
//! "details"}}`, `application/problem+json`).
//!
//! The one deliberate SDK delta, documented here so it is not re-litigated:
//! the SDK maps `UNSUPPORTED_OPERATION` to HTTP 400 while the previous
//! hand-written bindings answered 501. The A2A REST spec (§9.6.2) does not
//! reserve 501 for unsupported operations.
//!
//! # Surface
//!
//! - `GET /.well-known/agent-card.json` -- the public agent card (no auth,
//!   CORS for discovery) served by the SDK's `agent_card_router`.
//! - SDK `rest_router` (`/message:send`, `/tasks`, `/tasks/{id}`,
//!   `/tasks/{id}/cancel`, ...) over a [`ServerRequestHandler`] that
//!   implements `GetTask`, `ListTasks`, `CancelTask` over the [`TaskBackend`]
//!   trait and `SendMessage` over an optional [`MessageSink`].
//! - `SendStreamingMessage`, `SubscribeToTask`, push-notification config and
//!   `GetExtendedAgentCard` answer the SDK's dedicated errors.
//!
//! Authorization is enforced inside [`ServerRequestHandler`] from the
//! caller's [`AuthVerifier`] (each `RequestHandler` method receives the
//! request's `ServiceParams`); the agent card stays public.

mod auth;
mod backend;
mod card;
mod handler;
#[cfg(feature = "a2a")]
pub mod ingress;

#[cfg(feature = "a2a")]
pub mod inbox;

#[cfg(feature = "a2a")]
pub mod audit;

pub mod hindsight_hook;
#[cfg(feature = "a2a")]
pub mod inject;

#[cfg(feature = "a2a")]
pub mod delivery;

#[cfg(feature = "a2a")]
pub mod mem;

#[cfg(feature = "a2a")]
pub mod http;

#[cfg(feature = "a2a")]
pub mod delivery_sock;

#[cfg(feature = "a2a")]
pub mod local_api;

#[cfg(feature = "a2a")]
pub mod outbound;

#[cfg(feature = "a2a")]
pub mod client;

#[cfg(feature = "a2a")]
pub mod policy;

#[cfg(feature = "a2a")]
pub mod receive;

#[cfg(feature = "a2a")]
pub mod sink;

#[cfg(feature = "a2a")]
#[cfg(feature = "a2a")]
pub mod stream;

#[cfg(feature = "a2a")]
pub mod deliver_message;

pub use auth::A2aAuthLayer;
pub use backend::{map_job_status, A2AError, A2aTask, TaskBackend};
pub use card::{
    advertised_url, pod_name, role_description, role_skills, A2aModel, A2A_URL_ENV,
    ROLE_ORCHESTRATOR, ROLE_WORKER, WELL_KNOWN_AGENT_CARD_PATH,
};
pub use handler::{a2a_rate_limited, DeliveryMeta, MessageSink, ServerRequestHandler};
#[cfg(feature = "a2a")]
pub use policy::{
    fetch_policy_bundle, global_enforcer, install_global, max_stale_secs_from_env, PolicyEnforcer,
};

use std::sync::Arc;

use a2a_server::agent_card::agent_card_router;
use a2a_server::rest::rest_router;
use a2a_server::StaticAgentCard;
use axum::http::HeaderMap;
use axum::Router;

/// Caller-supplied request authorizer for the protected routes.
///
/// Returns `true` when the request's headers carry an accepted bearer token.
/// The wrapper serving the router builds this from its configured token
/// (constant-time compare; see [`constant_time_eq`]). A `None` value disables
/// the check entirely -- a state only reached on the explicit
/// `KUBEADP_API_ALLOW_OPEN` path (the mount sites refuse to serve open A2A
/// routes without that flag, so the endpoint is never reachable by accident).
pub type AuthVerifier = Arc<dyn Fn(&HeaderMap) -> bool + Send + Sync>;

/// Builds the A2A axum router from the SDK's sub-routers.
///
/// - the public agent card router (no auth)
/// - the SDK REST router (`/message:send`, `/tasks`, ...)
///
/// The REST sub-router uses [`ServerRequestHandler`] carrying the optional
/// bearer verifier and [`MessageSink`]; an absent verifier lets everything
/// through (the explicit `KUBEADP_API_ALLOW_OPEN` path -- the mount sites
/// refuse to serve open A2A routes without that flag). The agent card stays
/// public.
pub fn a2a_router(
    model: A2aModel,
    backend: Arc<dyn TaskBackend>,
    sink: Option<Arc<dyn MessageSink>>,
    auth: Option<AuthVerifier>,
) -> Router {
    let handler = Arc::new(ServerRequestHandler::new(backend, sink));

    // Authentication is applied as ONE router-level layer on the SDK REST
    // sub-router, so it runs for every A2A route before the SDK parses or
    // validates the body; the public card router is merged separately and is
    // never gated.
    let rest = rest_router(handler).layer(A2aAuthLayer::new(auth));

    let card_router = agent_card_router(Arc::new(StaticAgentCard::new(model.to_agent_card())));

    card_router.merge(rest)
}

/// Constant-time comparison of two byte strings, used to validate a bearer
/// token (the hop-token MAC check in [`ingress`]) without leaking the
/// length-independent comparison timing.
///
/// Thin re-export of the shared [`crate::core::crypto::ct_eq`] so the
/// `a2a::constant_time_eq` call site is unchanged.
pub fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    crate::core::crypto::ct_eq(a, b)
}
/// Test-only helper: mutate the process environment (which the card helpers,
/// the receive-side inbox helpers and the state-root resolution read) under a
/// process-wide lock so env-touching unit tests never race each other (cargo
/// runs unit tests on parallel threads). Sets the given (var, value) pairs --
/// clearing any of the known `VARS` not listed first -- and restores the
/// previous values on drop (while still holding the lock).
///
/// Every test in the crate that touches one of these variables MUST go
/// through this guard (or the `testenv::with_env` closure form): a
/// module-local `Mutex` does not serialize against a sibling module, so two
/// tests could otherwise read each other's half-applied environment.
#[cfg(test)]
pub(crate) mod testenv {
    use std::sync::MutexGuard;

    /// Every env var the crate's tests touch. A guard clears all of these and
    /// restores them on drop, so a test can never leak a variable into a
    /// sibling test (e.g. `KUBEADP_A2A_INBOX_TOKEN` leaking into the direct
    /// `a2a-hook` path and silently switching it to the remote inbox).
    const VARS: &[&str] = &[
        "KUBEADP_A2A_NAME",
        "A2A_SELF_NAME",
        "POD_NAME",
        "HOSTNAME",
        "KUBEADP_A2A_URL",
        "KUBEADP_A2A_INBOX_DIR",
        "KUBEADP_A2A_INBOX_TOKEN",
        "KUBEADP_A2A_INBOX_URL",
        "KUBEADP_A2A_LOCAL_SOCKET",
        "AGENT_RUN_STATE_ROOT",
        "AGENT_RUN_WORKSPACE_ROOT",
        "AGENT_RUN_CONFIG",
        "AGENT_RUN_JOB_ID",
        "KUBEADP_SESSION_NAME",
        "AGENT_RUN_HINDSIGHT_TURN_SYNC",
        "AGENT_RUN_HINDSIGHT_AUTO_RETAIN",
        "AGENT_RUN_HINDSIGHT_TAG",
        "AGENT_RUN_HINDSIGHT_BANK",
        "AGENT_RUN_HINDSIGHT_URL",
        "AGENT_RUN_HINDSIGHT_API_KEY",
        "HTTP_PROXY",
        "HTTPS_PROXY",
    ];

    pub struct Guard {
        _lock: MutexGuard<'static, ()>,
        prior: Vec<(&'static str, Option<String>)>,
    }

    impl Guard {
        /// Takes the env lock, clears the known vars, applies `pairs`. The
        /// returned guard restores the previous values on drop (still holding
        /// the lock). Scope it tightly (a block) so it is dropped before the
        /// next guard.
        pub fn set(pairs: &[(&str, Option<&str>)]) -> Self {
            let lock = crate::test_env_lock();
            let prior = VARS
                .iter()
                .map(|var| (*var, std::env::var(*var).ok()))
                .collect::<Vec<_>>();
            for var in VARS {
                std::env::remove_var(var);
            }
            for (var, value) in pairs {
                if let Some(v) = value {
                    std::env::set_var(var, v);
                }
            }
            Self { _lock: lock, prior }
        }
    }

    impl Drop for Guard {
        fn drop(&mut self) {
            for (var, value) in self.prior.drain(..) {
                match value {
                    Some(v) => std::env::set_var(var, v),
                    None => std::env::remove_var(var),
                }
            }
        }
    }

    /// Runs `f` under the env lock with the known vars cleared and the given
    /// pairs applied. Helpful when the body is a closure (e.g. async tests
    /// that must not hold the lock across an await).
    pub fn with_env<T>(pairs: &[(&str, Option<&str>)], f: impl FnOnce() -> T) -> T {
        let guard = Guard::set(pairs);
        let out = f();
        drop(guard);
        out
    }
}
