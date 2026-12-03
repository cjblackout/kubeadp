//! Loopback reverse-proxy header tap for opencode providers.
//!
//! Rewrites each provider's `options.baseURL` in `opencode.json` to
//! `http://127.0.0.1:<tap_port>/<provider_id>` and streams requests/responses
//! byte-for-byte to the real upstream while harvesting rate-limit/budget
//! response headers into `quota_snapshots` (`via = passive`, `source = native`).
//!
//! Limitation: in sandbox `net: relay` mode the agent only has a loopback
//! network namespace, so the tap is bypassed there (the explicit probe still
//! works from the worker).

use std::collections::HashMap;
#[cfg(feature = "cli")]
use std::io::Read;
use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::{Arc, LazyLock, RwLock};
#[cfg(feature = "cli")]
use std::time::Duration;

#[cfg(feature = "cli")]
use axum::body::{Body, Bytes};
use axum::extract::{Path, Request, State};
use axum::http::StatusCode;
#[cfg(feature = "cli")]
use axum::http::{HeaderMap, HeaderName, HeaderValue};
use axum::response::{IntoResponse, Response};
use axum::routing::any;
use axum::Router;
#[cfg(feature = "cli")]
use chrono::Utc;
#[cfg(feature = "cli")]
use http_body_util::BodyExt;
use serde_json::Value;
use tokio::net::TcpListener;
#[cfg(feature = "cli")]
use tokio::sync::mpsc;
#[cfg(feature = "cli")]
use tokio_stream::wrappers::ReceiverStream;

#[cfg(feature = "cli")]
use crate::core::job::open_state_db;
#[cfg(feature = "cli")]
use crate::core::quota::ledger::upsert_snapshot;
#[cfg(feature = "cli")]
use crate::core::quota::model::QuotaVia;
#[cfg(feature = "cli")]
use crate::core::quota::providers::headers::parse_headers;
#[cfg(feature = "cli")]
use crate::core::quota::providers::opencode::observation_to_snapshot;
use crate::core::quota::providers::opencode::OpenCodeProviderEntry;

static ACTIVE_TAP_PORT: LazyLock<RwLock<Option<u16>>> = LazyLock::new(|| RwLock::new(None));

/// Returns the bound loopback port of the active header tap, if running.
pub fn active_tap_port() -> Option<u16> {
    *ACTIVE_TAP_PORT.read().unwrap_or_else(|p| p.into_inner())
}

/// Shared state for the header tap router.
#[derive(Clone)]
pub struct TapState {
    pub providers: Arc<RwLock<HashMap<String, OpenCodeProviderEntry>>>,
    pub state_root: PathBuf,
    pub account_key: String,
}

impl TapState {
    pub fn new(
        providers: HashMap<String, OpenCodeProviderEntry>,
        state_root: PathBuf,
        account_key: String,
    ) -> Self {
        Self {
            providers: Arc::new(RwLock::new(providers)),
            state_root,
            account_key,
        }
    }
}

#[cfg(feature = "cli")]
fn is_hop_by_hop(name: &str) -> bool {
    matches!(
        name.to_ascii_lowercase().as_str(),
        "connection"
            | "keep-alive"
            | "proxy-authenticate"
            | "proxy-authorization"
            | "te"
            | "trailers"
            | "transfer-encoding"
            | "upgrade"
    )
}

/// Rewrites each provider's `options.baseURL` in `opencode.json` to point at
/// `http://127.0.0.1:<tap_port>/<provider_id>`.
pub fn rewrite_opencode_base_urls(config_json: &mut Value, tap_port: u16) {
    let Some(providers) = config_json
        .get_mut("provider")
        .and_then(Value::as_object_mut)
    else {
        return;
    };
    for (id, entry) in providers.iter_mut() {
        let Some(options) = entry.get_mut("options").and_then(Value::as_object_mut) else {
            continue;
        };
        let has_url = options
            .get("baseURL")
            .and_then(Value::as_str)
            .is_some_and(|s| !s.trim().is_empty());
        if has_url {
            options.insert(
                "baseURL".to_string(),
                Value::String(format!("http://127.0.0.1:{tap_port}/{id}")),
            );
        }
    }
}

/// Builds the axum [`Router`] for the header tap.
pub fn tap_router(state: TapState) -> Router {
    Router::new()
        .route("/{provider_id}/{*rest}", any(proxy_handler))
        .route("/{provider_id}", any(proxy_root_handler))
        .with_state(state)
}

async fn proxy_root_handler(
    State(state): State<TapState>,
    Path(provider_id): Path<String>,
    req: Request,
) -> Response {
    proxy_inner(state, provider_id, String::new(), req).await
}

