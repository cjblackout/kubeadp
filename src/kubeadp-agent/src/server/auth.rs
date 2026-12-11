//! Shared HTTP auth for the agent-run API surface (`/api/v1/*`).
//!
//! Both servers that expose the `/api/v1` agent-run routes use one bearer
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

/// The optional operator-token digest (and throttling state) that gates the
/// `/api/v1` route group.
///
/// `None` = no token configured; the caller must not serve without one unless
/// `api_allow_unauthenticated` is set (enforced at startup).
#[derive(Clone, Default)]
pub struct AuthState {
    digest: Option<[u8; 32]>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
}

impl AuthState {
    /// No bearer auth (the legacy default for agent-run-api; used by tests
    /// and by servers started with `api_allow_unauthenticated`).
    pub fn none() -> Self {
        Self {
            digest: None,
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
            throttle: Some(Arc::new(Mutex::new(PeerThrottle::new()))),
        }
    }

    /// Builds the auth state from the operator-token configuration resolved
    /// at startup (see [`super::token::startup_auth`]).
    pub fn from_startup_auth(startup: &super::token::StartupAuth) -> anyhow::Result<Self> {
        match startup {
            super::token::StartupAuth::Token(token) => Ok(Self::token(token.clone())),
            super::token::StartupAuth::Unauthenticated => {
                eprintln!(
                    "WARNING: no operator api token configured and api_allow_unauthenticated is set; \
                     the API surface is unauthenticated (in-cluster NetworkPolicy must \
                     restrict reachability). The A2A routes additionally require \
                     KUBEADP_API_ALLOW_OPEN=true, otherwise they are not mounted"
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
        eprintln!(
            "[agent-run-api] cross-job worktree read: caller={} target_job={} op={} path={} bytes={}",
            c.subject, target_job, op, path, bytes
        );
    }
}

/// Extracts `job_id` if `method` + `path` is a read-only peer worktree route
/// (`GET /api/v1/jobs/{job_id}/{files|cat|diff|archive}`).
#[cfg(feature = "a2a")]
fn peer_worktree_read_target<'a>(method: &axum::http::Method, path: &'a str) -> Option<&'a str> {
    if method != axum::http::Method::GET {
        return None;
    }
    let rest = path.strip_prefix("/api/v1/jobs/")?;
    let (job_id, sub) = rest.split_once('/')?;
    if !job_id.is_empty() && matches!(sub, "files" | "cat" | "diff" | "archive") {
        Some(job_id)
    } else {
        None
    }
}

/// Verifies a mesh ServiceAccount JWT offline and checks `A2APolicy`
/// (`read-task`) for a read-only cross-job worktree read.
#[cfg(feature = "a2a")]
fn authorize_mesh_peer_read(
    enforcer: &crate::core::a2a::policy::PolicyEnforcer,
    token: &str,
    target_job: &str,
) -> Result<MeshCaller, (StatusCode, &'static str)> {
    let Some(bundle) = enforcer.bundle() else {
        return Err((StatusCode::UNAUTHORIZED, "unauthorized"));
    };
    let claims = crate::core::mesh_token::verify_peer_token_offline(
        token,
        &bundle.oidc_issuer,
        &bundle.oidc_audience,
        &bundle.jwks_json,
        &[],
        None,
    )
    .map_err(|_| (StatusCode::UNAUTHORIZED, "unauthorized"))?;

    let now = crate::core::a2a::inbox::now_unix() as i64;
    if enforcer.stale(now, crate::core::a2a::policy::max_stale_secs_from_env()) {
        return Err((StatusCode::FORBIDDEN, "policy_denied"));
    }

    if enforcer.is_revoked(&claims.sub) {
        return Err((StatusCode::FORBIDDEN, "policy_denied"));
    }

    let Some(sender) = enforcer
        .principal_by_subject(&claims.sub)
        .or_else(|| enforcer.principal_by_name(&claims.sub, None))
    else {
        return Err((StatusCode::FORBIDDEN, "policy_denied"));
    };

    let ns = (!sender.namespace.is_empty()).then_some(sender.namespace.as_str());
    let target = enforcer
        .principal_by_name(target_job, ns)
        .or_else(|| {
            ns.and_then(|n| {
                enforcer.principal_by_subject(&format!(
                    "system:serviceaccount:{n}:kubeadp-job-{target_job}"
                ))
            })
        })
        .or_else(|| {
            let mut matches: Vec<_> = bundle
                .principals
                .values()
                .filter(|p| {
                    p.kind == "job"
                        && ns.is_none_or(|n| p.namespace == n)
                        && !p.job_id.is_empty()
                        && p.job_id == target_job
                })
                .cloned()
                .collect();
            if matches.len() == 1 {
                matches.pop()
            } else {
                None
            }
        });
    let Some(target) = target else {
        return Err((StatusCode::FORBIDDEN, "policy_denied"));
    };

    let ctx = crate::core::a2a::policy::RequestContext {
        hop: 0,
        size: 0,
        time: now,
        state: String::new(),
    };
    if enforcer
        .evaluate(
            &sender,
            &target,
            crate::core::a2a::policy::ACTION_READ_TASK,
            &ctx,
        )
        .allow
    {
        Ok(MeshCaller {
            subject: claims.sub,
        })
    } else {
        Err((StatusCode::FORBIDDEN, "policy_denied"))
    }
}

/// A [`tower::Layer`] that guards a route group with the optional bearer
/// token. See the module docs.
#[derive(Clone)]
pub struct BearerAuthLayer {
    digest: Option<[u8; 32]>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
    #[cfg(feature = "a2a")]
    enforcer: Option<Arc<crate::core::a2a::policy::PolicyEnforcer>>,
}

impl BearerAuthLayer {
    pub fn new(state: &AuthState) -> Self {
        Self {
            digest: state.digest,
            throttle: state.throttle.clone(),
            #[cfg(feature = "a2a")]
            enforcer: None,
        }
    }

