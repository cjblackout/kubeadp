//! HTTP REST API for supervising agent sessions (LIST, GET, START, STOP,
//! RESTART, LOG tail).
//!
//! This is the supervisor's own addition on top of the shared
//! `crate::server` module: it exposes the sessions the supervisor
//! manages so the `kubeadp-cli` (or any in-cluster client) can inspect and
//! control them. It deliberately never writes to a session's PTY, so it
//! cannot become a remote shell: control is limited to pausing/resuming the
//! supervision thread (which then kills the child process group) and to a
//! redacted log tail served from the ring buffer.
//!
//! Auth is handled ONCE, by the shared [`crate::server::obs`] layer that
//! wraps the whole `/api/v1` group in [`crate::server::auth`] (see
//! `crate::orchestrate::http_server::build_router`): every `/api/v1` route -- the
//! kubeadp-agent routes and these sessions routes alike -- requires the bearer
//! token when `AGENT_ORCHESTRATE_TOKEN_FILE` (or `AGENT_ORCHESTRATE_TOKEN`)
//! is configured, and none when it is not. There are no per-handler auth
//! checks here, so a route added to this router is protected automatically.
//! `/healthz` and `/readyz` never require a token.

use std::collections::HashMap;
use std::sync::atomic::Ordering;
use std::sync::Arc;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use crate::server::reject::{ApiPath, ApiQuery};
use axum::body::Bytes;
use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post, put};
use axum::{Extension, Json, Router};
use serde::Deserialize;
use serde_json::{json, Value};

use crate::orchestrate::config::SupervisorConfig;
use crate::orchestrate::session_control::{set_paused, SessionControl, SessionControlRegistry};
use crate::orchestrate::session_log::SessionLogs;
use crate::orchestrate::state::{SessionStatus, SupervisorState};

/// Dynamic session lifecycle hook implemented by the orchestrator supervisor.
pub trait DynamicSessionManager: Send + Sync {
    /// Spawns or hot-replaces a dynamic session supervision thread.
    fn apply_session(
        &self,
        name: &str,
        config: crate::orchestrate::config::SessionConfig,
    ) -> Result<(), String>;
    /// Stops and removes a dynamic session supervision thread.
    fn remove_session(&self, name: &str) -> Result<(), String>;
}

/// Shared runtime state handed to the sessions API handlers as an Extension.
#[derive(Clone)]
pub struct SessionsApiState {
    /// The supervisor's in-memory session state (pid, status, restart counts).
    pub supervisor_state: Arc<Mutex<SupervisorState>>,
    /// Per-session control handles (paused/running/restart flags).
    pub controls: SessionControlRegistry,
    /// Per-session redacted log ring buffers.
    pub session_logs: Arc<SessionLogs>,
    /// Per-session sliding-window rate limiter for injected messages.
    pub message_limits: Arc<Mutex<MessageRateLimiter>>,
    /// Per-caller sliding-window rate limiter for apply/delete endpoints (60/min).
    pub apply_limits: Arc<Mutex<ApplyRateLimiter>>,
    /// Optional SQLite session store for persisting API-applied sessions.
    pub session_store: Option<Arc<crate::state::sessions::SessionStore>>,
    /// The persistent, per-session *event* log (facts, not terminal output).
    pub session_events: crate::orchestrate::session_events::SessionEvents,
    /// Optional dynamic session manager for spawning/stopping sessions at runtime.
    pub dynamic_manager: Option<Arc<dyn DynamicSessionManager>>,
    /// Names of API-applied sessions shadowed by file-defined sessions at startup.
    pub shadowed_sessions: Arc<Mutex<Vec<String>>>,
}

impl std::fmt::Debug for SessionsApiState {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "SessionsApiState {{ controls: {} }}",
            self.controls.len()
        )
    }
}

impl SessionsApiState {
    /// Builds API state from the pieces the supervisor already holds.
    pub fn new(
        supervisor_state: Arc<Mutex<SupervisorState>>,
        controls: SessionControlRegistry,
        session_logs: Arc<SessionLogs>,
    ) -> Arc<Self> {
        Arc::new(Self {
            supervisor_state,
            controls,
            session_logs,
            message_limits: Arc::new(Mutex::new(MessageRateLimiter::new())),
            apply_limits: Arc::new(Mutex::new(ApplyRateLimiter::new())),
            session_store: None,
            session_events: crate::orchestrate::session_events::SessionEvents::disabled(),
            dynamic_manager: None,
            shadowed_sessions: Arc::new(Mutex::new(Vec::new())),
        })
    }

    /// Builds API state with persistence and dynamic session management wired.
    pub fn with_dynamic(
        supervisor_state: Arc<Mutex<SupervisorState>>,
        controls: SessionControlRegistry,
        session_logs: Arc<SessionLogs>,
        session_store: Option<Arc<crate::state::sessions::SessionStore>>,
        dynamic_manager: Option<Arc<dyn DynamicSessionManager>>,
        shadowed_sessions: Vec<String>,
    ) -> Arc<Self> {
        Arc::new(Self {
            supervisor_state,
            controls,
            session_logs,
            message_limits: Arc::new(Mutex::new(MessageRateLimiter::new())),
            apply_limits: Arc::new(Mutex::new(ApplyRateLimiter::new())),
            session_store: session_store.clone(),
            session_events: crate::orchestrate::session_events::SessionEvents::from_store(
                session_store,
            ),
            dynamic_manager,
            shadowed_sessions: Arc::new(Mutex::new(shadowed_sessions)),
        })
    }
}

/// Builds the `/api/v1/sessions` router group as a `Router<()>` so it merges
/// with the shared kubeadp-agent server router.
///
/// Auth is applied once, to the whole merged `/api/v1` group, by
/// [`crate::orchestrate::http_server::build_router`] -- this router itself has no
/// per-handler auth check.
pub fn router(state: Arc<SessionsApiState>) -> Router<()> {
    Router::new()
        .route("/api/v1/sessions", get(list_sessions))
        .route(
            "/api/v1/sessions/{name}",
            get(get_session)
                .put(apply_session)
                .delete(delete_session)
                .layer(axum::extract::DefaultBodyLimit::max(
                    crate::core::run_creds::MAX_CREDS_BODY_BYTES,
                )),
        )
        .route("/api/v1/sessions/{name}/start", post(start_session))
        .route("/api/v1/sessions/{name}/stop", post(stop_session))
        .route("/api/v1/sessions/{name}/restart", post(restart_session))
        .route("/api/v1/sessions/{name}/log", get(get_session_log))
        .route("/api/v1/sessions/{name}/files", get(session_files))
        .route("/api/v1/sessions/{name}/cat", get(session_cat))
        .route("/api/v1/sessions/{name}/message", post(inject_message))
        .route(
            "/api/v1/sessions/{name}/attach",
            get(crate::server::attach::attach_session),
        )
        .route(
            "/api/v1/sessions/{name}/access-token",
            put(put_session_access_token).delete(delete_session_access_token),
        )
        .route(
            "/api/v1/sessions/{name}/credentials",
            put(put_session_run_creds)
                .delete(delete_session_run_creds)
                .layer(axum::extract::DefaultBodyLimit::max(
                    crate::core::run_creds::MAX_CREDS_BODY_BYTES,
                )),
        )
        .with_state(())
        .layer(Extension(state))
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

fn session_state_snapshot(
    state: &SessionsApiState,
    name: &str,
) -> Option<(
    crate::orchestrate::state::SessionState,
    bool,
    bool,
    Option<bool>,
)> {
    let st = state
        .supervisor_state
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let mut sess = st.sessions.get(name)?.clone();
    let control = state.controls.get(name);
    let (mut paused, running, restarting) = match control.as_ref() {
        Some(c) => (
            c.paused.load(Ordering::SeqCst),
            c.running.load(Ordering::SeqCst),
            c.restarting.load(Ordering::SeqCst),
        ),
        None => (false, false, false),
    };
    // While a restart is draining the old thread (and the user has not
    // subsequently stopped the session), report "restarting" and paused=false
    // so callers never observe an intermediate Stopped/paused flicker.
    if restarting && sess.desired_state.as_deref() != Some("stopped") {
        sess.status = SessionStatus::Restarting;
        paused = false;
    }
    let engine_ready = engine_ready_of(&sess, control.as_ref());
    Some((sess, paused, running, engine_ready))
}

/// Whether the session's engine reports a warm state, for the additive
/// `engine_ready` field of the session JSON. `None` for engines without a
/// warm-up (the field is then omitted), `Some(true)` once the engine's
/// warm-up has finished, `Some(false)` while it is still starting.
fn engine_ready_of(
    sess: &crate::orchestrate::state::SessionState,
    control: Option<&std::sync::Arc<crate::orchestrate::session_control::SessionControl>>,
) -> Option<bool> {
    // Legacy (pre-engine-selection) sessions are claude and have no warm-up.
    let engine = sess.engine.as_deref()?;
    let control = control?;
    let core_config = crate::core::config::Config::load().ok()?;
    let registry = crate::engine::EngineRegistry::with_builtin(&core_config);
    let eng = registry
        .resolve(crate::engine::RunKind::Session, Some(engine), None)
        .ok()?;
    eng.engine_ready(&control.config)
}

fn session_json(
    name: &str,
    sess: &crate::orchestrate::state::SessionState,
    paused: bool,
    running: bool,
    engine_ready: Option<bool>,
) -> Value {
    let mut value = json!({
        "name": name,
        "status": sess.status.to_string(),
        "pid": sess.pid,
        "start_time": sess.start_time,
        "start_time_epoch": sess.start_time_epoch,
        "uptime_secs": sess.uptime_secs,
        "restart_count": sess.restart_count,
        "last_exit_reason": sess.last_exit_reason,
        "last_health_result": sess.last_health_result,
        "paused": paused,
        "controlled": running,
        "engine": sess.engine,
    });
    // Additive: only engines with a warm-up (opencode) carry the field.
    if let Some(ready) = engine_ready {
        value["engine_ready"] = json!(ready);
    }
    // Additive: only sessions whose workdir carries a note of the
    // session-clone init container (a changed repository) carry the field.
    if let Some(note) = &sess.repo_note {
        value["repo_note"] = json!(note);
    }
    // Additive: only sessions whose engine reports its remote control carry
    // the field (never OpenCode, never a disabled session).
    if let Some(rc) = &sess.remote_control {
        value["remote_control"] = serde_json::to_value(rc).unwrap_or(Value::Null);
    }
    value
}

async fn list_sessions(Extension(state): Extension<Arc<SessionsApiState>>) -> Response {
    let names: Vec<String> = {
        let st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        st.sessions.keys().cloned().collect()
    };
    let memory_snapshot = crate::core::config::Config::load()
        .ok()
        .map(|cfg| crate::core::hindsight_queue::MemoryStatusSnapshot::load(&cfg.state_root));
    let mut sessions: Vec<Value> = Vec::with_capacity(names.len());
    for name in names {
        if let Some((sess, paused, running, engine_ready)) = session_state_snapshot(&state, &name) {
            let mut obj = session_json(&name, &sess, paused, running, engine_ready);
            attach_session_meta(&state, &name, &mut obj, memory_snapshot.as_ref());
            sessions.push(obj);
        }
    }
    let shadowed: Vec<String> = state
        .shadowed_sessions
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .clone();
    if shadowed.is_empty() {
        Json(json!({ "sessions": sessions })).into_response()
    } else {
        Json(json!({ "sessions": sessions, "shadowed": shadowed })).into_response()
    }
}

async fn get_session(
    ApiPath(name): ApiPath<String>,
    Extension(state): Extension<Arc<SessionsApiState>>,
) -> Response {
    match session_state_snapshot(&state, &name) {
        Some((sess, paused, running, engine_ready)) => {
            let mut obj = session_json(&name, &sess, paused, running, engine_ready);
            let memory_snapshot = crate::core::config::Config::load()
                .ok()
                .map(|cfg| crate::core::hindsight_queue::MemoryStatusSnapshot::load(&cfg.state_root));
            attach_session_meta(&state, &name, &mut obj, memory_snapshot.as_ref());
            Json(obj).into_response()
        }
        None => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
        )
            .into_response(),
    }
}

fn attach_session_meta(
    state: &SessionsApiState,
    name: &str,
    obj: &mut Value,
    memory_snapshot: Option<&crate::core::hindsight_queue::MemoryStatusSnapshot>,
) {
    if let (Some(ctrl), Some(map)) = (state.controls.get(name), obj.as_object_mut()) {
        map.insert(
            "config_hash".to_string(),
            Value::String(
                ctrl.config_hash
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .clone(),
            ),
        );
        map.insert(
            "source".to_string(),
            Value::String(ctrl.source.as_str().to_string()),
        );
    }
    if let (Some(map), Some(snap)) = (obj.as_object_mut(), memory_snapshot) {
        let mem = snap.for_key(name, None);
        if !mem.is_empty() {
            map.insert("hindsight_memory".to_string(), mem.to_api_json());
        }
    }
}

/// Maximum number of API-applied sessions allowed concurrently.
pub const MAX_APPLIED_SESSIONS: usize = 256;
/// Maximum request body size for `PUT /api/v1/sessions/{name}` (64 KiB).
pub const APPLY_MAX_BODY_BYTES: usize = 65_536;
/// Maximum apply/delete requests per caller per 60 s window.
pub const APPLY_RATE_MAX: usize = 60;
const APPLY_RATE_WINDOW: Duration = Duration::from_secs(60);

/// Sliding-window rate limiter for `PUT`/`DELETE /api/v1/sessions/{name}`.
#[derive(Debug, Default)]
pub struct ApplyRateLimiter {
    windows: HashMap<String, Vec<Instant>>,
}

impl ApplyRateLimiter {
    pub fn new() -> Self {
        Self::default()
    }

