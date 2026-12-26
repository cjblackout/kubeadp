//! Shared observability endpoints for the kubeadp-agent HTTP servers:
//!
//! - `GET /readyz` -- unauthenticated (like `/healthz`); answers
//!   `{"status":"ready"}` when the server is ready to serve, otherwise
//!   `503` with `{"error","code":"not_ready"}`. "Ready" is a probe closure
//!   the server supplies (state store / sessions registry usable), so the
//!   shared module knows nothing about either server's internals.
//! - `GET /metrics` -- Prometheus text format, guarded by the same bearer
//!   auth as `/api/v1` when a token is configured. The metric set is small
//!   and fixed: process uptime, a per-status gauge of the server's primary
//!   workload (jobs by status for agent-run-api, sessions by state for
//!   agent-orchestrate; supplied by the caller as a closure), and a cheap
//!   counter of completed responses by status class for the whole router.
//!
//! [`add_observability`] wraps an authenticated router (everything a
//! [`crate::server::router`] carries, i.e. every `/api/v1` route) with the
//! bearer-auth layer and appends the unauthenticated `public` routes last.

use std::collections::BTreeMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::time::Instant;

use axum::extract::{MatchedPath, Request};
use axum::http::{HeaderName, HeaderValue, StatusCode};
use axum::middleware::Next;
use axum::response::{IntoResponse, Response};
use axum::routing::get;
use axum::{Extension, Json, Router};
use serde_json::json;

/// Per-request metadata carried in a task-local so response helpers (like
/// `error_to_response`) log method, route, and requestId without changing
/// their signature, and avoid duplicate 5xx lines.
#[derive(Clone)]
pub struct RequestContext {
    pub method: String,
    pub route: String,
    pub request_id: String,
    failure_logged: Arc<AtomicBool>,
}

impl RequestContext {
    pub fn mark_failure_logged(&self) {
        self.failure_logged.store(true, Ordering::Relaxed);
    }

    pub fn has_failure_logged(&self) -> bool {
        self.failure_logged.load(Ordering::Relaxed)
    }
}

tokio::task_local! {
    static CURRENT_REQUEST: RequestContext;
}

/// Returns the current request's logging context when running inside the
/// observability middleware.
pub fn current_request() -> Option<RequestContext> {
    CURRENT_REQUEST.try_with(Clone::clone).ok()
}

/// Marks the current request as having already emitted its failure log line.
pub fn mark_current_request_failure_logged() {
    let _ = CURRENT_REQUEST.try_with(|ctx| ctx.mark_failure_logged());
}

fn resolve_request_id(request: &Request) -> String {
    request
        .headers()
        .get(crate::logging::REQUEST_ID_HEADER)
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
        .filter(|s| !s.is_empty() && s.len() <= 128 && !s.chars().any(|c| c.is_control()))
        .map(str::to_string)
        .unwrap_or_else(|| uuid::Uuid::new_v4().to_string())
}

fn request_route(request: &Request) -> String {
    if let Some(matched) = request.extensions().get::<MatchedPath>() {
        return matched.as_str().to_string();
    }
    crate::logging::safe_path(request.uri().path())
}

/// Readiness probe for `/readyz`: `Ok(())` means ready, `Err(reason)` is
/// returned to the operator via the 503 body and a server-side log line.
pub type Readiness = Arc<dyn Fn() -> Result<(), String> + Send + Sync>;

/// Extra state-gauge metrics for `/metrics`: a list of `(label, value)`
/// pairs (already grouped; a caller returns one entry per status/distinct
/// label). Returned verbatim as `agent_state{status="<label>"}` lines, so
/// agent-run-api can publish jobs by status and agent-orchestrate sessions
/// by state without the shared module knowing either vocabulary.
pub type StateMetrics = Arc<dyn Fn() -> Vec<(String, u64)> + Send + Sync>;

/// A constant-time guarantee set (no-op) for the metrics body's ordering.
#[derive(Default)]
struct StatusClasses {
    ok: u64,
    redir: u64,
    client_err: u64,
    server_err: u64,
}

impl StatusClasses {
    fn record(&mut self, code: u16) {
        match code {
            200..=299 => self.ok += 1,
            300..=399 => self.redir += 1,
            400..=499 => self.client_err += 1,
            _ => self.server_err += 1,
        }
    }

    fn snapshot(&self) -> (u64, u64, u64, u64) {
        (self.ok, self.redir, self.client_err, self.server_err)
    }
}

/// Shared per-process counters. Injected as an axum extension so the
/// counting middleware and the `/metrics` handler read one source of truth.
struct ServerMetrics {
    started: Instant,
    status_classes: std::sync::Mutex<StatusClasses>,
}

