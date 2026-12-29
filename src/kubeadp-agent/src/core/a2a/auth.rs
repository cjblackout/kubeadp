//! Router-level bearer-token authentication for the A2A REST routes.
//!
//! [`A2aAuthLayer`] guards the SDK REST sub-router with a caller-supplied
//! [`AuthVerifier`] built by the mount site from the shared operator
//! credential. Peer-to-peer mesh token authentication was removed: agents
//! answer only the kubeadp operator, which relays processed messages to the
//! addressed run over `/api/v1/a2a/deliver`.

use axum::extract::Request;
use axum::http::{header, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::Json;
use serde_json::json;
use tower::Service;

use crate::core::a2a::AuthVerifier;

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