    /// Checks and records one request for `caller`. Returns `Ok(())` or
    /// `Err(retry_after_secs)`.
    pub fn check_and_record(&mut self, caller: &str) -> Result<(), u64> {
        let now = Instant::now();
        let cutoff = now.checked_sub(APPLY_RATE_WINDOW).unwrap_or(now);
        // Evict stale caller entries to prevent unbounded memory growth.
        self.windows.retain(|_, ts| {
            ts.retain(|&t| t > cutoff);
            !ts.is_empty()
        });
        let entry = self.windows.entry(caller.to_string()).or_default();
        if entry.len() >= APPLY_RATE_MAX {
            let oldest = entry[0];
            let wait = oldest
                .checked_add(APPLY_RATE_WINDOW)
                .and_then(|end| end.checked_duration_since(now))
                .map(|d| d.as_secs().max(1))
                .unwrap_or(1);
            return Err(wait);
        }
        entry.push(now);
        Ok(())
    }
}

fn caller_key(headers: &HeaderMap) -> String {
    headers
        .get("x-agent-id")
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("operator")
        .to_string()
}

fn rate_limit_response(retry_after: u64) -> Response {
    (
        StatusCode::TOO_MANY_REQUESTS,
        [("Retry-After", retry_after.to_string())],
        Json(json!({
            "error": "rate limit exceeded (60/min)",
            "code": "rate_limited"
        })),
    )
        .into_response()
}

fn api_error(status: StatusCode, code: &str, message: impl Into<String>) -> Response {
    (
        status,
        Json(json!({ "error": message.into(), "code": code })),
    )
        .into_response()
}

async fn apply_session(
    ApiPath(name): ApiPath<String>,
    Extension(state): Extension<Arc<SessionsApiState>>,
    headers: HeaderMap,
    mut body: Bytes,
) -> Response {
    let caller = caller_key(&headers);
    if let Err(retry_after) = state
        .apply_limits
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .check_and_record(&caller)
    {
        return rate_limit_response(retry_after);
    }

    if let Err(msg) = crate::orchestrate::config::validate_api_session_name(&name) {
        return api_error(StatusCode::BAD_REQUEST, "invalid_name", msg);
    }

    if body.len() > crate::core::run_creds::MAX_CREDS_BODY_BYTES {
        return api_error(
            StatusCode::PAYLOAD_TOO_LARGE,
            "too_large",
            format!(
                "session apply body exceeds {} bytes (credentials limit)",
                crate::core::run_creds::MAX_CREDS_BODY_BYTES
            ),
        );
    }

    // Engine isolation: a session always runs on its Agent's engine, which the
    // operator passes as the daemon's default session engine. The sessions API
    // must never honour a per-session engine override, so refuse any body that
    // carries a top-level "engine" key (checked before SessionConfig is parsed,
    // since that field no longer exists).
    let mut access_payload: Option<crate::core::access_token::AccessTokenPayload> = None;
    let mut creds_payload: Option<crate::core::run_creds::RunCredsPayload> = None;
    if let Ok(Value::Object(fields)) = serde_json::from_slice::<Value>(&body) {
        if fields.contains_key("engine") {
            return api_error(
                StatusCode::BAD_REQUEST,
                "engine_not_allowed",
                "a per-session 'engine' override is not supported; the session always runs on its Agent's engine",
            );
        }
        // The operator embeds the per-run access token payload next to the
        // config. Strip it before the config is parsed: it is not part of
        // SessionConfig and must never influence the config hash.
        if let Some(v) = fields.get("access_token") {
            match serde_json::from_value::<crate::core::access_token::AccessTokenPayload>(v.clone())
            {
                Ok(p) => access_payload = Some(p),
                Err(e) => {
                    return api_error(
                        StatusCode::BAD_REQUEST,
                        "invalid_body",
                        format!("invalid access_token payload: {}", e),
                    );
                }
            }
        }
        if let Some(v) = fields.get("credentials") {
            match serde_json::from_value::<crate::core::run_creds::RunCredsPayload>(v.clone()) {
                Ok(p) => creds_payload = Some(p),
                Err(e) => {
                    return api_error(
                        StatusCode::BAD_REQUEST,
                        "invalid_body",
                        format!("invalid credentials payload: {}", e),
                    );
                }
            }
        }
    }
    let mut contexts_payload: Option<crate::core::contexts::JobContexts> = None;
    if let Ok(mut obj) = serde_json::from_slice::<serde_json::Value>(&body) {
        if let Some(raw_ctx) = obj.as_object_mut().and_then(|m| m.remove("contexts")) {
            match serde_json::from_value::<crate::core::contexts::JobContexts>(raw_ctx) {
                Ok(parsed) => {
                    contexts_payload = Some(parsed);
                    if let Ok(v) = serde_json::to_vec(&obj) {
                        body = Bytes::from(v);
                    }
                }
                Err(e) => {
                    return api_error(
                        StatusCode::BAD_REQUEST,
                        "invalid_body",
                        format!("invalid contexts payload: {}", e),
                    );
                }
            }
        }
    }

    let mut cfg: crate::orchestrate::config::SessionConfig = match serde_json::from_slice(&body) {
        Ok(c) => c,
        Err(e) => {
            return api_error(
                StatusCode::BAD_REQUEST,
                "invalid_body",
                format!("invalid session JSON: {}", e),
            );
        }
    };

    if cfg.name != name {
        return api_error(
            StatusCode::BAD_REQUEST,
            "invalid_config",
            format!(
                "session name in body '{}' does not match path '{}'",
                cfg.name, name
            ),
        );
    }

    if let Err(msg) = cfg.validate_durations() {
        return api_error(StatusCode::BAD_REQUEST, "invalid_config", msg);
    }
    if let Some(ref mut grants) = cfg.grants {
        // Dropped grants (sandbox-isolation-relevant) must stay auditable on
        // the API path too, not only on the config-file load path.
        for warning in grants.sanitize(&name) {
            tracing::warn!(
                component = "supervisor",
                session = %name,
                error = %warning,
                action = "ignored",
                "session grant sanitized"
            );
        }
    }

    if let Some(existing) = state.controls.get(&name) {
        if existing.source == crate::orchestrate::session_control::SessionSource::File {
            return api_error(
                StatusCode::CONFLICT,
                "session_defined_in_file",
                format!("session '{}' is defined in the config file", name),
            );
        }
    }

    // Materialize the run's credentials before anything references them (the
    // dynamic manager may spawn the session right away): the payload carries
    // the server token of every session and, for a session whose spec.access
    // was granted, its Kubernetes API token. A session with access but no
    // embedded payload still gets its empty directory, so the sandbox mount
    // and KUBECONFIG work once the operator re-delivers the token over the
    // access-token route.
    match access_payload.as_ref() {
        Some(payload) => {
            if let Err(e) = crate::core::access_token::install_session(&name, payload) {
                return api_error(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal",
                    format!("cannot write the session's access credentials: {}", e),
                );
            }
        }
        None if cfg.access => {
            if let Err(e) = crate::core::access_token::ensure_session_dir(&name) {
                return api_error(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal",
                    format!("cannot write the session's access credentials: {}", e),
                );
            }
        }
        None => {}
    }
    if let Some(creds) = creds_payload.as_ref() {
        if creds.items.is_empty() && !crate::core::run_creds::payload_has_settings(creds) {
            crate::core::run_creds::remove_session_creds(&name);
            if let Ok(core_cfg) = crate::core::config::Config::load() {
                crate::core::run_creds::clear_session_creds_expected(&core_cfg.state_root, &name);
            }
        } else {
            if let Ok(core_cfg) = crate::core::config::Config::load() {
                crate::core::run_creds::set_session_creds_expected(&core_cfg.state_root, &name);
            }
            if let Err(e) = crate::core::run_creds::install_session_creds(&name, creds) {
                return credentials_error(&e);
            }
        }
    }
    if let Some(ctxs) = contexts_payload.as_ref() {
        // Store contexts.json in the in-memory session access directory (mode
        // 0600) because URL headers and tokens must never sit on the persistent
        // volume in session-data. The completion marker stays in state_root.
        let mem_dir = match crate::core::access_token::session_access_dir(&name) {
            Ok(d) => d,
            Err(e) => {
                return api_error(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal",
                    format!("cannot resolve in-memory session directory: {}", e),
                );
            }
        };
        if let Err(e) = crate::core::access_token::ensure_dir(&mem_dir) {
            return api_error(
                StatusCode::INTERNAL_SERVER_ERROR,
                "internal",
                format!("cannot create in-memory session contexts dir: {}", e),
            );
        }
        let raw = match serde_json::to_string(ctxs) {
            Ok(s) => s,
            Err(e) => {
                return api_error(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal",
                    format!("cannot serialize session contexts: {}", e),
                );
            }
        };
        if let Err(e) =
            crate::core::access_token::write_file_atomic(&mem_dir, "contexts.json", &raw)
        {
            return api_error(
                StatusCode::INTERNAL_SERVER_ERROR,
                "internal",
                format!("cannot persist in-memory session contexts: {}", e),
            );
        }
    }

    let (canonical_json, config_hash) = match cfg.canonical_json_and_hash() {
        Ok(v) => v,
        Err(e) => {
            return api_error(
                StatusCode::INTERNAL_SERVER_ERROR,
                "internal",
                format!("failed to canonicalize config: {}", e),
            );
        }
    };

    let existing = state.controls.get(&name);
    if let Some(ref ctrl) = existing {
        if *ctrl.config_hash.lock().unwrap_or_else(|e| e.into_inner()) == config_hash {
            let mut obj = session_state_snapshot(&state, &name)
                .map(|(s, p, r, er)| session_json(&name, &s, p, r, er))
                .unwrap_or_else(|| json!({ "name": name }));
            attach_session_meta(&state, &name, &mut obj, None);
            if let Some(map) = obj.as_object_mut() {
                map.insert(
                    "applied".to_string(),
                    Value::String("unchanged".to_string()),
                );
            }
            return (StatusCode::OK, Json(obj)).into_response();
        }
    } else {
        let api_count = state
            .controls
            .all()
            .into_iter()
            .filter(|c| c.source == crate::orchestrate::session_control::SessionSource::Api)
            .count();
        if api_count >= MAX_APPLIED_SESSIONS {
            return api_error(
                StatusCode::CONFLICT,
                "too_many_sessions",
                format!(
                    "maximum number of API-applied sessions ({}) reached",
                    MAX_APPLIED_SESSIONS
                ),
            );
        }
    }

    if let Some(ref store) = state.session_store {
        if let Err(e) = store.upsert_applied_session(&name, &canonical_json, &config_hash) {
            return api_error(StatusCode::INTERNAL_SERVER_ERROR, "internal", e);
        }
    }

    if let Some(ref mgr) = state.dynamic_manager {
        if let Err(e) = mgr.apply_session(&name, cfg) {
            return api_error(StatusCode::INTERNAL_SERVER_ERROR, "internal", e);
        }
    } else {
        let ctrl = Arc::new(SessionControl::with_source(
            cfg,
            crate::orchestrate::session_control::SessionSource::Api,
        ));
        state.controls.insert(ctrl);
        let mut st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        st.sessions
            .entry(name.clone())
            .or_insert_with(|| crate::orchestrate::state::SessionState::new(name.clone()));
    }

    let applied_label = if existing.is_some() {
        "replaced"
    } else {
        "created"
    };
    let status = if existing.is_some() {
        StatusCode::OK
    } else {
        StatusCode::CREATED
    };

    let mut obj = session_state_snapshot(&state, &name)
        .map(|(s, p, r, er)| session_json(&name, &s, p, r, er))
        .unwrap_or_else(|| json!({ "name": name }));
    attach_session_meta(&state, &name, &mut obj, None);
    if let Some(map) = obj.as_object_mut() {
        map.insert(
            "applied".to_string(),
            Value::String(applied_label.to_string()),
        );
    }
    (status, Json(obj)).into_response()
}

async fn delete_session(
    ApiPath(name): ApiPath<String>,
    Extension(state): Extension<Arc<SessionsApiState>>,
    headers: HeaderMap,
) -> Response {
    let caller = caller_key(&headers);
    if let Err(retry_after) = state
        .apply_limits
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .check_and_record(&caller)
    {
        return rate_limit_response(retry_after);
    }

    if let Err(msg) = crate::orchestrate::config::validate_api_session_name(&name) {
        return api_error(StatusCode::BAD_REQUEST, "invalid_name", msg);
    }

    match state.controls.get(&name) {
        None => {
            return api_error(
                StatusCode::NOT_FOUND,
                "session_not_found",
                format!("no session named '{}'", name),
            );
        }
        Some(c) if c.source == crate::orchestrate::session_control::SessionSource::File => {
            return api_error(
                StatusCode::CONFLICT,
                "session_defined_in_file",
                format!("session '{}' is defined in the config file", name),
            );
        }
        Some(_) => {}
    }

    if let Some(ref mgr) = state.dynamic_manager {
        if let Err(e) = mgr.remove_session(&name) {
            return api_error(StatusCode::INTERNAL_SERVER_ERROR, "internal", e);
        }
    } else {
        state.controls.remove(&name);
        let mut st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        st.sessions.remove(&name);
    }
    // The session is gone; its access credentials and memory status must not
    // outlive it (best-effort: nothing left to fail on).
    crate::core::access_token::remove_session(&name);
    crate::engine::setup::remove_engine_setup(&name);
    if let Ok(core_config) = crate::core::config::Config::load() {
        crate::core::hindsight_queue::forget_memory_outcome(&core_config.state_root, &name);
        if let Err(e) =
            crate::core::antigravity_home::remove_session_state(&core_config.state_root, &name)
        {
            tracing::warn!(
                component = "sessions",
                session = %name,
                error = %format!("{e:#}"),
                action = "ignored",
                "the data of the deleted session was not removed"
            );
        }
    }

    if let Some(ref store) = state.session_store {
        if let Err(e) = store.delete_applied_session(&name) {
            return api_error(StatusCode::INTERNAL_SERVER_ERROR, "internal", e);
        }
    }
    // A deleted session starts empty when recreated under the same name.
    state.session_events.delete(&name);

    StatusCode::NO_CONTENT.into_response()
}