    #[cfg(all(test, feature = "a2a"))]
    pub fn with_enforcer(
        state: &AuthState,
        enforcer: Arc<crate::core::a2a::policy::PolicyEnforcer>,
    ) -> Self {
        Self {
            digest: state.digest,
            throttle: state.throttle.clone(),
            enforcer: Some(enforcer),
        }
    }
}

impl<S> Layer<S> for BearerAuthLayer {
    type Service = BearerAuth<S>;

    fn layer(&self, inner: S) -> Self::Service {
        BearerAuth {
            inner,
            digest: self.digest,
            throttle: self.throttle.clone(),
            #[cfg(feature = "a2a")]
            enforcer: self.enforcer.clone(),
        }
    }
}

/// The service produced by [`BearerAuthLayer`].
#[derive(Clone)]
pub struct BearerAuth<S> {
    inner: S,
    digest: Option<[u8; 32]>,
    throttle: Option<Arc<Mutex<PeerThrottle>>>,
    #[cfg(feature = "a2a")]
    enforcer: Option<Arc<crate::core::a2a::policy::PolicyEnforcer>>,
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

        // Read-only cross-job worktree sharing (KA-182): a peer presenting a
        // valid mesh ServiceAccount token may read another job's worktree
        // (`files`, `cat`, `diff`, `archive`) when A2APolicy permits
        // `read-task`. All other /api/v1 routes reject mesh tokens with 401.
        #[cfg(feature = "a2a")]
        if !presented.is_empty() {
            if let Some(target_job) =
                peer_worktree_read_target(request.method(), request.uri().path())
            {
                let enforcer = self
                    .enforcer
                    .clone()
                    .unwrap_or_else(crate::core::a2a::policy::global_enforcer);
                match authorize_mesh_peer_read(&enforcer, presented, target_job) {
                    Ok(caller) => {
                        let mut request = request;
                        request.extensions_mut().insert(caller);
                        let mut inner = self.inner.clone();
                        return Box::pin(async move { inner.call(request).await });
                    }
                    Err((status, code)) => {
                        if status == StatusCode::UNAUTHORIZED {
                            if let Some(throttle) = &throttle {
                                throttle
                                    .lock()
                                    .unwrap_or_else(|e| e.into_inner())
                                    .record_failure(&peer, Instant::now());
                            }
                        }
                        let response = problem_json(status, code, code);
                        return Box::pin(async move { Ok(response) });
                    }
                }
            }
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

    #[cfg(feature = "a2a")]
    #[tokio::test]
    async fn mesh_peer_worktree_read_allow_and_deny() {
        use ring::signature::{Ed25519KeyPair, KeyPair};

        fn b64url(data: &[u8]) -> String {
            const TABLE: &[u8; 64] =
                b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
            let mut out = String::with_capacity((data.len() * 4).div_ceil(3));
            let mut i = 0;
            while i < data.len() {
                let b0 = data[i];
                let b1 = if i + 1 < data.len() { data[i + 1] } else { 0 };
                let b2 = if i + 2 < data.len() { data[i + 2] } else { 0 };
                out.push(TABLE[(b0 >> 2) as usize] as char);
                out.push(TABLE[(((b0 & 0x03) << 4) | (b1 >> 4)) as usize] as char);
                if i + 1 < data.len() {
                    out.push(TABLE[(((b1 & 0x0f) << 2) | (b2 >> 6)) as usize] as char);
                }
                if i + 2 < data.len() {
                    out.push(TABLE[(b2 & 0x3f) as usize] as char);
                }
                i += 3;
            }
            out
        }

        let rng = ring::rand::SystemRandom::new();
        let pkcs8 = Ed25519KeyPair::generate_pkcs8(&rng).unwrap();
        let kp = Ed25519KeyPair::from_pkcs8(pkcs8.as_ref()).unwrap();
        let jwks = serde_json::json!({
            "keys": [{
                "kty": "OKP",
                "crv": "Ed25519",
                "kid": "k1",
                "x": b64url(kp.public_key().as_ref()),
            }]
        })
        .to_string();

        let now = crate::core::a2a::inbox::now_unix();
        let header = serde_json::json!({"alg": "EdDSA", "kid": "k1", "typ": "JWT"});
        // Operator-shaped ServiceAccount subject for job "peer-1" in namespace "agents".
        let payload = serde_json::json!({
            "iss": "https://kubernetes.default.svc",
            "sub": "system:serviceaccount:agents:kubeadp-job-peer-1",
            "aud": ["kubeadp-mesh"],
            "iat": now,
            "exp": now + 600,
            "kubernetes.io": {
                "namespace": "agents",
                "pod": { "name": "peer-1", "uid": "uid-1" }
            },
        });
        let signing_input = format!(
            "{}.{}",
            b64url(header.to_string().as_bytes()),
            b64url(payload.to_string().as_bytes())
        );
        let sig = kp.sign(signing_input.as_bytes());
        let jwt = format!("{signing_input}.{}", b64url(sig.as_ref()));

        // Hermetic per-test PolicyEnforcer (never shares state with other tests).
        let enforcer = Arc::new(crate::core::a2a::policy::PolicyEnforcer::new());
        let app = axum::Router::new()
            .route(
                "/api/v1/jobs/{job_id}/files",
                axum::routing::get(|| async { Json(json!({"ok": true})) }),
            )
            .layer(BearerAuthLayer::with_enforcer(
                &AuthState::token("operator-secret-token".to_string()),
                Arc::clone(&enforcer),
            ));

        // Operator-shaped principals map keyed by ServiceAccount subject.
        let mut principals = HashMap::new();
        principals.insert(
            "system:serviceaccount:agents:kubeadp-job-peer-1".to_string(),
            crate::core::a2a::policy::Principal {
                name: "peer-1".to_string(),
                namespace: "agents".to_string(),
                kind: "job".to_string(),
                team: "dev".to_string(),
                service_account: "kubeadp-job-peer-1".to_string(),
                ..Default::default()
            },
        );
        principals.insert(
            "system:serviceaccount:agents:kubeadp-job-adopted-worker-job-1".to_string(),
            crate::core::a2a::policy::Principal {
                name: "adopted-worker-job-1".to_string(),
                namespace: "agents".to_string(),
                kind: "job".to_string(),
                team: "dev".to_string(),
                service_account: "kubeadp-job-adopted-worker-job-1".to_string(),
                job_id: "job-1".to_string(),
                ..Default::default()
            },
        );

        let fresh_issued_at = chrono::Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true);

        // Default-deny bundle -> 403 Forbidden.
        assert!(enforcer.install(
            crate::core::a2a::policy::PolicyBundle {
                revision: 1,
                issued_at: fresh_issued_at.clone(),
                operator: "op".to_string(),
                principals: principals.clone(),
                rules: vec![],
                oidc_issuer: "https://kubernetes.default.svc".to_string(),
                oidc_audience: "kubeadp-mesh".to_string(),
                jwks_json: jwks.clone(),
                ..Default::default()
            },
            now as i64,
        ));
        let resp = app
            .clone()
            .oneshot(authed_request("/api/v1/jobs/job-1/files", &jwt))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::FORBIDDEN);

