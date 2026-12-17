//! Router-level authentication for the A2A REST routes.
//!
//! [`MeshAuthLayer`] authenticates every incoming A2A request using the
//! caller's Kubernetes ServiceAccount mesh token verified offline against the
//! issuer keys in the installed [`PolicyBundle`], followed by policy evaluation
//! via [`PolicyEnforcer`]. No open or unauthenticated fallback is permitted.

use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use std::time::Instant;

use axum::body::Body;
use axum::extract::Request;
use axum::http::{header, HeaderMap, StatusCode, Uri};
use axum::response::{IntoResponse, Response};
use axum::Json;
use http_body_util::BodyExt;
use serde_json::{json, Value};
use tower::Service;

use crate::core::a2a::ingress::HopGuard;
use crate::core::a2a::policy::{max_stale_secs_from_env, PolicyEnforcer, RequestContext};
use crate::core::a2a::AuthVerifier;
use crate::core::mesh_token::verify_peer_token_offline;

/// Largest `/message:send` body the auth layer reads to resolve the target.
const MAX_INSPECT_BODY: usize = 1024 * 1024;

/// Token-bucket capacity for per-caller A2A sends.
pub const RATE_CAPACITY: f64 = 30.0;
/// Token-bucket refill interval in seconds.
pub const RATE_REFILL_SECS: f64 = 60.0;

#[derive(Clone)]
struct RateBucket {
    tokens: f64,
    last: Instant,
}

#[derive(Default)]
struct RateLimiter {
    buckets: Mutex<HashMap<String, RateBucket>>,
}

impl RateLimiter {
    fn allow(&self, key: &str) -> bool {
        let mut map = self.buckets.lock().unwrap_or_else(|e| e.into_inner());
        let now = Instant::now();
        let bucket = map.entry(key.to_string()).or_insert(RateBucket {
            tokens: RATE_CAPACITY,
            last: now,
        });
        let elapsed = now.duration_since(bucket.last).as_secs_f64();
        let refill = (elapsed / RATE_REFILL_SECS) * RATE_CAPACITY;
        bucket.tokens = (bucket.tokens + refill).min(RATE_CAPACITY);
        bucket.last = now;
        if bucket.tokens >= 1.0 {
            bucket.tokens -= 1.0;
            true
        } else {
            false
        }
    }
}

/// Router-level bearer-token auth layer (used by test harnesses).
#[derive(Clone)]
pub struct A2aAuthLayer {
    verifier: Option<AuthVerifier>,
}

impl A2aAuthLayer {
    pub fn new(verifier: Option<AuthVerifier>) -> Self {
        Self { verifier }
    }
}

impl<S> tower::Layer<S> for A2aAuthLayer {
    type Service = A2aAuthService<S>;
    fn layer(&self, inner: S) -> Self::Service {
        A2aAuthService {
            inner,
            verifier: self.verifier.clone(),
        }
    }
}

#[derive(Clone)]
pub struct A2aAuthService<S> {
    inner: S,
    verifier: Option<AuthVerifier>,
}