/// `PUT /api/v1/sessions/{name}/access-token` -- the operator delivers or
/// renews the Kubernetes access token of one session. The session must be
/// known; the payload is written to the session's private access directory
/// only (never stored in the session store, never returned by an API).
async fn put_session_access_token(
    ApiPath(name): ApiPath<String>,
    Extension(state): Extension<Arc<SessionsApiState>>,
    body: Bytes,
) -> Response {
    if state.controls.get(&name).is_none() {
        return api_error(
            StatusCode::NOT_FOUND,
            "session_not_found",
            format!("no session named '{}'", name),
        );
    }
    if body.len() > APPLY_MAX_BODY_BYTES {
        return api_error(
            StatusCode::PAYLOAD_TOO_LARGE,
            "too_large",
            format!("request body exceeds {} bytes", APPLY_MAX_BODY_BYTES),
        );
    }
    let payload: crate::core::access_token::AccessTokenPayload = match serde_json::from_slice(&body)
    {
        Ok(p) => p,
        Err(e) => {
            return api_error(
                StatusCode::BAD_REQUEST,
                "invalid_body",
                format!("invalid access_token payload: {}", e),
            );
        }
    };
    if let Err(e) = crate::core::access_token::install_session(&name, &payload) {
        return api_error(
            StatusCode::INTERNAL_SERVER_ERROR,
            "internal",
            format!("cannot write the session's access credentials: {}", e),
        );
    }
    (StatusCode::OK, Json(json!({ "status": "ok" }))).into_response()
}

/// `DELETE /api/v1/sessions/{name}/access-token` -- the session's access was
/// revoked, removed or the session ended; dropping the files is idempotent.
async fn delete_session_access_token(
    ApiPath(name): ApiPath<String>,
    Extension(_state): Extension<Arc<SessionsApiState>>,
) -> Response {
    crate::core::access_token::remove_session(&name);
    StatusCode::NO_CONTENT.into_response()
}

/// `PUT /api/v1/sessions/{name}/credentials` -- the operator delivers or
/// renews the per-run credentials of one session.
async fn put_session_run_creds(
    ApiPath(name): ApiPath<String>,
    Extension(state): Extension<Arc<SessionsApiState>>,
    body: Bytes,
) -> Response {
    if state.controls.get(&name).is_none() {
        return api_error(
            StatusCode::NOT_FOUND,
            "session_not_found",
            format!("no session named '{}'", name),
        );
    }
    if body.len() > crate::core::run_creds::MAX_CREDS_BODY_BYTES {
        return api_error(
            StatusCode::PAYLOAD_TOO_LARGE,
            "too_large",
            format!(
                "credentials body exceeds {} bytes",
                crate::core::run_creds::MAX_CREDS_BODY_BYTES
            ),
        );
    }
    let payload: crate::core::run_creds::RunCredsPayload = match serde_json::from_slice(&body) {
        Ok(p) => p,
        Err(e) => {
            return api_error(
                StatusCode::BAD_REQUEST,
                "invalid_body",
                format!("invalid credentials payload: {}", e),
            );
        }
    };
    if payload.items.is_empty() {
        crate::core::run_creds::remove_session_creds(&name);
        if let Ok(core_cfg) = crate::core::config::Config::load() {
            crate::core::run_creds::clear_session_creds_expected(&core_cfg.state_root, &name);
        }
    } else {
        if let Ok(core_cfg) = crate::core::config::Config::load() {
            crate::core::run_creds::set_session_creds_expected(&core_cfg.state_root, &name);
        }
        if let Err(e) = crate::core::run_creds::install_session_creds(&name, &payload) {
            return credentials_error(&e);
        }
    }
    (StatusCode::OK, Json(json!({ "status": "ok" }))).into_response()
}

/// The answer for credentials that could not be installed: refused content is
/// the caller's mistake, a failed write is not.
fn credentials_error(e: &std::io::Error) -> Response {
    use std::io::ErrorKind;
    let (status, code) = match e.kind() {
        ErrorKind::InvalidInput | ErrorKind::InvalidData => {
            (StatusCode::BAD_REQUEST, "invalid_credentials")
        }
        _ => (StatusCode::INTERNAL_SERVER_ERROR, "internal"),
    };
    api_error(
        status,
        code,
        format!("cannot write the session's credentials: {e}"),
    )
}

/// `DELETE /api/v1/sessions/{name}/credentials` -- removes per-run credential
/// files for a session (idempotent).
async fn delete_session_run_creds(
    ApiPath(name): ApiPath<String>,
    Extension(_state): Extension<Arc<SessionsApiState>>,
) -> Response {
    crate::core::run_creds::remove_session_creds(&name);
    if let Ok(core_cfg) = crate::core::config::Config::load() {
        crate::core::run_creds::clear_session_creds_expected(&core_cfg.state_root, &name);
    }
    StatusCode::NO_CONTENT.into_response()
}

/// Finds a control or returns a 404 response.
fn find_control(
    state: &SessionsApiState,
    name: &str,
) -> Result<Arc<crate::orchestrate::session_control::SessionControl>, Box<Response>> {
    let ctl = state.controls.get(name).ok_or_else(|| {
        (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
        )
            .into_response()
    })?;
    Ok(ctl)
}

fn control_response(state: &SessionsApiState, name: &str) -> Response {
    match session_state_snapshot(state, name) {
        Some((sess, paused, running, engine_ready)) => {
            Json(session_json(name, &sess, paused, running, engine_ready)).into_response()
        }
        None => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
        )
            .into_response(),
    }
}

/// `POST /api/v1/sessions/{name}/stop`: pause the supervision thread. The
/// loop exits and the bounded child-escalation path kills the process group.
async fn stop_session(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
) -> Response {
    let cloned = match find_control(&state, &name) {
        Ok(c) => c,
        Err(resp) => return *resp,
    };
    // Mark status Stopped and desired_state = "stopped" immediately so callers
    // and any in-flight restart see a deterministic stop (last request wins).
    {
        let mut st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        set_paused(&cloned, true);
        cloned.restart.store(false, Ordering::SeqCst);
        if let Some(sess) = st.sessions.get_mut(&name) {
            sess.desired_state = Some("stopped".to_string());
            if sess.status != SessionStatus::Failed {
                sess.status = SessionStatus::Stopped;
            }
        }
    }
    cloned.notify_state_change();
    control_response(&state, &name)
}

/// `POST /api/v1/sessions/{name}/start`: resume a stopped/paused session or
/// (re)spawn its thread if none is running.
async fn start_session(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
) -> Response {
    let control = match find_control(&state, &name) {
        Ok(c) => c,
        Err(resp) => return *resp,
    };
    {
        let mut st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some(sess) = st.sessions.get_mut(&name) {
            sess.desired_state = None;
        }
        // If a restart is already in flight, do not trigger a second start;
        // clearing desired_state lets the in-flight restart finish starting it.
        if control.restarting.load(Ordering::SeqCst) {
            return {
                drop(st);
                control_response(&state, &name)
            };
        }
        if control.running.load(Ordering::SeqCst) {
            // Live thread: unpause it.
            set_paused(&control, false);
        } else {
            // No live thread: unpause and ask the heartbeat loop to (re)spawn one.
            set_paused(&control, false);
            control.restart.store(true, Ordering::SeqCst);
        }
    }
    control_response(&state, &name)
}

/// Releases a session's `restarting` flag on every exit path, including early
/// returns and task panics.
struct RestartGuard {
    flag: Arc<std::sync::atomic::AtomicBool>,
}

impl Drop for RestartGuard {
    fn drop(&mut self) {
        self.flag.store(false, Ordering::SeqCst);
    }
}

/// `POST /api/v1/sessions/{name}/restart`: accept the restart immediately
/// (`202 Accepted`), refuse a second request while the first runs (`409
/// Conflict`), drain the running child in the background, and then clear
/// `paused` and ask the heartbeat loop to spawn a fresh session thread.
///
/// The exit wait matters: the heartbeat loop only honours `restart` when no
/// live handle is registered, so setting `restart` while the old thread is
/// still draining would consume the flag and leave the session stopped with
/// `paused: true`. Running the wait in the background keeps the HTTP call well
/// below client timeouts even when grace times exceed 30 seconds.
async fn restart_session(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
) -> Response {
    let control = match find_control(&state, &name) {
        Ok(c) => c,
        Err(resp) => return *resp,
    };
    if control
        .restarting
        .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
        .is_err()
    {
        return (
            StatusCode::CONFLICT,
            Json(json!({
                "error": format!(
                    "session '{}' is already restarting; wait for the current restart to finish",
                    name
                ),
                "code": "restart_in_progress"
            })),
        )
            .into_response();
    }
    let guard = RestartGuard {
        flag: Arc::clone(&control.restarting),
    };

    // Mark the session as restarting right away so callers and attached views
    // observe the transition immediately.
    {
        let mut st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        let Some(sess) = st.sessions.get_mut(&name) else {
            drop(guard);
            return (
                StatusCode::NOT_FOUND,
                Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
            )
                .into_response();
        };
        sess.desired_state = None;
        sess.status = SessionStatus::Restarting;
        sess.last_health_result = None;
    }
    set_paused(&control, true);
    control.restart.store(false, Ordering::SeqCst);
    control.notify_state_change();

    let Some(snapshot) = session_state_snapshot(&state, &name) else {
        drop(guard);
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
        )
            .into_response();
    };

    let bg_state = Arc::clone(&state);
    let bg_control = Arc::clone(&control);
    let bg_name = name.clone();
    tokio::spawn(async move {
        let _guard = guard;
        let exited = stop_and_wait_for_exit(&bg_control).await;
        // Re-check control identity and desired_state under the supervisor
        // state lock so a concurrent stop or delete wins over this restart.
        {
            let mut st = bg_state
                .supervisor_state
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            let still_same_control = bg_state
                .controls
                .get(&bg_name)
                .is_some_and(|c| Arc::ptr_eq(&c, &bg_control));
            if !still_same_control {
                return;
            }
            let Some(sess) = st.sessions.get_mut(&bg_name) else {
                return;
            };
            if sess.desired_state.as_deref() == Some("stopped") {
                // User stopped the session while restart was draining: keep it stopped.
                set_paused(&bg_control, true);
                bg_control.restart.store(false, Ordering::SeqCst);
                if sess.status != SessionStatus::Failed {
                    sess.status = SessionStatus::Stopped;
                }
                drop(st);
                drop(_guard);
                bg_control.notify_state_change();
                return;
            }
            if !exited {
                // The thread did not drain within the kill bounds (stuck child).
                // Leave it paused and do not arm a restart the draining thread
                // could consume; record the failure in session state.
                sess.status = SessionStatus::Failed;
                sess.last_exit_reason =
                    Some("restart failed: timed out waiting for the session to stop".to_string());
                sess.last_health_result = Some("restart_failed".to_string());
                drop(st);
                drop(_guard);
                bg_control.notify_state_change();
                return;
            }
            // Clear paused so the respawned thread runs. restart_count is left
            // unchanged: like `stop`, this is a controlled restart, not a crash,
            // so no crash accounting applies.
            sess.desired_state = None;
            sess.status = SessionStatus::Starting;
            set_paused(&bg_control, false);
            bg_control.restart.store(true, Ordering::SeqCst);
        }
        drop(_guard);
        bg_control.notify_state_change();
    });

    let (sess, paused, running, engine_ready) = snapshot;
    (
        StatusCode::ACCEPTED,
        Json(session_json(&name, &sess, paused, running, engine_ready)),
    )
        .into_response()
}

/// Pauses a session (same path as `stop`) and blocks until its supervision
/// thread has exited (or up to the configured kill bounds). Returns true when
/// the thread is confirmed gone, false on timeout. A session with no live
/// thread counts as already exited.
async fn stop_and_wait_for_exit(control: &SessionControl) -> bool {
    set_paused(control, true);
    let max_wait = Duration::from_secs_f64(
        control.config.kill_grace_secs
            + control.config.kill_wait_secs
            + control.config.pty_eof_grace_secs
            + 2.0,
    );
    let deadline = tokio::time::Instant::now() + max_wait;
    while control.running.load(Ordering::SeqCst) {
        if tokio::time::Instant::now() >= deadline {
            return false;
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    true
}

#[derive(Deserialize)]
struct LogQuery {
    /// Tail lines (default 5000) or tail bytes, resolved on the log itself.
    tail: Option<u64>,
}

/// `GET /api/v1/sessions/{name}/log?tail=N`: serve the session's persistent
/// *event* log — one structured JSON event per line (started, stopped,
/// restarted, turn start/end, compaction, error, remote control, ...). This is
/// a real log of facts, never the raw terminal screen or conversation content
/// (those stay on the Terminal tab / Transcript page). `tail` is the maximum
/// number of events to return.
async fn get_session_log(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
    ApiQuery(query): ApiQuery<LogQuery>,
) -> Response {
    if !state.controls.contains_key(&name) && {
        let st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        !st.sessions.contains_key(&name)
    } {
        return (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{}'", name), "code": "session_not_found" })),
        )
            .into_response();
    }

    let tail_events = query.tail.unwrap_or(1000).clamp(1, 100_000) as usize;
    let events = match state.session_events.tail(&name, tail_events) {
        Ok(events) => events,
        Err(e) => return api_error(StatusCode::INTERNAL_SERVER_ERROR, "log_unavailable", e),
    };
    let text = events.join("\n");
    Json(json!({ "session": name, "log": text })).into_response()
}

/// The folder of a session, or the response for an unknown one.
#[allow(clippy::result_large_err)]
fn session_folder(state: &SessionsApiState, name: &str) -> Result<std::path::PathBuf, Response> {
    let control = state.controls.get(name).ok_or_else(|| {
        api_error(
            StatusCode::NOT_FOUND,
            "session_not_found",
            format!("no session named '{name}'"),
        )
    })?;
    let folder = control.config.workdir.clone();
    if !folder.is_dir() {
        return Err(api_error(
            StatusCode::BAD_REQUEST,
            "worktree_not_found",
            format!("the folder of session '{name}' does not exist yet"),
        ));
    }
    Ok(folder)
}

/// `GET /api/v1/sessions/{name}/files?path=&depth=` -- as for a job.
async fn session_files(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
    ApiQuery(q): ApiQuery<super::FilesQuery>,
) -> Response {
    let folder = match session_folder(&state, &name) {
        Ok(folder) => folder,
        Err(response) => return response,
    };
    let list = move || crate::core::commands::files::files_in(&folder, q.path.as_deref(), q.depth);
    match super::run_blocking(list).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => super::error_to_response(err),
    }
}

/// `GET /api/v1/sessions/{name}/cat?path=&lines=&max_bytes=` -- as for a job.
async fn session_cat(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
    ApiQuery(q): ApiQuery<super::CatQuery>,
) -> Response {
    let folder = match session_folder(&state, &name) {
        Ok(folder) => folder,
        Err(response) => return response,
    };
    let read = move || {
        crate::core::commands::files::cat_in(&folder, &q.path, q.lines.as_deref(), q.max_bytes)
    };
    match super::run_blocking(read).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => super::error_to_response(err),
    }
}

