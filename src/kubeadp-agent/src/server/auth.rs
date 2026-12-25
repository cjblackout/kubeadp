//! Shared HTTP auth for the kubeadp-agent API surface (`/api/v1/*`).
//!
//! Both servers that expose the `/api/v1` kubeadp-agent routes use one bearer
//! scheme so every `/api/v1` route is protected the same way when a token is
//! configured:
//! - the route group is a single axum sub-router wrapped in one layer
//!   ([`BearerAuthLayer`]), so a route added to the group is authenticated
//!   automatically -- there is no per-handler check to forget;
//! - [`AuthState`] carries the operator token's SHA-256 digest; when none is
//!   configured the layer passes every request through untouched (the
//!   caller must not start without a token unless `api_allow_unauthenticated`
//!   is set -- enforced by [`super::token`] at startup);
//! - comparison is constant-time on the SHA-256 digest ([`super::token`]),
//!   and a failed attempt answers `401 Unauthorized` with an
//!   `application/problem+json` body;
//! - a bounded per-peer throttle ([`PeerThrottle`]) turns a brute-forced
//!   token into `429 Too Many Requests` with `Retry-After`, so the auth gate
//!   cannot be hammered;
//! - liveness/readiness/metrics endpoints are NOT part of the sub-router, so
//!   a probe never needs the token.