impl ServerMetrics {
    fn new() -> Self {
        Self {
            started: Instant::now(),
            status_classes: std::sync::Mutex::new(StatusClasses::default()),
        }
    }

    fn uptime_secs(&self) -> u64 {
        self.started.elapsed().as_secs()
    }

    fn record(&self, code: u16) {
        self.status_classes
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .record(code);
    }
}

/// Wraps `api_router` (the authenticated `/api/v1` routes, its state already
/// applied) with the bearer-auth layer, adds `GET /metrics` into the
/// authenticated group, appends the unauthenticated `GET /healthz` and
/// `GET /readyz`, and counts every completed response by status class.
///
/// - `auth` is the shared [`super::auth::AuthState`]; when no token is
///   configured (agent-run-api) the layer passes everything through and the
///   responses are byte-identical to the pre-auth router.
/// - `ready` and `state_metrics` are caller-supplied (see the type aliases),
///   so the shared module stays independent of both servers' state shapes.
pub fn add_observability(
    api_router: Router,
    auth: super::auth::AuthState,
    ready: Readiness,
    state_metrics: StateMetrics,
) -> Router {
    let metrics = Arc::new(ServerMetrics::new());

    let api = api_router.route("/metrics", get(metrics_handler));
    // Every `/api/v1` route (and `/metrics`) lives behind this one layer: a
    // route added to the sub-router is authenticated automatically.
    let gated = api.layer(super::auth::BearerAuthLayer::new(&auth));

    // Public, never-auth routes: merged last, on their own router, so their
    // paths are served without the bearer layer.
    let public = Router::new()
        .route("/readyz", get(readyz_handler))
        .route("/healthz", get(healthz_handler));

    let merged = gated.merge(public);

    let counted = merged.layer(axum::middleware::from_fn({
        let metrics = Arc::clone(&metrics);
        move |request: Request, next: Next| {
            let metrics = Arc::clone(&metrics);
            async move {
                let method = request.method().as_str().to_string();
                let route = request_route(&request);
                let request_id = resolve_request_id(&request);
                let ctx = RequestContext {
                    method: method.clone(),
                    route: route.clone(),
                    request_id: request_id.clone(),
                    failure_logged: Arc::new(AtomicBool::new(false)),
                };
                let mut response = CURRENT_REQUEST.scope(ctx.clone(), next.run(request)).await;
                let status = response.status().as_u16();
                metrics.record(status);
                if let Ok(val) = HeaderValue::from_str(&request_id) {
                    response.headers_mut().insert(
                        HeaderName::from_static(crate::logging::REQUEST_ID_HEADER),
                        val,
                    );
                }
                if status >= 500 && !ctx.has_failure_logged() {
                    tracing::error!(
                        component = "http",
                        method = %method,
                        route = %route,
                        request_id = %request_id,
                        status = status,
                        action = "gave-up",
                        error = %format!("HTTP {status}"),
                        "request failed"
                    );
                } else if status == StatusCode::TOO_MANY_REQUESTS.as_u16()
                    && !ctx.has_failure_logged()
                {
                    tracing::warn!(
                        component = "http",
                        method = %method,
                        route = %route,
                        request_id = %request_id,
                        status = status,
                        action = "retry",
                        error = %format!("HTTP {status}"),
                        "request rate limited"
                    );
                } else if status == StatusCode::CONFLICT.as_u16() {
                    tracing::debug!(
                        component = "http",
                        method = %method,
                        route = %route,
                        request_id = %request_id,
                        status = status,
                        action = "ignored",
                        "request conflict"
                    );
                } else if status >= 400 && !ctx.has_failure_logged() {
                    tracing::info!(
                        component = "http",
                        method = %method,
                        route = %route,
                        request_id = %request_id,
                        status = status,
                        action = "ignored",
                        "request rejected"
                    );
                }
                response
            }
        }
    }));

    counted
        .layer(Extension(metrics))
        .layer(Extension(ready))
        .layer(Extension(state_metrics))
}

/// `GET /readyz` -- liveness/compatibility probe (never-auth).
async fn readyz_handler(Extension(ready): Extension<Readiness>) -> Response {
    let result = match tokio::task::spawn_blocking(move || ready()).await {
        Ok(res) => res,
        Err(join_err) => Err(format!("readiness probe task panicked: {join_err}")),
    };
    match result {
        Ok(()) => Json(json!({ "status": "ready" })).into_response(),
        Err(reason) => {
            tracing::warn!(
                component = "readyz",
                error = %reason,
                action = "degraded",
                "readiness check failed"
            );
            (
                StatusCode::SERVICE_UNAVAILABLE,
                Json(json!({ "error": "not ready", "code": "not_ready" })),
            )
                .into_response()
        }
    }
}

/// `GET /healthz` -- liveness probe (never-auth).
async fn healthz_handler() -> Response {
    Json(json!({ "status": "ok" })).into_response()
}