// ---------------------------------------------------------------------------
// Message injection
// ---------------------------------------------------------------------------

/// Maximum message size in bytes (after UTF-8 validation and trimming). This is
/// the single PTY-delivery cap; the A2A ingress size limit is derived from it
/// (see [`crate::core::a2a::ingress::MAX_INGRESS_TEXT_BYTES`]).
pub const MESSAGE_MAX_BYTES: usize = 8192;
/// Bracketed paste open: the child treats everything until `CSI 201~` as
/// pasted input, so embedded newlines never submit early.
pub const PASTE_START: &[u8] = b"\x1b[200~";
/// Bracketed paste close.
pub const PASTE_END: &[u8] = b"\x1b[201~";
/// Messages allowed per (session, sender) per minute.
pub const MESSAGE_RATE_MAX: usize = 30;
const MESSAGE_RATE_WINDOW: Duration = Duration::from_secs(60);
/// Maximum distinct `(session, sender)` keys tracked simultaneously so spoofed
/// claimed A2A sender strings cannot grow the rate-limiter map without bound.
const MAX_TRACKED_SENDERS: usize = 1024;

/// Sliding-window rate limiter: at most `MESSAGE_RATE_MAX` injected messages
/// per (session, sender) within `MESSAGE_RATE_WINDOW`, with `Retry-After` on
/// the burst. The budget is keyed by the *sender* so one noisy sender cannot
/// exhaust a session's budget and starve the legitimate peers of the same
/// session (the REST path uses the "rest" sender, the A2A path uses the
/// claimed `a2a.sender`).
#[derive(Default)]
pub struct MessageRateLimiter {
    per_sender: HashMap<String, Vec<Instant>>,
}

impl MessageRateLimiter {
    pub fn new() -> Self {
        Self::default()
    }

    /// Records one accepted message from `sender` into `session` and returns
    /// `Some(retry_after_secs)` when that (session, sender) pair exceeds the
    /// window budget, in which case nothing is added.
    pub fn record(&mut self, session: &str, sender: &str, now: Instant) -> Option<u64> {
        self.cleanup(now);
        let key = format!("{session}\x1f{sender}");
        if !self.per_sender.contains_key(&key) && self.per_sender.len() >= MAX_TRACKED_SENDERS {
            // Evict the entry with the oldest last-seen timestamp so a flood of
            // distinct claimed senders stays bounded in memory.
            if let Some(oldest_key) = self
                .per_sender
                .iter()
                .min_by_key(|(_, ts)| ts.last().copied().unwrap_or(now))
                .map(|(k, _)| k.clone())
            {
                self.per_sender.remove(&oldest_key);
            }
        }
        let window = self.per_sender.entry(key).or_default();
        if window.len() >= MESSAGE_RATE_MAX {
            let oldest = window[0];
            let elapsed = now.duration_since(oldest);
            return Some(if elapsed < MESSAGE_RATE_WINDOW {
                (MESSAGE_RATE_WINDOW - elapsed).as_secs().max(1)
            } else {
                1
            });
        }
        window.push(now);
        None
    }

    /// Removes the most recent accepted message from `sender` into `session`.
    /// Used when the delivery that consumed the budget subsequently failed
    /// (PTY write timeout), so a failed attempt does not eat the allowance.
    pub fn refund(&mut self, session: &str, sender: &str) {
        let key = format!("{session}\x1f{sender}");
        if let Some(window) = self.per_sender.get_mut(&key) {
            window.pop();
            if window.is_empty() {
                self.per_sender.remove(&key);
            }
        }
    }

    fn cleanup(&mut self, now: Instant) {
        self.per_sender.retain(|_, ts| {
            ts.retain(|&t| now.duration_since(t) < MESSAGE_RATE_WINDOW);
            !ts.is_empty()
        });
    }

    /// How many accepted messages the (session, sender) pair currently has in
    /// its sliding window (test/introspection hook).
    pub fn uses(&self, session: &str, sender: &str) -> usize {
        self.per_sender
            .get(&format!("{session}\x1f{sender}"))
            .map(|ts| ts.len())
            .unwrap_or(0)
    }
}

/// The synthetic sender identity for messages injected over the REST API
/// (which has no A2A claimed sender). Distinct from any A2A `a2a.sender`.
pub const REST_SENDER: &str = "\x00rest";

/// `POST /api/v1/sessions/{name}/message` body.
#[derive(Deserialize)]
struct MessageRequest {
    text: String,
}

/// A user message as terminal input: a bracketed paste and one Enter.
pub fn paste_frame(payload: &[u8]) -> Vec<u8> {
    [PASTE_START, payload, PASTE_END, b"\r"].concat()
}

/// Strips control bytes and escape sequences from a message, keeping `\n` and
/// `\r` (both are delivered as paste content, never submitted early). An
/// embedded `ESC[201~` is removed wholesale so input cannot close the paste
/// bracket in the middle of the payload. `\r` is converted into `\n` so all
/// newlines arrive uniformly inside the paste.
pub fn sanitize_message_text(text: &str) -> Vec<u8> {
    let mut out = Vec::with_capacity(text.len());
    let bytes = text.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        let b = bytes[i];
        if b == b'\n' {
            out.push(b'\n');
            i += 1;
        } else if b == b'\r' {
            out.extend_from_slice(b"\n");
            i += 1;
        } else if b == 0x1b {
            let rem = &bytes[i..];
            if rem.starts_with(PASTE_END) {
                i += PASTE_END.len();
            } else {
                // Consume a whole CSI/OSC escape: ESC followed by a bracket
                // byte and an argument set terminated by a final byte in the
                // 0x40..=0x7E range (or a lone ESC otherwise).
                if rem.len() >= 2 && (rem[1] == b'[' || rem[1] == b']') {
                    let mut j = 2;
                    while j < rem.len() && (0x20..=0x3F).contains(&rem[j]) {
                        j += 1;
                    }
                    if j < rem.len() {
                        j += 1;
                    }
                    i += j;
                } else {
                    i += 1;
                }
            }
        } else if (0x00..0x20).contains(&b) || b == 0x7f {
            i += 1;
        } else {
            out.push(b);
            i += 1;
        }
    }
    out
}

/// FNV-1a prefix of the message bytes for the audit log (never the text).
pub fn message_hash_prefix(text: &[u8], max_hex: usize) -> String {
    let mut hash = 0xcbf29ce484222325u64;
    for &b in text {
        hash ^= b as u64;
        hash = hash.wrapping_mul(0x100000001b3);
    }
    let hex = format!("{hash:016x}");
    hex.chars().take(max_hex).collect()
}

/// Maps a [`DeliverOutcome`] to the sessions API response.
fn message_response(name: &str, outcome: DeliverOutcome) -> Response {
    match outcome {
        DeliverOutcome::Accepted { bytes } => (
            StatusCode::ACCEPTED,
            Json(json!({ "session": name, "accepted": true, "bytes": bytes })),
        )
            .into_response(),
        DeliverOutcome::NotFound => (
            StatusCode::NOT_FOUND,
            Json(json!({ "error": format!("no session named '{name}'"), "code": "session_not_found" })),
        )
            .into_response(),
        DeliverOutcome::Empty => (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "message text must not be empty", "code": "invalid_body" })),
        )
            .into_response(),
        DeliverOutcome::TooLarge => (
            StatusCode::PAYLOAD_TOO_LARGE,
            Json(json!({ "error": "message text is too large", "code": "too_large" })),
        )
            .into_response(),
        DeliverOutcome::RateLimited { retry_after_secs } => (
            StatusCode::TOO_MANY_REQUESTS,
            [
                (axum::http::header::RETRY_AFTER, retry_after_secs.to_string()),
                (
                    axum::http::header::CONTENT_TYPE,
                    "application/json".to_string(),
                ),
            ],
            Json(json!({ "code": "rate_limited" })),
        )
            .into_response(),
        DeliverOutcome::NotReady => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({
                "code": "not_ready",
                "error": "the session engine is still starting; retry the call"
            })),
        )
            .into_response(),
        DeliverOutcome::NotRunning => (StatusCode::CONFLICT, Json(json!({ "code": "not_running" }))).into_response(),
        DeliverOutcome::InteractiveAttached => (StatusCode::CONFLICT, Json(json!({ "code": "interactive_tui_attached" }))).into_response(),
        DeliverOutcome::EngineSetupRequired(reason) => (
            StatusCode::CONFLICT,
            Json(json!({
                "code": "engine_setup_required",
                "error": reason
            })),
        )
            .into_response(),
    }
}

/// `POST /api/v1/sessions/{name}/message`: inject one message into a running
/// session's PTY as a bracketed paste (so newlines never submit early and the
/// text cannot run as a command) followed by a single Enter. Claude Code
/// queues text typed during an active turn, so this never kills the session.
async fn inject_message(
    Extension(state): Extension<Arc<SessionsApiState>>,
    ApiPath(name): ApiPath<String>,
    crate::server::reject::ApiJson(req): crate::server::reject::ApiJson<MessageRequest>,
) -> Response {
    let MessageRequest { text } = req;
    // deliver_message does a (deadline-bounded) blocking PTY write and takes
    // the pty_input mutex; run it off the tokio worker threads so a stuck
    // child cannot hold a worker thread (and the mutex) and starve /healthz.
    let state = Arc::clone(&state);
    let closure_name = name.clone();
    let outcome = match tokio::task::spawn_blocking(move || {
        deliver_message(&state, &closure_name, REST_SENDER, &text, true)
    })
    .await
    {
        Ok(outcome) => outcome,
        Err(err) if err.is_panic() => {
            return api_error(
                StatusCode::INTERNAL_SERVER_ERROR,
                "internal",
                "message delivery task panicked",
            );
        }
        // Runtime shutdown: nothing sensible to serve; report the delivery as
        // not running so the client can retry against a restarted server.
        Err(_) => {
            return (StatusCode::CONFLICT, Json(json!({ "code": "not_running" }))).into_response()
        }
    };
    message_response(&name, outcome)
}

/// Outcome of a [`deliver_message`] attempt, shared by the REST handler and
/// the A2A `SendMessage` sink so both paths use the same session lookup, PTY
/// write and message budget.
#[derive(Debug)]
pub enum DeliverOutcome {
    /// The message was written to the session PTY.
    Accepted { bytes: usize },
    /// No such session.
    NotFound,
    /// Trimmed text is empty.
    Empty,
    /// Text exceeds [`MESSAGE_MAX_BYTES`].
    TooLarge,
    /// The per-session budget is exhausted.
    RateLimited { retry_after_secs: u64 },
    /// The session's server-backed engine is still warming up (the supervised
    /// `opencode serve` is up but has not answered yet). The call may be
    /// retried; the sessions API answers `503 not_ready`.
    NotReady,
    /// The session has no live PTY (stopped/paused/stale slot) or its
    /// server-backed engine is dead/missing. The sessions API answers
    /// `409 not_running`.
    NotRunning,
    /// An interactive TUI attachment (`rw`) is currently driving this `antigravity`
    /// conversation; `stream-json` message injection is refused (`409
    /// interactive_tui_attached`).
    InteractiveAttached,
    /// Engine setup/terms declaration is required before this session can start.
    /// Messages are refused immediately with `409 engine_setup_required`.
    EngineSetupRequired(String),
}