impl<S> Service<Request> for A2aAuthService<S>
where
    S: Service<Request, Response = Response> + Clone + Send + 'static,
    S::Future: Send + 'static,
{
    type Response = Response;
    type Error = S::Error;
    type Future = std::pin::Pin<
        Box<dyn std::future::Future<Output = Result<Self::Response, Self::Error>> + Send>,
    >;

    fn poll_ready(
        &mut self,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Result<(), Self::Error>> {
        self.inner.poll_ready(cx)
    }

    fn call(&mut self, req: Request) -> Self::Future {
        let verifier = self.verifier.clone();
        let mut inner = self.inner.clone();
        Box::pin(async move {
            if let Some(v) = verifier {
                if !v(req.headers()) {
                    return Ok(unauthenticated_response("authentication required"));
                }
            }
            inner.call(req).await
        })
    }
}

/// Production router-level A2A auth layer: verifies the caller's mesh
/// ServiceAccount token offline against the issuer keys in the installed
/// [`PolicyBundle`], evaluates [`PolicyEnforcer`], and enforces the hop guard
/// and per-caller rate limit on `/message:send`.
#[derive(Clone)]
pub struct MeshAuthLayer {
    enforcer: Arc<PolicyEnforcer>,
    hop_guard: Arc<HopGuard>,
    rate_limiter: Arc<RateLimiter>,
    local_agent: Arc<str>,
}

impl MeshAuthLayer {
    pub fn new(enforcer: Arc<PolicyEnforcer>) -> Self {
        Self::with_local_agent(enforcer, String::new())
    }

    pub fn with_local_agent(enforcer: Arc<PolicyEnforcer>, local_agent: String) -> Self {
        Self {
            enforcer,
            hop_guard: Arc::new(HopGuard::new()),
            rate_limiter: Arc::new(RateLimiter::default()),
            local_agent: Arc::from(local_agent),
        }
    }
}

impl<S> tower::Layer<S> for MeshAuthLayer {
    type Service = MeshAuthService<S>;
    fn layer(&self, inner: S) -> Self::Service {
        MeshAuthService {
            inner,
            enforcer: Arc::clone(&self.enforcer),
            hop_guard: Arc::clone(&self.hop_guard),
            rate_limiter: Arc::clone(&self.rate_limiter),
            local_agent: Arc::clone(&self.local_agent),
        }
    }
}

#[derive(Clone)]
pub struct MeshAuthService<S> {
    inner: S,
    enforcer: Arc<PolicyEnforcer>,
    hop_guard: Arc<HopGuard>,
    rate_limiter: Arc<RateLimiter>,
    local_agent: Arc<str>,
}

impl<S> Service<Request> for MeshAuthService<S>
where
    S: Service<Request, Response = Response> + Clone + Send + 'static,
    S::Future: Send + 'static,
{
    type Response = Response;
    type Error = S::Error;
    type Future = std::pin::Pin<
        Box<dyn std::future::Future<Output = Result<Self::Response, Self::Error>> + Send>,
    >;

    fn poll_ready(
        &mut self,
        cx: &mut std::task::Context<'_>,
    ) -> std::task::Poll<Result<(), Self::Error>> {
        self.inner.poll_ready(cx)
    }

    fn call(&mut self, req: Request) -> Self::Future {
        let enforcer = Arc::clone(&self.enforcer);
        let hop_guard = Arc::clone(&self.hop_guard);
        let rate_limiter = Arc::clone(&self.rate_limiter);
        let local_agent = Arc::clone(&self.local_agent);
        let mut inner = self.inner.clone();

        Box::pin(async move {
            let (parts, body) = req.into_parts();
            let Some(token) = bearer_token(&parts.headers) else {
                return Ok(unauthenticated_response("missing mesh bearer token"));
            };

            let Some(bundle) = enforcer.bundle() else {
                return Ok(unauthenticated_response("policy bundle not loaded"));
            };

            let claims = match verify_peer_token_offline(
                token,
                &bundle.oidc_issuer,
                &bundle.oidc_audience,
                &bundle.jwks_json,
                &[],
                None,
            ) {
                Ok(c) => c,
                Err(_) => return Ok(unauthenticated_response("invalid or expired mesh token")),
            };
            if enforcer.is_revoked(&claims.sub) {
                return Ok(unauthenticated_response("mesh token revoked"));
            }

            let is_send = parts.uri.path().ends_with("/message:send");
            let body_bytes = if is_send {
                match body.collect().await {
                    Ok(collected) => {
                        let b = collected.to_bytes();
                        if b.len() > MAX_INSPECT_BODY {
                            return Ok(
                                (StatusCode::PAYLOAD_TOO_LARGE, "body too large").into_response()
                            );
                        }
                        Some(b)
                    }
                    Err(_) => return Ok((StatusCode::BAD_REQUEST, "invalid body").into_response()),
                }
            } else {
                None
            };

            let action = action_for_request(&parts.method, &parts.uri);
            let target = target_for_request(&parts.uri, body_bytes.as_deref(), &local_agent);

            let now_unix = std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|d| d.as_secs() as i64)
                .unwrap_or(0);
            if !enforcer.action_permitted(
                &claims.sub,
                &target,
                action,
                &RequestContext::default(),
                now_unix,
                max_stale_secs_from_env(),
            ) {
                return Ok(forbidden_response("policy_denied", "a2a policy denied"));
            }

            if is_send {
                if !rate_limiter.allow(&claims.sub) {
                    return Ok(rate_limited_response());
                }
                if let Some(ref b) = body_bytes {
                    if let Ok(mut v) = serde_json::from_slice::<Value>(b) {
                        if let Some(msg_id) = v
                            .pointer("/message/messageId")
                            .and_then(|m| m.as_str())
                            .map(str::to_string)
                        {
                            if hop_guard
                                .admit(&claims.sub, &msg_id, now_unix as u64)
                                .is_err()
                            {
                                return Ok(forbidden_response(
                                    "hop_limit_exceeded",
                                    "hop limit or replay",
                                ));
                            }
                        }
                        if let Some(meta) = v.pointer_mut("/message/metadata") {
                            if let Some(obj) = meta.as_object_mut() {
                                obj.remove("a2a.interrupt");
                            }
                        }
                        if let Some(meta) = v.pointer_mut("/message/metadata/a2a") {
                            if let Some(obj) = meta.as_object_mut() {
                                obj.remove("interrupt");
                            }
                        }
                        let new_body =
                            Body::from(serde_json::to_vec(&v).unwrap_or_else(|_| b.to_vec()));
                        let req = Request::from_parts(parts, new_body);
                        return inner.call(req).await;
                    }
                }
            }

            let new_body = Body::from(body_bytes.unwrap_or_default());
            let req = Request::from_parts(parts, new_body);
            inner.call(req).await
        })
    }
}