async fn proxy_handler(
    State(state): State<TapState>,
    Path((provider_id, rest)): Path<(String, String)>,
    req: Request,
) -> Response {
    proxy_inner(state, provider_id, rest, req).await
}

#[cfg(feature = "cli")]
struct ChannelReader {
    rx: std::sync::mpsc::Receiver<Bytes>,
    current: Bytes,
    pos: usize,
}

#[cfg(feature = "cli")]
impl Read for ChannelReader {
    fn read(&mut self, buf: &mut [u8]) -> std::io::Result<usize> {
        while self.pos >= self.current.len() {
            match self.rx.recv() {
                Ok(chunk) => {
                    self.current = chunk;
                    self.pos = 0;
                }
                Err(_) => return Ok(0),
            }
        }
        let avail = &self.current[self.pos..];
        let n = avail.len().min(buf.len());
        buf[..n].copy_from_slice(&avail[..n]);
        self.pos += n;
        Ok(n)
    }
}

#[cfg(feature = "cli")]
fn build_ureq_agent() -> ureq::Agent {
    let mut builder = ureq::AgentBuilder::new().timeout_connect(Duration::from_secs(10));
    if let Ok(proxy_url) = std::env::var("HTTPS_PROXY")
        .or_else(|_| std::env::var("https_proxy"))
        .or_else(|_| std::env::var("HTTP_PROXY"))
        .or_else(|_| std::env::var("http_proxy"))
    {
        if let Ok(proxy) = ureq::Proxy::new(&proxy_url) {
            builder = builder.proxy(proxy);
        }
    }
    builder.build()
}

#[cfg(feature = "cli")]
async fn proxy_inner(state: TapState, provider_id: String, rest: String, req: Request) -> Response {
    let entry = {
        let guard = state.providers.read().unwrap_or_else(|p| p.into_inner());
        guard.get(&provider_id).cloned()
    };
    let Some(entry) = entry else {
        return (StatusCode::BAD_GATEWAY, "unknown tap provider").into_response();
    };

    let (parts, mut body) = req.into_parts();
    let query = parts
        .uri
        .query()
        .map(|q| format!("?{q}"))
        .unwrap_or_default();
    let target_url = if rest.is_empty() {
        format!("{}{}", entry.base_url.trim_end_matches('/'), query)
    } else {
        format!(
            "{}/{}{}",
            entry.base_url.trim_end_matches('/'),
            rest.trim_start_matches('/'),
            query
        )
    };

    let method = parts.method.as_str().to_string();
    let mut req_headers = Vec::new();
    for (name, val) in &parts.headers {
        let n = name.as_str();
        if is_hop_by_hop(n) || n.eq_ignore_ascii_case("host") {
            continue;
        }
        if let Ok(v) = val.to_str() {
            req_headers.push((n.to_string(), v.to_string()));
        }
    }

    let (req_tx, req_rx) = std::sync::mpsc::sync_channel::<Bytes>(16);
    tokio::spawn(async move {
        while let Some(Ok(frame)) = body.frame().await {
            if let Ok(data) = frame.into_data() {
                if !data.is_empty() && req_tx.send(data).is_err() {
                    break;
                }
            }
        }
    });

    let upstream_res = tokio::task::spawn_blocking(move || {
        let agent = build_ureq_agent();
        let mut ureq_req = agent.request(&method, &target_url);
        for (k, v) in &req_headers {
            ureq_req = ureq_req.set(k, v);
        }
        let reader = ChannelReader {
            rx: req_rx,
            current: Bytes::new(),
            pos: 0,
        };
        ureq_req.send(reader).map_err(Box::new)
    })
    .await;

    let resp = match upstream_res {
        Ok(Ok(r)) => r,
        Ok(Err(e)) => match *e {
            ureq::Error::Status(_, r) => r,
            other => {
                return (StatusCode::BAD_GATEWAY, format!("upstream error: {other}"))
                    .into_response();
            }
        },
        Err(e) => {
            return (StatusCode::BAD_GATEWAY, format!("tap join error: {e}")).into_response();
        }
    };

    let status = StatusCode::from_u16(resp.status()).unwrap_or(StatusCode::BAD_GATEWAY);
    let mut resp_headers = HeaderMap::new();
    for name in resp.headers_names() {
        if is_hop_by_hop(&name) {
            continue;
        }
        if let Ok(hn) = HeaderName::from_bytes(name.as_bytes()) {
            for val in resp.all(&name) {
                if let Ok(hv) = HeaderValue::from_str(val) {
                    resp_headers.append(hn.clone(), hv);
                }
            }
        }
    }

    let now = Utc::now();
    if let Some(obs) = parse_headers(entry.kind, &resp_headers, now) {
        let snap = observation_to_snapshot(
            &provider_id,
            &state.account_key,
            &obs,
            QuotaVia::Passive,
            now,
        );
        if let Ok(conn) = open_state_db(&state.state_root) {
            let _ = upsert_snapshot(&conn, &snap, now.timestamp());
        }
    }

    let (body_tx, body_rx) = mpsc::channel::<Result<Bytes, std::io::Error>>(16);
    tokio::task::spawn_blocking(move || {
        let mut reader = resp.into_reader();
        let mut buf = [0u8; 8192];
        loop {
            match reader.read(&mut buf) {
                Ok(0) => break,
                Ok(n) => {
                    if body_tx
                        .blocking_send(Ok(Bytes::copy_from_slice(&buf[..n])))
                        .is_err()
                    {
                        break;
                    }
                }
                Err(e) => {
                    let _ = body_tx.blocking_send(Err(e));
                    break;
                }
            }
        }
    });

    let stream = ReceiverStream::new(body_rx);
    let mut out = Response::new(Body::from_stream(stream));
    *out.status_mut() = status;
    *out.headers_mut() = resp_headers;
    out
}