/// Shared message-delivery core behind both `POST /api/v1/sessions/{name}/message`
/// and the A2A `SendMessage` sink: validates the session and text, sanitizes
/// the payload, respects the shared per-(session, sender) rate budget and
/// writes a bracketed-paste payload (never a raw command line) into the
/// session PTY. `sender` identifies who is injecting (the REST caller for the
/// REST path, the claimed `a2a.sender` for the A2A path) so one noisy sender
/// cannot exhaust the session's budget.
pub fn deliver_message(
    state: &SessionsApiState,
    name: &str,
    sender: &str,
    text: &str,
    charge_budget: bool,
) -> DeliverOutcome {
    // 404/not_found for an unknown session.
    let Some(control) = state.controls.get(name) else {
        return DeliverOutcome::NotFound;
    };

    // 413 too_large is evaluated on the trimmed byte length.
    let text = text.trim();
    if text.is_empty() {
        return DeliverOutcome::Empty;
    }
    if text.len() > MESSAGE_MAX_BYTES {
        return DeliverOutcome::TooLarge;
    }

    // Refuse immediately when the session is waiting on EngineSetupRequired.
    if let Some(reason) = state
        .supervisor_state
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .sessions
        .get(name)
        .and_then(|s| s.last_exit_reason.as_deref())
        .filter(|r| r.starts_with("EngineSetupRequired"))
        .map(str::to_string)
    {
        return DeliverOutcome::EngineSetupRequired(reason);
    }

    // A session that was told to stop takes no message, also while its child
    // still ends: the message would be lost with it.
    if control.paused.load(Ordering::SeqCst) {
        return DeliverOutcome::NotRunning;
    }

    // not_running when the session has no live PTY (stopped/paused or a
    // dead thread left a stale slot).
    let payload = sanitize_message_text(text);
    // Set when the engine's server-backed delivery is still warming up (a
    // cold server): the caller answers a retryable 503 `not_ready` instead of
    // the 409 `not_running` a dead/missing server produces.
    let mut server_not_ready = false;
    // The engine this session runs on (E5 cross-use): read from the resolved
    // session state (the supervisor seeded it there when it spawned the
    // thread), falling back to the Agent's engine (core config
    // `default_session_engine`, always passed by the operator).
    let engine = {
        let st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(name)
            .and_then(|s| s.engine.clone())
            .or_else(|| {
                crate::core::config::Config::load()
                    .ok()
                    .and_then(|c| c.default_session_engine)
            })
    };
    if engine.as_deref() == Some("antigravity") && control.rw_attached.load(Ordering::SeqCst) {
        return DeliverOutcome::InteractiveAttached;
    }
    // Whether this call consumed the (session, sender) message budget; refunded
    // below when the delivery ultimately fails so retries are not penalized.
    let mut charged_budget = false;
    let write_ok = {
        let mut slot = control.pty_input.lock().unwrap_or_else(|e| e.into_inner());
        if !slot.taken() {
            false
        } else {
            // N7: a session message is charged ONCE against the budget. The
            // A2A sink charges at acceptance and passes `charge_budget=false`
            // here; the REST (and engine adapter) callers charge here.
            if charge_budget {
                let mut limits = state
                    .message_limits
                    .lock()
                    .unwrap_or_else(|e| e.into_inner());
                if let Some(retry_after) = limits.record(name, sender, Instant::now()) {
                    return DeliverOutcome::RateLimited {
                        retry_after_secs: retry_after,
                    };
                }
                charged_budget = true;
            }
            // The PTY write is bounded by a deadline (see PtyInput::write_all):
            // a stuck child that never drains its input queue turns into a
            // timeout instead of wedging the tokio worker / session thread.
            // Assemble the complete frame in one contiguous buffer so the write
            // is issued as a single batch rather than split across multiple
            // write_all calls.
            let deadline = Instant::now() + crate::orchestrate::pty::PTY_WRITE_TOTAL_DEADLINE;
            let core_config = crate::core::config::Config::load().unwrap_or_default();
            let registry = crate::engine::EngineRegistry::with_builtin(&core_config);
            let resolved =
                registry.resolve(crate::engine::RunKind::Session, engine.as_deref(), None);
            // A server-backed engine (opencode) delivers over its own channel
            // instead of the PTY and never falls back to the PTY (`opencode
            // serve` has no stdin consumer, so the text would be lost). Every
            // other engine takes the framed PTY write.
            if let Some(delivery) = resolved.as_ref().ok().and_then(|eng| {
                eng.deliver_session_message(&control.config, &String::from_utf8_lossy(&payload))
            }) {
                match delivery {
                    crate::engine::ServerDelivery::Ok => true,
                    crate::engine::ServerDelivery::NotReady(e) => {
                        tracing::warn!(
                            component = "supervisor",
                            session = %name,
                            error = %e,
                            action = "retry",
                            "server-backed message delivery not ready"
                        );
                        server_not_ready = true;
                        false
                    }
                    crate::engine::ServerDelivery::Err(e) => {
                        tracing::error!(
                            component = "supervisor",
                            session = %name,
                            error = %e,
                            action = "gave-up",
                            "server-backed message delivery failed"
                        );
                        false
                    }
                }
            } else {
                let frame = paste_frame(&payload);
                let res = slot.write_all(&frame, deadline);
                if res.is_err() && frame.starts_with(PASTE_START) {
                    // Best-effort close the bracketed paste if a partial write
                    // opened PASTE_START before timing out, so the terminal is
                    // not left wedged inside paste mode.
                    let close_deadline = Instant::now() + Duration::from_millis(50);
                    let _ = slot.write_all(PASTE_END, close_deadline);
                }
                res.is_ok()
            }
        }
    };
    let n = payload.len();

    if !write_ok {
        // The budget was charged before the PTY write; give it back so a
        // failed delivery does not consume the (session, sender) allowance.
        if charged_budget {
            let mut limits = state
                .message_limits
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            limits.refund(name, sender);
        }
        // A server-backed engine that is still warming up answers a retryable
        // 503, distinct from the 409 of a dead/missing server.
        if server_not_ready {
            return DeliverOutcome::NotReady;
        }
        return DeliverOutcome::NotRunning;
    }

    // Audit line: session, byte count and a hash prefix, never the message
    // text itself (the session log ring is never touched).
    tracing::info!(
        component = "supervisor",
        session = %name,
        bytes = n,
        sha = %message_hash_prefix(&payload, 12),
        "message injected"
    );
    DeliverOutcome::Accepted { bytes: n }
}

/// Delivers `text` into the session as a synthetic message (the A2A channel)
/// instead of as a user message. A server-backed engine (opencode) posts it to
/// its `serve` process over loopback HTTP, where opencode stores it as its own
/// message kind (with `description` and `metadata`) that is never a user
/// message; an engine without a synthetic channel (the PTY engines) falls back
/// to the framed PTY write, the historical user-message path. The same
/// validation, per-(session, sender) budget and not-running guard as
/// [`deliver_message`] apply; `id` is the caller's stable message id (it must
/// start with `msg_` for opencode) so a repeated delivery is not added twice.
#[allow(clippy::too_many_arguments)]
pub fn deliver_synthetic_message(
    state: &SessionsApiState,
    name: &str,
    sender: &str,
    id: &str,
    text: &str,
    description: &str,
    metadata: &serde_json::Value,
    charge_budget: bool,
) -> DeliverOutcome {
    // 404/not_found for an unknown session.
    let Some(control) = state.controls.get(name) else {
        return DeliverOutcome::NotFound;
    };

    // 400 empty / 413 too_large are evaluated on the framed text. The text is
    // delivered UNCHANGED for the synthetic (server-backed) path: it is posted
    // as its own message over the engine's HTTP channel (JSON-encoded, so no
    // terminal escape to strip), not typed into a terminal. Only the PTY
    // fallback (below) sanitizes, the historical user-message behaviour.
    if text.trim().is_empty() {
        return DeliverOutcome::Empty;
    }
    if text.len() > MESSAGE_MAX_BYTES {
        return DeliverOutcome::TooLarge;
    }
    if control.paused.load(Ordering::SeqCst) {
        return DeliverOutcome::NotRunning;
    }

    // Set when the engine's server-backed delivery is still warming up (a
    // cold server): the caller retries instead of the 409 `not_running`.
    let mut server_not_ready = false;
    // Set when the delivery went over the engine's synthetic channel (the
    // text was posted unchanged) rather than the PTY fallback (sanitized).
    // Drives the reported byte count.
    let mut used_synthetic = false;
    let engine = {
        let st = state
            .supervisor_state
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        st.sessions
            .get(name)
            .and_then(|s| s.engine.clone())
            .or_else(|| {
                crate::core::config::Config::load()
                    .ok()
                    .and_then(|c| c.default_session_engine)
            })
    };
    if engine.as_deref() == Some("antigravity") && control.rw_attached.load(Ordering::SeqCst) {
        return DeliverOutcome::InteractiveAttached;
    }
    let mut charged_budget = false;
    let write_ok = {
        let mut slot = control.pty_input.lock().unwrap_or_else(|e| e.into_inner());
        if !slot.taken() {
            false
        } else {
            if charge_budget {
                let mut limits = state
                    .message_limits
                    .lock()
                    .unwrap_or_else(|e| e.into_inner());
                if let Some(retry_after) = limits.record(name, sender, Instant::now()) {
                    return DeliverOutcome::RateLimited {
                        retry_after_secs: retry_after,
                    };
                }
                charged_budget = true;
            }
            let deadline = Instant::now() + crate::orchestrate::pty::PTY_WRITE_TOTAL_DEADLINE;
            let core_config = crate::core::config::Config::load().unwrap_or_default();
            let registry = crate::engine::EngineRegistry::with_builtin(&core_config);
            let resolved =
                registry.resolve(crate::engine::RunKind::Session, engine.as_deref(), None);
            // A server-backed engine (opencode) posts the synthetic message over
            // its own channel and never falls back to the PTY. The text is
            // delivered unchanged (posted over HTTP, not typed into a
            // terminal). Every other engine has no synthetic channel: it takes
            // the framed, sanitized PTY write, the historical user-message
            // path (unchanged behaviour).
            if let Some(delivery) = resolved.as_ref().ok().and_then(|eng| {
                eng.deliver_session_synthetic(&control.config, id, text, description, metadata)
            }) {
                used_synthetic = true;
                match delivery {
                    crate::engine::ServerDelivery::Ok => true,
                    crate::engine::ServerDelivery::NotReady(e) => {
                        tracing::warn!(
                            component = "supervisor",
                            session = %name,
                            error = %e,
                            action = "retry",
                            "server-backed synthetic delivery not ready"
                        );
                        server_not_ready = true;
                        false
                    }
                    crate::engine::ServerDelivery::Err(e) => {
                        tracing::error!(
                            component = "supervisor",
                            session = %name,
                            error = %e,
                            action = "gave-up",
                            "server-backed synthetic delivery failed"
                        );
                        false
                    }
                }
            } else {
                // The PTY fallback sanitizes (terminal escape handling): the
                // historical user-message behaviour, unchanged.
                let payload = sanitize_message_text(text);
                let frame = paste_frame(&payload);
                let res = slot.write_all(&frame, deadline);
                if res.is_err() && frame.starts_with(PASTE_START) {
                    let close_deadline = Instant::now() + Duration::from_millis(50);
                    let _ = slot.write_all(PASTE_END, close_deadline);
                }
                res.is_ok()
            }
        }
    };
    // The delivered bytes, mirroring `deliver_message`: the raw framed text for
    // the synthetic (server-backed) path (posted unchanged over HTTP), the
    // sanitized bytes for the PTY fallback.
    let delivered: Vec<u8> = if used_synthetic {
        text.as_bytes().to_vec()
    } else {
        sanitize_message_text(text)
    };
    let n = delivered.len();

    if !write_ok {
        if charged_budget {
            let mut limits = state
                .message_limits
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            limits.refund(name, sender);
        }
        if server_not_ready {
            return DeliverOutcome::NotReady;
        }
        return DeliverOutcome::NotRunning;
    }

    // Audit line: session, byte count and a hash prefix, never the message
    // text itself (the session log ring is never touched).
    tracing::info!(
        component = "supervisor",
        session = %name,
        id = %id,
        bytes = n,
        sha = %message_hash_prefix(&delivered, 12),
        "synthetic message injected"
    );
    DeliverOutcome::Accepted { bytes: n }
}