fn bearer_token(headers: &HeaderMap) -> Option<&str> {
    let val = headers.get(header::AUTHORIZATION)?.to_str().ok()?;
    val.strip_prefix("Bearer ")
        .map(str::trim)
        .filter(|s| !s.is_empty())
}

fn target_for_request(uri: &Uri, body_bytes: Option<&[u8]>, local_agent: &str) -> String {
    if let Some(v) = body_bytes.and_then(|b| serde_json::from_slice::<Value>(b).ok()) {
        for ptr in ["/message/taskId", "/message/metadata/a2a/target"] {
            if let Some(t) = v
                .pointer(ptr)
                .and_then(|t| t.as_str())
                .filter(|s| !s.is_empty())
            {
                return t.to_string();
            }
        }
    }
    if let Some(rest) = uri.path().strip_prefix("/tasks/") {
        let id = rest.strip_suffix(":cancel").unwrap_or(rest);
        let id = id.trim_end_matches('/');
        if !id.is_empty() && !id.contains('/') {
            return id.to_string();
        }
    }
    local_agent.to_string()
}

fn action_for_request(method: &axum::http::Method, uri: &Uri) -> &'static str {
    let path = uri.path();
    if path.ends_with("/message:send") {
        "send"
    } else if path.ends_with(":cancel") {
        "interrupt"
    } else if method == axum::http::Method::GET && path.ends_with("/tasks") {
        "list"
    } else {
        "read-task"
    }
}

fn unauthenticated_response(message: &str) -> Response {
    (
        StatusCode::UNAUTHORIZED,
        [(header::WWW_AUTHENTICATE, "Bearer")],
        Json(json!({
            "error": {
                "code": 401,
                "status": "UNAUTHENTICATED",
                "message": message,
            }
        })),
    )
        .into_response()
}

fn forbidden_response(code: &str, message: &str) -> Response {
    (
        StatusCode::FORBIDDEN,
        Json(json!({
            "error": {
                "code": 403,
                "status": "PERMISSION_DENIED",
                "reason": code,
                "message": message,
            }
        })),
    )
        .into_response()
}

fn rate_limited_response() -> Response {
    (
        StatusCode::TOO_MANY_REQUESTS,
        Json(json!({
            "error": {
                "code": 429,
                "status": "RESOURCE_EXHAUSTED",
                "message": "a2a rate limit exceeded",
            }
        })),
    )
        .into_response()
}