#[cfg(not(feature = "cli"))]
async fn proxy_inner(
    _state: TapState,
    _provider_id: String,
    _rest: String,
    _req: Request,
) -> Response {
    (StatusCode::NOT_IMPLEMENTED, "tap requires cli feature").into_response()
}

/// Spawns the loopback header tap server on `127.0.0.1:0` and returns its bound port.
///
/// Never fails the caller: if binding fails, logs once and returns `None`.
pub async fn spawn_tap(state: TapState) -> Option<u16> {
    let addr: SocketAddr = ([127, 0, 0, 1], 0).into();
    let listener = match TcpListener::bind(addr).await {
        Ok(l) => l,
        Err(e) => {
            eprintln!("quota tap: failed to bind loopback listener: {e}");
            return None;
        }
    };
    let port = match listener.local_addr() {
        Ok(a) => a.port(),
        Err(e) => {
            eprintln!("quota tap: failed to read local_addr: {e}");
            return None;
        }
    };
    *ACTIVE_TAP_PORT.write().unwrap_or_else(|p| p.into_inner()) = Some(port);

    let app = tap_router(state);
    tokio::spawn(async move {
        if let Err(e) = axum::serve(listener, app).await {
            eprintln!("quota tap: server exited: {e}");
        }
    });
    Some(port)
}

/// Spawns the opencode header tap if `quota.mode != Off` or `quota.opencode_tap` is true.
pub async fn spawn_opencode_tap_if_enabled(config: &crate::core::config::Config) -> Option<u16> {
    if config.quota.mode == crate::core::quota::policy::QuotaMode::Off && !config.quota.opencode_tap
    {
        return None;
    }
    let config_path = if let Ok(xdg) = std::env::var("XDG_CONFIG_HOME") {
        if !xdg.trim().is_empty() {
            PathBuf::from(xdg).join("opencode").join("opencode.json")
        } else {
            return None;
        }
    } else if let Ok(home) = std::env::var("HOME") {
        PathBuf::from(home)
            .join(".config")
            .join("opencode")
            .join("opencode.json")
    } else {
        return None;
    };
    let mut providers_map = HashMap::new();
    if let Ok(raw) = std::fs::read_to_string(&config_path) {
        if let Ok(val) = serde_json::from_str::<Value>(&raw) {
            for entry in crate::core::quota::providers::opencode::parse_opencode_providers(&val) {
                // Never treat a loopback URL (e.g. from a prior tap rewrite) as an upstream.
                if entry.base_url.starts_with("http://127.0.0.1:")
                    || entry.base_url.starts_with("http://localhost:")
                {
                    continue;
                }
                providers_map.insert(entry.id.clone(), entry);
            }
        }
    }
    if providers_map.is_empty() {
        return None;
    }
    let tap_state = TapState::new(
        providers_map,
        config.state_root.clone(),
        config.quota.account_key.clone(),
    );
    spawn_tap(tap_state).await
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rewrite_opencode_base_urls_golden() {
        let mut cfg = serde_json::json!({
            "provider": {
                "chat-provider": {
                    "npm": "@ai-sdk/openai-compatible",
                    "options": {
                        "baseURL": "https://chat.litellm.example.com/v1",
                        "apiKey": "{env:CHAT_PROVIDER_API_KEY}"
                    }
                }
            }
        });
        rewrite_opencode_base_urls(&mut cfg, 18080);
        assert_eq!(
            cfg["provider"]["chat-provider"]["options"]["baseURL"],
            "http://127.0.0.1:18080/chat-provider"
        );
        assert_eq!(
            cfg["provider"]["chat-provider"]["options"]["apiKey"],
            "{env:CHAT_PROVIDER_API_KEY}"
        );
    }
}