use std::collections::HashMap;
use std::net::{IpAddr, SocketAddr};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use axum::extract::{ConnectInfo, Request};
use axum::http::{header, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde_json::json;
use tower::{Layer, Service};

use super::token::constant_time_digest_eq;

/// Content type of the auth-failure bodies (RFC 7807 problem details).
pub const PROBLEM_JSON: &str = "application/problem+json";

/// Throttle window: failed auths within the last 60 s.
const THROTTLE_WINDOW: Duration = Duration::from_secs(60);
/// Allow at most this many failed auths per peer within the window.
const THROTTLE_MAX_FAILURES: usize = 10;
/// Bounded peer table size: a full map evicts one entry on a new peer.
const THROTTLE_MAX_PEERS: usize = 1024;

/// Bounded per-peer record of failed bearer-auth attempts (modelled on the
/// info-hub MCP's throttling so a brute-forced token cannot hammer the API).
#[derive(Default)]
pub struct PeerThrottle {
    failures: HashMap<IpAddr, Vec<Instant>>,
}

impl PeerThrottle {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn check_throttled(&mut self, peer: &IpAddr, now: Instant) -> Option<u64> {
        self.cleanup(now);
        let timestamps = self.failures.get(peer)?;
        let active = timestamps
            .iter()
            .filter(|&&t| now.duration_since(t) < THROTTLE_WINDOW)
            .count();
        if active < THROTTLE_MAX_FAILURES {
            return None;
        }
        let oldest = timestamps[0];
        let elapsed = now.duration_since(oldest);
        let retry_after = if elapsed < THROTTLE_WINDOW {
            (THROTTLE_WINDOW - elapsed).as_secs().max(1)
        } else {
            1
        };
        Some(retry_after)
    }

    pub fn record_failure(&mut self, peer: &IpAddr, now: Instant) {
        self.cleanup(now);
        if self.failures.len() >= THROTTLE_MAX_PEERS && !self.failures.contains_key(peer) {
            if let Some(k) = self.failures.keys().next().cloned() {
                self.failures.remove(&k);
            }
        }
        let list = self.failures.entry(*peer).or_default();
        list.retain(|&t| now.duration_since(t) < THROTTLE_WINDOW);
        list.push(now);
    }

    fn cleanup(&mut self, now: Instant) {
        self.failures.retain(|_, ts| {
            ts.retain(|&t| now.duration_since(t) < THROTTLE_WINDOW);
            !ts.is_empty()
        });
    }
}

/// Endpoints on the local agent HTTP surface that a run (session or job) may
/// call with its own run token. Everything else (all `/api/v1/*` operator
/// routes and `/metrics`) returns `403 Forbidden` to a run token.
pub const RUN_ALLOWED_PATHS: &[&str] = &[
    "/a2a-inbox/peek",
    "/a2a-inbox/claim",
    "/a2a-inbox/mark-injected",
];

/// The optional operator-token digest (and throttling state) that gates the
/// `/api/v1` route group.
///
/// `None` = no token configured; the caller must not serve without one unless
/// `api_allow_unauthenticated` is set (enforced at startup).
#[derive(Clone, Default)]
pub struct AuthState {
    digest: Option<[u8; 32]>,
    run_digests: Arc<Vec<[u8; 32]>>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
}

impl AuthState {
    /// No bearer auth (the legacy default for agent-run-api; used by tests
    /// and by servers started with `api_allow_unauthenticated`).
    pub fn none() -> Self {
        Self {
            digest: None,
            run_digests: Arc::new(Vec::new()),
            throttle: None,
        }
    }

    /// A configured operator token: its SHA-256 digest is stored (the raw
    /// token is hashed and dropped immediately). Throttling is enabled
    /// alongside the token.
    pub fn token(token: String) -> Self {
        let token = token.trim();
        if token.is_empty() {
            return Self::none();
        }
        Self {
            digest: Some(super::token::sha256(token.as_bytes())),
            run_digests: Arc::new(Vec::new()),
            throttle: Some(Arc::new(Mutex::new(PeerThrottle::new()))),
        }
    }

    /// Registers a run (session or job) token digest so that presenting it on
    /// an operator endpoint outside [`RUN_ALLOWED_PATHS`] answers `403
    /// Forbidden` instead of `401 Unauthorized`.
    pub fn with_run_token(mut self, token: &str) -> Self {
        let token = token.trim();
        if !token.is_empty() {
            let mut next = (*self.run_digests).clone();
            next.push(super::token::sha256(token.as_bytes()));
            self.run_digests = Arc::new(next);
        }
        self
    }

    /// Builds the auth state from the operator-token configuration resolved
    /// at startup (see [`super::token::startup_auth`]).
    pub fn from_startup_auth(startup: &super::token::StartupAuth) -> anyhow::Result<Self> {
        match startup {
            super::token::StartupAuth::Token(token) => Ok(Self::token(token.clone())),
            super::token::StartupAuth::Unauthenticated => {
                tracing::warn!(
                    component = "auth",
                    "no operator api token configured and api_allow_unauthenticated is set; API surface is unauthenticated (A2A routes require KUBEADP_API_ALLOW_OPEN=true)"
                );
                Ok(Self::none())
            }
            super::token::StartupAuth::Refused(msg) => anyhow::bail!("{msg}"),
        }
    }

    /// The configured operator-token digest, if any (used to build the A2A
    /// verifier from the same credential as the `/api/v1` layer).
    pub fn digest(&self) -> Option<[u8; 32]> {
        self.digest
    }
}

/// Builds an A2A [`crate::core::a2a::AuthVerifier`] from the same operator
/// token that guards `/api/v1`, so the REST sessions/jobs API and the A2A
/// surface share one credential. With no token configured (the
/// `api_allow_unauthenticated` path) the verifier is `None`; the mount sites
/// then refuse to serve the A2A routes unless `KUBEADP_API_ALLOW_OPEN` is set
/// (`crate::server::token::a2a_open_permitted`), so `None` never means
/// an accidentally open surface.
///
/// The raw token is never retained: the verifier closes over only the
/// SHA-256 digest and hashes the presented bearer credential before the
/// constant-time digest comparison.
#[cfg(feature = "a2a")]
pub fn auth_verifier_from_state(state: &AuthState) -> Option<crate::core::a2a::AuthVerifier> {
    let digest = state.digest()?;
    let verifier: crate::core::a2a::AuthVerifier =
        std::sync::Arc::new(move |headers: &axum::http::HeaderMap| {
            headers
                .get(axum::http::header::AUTHORIZATION)
                .and_then(|v| v.to_str().ok())
                .and_then(|v| v.strip_prefix("Bearer "))
                .map(str::trim_end)
                .is_some_and(|t| super::token::constant_time_digest_eq(t.as_bytes(), &digest))
        });
    Some(verifier)
}

/// Resolves the operator-token configuration from the environment and builds
/// the shared [`AuthState`], the single call both roles use at startup.
///
/// Returns `Err` when the server must not start: no token configured and
/// `api_allow_unauthenticated` not set (the refused-startup path, see
/// [`super::token::startup_auth`]). The token value from the file lives only
/// long enough to be hashed; it is never logged here or in
/// [`AuthState::token`].
pub fn resolve_startup_auth() -> anyhow::Result<AuthState> {
    let startup = super::token::startup_auth().map_err(anyhow::Error::msg)?;
    AuthState::from_startup_auth(&startup)
}

/// An RFC 7807 `application/problem+json` body for an authentication
/// failure. `type` stays short and stable (never leaks the token), `status`
/// mirrors the HTTP status, `title`/`detail` are human-readable.
fn problem_json(status: StatusCode, title: &str, code: &str) -> Response {
    (
        status,
        [(header::CONTENT_TYPE, PROBLEM_JSON)],
        Json(json!({
            "type": "about:blank",
            "title": title,
            "status": status.as_u16(),
            "code": code,
            "detail": title,
        })),
    )
        .into_response()
}

/// Verified mesh caller identity inserted into request extensions for
/// read-only cross-job worktree reads (`files`, `cat`, `diff`, `archive`).
#[derive(Clone, Debug)]
pub struct MeshCaller {
    pub subject: String,
}

/// Audits a cross-job worktree read (`files`, `cat`, `diff`, `archive`) when
/// A2A audit is enabled (`KUBEADP_A2A_AUDIT=true|1`), without logging file
/// content.
pub fn audit_cross_job_read(
    caller: Option<&MeshCaller>,
    target_job: &str,
    op: &str,
    path: &str,
    bytes: usize,
) {
    let Some(c) = caller else {
        return;
    };
    let audit_on = std::env::var("KUBEADP_A2A_AUDIT")
        .ok()
        .is_some_and(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"));
    if audit_on {
        tracing::info!(
            component = "auth",
            caller = %c.subject,
            job = %target_job,
            op = %op,
            path = %path,
            bytes = bytes,
            "cross-job worktree read"
        );
    }
}

/// A [`tower::Layer`] that guards a route group with the optional bearer
/// token. See the module docs.
#[derive(Clone)]
pub struct BearerAuthLayer {
    digest: Option<[u8; 32]>,
    run_digests: Arc<Vec<[u8; 32]>>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
}

impl BearerAuthLayer {
    pub fn new(state: &AuthState) -> Self {
        Self {
            digest: state.digest,
            run_digests: state.run_digests.clone(),
            throttle: state.throttle.clone(),
        }
    }
}

impl<S> Layer<S> for BearerAuthLayer {
    type Service = BearerAuth<S>;

    fn layer(&self, inner: S) -> Self::Service {
        BearerAuth {
            inner,
            digest: self.digest,
            run_digests: self.run_digests.clone(),
            throttle: self.throttle.clone(),
        }
    }
}

/// The service produced by [`BearerAuthLayer`].
#[derive(Clone)]
pub struct BearerAuth<S> {
    inner: S,
    digest: Option<[u8; 32]>,
    run_digests: Arc<Vec<[u8; 32]>>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
}

impl<S> Service<Request> for BearerAuth<S>
where
    S: Service<Request, Response = Response> + Clone + Send + 'static,
    S::Future: Send + 'static,
{
    type Response = Response;
    type Error = S::Error;
    type Future =
        std::pin::Pin<Box<dyn std::future::Future<Output = Result<Response, S::Error>> + Send>>;

    fn poll_ready(
        &mut self,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Result<(), Self::Error>> {
        self.inner.poll_ready(cx)
    }

    fn call(&mut self, request: Request) -> Self::Future {
        let Some(expected) = &self.digest else {
            // No token configured: pass through unchanged.
            let mut inner = self.inner.clone();
            return Box::pin(async move { inner.call(request).await });
        };
        let expected = *expected;
        let throttle = self.throttle.clone();

        // The peer for throttle accounting: ConnectInfo when the serve loop
        // provides it, otherwise loopback (tests / direct oneshot).
        let peer = request
            .extensions()
            .get::<ConnectInfo<SocketAddr>>()
            .map(|c| c.0.ip())
            .unwrap_or(IpAddr::from([127, 0, 0, 1]));

        // An already-throttled peer is refused without even reading the
        // header (matches the pre-existing sessions-API behaviour).
        if let Some(throttle) = &throttle {
            if let Some(retry_after) = throttle
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .check_throttled(&peer, Instant::now())
            {
                let response = (
                    StatusCode::TOO_MANY_REQUESTS,
                    [
                        (axum::http::header::RETRY_AFTER, retry_after.to_string()),
                        (header::CONTENT_TYPE, PROBLEM_JSON.to_string()),
                    ],
                    Json(json!({
                        "type": "about:blank",
                        "title": "too many requests",
                        "status": StatusCode::TOO_MANY_REQUESTS.as_u16(),
                        "code": "rate_limited",
                        "detail": "too many failed authentication attempts; retry later",
                    })),
                )
                    .into_response();
                return Box::pin(async move { Ok(response) });
            }
        }

        let presented = request
            .headers()
            .get(axum::http::header::AUTHORIZATION)
            .and_then(|v| v.to_str().ok())
            .and_then(|v| v.strip_prefix("Bearer "))
            .map(str::trim_end)
            .unwrap_or_default();

        if constant_time_digest_eq(presented.as_bytes(), &expected) {
            let mut inner = self.inner.clone();
            return Box::pin(async move { inner.call(request).await });
        }

        if !presented.is_empty()
            && self
                .run_digests
                .iter()
                .any(|d| constant_time_digest_eq(presented.as_bytes(), d))
        {
            if RUN_ALLOWED_PATHS.contains(&request.uri().path()) {
                let mut inner = self.inner.clone();
                return Box::pin(async move { inner.call(request).await });
            }
            let response = problem_json(
                StatusCode::FORBIDDEN,
                "forbidden: run token cannot access this endpoint",
                "run_token_forbidden",
            );
            return Box::pin(async move { Ok(response) });
        }

        if let Some(throttle) = &throttle {
            throttle
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .record_failure(&peer, Instant::now());
        }
        let response = problem_json(StatusCode::UNAUTHORIZED, "unauthorized", "unauthorized");
        Box::pin(async move { Ok(response) })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::{header, Request};
    use tower::ServiceExt;

    /// A minimal authenticated router: one /api/v1 route behind the layer.
    fn gated_router(state: AuthState) -> axum::Router {
        axum::Router::new()
            .route(
                "/api/v1/projects",
                axum::routing::get(|| async { Json(json!({})) }),
            )
            .layer(BearerAuthLayer::new(&state))
    }

    fn authed_request(uri: &str, token: &str) -> Request<Body> {
        Request::builder()
            .uri(uri)
            .header(header::AUTHORIZATION, format!("Bearer {token}"))
            .body(Body::empty())
            .unwrap()
    }

    #[tokio::test]
    async fn mesh_token_rejected_on_api_v1() {
        let app = gated_router(AuthState::token("operator-secret-token".to_string()));
        let mesh_jwt = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJzeXN0ZW06c2VydmljZWFjY291bnQ6YWdlbnRzOmFnZW50LTEiLCJhdWQiOlsia3ViZWFkcC1tZXNoIl19.sig";
        let resp = app
            .oneshot(authed_request("/api/v1/projects", mesh_jwt))
            .await
            .unwrap();
        assert_eq!(
            resp.status(),
            StatusCode::UNAUTHORIZED,
            "mesh token must NOT authorize /api/v1"
        );
    }

    #[tokio::test]
    async fn other_agent_token_and_server_token_rejected_on_api_v1() {
        let state = AuthState::token("agent-a-own-token".to_string());
        for (label, tok, want) in [
            ("agent A own token", "agent-a-own-token", StatusCode::OK),
            (
                "agent B token",
                "agent-b-own-token",
                StatusCode::UNAUTHORIZED,
            ),
            (
                "kubeadp-server token",
                "eyJhbGciOiJSUzI1NiJ9.eyJhdWQiOlsia3ViZWFkcC1zZXJ2ZXIiXX0.sig",
                StatusCode::UNAUTHORIZED,
            ),
            ("empty token", "", StatusCode::UNAUTHORIZED),
        ] {
            let resp = gated_router(state.clone())
                .oneshot(authed_request("/api/v1/projects", tok))
                .await
                .unwrap();
            assert_eq!(resp.status(), want, "{label}");
        }
    }

    #[tokio::test]
    async fn run_token_route_scope_table() {
        let agent_tok = "agent-a-own-token";
        let run_tok = "session-run-token";
        let ok = || async { Json(json!({ "ok": true })) };

        let routes: &[(&str, bool)] = &[
            // Allowed run-local A2A inbox/hook routes
            ("/a2a-inbox/peek", true),
            ("/a2a-inbox/claim", true),
            ("/a2a-inbox/mark-injected", true),
            // Operator-only routes: 403 for a run token, 401 without a token
            ("/api/v1/jobs", false),
            ("/api/v1/jobs/j1", false),
            ("/api/v1/jobs/j1/kill", false),
            ("/api/v1/jobs/j1/retry", false),
            ("/api/v1/jobs/j1/pause", false),
            ("/api/v1/jobs/j1/message", false),
            ("/api/v1/jobs/j1/access-token", false),
            ("/api/v1/sessions", false),
            ("/api/v1/sessions/s1/start", false),
            ("/api/v1/sessions/s1/stop", false),
            ("/api/v1/sessions/s1/message", false),
            ("/api/v1/a2a/deliver", false),
            ("/api/v1/info", false),
            ("/api/v1/quota", false),
            ("/api/v1/gc", false),
            ("/api/v1/init", false),
            ("/metrics", false),
        ];

        for &(path, run_allowed) in routes {
            let state = AuthState::token(agent_tok.to_string()).with_run_token(run_tok);
            let make_app = || {
                axum::Router::new()
                    .route(path, axum::routing::any(ok))
                    .layer(BearerAuthLayer::new(&state))
            };

            // No token -> 401
            let no_tok = Request::builder().uri(path).body(Body::empty()).unwrap();
            let resp = make_app().oneshot(no_tok).await.unwrap();
            assert_eq!(
                resp.status(),
                StatusCode::UNAUTHORIZED,
                "no token on {path} must be 401"
            );

            // Run token -> 200 on allowed endpoints, 403 everywhere else
            let resp = make_app()
                .oneshot(authed_request(path, run_tok))
                .await
                .unwrap();
            let want = if run_allowed {
                StatusCode::OK
            } else {
                StatusCode::FORBIDDEN
            };
            assert_eq!(resp.status(), want, "run token on {path}");

            // Agent's own operator token -> 200
            let resp = make_app()
                .oneshot(authed_request(path, agent_tok))
                .await
                .unwrap();
            assert_eq!(
                resp.status(),
                StatusCode::OK,
                "agent token on {path} must be 200"
            );
        }
    }
}