        let allow_rule = crate::core::a2a::policy::PolicyRule {
            name: "allow-team-read".to_string(),
            effect: "Allow".to_string(),
            from: Some(crate::core::a2a::policy::PrincipalSelector {
                team: "dev".to_string(),
                ..Default::default()
            }),
            to: Some(crate::core::a2a::policy::PrincipalSelector {
                team: "dev".to_string(),
                ..Default::default()
            }),
            actions: vec![crate::core::a2a::policy::ACTION_READ_TASK.to_string()],
            ..Default::default()
        };

        // Allow rule for read-task within team "dev" -> 200 OK (maps worker job id
        // "job-1" to operator principal "adopted-worker-job-1").
        assert!(enforcer.install(
            crate::core::a2a::policy::PolicyBundle {
                revision: 2,
                issued_at: fresh_issued_at,
                operator: "op".to_string(),
                principals: principals.clone(),
                rules: vec![allow_rule.clone()],
                oidc_issuer: "https://kubernetes.default.svc".to_string(),
                oidc_audience: "kubeadp-mesh".to_string(),
                jwks_json: jwks.clone(),
                ..Default::default()
            },
            now as i64,
        ));
        let resp = app
            .clone()
            .oneshot(authed_request("/api/v1/jobs/job-1/files", &jwt))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);

        // Stale bundle (older than maxStale) -> 403 Forbidden even with Allow rule.
        assert!(enforcer.install(
            crate::core::a2a::policy::PolicyBundle {
                revision: 3,
                issued_at: "2026-01-01T00:00:00Z".to_string(),
                operator: "op".to_string(),
                principals,
                rules: vec![allow_rule],
                oidc_issuer: "https://kubernetes.default.svc".to_string(),
                oidc_audience: "kubeadp-mesh".to_string(),
                jwks_json: jwks,
                ..Default::default()
            },
            now as i64,
        ));
        let resp = app
            .oneshot(authed_request("/api/v1/jobs/job-1/files", &jwt))
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::FORBIDDEN);
    }
}