/// `GET /metrics` -- Prometheus text format (auth-gated like `/api/v1`).
async fn metrics_handler(
    Extension(metrics): Extension<Arc<ServerMetrics>>,
    Extension(state_metrics): Extension<StateMetrics>,
) -> Response {
    let (ok, redir, client_err, server_err) = {
        let guard = metrics
            .status_classes
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        guard.snapshot()
    };

    // Group the caller's gauges deterministically (status labels sort
    // lexically) so repeated scrapes render in a stable order.
    let raw_states = tokio::task::spawn_blocking(move || state_metrics())
        .await
        .unwrap_or_default();
    let mut states: BTreeMap<String, u64> = BTreeMap::new();
    for (label, value) in raw_states {
        *states.entry(label).or_default() += value;
    }

    let mut out = String::new();
    out.push_str("# TYPE agent_process_uptime_seconds gauge\n");
    out.push_str("# HELP agent_process_uptime_seconds Process uptime in seconds.\n");
    out.push_str(&format!(
        "agent_process_uptime_seconds {}\n",
        metrics.uptime_secs()
    ));
    out.push_str("# TYPE agent_state gauge\n");
    out.push_str("# HELP agent_state Workload count by status (jobs for agent-run-api, sessions for agent-orchestrate).\n");
    for (label, value) in states {
        out.push_str(&format!("agent_state{{status=\"{}\"}} {}\n", label, value));
    }
    out.push_str("# TYPE agent_requests_total counter\n");
    out.push_str("# HELP agent_requests_total HTTP responses by status class.\n");
    out.push_str(&format!("agent_requests_total{{class=\"2xx\"}} {ok}\n"));
    out.push_str(&format!("agent_requests_total{{class=\"3xx\"}} {redir}\n"));
    out.push_str(&format!(
        "agent_requests_total{{class=\"4xx\"}} {client_err}\n"
    ));
    out.push_str(&format!(
        "agent_requests_total{{class=\"5xx\"}} {server_err}\n"
    ));

    (
        StatusCode::OK,
        [(
            axum::http::header::CONTENT_TYPE,
            "text/plain; version=0.0.4; charset=utf-8",
        )],
        out,
    )
        .into_response()
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::body::Body;
    use axum::http::Method;
    use tower::ServiceExt;

    const TEST_FAIL_PATH: &str = "/test/fail";

    fn test_router() -> Router {
        let api = Router::new().route(
            TEST_FAIL_PATH,
            get(|| async { (StatusCode::INTERNAL_SERVER_ERROR, "boom") }),
        );
        add_observability(
            api,
            super::super::auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    #[tokio::test]
    async fn echoes_valid_operator_request_id_and_logs_it() {
        let req = Request::builder()
            .method(Method::GET)
            .uri("/test/fail")
            .header(crate::logging::REQUEST_ID_HEADER, "op-req-12345")
            .body(Body::empty())
            .unwrap();
        let resp = test_router().oneshot(req).await.unwrap();
        assert_eq!(resp.status(), StatusCode::INTERNAL_SERVER_ERROR);
        assert_eq!(
            resp.headers()
                .get(crate::logging::REQUEST_ID_HEADER)
                .and_then(|v| v.to_str().ok()),
            Some("op-req-12345")
        );
    }

    #[tokio::test]
    async fn replaces_invalid_or_oversized_request_id() {
        let long = "a".repeat(129);
        for bad in [long.as_str(), ""] {
            let req = Request::builder()
                .method(Method::GET)
                .uri("/test/fail")
                .header(crate::logging::REQUEST_ID_HEADER, bad)
                .body(Body::empty())
                .unwrap();
            let resp = test_router().oneshot(req).await.unwrap();
            let got = resp
                .headers()
                .get(crate::logging::REQUEST_ID_HEADER)
                .and_then(|v| v.to_str().ok())
                .unwrap();
            assert!(!got.is_empty());
            assert!(got.len() <= 128);
            assert_ne!(got, bad);
            assert!(uuid::Uuid::parse_str(got).is_ok(), "got={got}");
        }

        // Control chars / newlines rejected at resolve_request_id directly.
        let nl = Request::builder()
            .method(Method::GET)
            .uri("/test/fail")
            .body(Body::empty())
            .unwrap();
        let mut nl_req = nl;
        nl_req.headers_mut().insert(
            HeaderName::from_static(crate::logging::REQUEST_ID_HEADER),
            HeaderValue::from_bytes(b"bad\nid").unwrap_or_else(|_| HeaderValue::from_static("")),
        );
        let resolved = resolve_request_id(&nl_req);
        assert!(uuid::Uuid::parse_str(&resolved).is_ok(), "got={resolved}");
    }
}