/// Builds the bearer token from env (file takes precedence over inline).
pub fn bearer_token_from_env() -> Option<String> {
    if let Some(path) = std::env::var_os("AGENT_ORCHESTRATE_TOKEN_FILE") {
        let p = std::path::PathBuf::from(&path);
        if let Ok(bytes) = std::fs::read(&p) {
            let s = String::from_utf8_lossy(&bytes).trim().to_string();
            if !s.is_empty() {
                return Some(s);
            }
        }
    }
    std::env::var("AGENT_ORCHESTRATE_TOKEN")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

/// Returns the list of session names from config (used by main.rs to seed the
/// registry before spawning threads).
pub fn config_session_names(config: &SupervisorConfig) -> Vec<String> {
    config.sessions.iter().map(|s| s.name.clone()).collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::orchestrate::session_control::SessionControl;
    use crate::orchestrate::state::SessionState;

    use axum::body::Body;
    use axum::http::Request;
    use http_body_util::BodyExt;
    use tower::ServiceExt;

    fn sample_state(name: &str) -> SupervisorState {
        let mut st = SupervisorState::new(1234);
        st.sessions
            .insert(name.to_string(), SessionState::new(name.to_string()));
        st
    }

    fn api_state() -> Arc<SessionsApiState> {
        let st = Arc::new(Mutex::new(sample_state("sess-a")));
        let logs = Arc::new(SessionLogs::new(10_000));
        logs.append("sess-a", b"line one\nBearer secret-abc\nline three\n");
        SessionsApiState::new(st, SessionControlRegistry::new(), logs)
    }

    fn seeded_registry_state() -> Arc<SessionsApiState> {
        let st = Arc::new(Mutex::new(sample_state("sess-a")));
        let logs = Arc::new(SessionLogs::new(10_000));
        logs.append("sess-a", b"hello world\n");
        let controls = SessionControlRegistry::new();
        controls.insert(Arc::new(SessionControl::new(
            crate::orchestrate::config::SessionConfig {
                name: "sess-a".to_string(),
                workdir: std::path::PathBuf::from("/tmp"),
                session_id: "session-a".to_string(),
                claude_code_binary: std::path::PathBuf::from("/bin/true"),
                claude_args: vec![],
                antigravity_binary: std::path::PathBuf::from("antigravity"),
                env: Default::default(),
                session_file: None,
                memory_file: None,
                instructions_file: None,
                readiness_poll_secs: 1.0,
                hang_timeout_secs: 0.0,
                kill_grace_secs: 1.0,
                pty_eof_grace_secs: 1.0,
                kill_wait_secs: 2.0,
                sandbox: true,
                grants: None,
                access: false,
                remote_control: None,
                remote_name: None,
                accept_terms: None,
                model: None,
                base_backoff_secs: 1.0,
                max_backoff_secs: 10.0,
                healthy_run_secs: 30.0,
                max_crashes: 3,
                crash_window_secs: 60.0,
                prefix_output: true,
                transcript_path: None,
                failed_cooldown_secs: 1.0,
                backoff_window_secs: 60.0,
                resume_fail_quarantine_after: 3,
                resume_fail_uptime_secs: 60.0,
                repository: None,
            },
        )));
        SessionsApiState::new(st, controls, logs)
    }

    fn get_request(uri: &str) -> Request<Body> {
        Request::builder()
            .uri(uri)
            .body(Body::empty())
            .expect("request")
    }

    fn get_request_auth(uri: &str, token: &str) -> Request<Body> {
        Request::builder()
            .uri(uri)
            .header(axum::http::header::AUTHORIZATION, format!("Bearer {token}"))
            .body(Body::empty())
            .expect("request")
    }

    fn post_request(uri: &str) -> Request<Body> {
        Request::builder()
            .method("POST")
            .uri(uri)
            .body(Body::empty())
            .expect("request")
    }

    async fn body_string(body: axum::body::Body) -> String {
        let bytes = body.collect().await.expect("body").to_bytes();
        String::from_utf8_lossy(&bytes).to_string()
    }

    // -----------------------------------------------------------------------
    // Auth (shared layer): the whole merged /api/v1 group -- kubeadp-agent and
    // sessions routes alike -- is gated by the shared bearer layer from
    // `crate::server::obs`. These tests build the router the same way
    // `crate::orchestrate::http_server::build_router` does.
    // -----------------------------------------------------------------------

    fn authed_router(token: &str) -> axum::Router {
        let base = crate::server::router(
            Arc::new(crate::core::config::Config::default()),
            Arc::new(crate::core::auth::AuthManager::new()),
        );
        let app = crate::server::router_with_sessions(base, Some(api_state()));
        crate::server::obs::add_observability(
            app,
            crate::server::auth::AuthState::token(token.to_string()),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    fn open_router() -> axum::Router {
        let base = crate::server::router(
            Arc::new(crate::core::config::Config::default()),
            Arc::new(crate::core::auth::AuthManager::new()),
        );
        let app = crate::server::router_with_sessions(base, Some(api_state()));
        crate::server::obs::add_observability(
            app,
            crate::server::auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    #[tokio::test]
    async fn test_read_routes_require_token_when_configured() {
        // Every /api/v1 read route must answer 401 without a token, and 200
        // with one: sessions (the supervisor's own group) as well as jobs and
        // info (the shared kubeadp-agent group) -- no route can be added without
        // auth by accident.
        let app = authed_router("sekret-token");
        for uri in [
            "/api/v1/sessions",
            "/api/v1/jobs",
            "/api/v1/info",
            "/api/v1/sessions/sess-a",
            "/api/v1/sessions/sess-a/log",
        ] {
            let res = app.clone().oneshot(get_request(uri)).await.unwrap();
            assert_eq!(
                res.status(),
                StatusCode::UNAUTHORIZED,
                "GET {uri} without token must be 401"
            );
            let res_ok = app
                .clone()
                .oneshot(get_request_auth(uri, "sekret-token"))
                .await
                .unwrap();
            assert_eq!(
                res_ok.status(),
                StatusCode::OK,
                "GET {uri} with token must be 200"
            );
        }
    }

    #[tokio::test]
    async fn test_wrong_token_is_401_with_json_body() {
        let app = authed_router("sekret-token");
        let res = app
            .oneshot(get_request_auth("/api/v1/sessions", "wrong"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unauthorized");
    }

    #[tokio::test]
    async fn test_no_token_configured_is_reachable() {
        // No token set: the routes are reachable without credentials
        // (in-cluster NetworkPolicy is the access control), matching
        // agent-run-api.
        let app = open_router();
        for uri in ["/api/v1/sessions", "/api/v1/jobs", "/api/v1/info"] {
            let res = app.clone().oneshot(get_request(uri)).await.unwrap();
            assert_eq!(res.status(), StatusCode::OK, "GET {uri} must stay open");
        }
    }

    #[tokio::test]
    async fn test_sessions_routes_omitted_without_supervisor_state() {
        // When no SessionsApiState is attached (None), sessions routes are not mounted and answer 404.
        let base = crate::server::router(
            Arc::new(crate::core::config::Config::default()),
            Arc::new(crate::core::auth::AuthManager::new()),
        );
        let app = crate::server::router_with_sessions(base, None);
        let app = crate::server::obs::add_observability(
            app,
            crate::server::auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        );
        let res = app
            .clone()
            .oneshot(get_request("/api/v1/sessions"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        // Standard API endpoints like /api/v1/jobs remain accessible.
        let res_jobs = app.oneshot(get_request("/api/v1/jobs")).await.unwrap();
        assert_eq!(res_jobs.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_health_and_ready_stay_open_with_token_configured() {
        let app = authed_router("sekret-token");
        let res = app.clone().oneshot(get_request("/healthz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let res = app.clone().oneshot(get_request("/readyz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_metrics_requires_token_when_configured() {
        let app = authed_router("sekret-token");
        let res = app.clone().oneshot(get_request("/metrics")).await.unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);
        let res = app
            .oneshot(get_request_auth("/metrics", "sekret-token"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_session_not_found_carries_code() {
        let app = open_router();
        let res = app
            .oneshot(get_request("/api/v1/sessions/nope"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "session_not_found");
    }

    #[tokio::test]
    async fn test_session_not_found_body_leaks_no_state_path() {
        // : a not-found body must never carry a server-side state path
        // -- a path-shaped session name must not echo any filesystem location
        // back to the client; the only body content is the fixed message.
        let st = api_state();
        let app = router(st.clone());
        let res = app
            .oneshot(get_request("/api/v1/sessions/var-lib-agent-orchestrate"))
            .await
            .unwrap();
        let body = body_string(res.into_body()).await;
        assert!(
            !body.contains("agent-orchestrate-state.sqlite") && !body.contains("/var/lib"),
            "state path leaked: {body}"
        );
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["code"], "session_not_found");
    }

    #[tokio::test]
    async fn test_list_sessions_handler_returns_names() {
        let st = api_state();
        let app = router(st.clone());
        let res = app.oneshot(get_request("/api/v1/sessions")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        let sessions = value["sessions"].as_array().unwrap();
        assert_eq!(sessions.len(), 1);
        assert_eq!(sessions[0]["name"], "sess-a");
    }

    #[tokio::test]
    async fn test_get_session_handler_found_and_missing() {
        let st = api_state();
        let app = router(st.clone());
        let ok = app
            .clone()
            .oneshot(get_request("/api/v1/sessions/sess-a"))
            .await
            .unwrap();
        assert_eq!(ok.status(), StatusCode::OK);
        let body = body_string(ok.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["name"], "sess-a");

        let missing = app
            .oneshot(get_request("/api/v1/sessions/nope"))
            .await
            .unwrap();
        assert_eq!(missing.status(), StatusCode::NOT_FOUND);
    }

    #[tokio::test]
    async fn test_stop_sets_paused_and_status() {
        let st = seeded_registry_state();
        let app = router(st.clone());
        let res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/stop"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert!(value["paused"].as_bool().unwrap());
        let control = st.controls.get("sess-a").unwrap();
        assert!(control.paused.load(Ordering::SeqCst));

        // 404 for an unregistered session.
        let missing = app
            .oneshot(post_request("/api/v1/sessions/nope/stop"))
            .await
            .unwrap();
        assert_eq!(missing.status(), StatusCode::NOT_FOUND);
    }

    #[tokio::test]
    async fn test_start_unpauses_or_restarts() {
        let st = seeded_registry_state();
        st.controls
            .get("sess-a")
            .unwrap()
            .paused
            .store(true, Ordering::SeqCst);
        let app = router(st.clone());
        let res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/start"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let control = st.controls.get("sess-a").unwrap();
        assert!(!control.paused.load(Ordering::SeqCst));
    }

    fn access_body_request(method: &str, uri: &str, body: &str) -> Request<Body> {
        Request::builder()
            .method(method)
            .uri(uri)
            .header("Content-Type", "application/json")
            .body(Body::from(body.to_string()))
            .expect("request")
    }

    #[test]
    fn test_session_access_token_put_installs_delete_removes() {
        // A sync test with its own runtime: the env guard for KUBEADP_ACCESS_ROOT
        // must not be held across an await point (clippy await_holding_lock).
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = tempfile::tempdir().unwrap();
        std::env::set_var("KUBEADP_ACCESS_ROOT", tmp.path());
        let st = seeded_registry_state();
        let app = router(st);
        let payload = serde_json::json!({
            "token": "eyJhbGciOiJSUzI1NiJ9.sess-token.sig",
            "expires_at": "2026-12-24T12:00:00Z",
            "server": "https://kubernetes.default.svc.cluster.local",
            "ca": "",
            "namespace": "team-a"
        })
        .to_string();

        let run = tokio::runtime::Runtime::new().unwrap();
        run.block_on(async {
            let res = app
                .clone()
                .oneshot(access_body_request(
                    "PUT",
                    "/api/v1/sessions/sess-a/access-token",
                    &payload,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let body = body_string(res.into_body()).await;
            assert!(!body.contains("sess-token"), "{body}");
            let dir = crate::core::access_token::session_access_dir("sess-a").unwrap();
            assert_eq!(
                std::fs::read_to_string(dir.join(crate::core::access_token::TOKEN_FILE)).unwrap(),
                "eyJhbGciOiJSUzI1NiJ9.sess-token.sig\n"
            );
            assert!(dir
                .join(crate::core::access_token::KUBECONFIG_FILE)
                .exists());

            // An unknown session is refused and nothing is written.
            let res = app
                .clone()
                .oneshot(access_body_request(
                    "PUT",
                    "/api/v1/sessions/nope/access-token",
                    &payload,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NOT_FOUND);
            assert!(!crate::core::access_token::session_access_dir("nope")
                .unwrap()
                .exists());

            // DELETE removes the files, idempotently.
            let res = app
                .clone()
                .oneshot(access_body_request(
                    "DELETE",
                    "/api/v1/sessions/sess-a/access-token",
                    "",
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NO_CONTENT);
            assert!(!dir.exists());
        });
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }

    #[tokio::test]
    async fn test_start_when_not_running_sets_restart() {
        // No live thread (running stays false): start flips the restart flag.
        let st = seeded_registry_state();
        let app = router(st.clone());
        let res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/start"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let control = st.controls.get("sess-a").unwrap();
        assert!(!control.paused.load(Ordering::SeqCst));
        assert!(control.restart.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_restart_clears_paused_and_sets_restart() {
        // A session with no live thread: restart returns 202 immediately with
        // status "restarting", then clears paused and asks the heartbeat loop
        // to spawn a fresh thread.
        let st = seeded_registry_state();
        let app = router(st.clone());
        let res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["status"].as_str(), Some("restarting"));
        let control = st.controls.get("sess-a").unwrap();
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart task did not finish"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        assert!(!control.paused.load(Ordering::SeqCst));
        assert!(control.restart.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_restart_waits_for_thread_exit_before_arming() {
        // A live thread that is still draining: restart returns 202 right away,
        // rejects a second restart with 409 Conflict, and completes once the
        // thread exits (slow restart path).
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let app = router(st.clone());
        let res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        assert!(control.paused.load(Ordering::SeqCst));
        assert!(!control.restart.load(Ordering::SeqCst));

        // Second request while first restart is in flight must be refused.
        let res2 = app
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res2.status(), StatusCode::CONFLICT);
        let body2 = body_string(res2.into_body()).await;
        assert!(
            body2.contains("already restarting"),
            "expected clear conflict message, got: {body2}"
        );

        // Simulate slow exit completing.
        tokio::time::sleep(Duration::from_millis(120)).await;
        control.running.store(false, Ordering::SeqCst);
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart task did not finish after thread exit"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        assert!(!control.paused.load(Ordering::SeqCst));
        assert!(control.restart.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_restart_timeout_reports_failed_state() {
        // A stuck thread that never exits within the kill bounds: restart
        // leaves it paused, does not arm restart, and records failure in state.
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        // Rebuild control with zero grace/wait so timeout happens fast in tests.
        let mut cfg = control.config.clone();
        cfg.kill_grace_secs = 0.0;
        cfg.kill_wait_secs = 0.0;
        cfg.pty_eof_grace_secs = 0.0;
        let fast = Arc::new(SessionControl::new(cfg));
        fast.running.store(true, Ordering::SeqCst);
        st.controls.insert(fast.clone());

        let app = router(st.clone());
        let res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);

        let deadline = tokio::time::Instant::now() + Duration::from_secs(5);
        while fast.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "stuck restart did not time out"
            );
            tokio::time::sleep(Duration::from_millis(25)).await;
        }
        assert!(fast.paused.load(Ordering::SeqCst));
        assert!(!fast.restart.load(Ordering::SeqCst));
        let sess = st
            .supervisor_state
            .lock()
            .unwrap()
            .sessions
            .get("sess-a")
            .cloned()
            .unwrap();
        assert_eq!(sess.status, SessionStatus::Failed);
        assert!(
            sess.last_exit_reason
                .as_deref()
                .unwrap_or("")
                .contains("restart failed"),
            "expected restart failure reason, got {:?}",
            sess.last_exit_reason
        );
    }

    #[tokio::test]
    async fn test_restart_stop_during_restart_wins() {
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let app = router(st.clone());

        let res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);

        // User stops the session while the old thread is draining.
        let stop_res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/stop"))
            .await
            .unwrap();
        assert_eq!(stop_res.status(), StatusCode::OK);
        let stop_body: Value =
            serde_json::from_str(&body_string(stop_res.into_body()).await).unwrap();
        assert_eq!(stop_body["status"].as_str(), Some("stopped"));
        assert!(stop_body["paused"].as_bool().unwrap());

        // Old thread finishes exiting: restart must NOT start the session again.
        control.running.store(false, Ordering::SeqCst);
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart guard was not released after stop"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        assert!(control.paused.load(Ordering::SeqCst));
        assert!(!control.restart.load(Ordering::SeqCst));
        let sess = st
            .supervisor_state
            .lock()
            .unwrap()
            .sessions
            .get("sess-a")
            .cloned()
            .unwrap();
        assert_eq!(sess.status, SessionStatus::Stopped);
        assert_eq!(sess.desired_state.as_deref(), Some("stopped"));
    }

    #[tokio::test]
    async fn test_restart_start_during_restart_does_not_double_start() {
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let app = router(st.clone());

        let res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);

        // User sends start while restart is draining: must NOT unpause or arm restart early.
        let start_res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/start"))
            .await
            .unwrap();
        assert_eq!(start_res.status(), StatusCode::OK);
        assert!(control.paused.load(Ordering::SeqCst));
        assert!(!control.restart.load(Ordering::SeqCst));

        // Once the old thread exits, the original restart arms exactly once.
        control.running.store(false, Ordering::SeqCst);
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart task did not finish"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        assert!(!control.paused.load(Ordering::SeqCst));
        assert!(control.restart.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_restart_delete_during_restart_does_not_arm_restart() {
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let app = router(st.clone());

        let res = app
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);

        // Simulate deletion while draining.
        st.controls.remove("sess-a");
        st.supervisor_state
            .lock()
            .unwrap()
            .sessions
            .remove("sess-a");
        control.running.store(false, Ordering::SeqCst);

        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart guard was not released after delete"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        assert!(!control.restart.load(Ordering::SeqCst));
        assert!(!st
            .supervisor_state
            .lock()
            .unwrap()
            .sessions
            .contains_key("sess-a"));
    }

    #[tokio::test]
    async fn test_restart_masks_intermediate_stopped_status_and_paused() {
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let app = router(st.clone());

        let res = app
            .clone()
            .oneshot(post_request("/api/v1/sessions/sess-a/restart"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);

        // Simulate the draining session loop temporarily writing Stopped and paused=true.
        {
            let mut sup = st.supervisor_state.lock().unwrap();
            sup.sessions.get_mut("sess-a").unwrap().status = SessionStatus::Stopped;
        }
        set_paused(&control, true);

        let get_res = app
            .oneshot(get_request("/api/v1/sessions/sess-a"))
            .await
            .unwrap();
        assert_eq!(get_res.status(), StatusCode::OK);
        let body: Value = serde_json::from_str(&body_string(get_res.into_body()).await).unwrap();
        assert_eq!(body["status"].as_str(), Some("restarting"));
        assert!(!body["paused"].as_bool().unwrap());

        control.running.store(false, Ordering::SeqCst);
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        while control.restarting.load(Ordering::SeqCst) {
            assert!(
                tokio::time::Instant::now() < deadline,
                "restart task did not finish"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    }

    #[tokio::test]
    async fn test_stop_and_wait_for_exit_returns_once_thread_is_done() {
        // The helper must only return true after running flips to false, so
        // the caller can safely arm restart without racing the draining thread.
        let st = seeded_registry_state();
        let control = st.controls.get("sess-a").unwrap();
        control.running.store(true, Ordering::SeqCst);
        let ctl = control.clone();
        let joiner = tokio::spawn(async move { stop_and_wait_for_exit(&ctl).await });
        // Let the helper observe the running flag a few times...
        tokio::time::sleep(Duration::from_millis(150)).await;
        control.running.store(false, Ordering::SeqCst);
        let done = tokio::time::timeout(Duration::from_secs(2), joiner)
            .await
            .expect("helper must return once the thread is done")
            .unwrap();
        assert!(done);
        assert!(control.paused.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_log_handler_tail_redacted_needs_control() {
        // Control is required for the log route (or state presence); helper
        // checks both. A session with no persisted event log yields an empty
        // log string (the event log, not the raw terminal tail).
        let st = api_state();
        let app = router(st);
        let res = app
            .oneshot(get_request("/api/v1/sessions/sess-a/log?tail=5"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["session"], "sess-a");
        assert_eq!(value["log"].as_str().unwrap(), "");
    }

    #[tokio::test]
    async fn test_log_handler_serves_persisted_events_not_terminal() {
        // A session backed by a real session store serves its persisted event
        // log (one JSON event per line), not raw terminal bytes.
        let dir = tempfile::tempdir().unwrap();
        let store = Arc::new(crate::state::StateDb::open(dir.path()).unwrap().sessions());
        let st = Arc::new(Mutex::new(sample_state("sess-a")));
        let controls = SessionControlRegistry::new();
        controls.insert(Arc::new(SessionControl::new(
            crate::orchestrate::config::SessionConfig {
                name: "sess-a".to_string(),
                workdir: std::path::PathBuf::from("/tmp"),
                session_id: "session-a".to_string(),
                claude_code_binary: std::path::PathBuf::from("/bin/true"),
                claude_args: vec![],
                antigravity_binary: std::path::PathBuf::from("antigravity"),
                env: Default::default(),
                session_file: None,
                memory_file: None,
                instructions_file: None,
                readiness_poll_secs: 1.0,
                hang_timeout_secs: 0.0,
                kill_grace_secs: 1.0,
                pty_eof_grace_secs: 1.0,
                kill_wait_secs: 2.0,
                sandbox: true,
                grants: None,
                access: false,
                remote_control: None,
                remote_name: None,
                accept_terms: None,
                model: None,
                base_backoff_secs: 1.0,
                max_backoff_secs: 10.0,
                healthy_run_secs: 30.0,
                max_crashes: 3,
                crash_window_secs: 60.0,
                prefix_output: true,
                transcript_path: None,
                failed_cooldown_secs: 1.0,
                backoff_window_secs: 60.0,
                resume_fail_quarantine_after: 3,
                resume_fail_uptime_secs: 60.0,
                repository: None,
            },
        )));
        let logs = Arc::new(SessionLogs::new(10_000));
        logs.append(
            "sess-a",
            b"raw terminal screen bytes \x1b[31mthat must not appear\n",
        );
        let state = SessionsApiState::with_dynamic(
            st,
            controls,
            logs,
            Some(store.clone()),
            None,
            Vec::new(),
        );
        store
            .append_session_event(
                "sess-a",
                1_700_000_000_000,
                r#"{"time":"2026-01-01T00:00:00Z","level":"info","component":"session","event":"started","message":"session started on engine claude"}"#,
            )
            .unwrap();
        let app = router(state);
        let res = app
            .oneshot(get_request("/api/v1/sessions/sess-a/log"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["session"], "sess-a");
        let log_text = value["log"].as_str().unwrap();
        assert!(
            log_text.contains("\"event\":\"started\""),
            "got: {log_text}"
        );
        assert!(
            !log_text.contains("raw terminal screen bytes"),
            "got: {log_text}"
        );
        assert!(!log_text.contains("\x1b[31m"), "got: {log_text}");
    }

    #[tokio::test]
    async fn test_log_handler_unknown_session_404() {
        let st = api_state();
        let app = router(st);
        let res = app
            .oneshot(get_request("/api/v1/sessions/ghost/log"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
    }

    #[tokio::test]
    async fn test_log_handler_empty_log_returns_empty_string() {
        // A session present in state but with no collected bytes still yields
        // 200 with an empty log (logged-in shape), not an error.
        let st = seeded_registry_state();
        let app = router(st);
        let res = app
            .oneshot(get_request("/api/v1/sessions/sess-a/log"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_bearer_token_from_env_file_and_inline() {
        let _guard = crate::test_env_lock();
        // File env takes precedence over inline env.
        let dir = tempfile::tempdir().unwrap();
        let token_file = dir.path().join("token");
        std::fs::write(&token_file, "  from-file-token  \n").unwrap();
        unsafe {
            std::env::set_var("AGENT_ORCHESTRATE_TOKEN_FILE", &token_file);
            std::env::set_var("AGENT_ORCHESTRATE_TOKEN", "from-inline");
        }
        let got = bearer_token_from_env();
        unsafe {
            std::env::remove_var("AGENT_ORCHESTRATE_TOKEN_FILE");
            std::env::remove_var("AGENT_ORCHESTRATE_TOKEN");
        }
        assert_eq!(got.as_deref(), Some("from-file-token"));
    }

    // -----------------------------------------------------------------------
    // Message injection: sanitizer, rate limiter and the endpoint end to end.
    // -----------------------------------------------------------------------

    fn message_request(uri: &str, body: &str) -> Request<Body> {
        Request::builder()
            .method("POST")
            .uri(uri)
            .header(axum::http::header::CONTENT_TYPE, "application/json")
            .body(Body::from(body.to_string()))
            .expect("request")
    }

    /// Puts a real PTY master into the control's input slot (as the session
    /// thread would) so the endpoint has something live to write to.
    fn seed_pty_input(control: &Arc<SessionControl>, pty: &crate::orchestrate::pty::Pty) {
        control
            .pty_input
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .put(pty.master);
    }

    /// Switches the slave side to raw mode (input processing off, so an `\r`
    /// written to the master is not translated to `\n`). Must run before the
    /// write: the n_tty discipline translates input as it arrives.
    fn make_slave_raw(slave: libc::c_int) {
        let mut t: libc::termios = unsafe { std::mem::zeroed() };
        unsafe {
            libc::tcgetattr(slave, &mut t);
            libc::cfmakeraw(&mut t);
            libc::tcsetattr(slave, libc::TCSANOW, &t);
        }
    }

    /// Blocks the caller reading the slave side of a PTY until `expected`
    /// bytes arrive or the timeout elapses, then returns them.
    fn read_slave_available(slave: libc::c_int, expected: usize, timeout: Duration) -> Vec<u8> {
        let deadline = std::time::Instant::now() + timeout;
        let mut out = Vec::new();
        let mut buf = [0u8; 512];
        while out.len() < expected && std::time::Instant::now() < deadline {
            let mut pfd = libc::pollfd {
                fd: slave,
                events: libc::POLLIN,
                revents: 0,
            };
            let ret = unsafe { libc::poll(&mut pfd, 1, 100) };
            if ret > 0 && (pfd.revents & libc::POLLIN) != 0 {
                let n =
                    unsafe { libc::read(slave, buf.as_mut_ptr() as *mut libc::c_void, buf.len()) };
                if n > 0 {
                    out.extend_from_slice(&buf[..n as usize]);
                }
            }
        }
        out
    }

    #[test]
    fn test_sanitize_keeps_newlines_removes_controls() {
        let out = sanitize_message_text("line one\nline two\t\ngo  \x1b[31mred\x1b[0m now\n");
        // Controls, tab and escape sequences stripped; newlines kept.
        assert_eq!(out, b"line one\nline two\ngo  red now\n".to_vec());
    }

    #[test]
    fn test_sanitize_strips_embedded_csi_201() {
        // An embedded ESC[201~ must not close the paste bracket early.
        let out = sanitize_message_text("hello\x1b[201~world");
        assert_eq!(out, b"helloworld".to_vec());
        let out2 = sanitize_message_text("\x1b[201~");
        assert!(out2.is_empty());
    }

    #[test]
    fn test_sanitize_normalizes_carriage_returns() {
        let out = sanitize_message_text("a\r\nb");
        assert_eq!(out, b"a\n\nb".to_vec()); // \r -> \n, \n kept
    }

    #[test]
    fn test_message_hash_prefix_stable_and_strips() {
        // Deterministic per input and short enough to never leak the text.
        let h = message_hash_prefix(b"some message", 12);
        assert_eq!(h.len(), 12);
        assert!(h.chars().all(|c| c.is_ascii_hexdigit()));
        assert_eq!(h, message_hash_prefix(b"some message", 12));
        assert_ne!(h, message_hash_prefix(b"some messagf", 12));
    }

    #[test]
    fn test_message_rate_limiter_allows_30_then_rejects() {
        let mut lim = MessageRateLimiter::new();
        let now = Instant::now();
        for _ in 0..MESSAGE_RATE_MAX {
            assert!(lim.record("s", REST_SENDER, now).is_none());
        }
        let retry = lim.record("s", REST_SENDER, now);
        assert!(retry.is_some());
        // Other sessions are unaffected.
        assert!(lim.record("other", REST_SENDER, now).is_none());
    }

    #[test]
    fn test_message_rate_limiter_per_sender_budget() {
        // One sender exhausting a session's budget must NOT starve another
        // sender of the same session: the budget is per (session, sender).
        let mut lim = MessageRateLimiter::new();
        let now = Instant::now();
        for _ in 0..MESSAGE_RATE_MAX {
            assert!(lim.record("s", "noisy", now).is_none());
        }
        // "noisy" is now at its limit...
        assert!(lim.record("s", "noisy", now).is_some());
        // ...but a legitimate peer of the same session still has a full budget.
        assert!(lim.record("s", "peer", now).is_none());
        // And "rest" (the REST caller) has its own budget too.
        assert!(lim.record("s", REST_SENDER, now).is_none());
    }

    #[test]
    fn test_message_rate_limiter_refund_restores_budget() {
        // A charged message whose PTY write failed is refunded, so the retry
        // is not rejected as rate-limited.
        let mut lim = MessageRateLimiter::new();
        let now = Instant::now();
        for _ in 0..MESSAGE_RATE_MAX {
            assert!(lim.record("s", REST_SENDER, now).is_none());
        }
        // At the limit...
        assert!(lim.record("s", REST_SENDER, now).is_some());
        // ...the failed delivery is refunded...
        lim.refund("s", REST_SENDER);
        assert!(lim.record("s", REST_SENDER, now).is_none());
        // Refunding an empty budget is a no-op.
        lim.refund("s", REST_SENDER);
        lim.refund("ghost", REST_SENDER);
    }

    #[test]
    fn test_message_rate_limiter_sliding_window() {
        let mut lim = MessageRateLimiter::new();
        let now = Instant::now();
        for _ in 0..MESSAGE_RATE_MAX {
            lim.record("s", REST_SENDER, now);
        }
        // Once the oldest request falls out of the window the budget is free.
        let later = now + MESSAGE_RATE_WINDOW + Duration::from_secs(1);
        assert!(lim.record("s", REST_SENDER, later).is_none());
    }

    #[tokio::test]
    async fn test_inject_unknown_session_404() {
        let st = seeded_registry_state();
        let app = router(st);
        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/ghost/message",
                r#"{"text":"hi"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
    }

    #[tokio::test]
    async fn test_inject_no_live_pty_409() {
        // Session exists but no PTY slot is filled (stopped/paused).
        let st = seeded_registry_state();
        let app = router(st);
        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"text":"hi"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::CONFLICT);
        let body = body_string(res.into_body()).await;
        assert!(body.contains("not_running"), "body: {body}");
    }

    /// A server-backed engine still warming up answers `503 not_ready` (a
    /// retryable cold-start), distinct from the `409 not_running` a dead server
    /// produces. Exercised directly on the outcome->response mapping.
    #[tokio::test]
    async fn test_not_ready_maps_to_503() {
        let res = message_response("sess-a", DeliverOutcome::NotReady);
        assert_eq!(res.status(), StatusCode::SERVICE_UNAVAILABLE);
        let body = body_string(res.into_body()).await;
        assert!(body.contains("not_ready"), "body: {body}");
        assert!(body.contains("retry"), "body: {body}");

        let res = message_response("sess-a", DeliverOutcome::NotRunning);
        assert_eq!(res.status(), StatusCode::CONFLICT);
        let res_attached = message_response("sess-a", DeliverOutcome::InteractiveAttached);
        assert_eq!(res_attached.status(), StatusCode::CONFLICT);
        let body = body_string(res.into_body()).await;
        assert!(body.contains("not_running"), "body: {body}");
    }

    #[tokio::test]
    async fn test_inject_bad_body_400() {
        let st = seeded_registry_state();
        let app = router(st);
        // Not JSON at all -> 400 with the standard {error, code} JSON shape.
        let res = app
            .clone()
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                "not json",
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_body");
        assert!(value["error"].is_string());
        // JSON but no `text` field -> 422 (axum's JsonDataError).
        let res2 = app
            .clone()
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"other":1}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res2.status(), StatusCode::UNPROCESSABLE_ENTITY);
        let value2: Value = serde_json::from_str(&body_string(res2.into_body()).await).unwrap();
        assert_eq!(value2["code"], "invalid_body");
        // Whitespace-only text.
        let res3 = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"text":"   "}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res3.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn test_inject_wrong_content_type_is_415_json() {
        // : a request with the wrong content type is rejected with the
        // JSON error shape (415 unsupported media type), like every other
        // POST route.
        let st = seeded_registry_state();
        let app = router(st);
        let req = Request::builder()
            .method("POST")
            .uri("/api/v1/sessions/sess-a/message")
            .header("Content-Type", "text/plain")
            .body(Body::from(r#"{"text":"hi"}"#))
            .unwrap();
        let res = app.oneshot(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::UNSUPPORTED_MEDIA_TYPE);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_content_type");
    }

    #[tokio::test]
    async fn test_inject_too_large_413() {
        let st = seeded_registry_state();
        let app = router(st);
        let big = "x".repeat(MESSAGE_MAX_BYTES + 1);
        let body = format!(r#"{{"text":"{}"}}"#, big);
        let res = app
            .oneshot(message_request("/api/v1/sessions/sess-a/message", &body))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::PAYLOAD_TOO_LARGE);
    }

    #[tokio::test]
    async fn test_inject_accepted_bytes_and_not_in_logs() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        make_slave_raw(pty.slave);
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);
        let app = router(st.clone());

        // "…red…" is text; "{red}" is an escape sequence that the sanitizer
        // strips, so the pasted payload never contains the ANSI codes.
        let body = "{\"text\":\"ZULU SECRET qi7\\u001b[31m{red}\\u001b[0m now\"}";
        let res = app
            .oneshot(message_request("/api/v1/sessions/sess-a/message", body))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["session"], "sess-a");
        assert_eq!(value["accepted"], true);
        assert!(value["bytes"].as_u64().unwrap() > 0);

        // The session log ring must be untouched: the secret never lands there.
        let raw = st.session_logs.tail_redacted("sess-a", 10_000).unwrap();
        let text = String::from_utf8_lossy(&raw);
        assert!(
            !text.contains("ZULU SECRET qi7"),
            "leaked into ring: {text}"
        );
    }

    #[tokio::test]
    async fn test_inject_reaches_slave_as_bracketed_paste() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        make_slave_raw(pty.slave);
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);
        let app = router(st);

        let expected = b"hello there\nsecond line".as_slice();
        let wait_len = PASTE_START.len() + expected.len() + PASTE_END.len() + 1;

        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"text":"hello there\nsecond line\n"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        let received = read_slave_available(pty.slave, wait_len, Duration::from_secs(2));
        assert_eq!(
            received,
            [PASTE_START, expected, PASTE_END, b"\r"].concat(),
            "child must see bracketed paste + one final Enter"
        );
    }

    #[tokio::test]
    async fn test_inject_antigravity_session_is_a_bracketed_paste() {
        // The interactive program shows its input as typed: it gets the text
        // itself, never the stream-json line of a job.
        let st = seeded_registry_state();
        {
            let mut st = st
                .supervisor_state
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            st.sessions.get_mut("sess-a").unwrap().engine = Some("antigravity".to_string());
        }
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        make_slave_raw(pty.slave);
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);
        let app = router(st.clone());

        let text = "hello there\nsecond line";
        let expected = [PASTE_START, text.as_bytes(), PASTE_END, b"\r"].concat();
        let wait_len = expected.len();

        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"text":"hello there\nsecond line\n"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["bytes"].as_u64().unwrap(), text.len() as u64);

        let received = read_slave_available(pty.slave, wait_len, Duration::from_secs(2));
        assert_eq!(received, expected);
    }

    #[tokio::test]
    async fn test_inject_embedded_csi201_not_closing_early() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        make_slave_raw(pty.slave);
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);
        let app = router(st);

        // The sanitised payload is "hi"; a nested ESC[201~ must be dropped so
        // the paste cannot be closed and re-submitted from inside.
        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                // real ESC 0x1b via JSON \u001b
                "{\"text\":\"hi\\u001b[201~\"}",
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::ACCEPTED);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["bytes"], 2);

        let wait_len = PASTE_START.len() + 2 + PASTE_END.len() + 1;
        let received = read_slave_available(pty.slave, wait_len, Duration::from_secs(2));
        assert_eq!(received, [PASTE_START, b"hi", PASTE_END, b"\r"].concat());
    }

    #[tokio::test]
    async fn test_inject_rate_limited_429() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);
        // Pre-fill the limiter to the ceiling for this session's REST sender.
        {
            let mut lim = st.message_limits.lock().unwrap_or_else(|e| e.into_inner());
            let now = Instant::now();
            for _ in 0..MESSAGE_RATE_MAX {
                lim.record("sess-a", REST_SENDER, now);
            }
        }
        let app = router(st.clone());
        let res = app
            .oneshot(message_request(
                "/api/v1/sessions/sess-a/message",
                r#"{"text":"one too many"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::TOO_MANY_REQUESTS);
        assert!(
            res.headers().get(axum::http::header::RETRY_AFTER).is_some(),
            "429 must carry Retry-After"
        );
    }

    /// A synthetic delivery to an unknown session is a clean not-found, like
    /// the user-message path.
    #[test]
    fn deliver_synthetic_unknown_session_is_not_found() {
        let st = api_state();
        let out = deliver_synthetic_message(
            &st,
            "no-such-session",
            "peer-a",
            "msg_1",
            "text",
            "A2A from peer-a (hop 1)",
            &serde_json::json!({"source": "a2a"}),
            false,
        );
        assert!(matches!(out, DeliverOutcome::NotFound), "{out:?}");
    }

    /// Blank and oversized synthetic text are rejected before any delivery,
    /// mirroring the user-message validation.
    #[test]
    fn deliver_synthetic_rejects_empty_and_too_large() {
        let st = seeded_registry_state();
        let metadata = serde_json::json!({"source": "a2a"});
        let blank = deliver_synthetic_message(
            &st, "sess-a", "peer-a", "msg_1", "   \n", "d", &metadata, false,
        );
        assert!(matches!(blank, DeliverOutcome::Empty), "{blank:?}");
        let huge = "x".repeat(MESSAGE_MAX_BYTES + 1);
        let big = deliver_synthetic_message(
            &st, "sess-a", "peer-a", "msg_1", &huge, "d", &metadata, false,
        );
        assert!(matches!(big, DeliverOutcome::TooLarge), "{big:?}");
    }

    /// A server-backed opencode session whose `serve` is not running (no
    /// persisted serve state) keeps the historical not-running mapping: the
    /// delivery is not a user message and nothing is written to the PTY.
    #[cfg(feature = "a2a")]
    #[test]
    fn deliver_synthetic_opencode_with_no_serve_state_is_not_running() {
        let st = seeded_registry_state();
        {
            let mut st = st
                .supervisor_state
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            st.sessions.get_mut("sess-a").unwrap().engine = Some("opencode".to_string());
        }
        // A taken PTY slot (a serve session always has one) so the guard
        // reaches the engine delivery, not the not-taken short-circuit.
        st.controls
            .get("sess-a")
            .unwrap()
            .pty_input
            .lock()
            .unwrap()
            .put(3);
        // No serve state file exists for this session, so the delivery cannot
        // reach a server.
        let tmp = tempfile::tempdir().unwrap();
        let root_str = tmp.path().to_str().unwrap().to_string();
        let out = crate::core::a2a::testenv::with_env(
            &[
                ("AGENT_RUN_STATE_ROOT", Some(&root_str)),
                ("AGENT_RUN_WORKSPACE_ROOT", Some(&root_str)),
            ],
            || {
                deliver_synthetic_message(
                    &st,
                    "sess-a",
                    "peer-a",
                    "msg_1",
                    "text",
                    "A2A from peer-a (hop 1)",
                    &serde_json::json!({"source": "a2a"}),
                    false,
                )
            },
        );
        assert!(
            matches!(out, DeliverOutcome::NotRunning),
            "an opencode session with no serve state is not-running, not a user message: {out:?}"
        );
    }

    /// An engine without a synthetic channel (the PTY engines) takes the
    /// historical framed PTY write: `deliver_synthetic_message` falls back to
    /// the user-message path, so a non-opencode session is unaffected.
    #[test]
    fn deliver_synthetic_non_opencode_engine_falls_back_to_pty_user_message() {
        let st = seeded_registry_state();
        {
            let mut st = st
                .supervisor_state
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            st.sessions.get_mut("sess-a").unwrap().engine = Some("claude-code".to_string());
        }
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        make_slave_raw(pty.slave);
        seed_pty_input(&st.controls.get("sess-a").unwrap(), &pty);

        let text = "hello there";
        let wait_len = PASTE_START.len() + text.len() + PASTE_END.len() + 1;
        let out = deliver_synthetic_message(
            &st,
            "sess-a",
            "peer-a",
            "msg_1",
            text,
            "A2A from peer-a (hop 1)",
            &serde_json::json!({"source": "a2a"}),
            false,
        );
        assert!(
            matches!(out, DeliverOutcome::Accepted { bytes: 11 }),
            "a PTY engine takes the historical framed write: {out:?}"
        );
        let received = read_slave_available(pty.slave, wait_len, Duration::from_secs(2));
        assert_eq!(
            received,
            [PASTE_START, text.as_bytes(), PASTE_END, b"\r"].concat(),
            "the PTY fallback must write the bracketed paste + one final Enter"
        );
    }

    /// Between the stop request and the end of the child the terminal still
    /// takes input, which would be lost with the child.
    #[test]
    fn a_stopping_session_takes_no_message() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        let control = st.controls.get("sess-a").unwrap();
        seed_pty_input(&control, &pty);
        set_paused(&control, true);

        let out = deliver_message(&st, "sess-a", REST_SENDER, "hi", false);
        assert!(matches!(out, DeliverOutcome::NotRunning), "{out:?}");
        let meta = serde_json::json!({});
        let out = deliver_synthetic_message(&st, "sess-a", "p", "msg_1", "hi", "", &meta, false);
        assert!(matches!(out, DeliverOutcome::NotRunning), "{out:?}");
    }

    #[test]
    fn engine_setup_required_refuses_message_immediately() {
        let st = seeded_registry_state();
        let pty = crate::orchestrate::pty::Pty::open().expect("pty");
        let control = st.controls.get("sess-a").unwrap();
        seed_pty_input(&control, &pty);
        {
            let mut sup = st
                .supervisor_state
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            let sess = sup
                .sessions
                .entry("sess-a".to_string())
                .or_insert_with(|| SessionState::new("sess-a".to_string()));
            sess.status = SessionStatus::Failed;
            sess.last_exit_reason = Some(
                "EngineSetupRequired: Set spec.acceptTerms to true on the AgentSession."
                    .to_string(),
            );
        }

        let out = deliver_message(&st, "sess-a", REST_SENDER, "hi", false);
        assert!(
            matches!(out, DeliverOutcome::EngineSetupRequired(ref r) if r.contains("acceptTerms")),
            "expected EngineSetupRequired refusal, got {out:?}"
        );
    }

    #[test]
    fn session_json_carries_the_repo_note() {
        let sess = SessionState::new("sess-a".to_string());
        let json = session_json("sess-a", &sess, false, true, None);
        assert!(json.get("repo_note").is_none(), "no note, no field: {json}");

        let mut sess = SessionState::new("sess-a".to_string());
        sess.repo_note = Some("ref-applied feat".to_string());
        let json = session_json("sess-a", &sess, false, true, None);
        assert_eq!(json["repo_note"], "ref-applied feat");
    }
}
