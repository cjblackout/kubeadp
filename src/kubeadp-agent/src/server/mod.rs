//! HTTP API for kubeadp-agent: every command of the `kubeadp-cli`, served over
//! HTTP for the kubeadp server and operator control plane.
//!
//! Handlers deserialize requests into the core's clap arg structs and call
//! the same `commands::<x>::run(config, args)` the local CLI uses, so the job
//! lifecycle (worktree creation, antigravity invocation, status classification,
//! hindsight recall/retain, PR/commit/clean/gc semantics) is identical by
//! construction. `log` and `diff` return raw text (mirroring local stdout);
//! `log?offset=` additionally sends the `Agent-Run-Log-Offset` response
//! header so the remote client's tail loop can resume, and `log?limit=` bounds
//! each read to a byte portion (cut at a full line) with the
//! `Agent-Run-Log-Has-More` response header.

#[cfg(feature = "engine")]
pub mod attach;
pub mod auth;
pub mod bind;
pub mod capabilities;
mod events;
pub mod obs;
pub mod reject;
#[cfg(feature = "engine")]
pub mod runs;
pub mod sessions;
pub mod token;

pub use reject::{ApiJson, ApiPath, ApiQuery, OptionalJson};

use crate::core::args::{
    CatArgs, CleanArgs, CommitArgs, DiffArgs, DiscardArgs, ExportArgs, FilesArgs, GcArgs,
    HindsightFlag, InfoArgs, InitArgs, JobIdArg, ListArgs, ProjectsArgs, RepairArgs, ResultArgs,
    RetryArgs, ReviewArgs, StartArgs, WaitArgs,
};
use crate::core::auth::{AuthManager, AuthStart};
use crate::core::commands;
use crate::core::config::Config;
use crate::core::job::JobMetadata;
use crate::core::output::CommandOutput;
#[cfg(feature = "engine")]
use crate::engine::{Engine, EngineRegistry};
use anyhow::{Context, Result};
use axum::extract::{RawQuery, State};
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use axum::routing::{delete, get, post, put};
use axum::Extension;
use axum::{Json, Router};
use serde::Deserialize;
use serde_json::{json, Value};
use std::io::{Read, Seek};
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;

/// Response header carrying the offset just past the bytes returned by a
/// `log?offset=` read (the remote client resumes from it).
pub const LOG_OFFSET_HEADER: &str = "Agent-Run-Log-Offset";

/// Response header stating whether more of the log remains past the returned
/// portion (a `limit=` read returns `true` while the end of the log is not
/// reached).
pub const LOG_HAS_MORE_HEADER: &str = "Agent-Run-Log-Has-More";

/// Default `log?limit=` when the caller does not provide one.
pub const LOG_LIMIT_DEFAULT: u64 = 256 * 1024;
/// Maximum `log?limit=` (bytes) a single read may return.
pub const LOG_LIMIT_MAX: u64 = 4 * 1024 * 1024;

pub(crate) type AppState = Arc<Config>;

/// In-memory state tracking for remote control supervision.
#[derive(Clone, Default)]
pub struct RemoteControlState {
    pub suppressed: Arc<AtomicBool>,
}

/// Builds the axum router for all authenticated API routes (contract §4.1
/// endpoint map), gated as one sub-router by
/// [`auth::BearerAuthLayer`] (see [`obs::add_observability`], which every
/// server builds on). The auth manager (one global, created at startup; at
/// most one in-progress OAuth flow) is shared as an extension alongside the
/// `Config` state.
///
/// The returned router carries the `/api/v1/*` routes plus their state; it
/// deliberately has NO `/healthz` (that is added by [`obs::add_observability`]
/// after the auth layer, so a liveness probe never needs a token). When no
/// bearer token is configured (only the explicit `api_allow_unauthenticated`
/// path) the auth layer passes requests through untouched.
#[allow(dead_code)]
pub fn router(state: AppState, auth: Arc<AuthManager>) -> Router {
    router_with_rc(state, auth, RemoteControlState::default())
}

/// Builds the router with an explicit remote control supervisor state extension.
///
/// All `/api/v1` routes live in ONE nested sub-router (with a JSON fallback
/// for unknown `/api/v1/*` paths). [`obs::add_observability`] wraps that
/// sub-router in a single bearer-auth layer, so a route added to this group
/// is authenticated automatically -- there is no per-handler check to
/// forget. The router carries NO `/healthz` (added by
/// [`obs::add_observability`] after the auth layer). With no bearer token
/// configured (only the explicit `api_allow_unauthenticated` path) the layer
/// passes requests through untouched.
pub fn router_with_rc(
    state: AppState,
    auth: Arc<AuthManager>,
    rc_state: RemoteControlState,
) -> Router {
    // E1: the engine registry defaults to empty (no engines registered yet);
    // the role entry points pass their configured registry through
    // `router_with_engines` in E3/E5.
    let api_v1 = Router::new()
        // start (POST body) / list (GET query)
        .route(
            "/jobs",
            post(start_job).get(list_jobs).layer(START_BODY_LIMIT),
        )
        // wait -- registered before `{job_id}` so the static segment wins
        .route("/jobs/wait", post(wait_jobs))
        // repair --all, likewise before `{job_id}`
        .route("/jobs/repair", post(repair_all))
        .route("/jobs/{job_id}", get(job_status))
        .route("/jobs/{job_id}/clean", delete(clean_job))
        .route("/jobs/{job_id}/kill", post(kill_job))
        .route(
            "/jobs/{job_id}/access-token",
            put(job_access_token_put).delete(job_access_token_delete),
        )
        .route(
            "/jobs/{job_id}/credentials",
            put(job_run_creds_put).delete(job_run_creds_delete).layer(
                axum::extract::DefaultBodyLimit::max(crate::core::run_creds::MAX_CREDS_BODY_BYTES),
            ),
        )
        .route("/jobs/{job_id}/retry", post(retry_job))
        .route("/jobs/{job_id}/repair", post(repair_job))
        .route("/jobs/{job_id}/commit", post(commit_job))
        .route("/jobs/{job_id}/discard", post(discard_job))
        .route("/jobs/{job_id}/export", get(export_job))
        .route("/jobs/{job_id}/review", post(review_job))
        .route("/jobs/{job_id}/log", get(log_job))
        .route("/jobs/{job_id}/diff", get(diff_job))
        .route("/jobs/{job_id}/files", get(files_job))
        .route("/jobs/{job_id}/cat", get(cat_job))
        .route("/jobs/{job_id}/archive", get(archive_job))
        .route("/jobs/{job_id}/result", get(result_job))
        .route("/jobs/{job_id}/events", get(events::events_job))
        .route("/projects", get(projects_cmd))
        .route("/projects/{name}/branches", get(project_branches_cmd))
        .route("/gc", post(gc_job))
        .route("/init", post(init_job))
        // auth (antigravity-owned home credentials; the manager is an extension)
        .route("/auth/status", get(auth_status))
        .route("/info", get(info_cmd))
        .route("/models", get(models_cmd))
        .route("/quota", get(quota_cmd))
        .route("/quota/refresh", post(quota_refresh))
        .route("/quota/decisions", get(quota_decisions))
        .route("/remote-control/enable", post(remote_control_enable))
        .route("/remote-control/disable", post(remote_control_disable))
        .route("/remote-control/status", get(remote_control_status))
        .route("/auth", post(start_auth))
        .route("/auth/code", post(submit_auth_code))
        .route("/auth/cancel", post(cancel_auth))
        .route("/auth/methods", get(auth_methods))
        .route("/auth/credentials", put(auth_set_credentials))
        .route(
            "/auth/credentials/{provider}",
            delete(auth_delete_credentials),
        )
        .fallback(api_v1_not_found)
        .with_state(state.clone())
        .layer(Extension(state.clone()))
        .layer(Extension(auth.clone()))
        .layer(Extension(rc_state));

    #[cfg(feature = "engine")]
    let api_v1 = api_v1
        .route("/capabilities", get(capabilities::capabilities_handler))
        .route("/runs/{run_id}/interrupt", post(runs::interrupt_run))
        .route("/runs/{run_id}/pause", post(runs::pause_run))
        .route("/runs/{run_id}/compact", post(runs::compact_run))
        .route("/runs/{run_id}/fork", post(runs::fork_run))
        .route("/runs/{run_id}/revert", post(runs::revert_run))
        .route("/runs/{run_id}/todo", get(runs::todo_run))
        .route("/runs/{run_id}/permissions", get(runs::permissions_run))
        .layer(Extension(Arc::new(crate::state::RunRegistry::lazy(
            &state.state_root,
        ))))
        .layer(Extension(Arc::new(EngineRegistry::with_builtin_auth(
            &state,
            Arc::clone(&auth),
        ))));

    Router::new().nest("/api/v1", api_v1)
}

/// Engine-aware variant of [`router_with_rc`]: the same `/api/v1` routes plus
/// `GET /api/v1/capabilities` carrying the caller's [`EngineRegistry`] (the
/// role entry points construct it from config in E3/E5).
///
/// When the crate builds without the `engine` feature this is behaviourally
/// identical to [`router_with_rc`] except for the registry.
#[cfg(feature = "engine")]
pub fn router_with_engines(
    state: AppState,
    auth: Arc<AuthManager>,
    rc_state: RemoteControlState,
    engines: Arc<EngineRegistry>,
) -> Router {
    let runs = Arc::new(crate::state::RunRegistry::lazy(&state.state_root));
    router_with_engines_and_runs(state, auth, rc_state, engines, runs)
}

/// Extends a router with the `/api/v1/sessions` supervisor endpoints when a
/// supervisor handle (`SessionsApiState`) is provided. If `None`, the sessions
/// routes are not mounted.
pub fn router_with_sessions(
    router: Router,
    sessions_state: Option<Arc<sessions::SessionsApiState>>,
) -> Router {
    if let Some(state) = sessions_state {
        router
            .merge(sessions::router(state.clone()))
            .layer(axum::Extension(state))
    } else {
        router
    }
}

#[cfg(feature = "engine")]
pub fn router_with_engines_and_runs(
    state: AppState,
    auth: Arc<AuthManager>,
    rc_state: RemoteControlState,
    engines: Arc<EngineRegistry>,
    runs: Arc<crate::state::RunRegistry>,
) -> Router {
    let api_v1 = Router::new()
        .route(
            "/jobs",
            post(start_job).get(list_jobs).layer(START_BODY_LIMIT),
        )
        .route("/jobs/wait", post(wait_jobs))
        .route("/jobs/repair", post(repair_all))
        .route("/jobs/{job_id}", get(job_status))
        .route("/jobs/{job_id}/clean", delete(clean_job))
        .route("/jobs/{job_id}/kill", post(kill_job))
        .route(
            "/jobs/{job_id}/access-token",
            put(job_access_token_put).delete(job_access_token_delete),
        )
        .route(
            "/jobs/{job_id}/credentials",
            put(job_run_creds_put).delete(job_run_creds_delete).layer(
                axum::extract::DefaultBodyLimit::max(crate::core::run_creds::MAX_CREDS_BODY_BYTES),
            ),
        )
        .route("/jobs/{job_id}/retry", post(retry_job))
        .route("/jobs/{job_id}/repair", post(repair_job))
        .route("/jobs/{job_id}/commit", post(commit_job))
        .route("/jobs/{job_id}/discard", post(discard_job))
        .route("/jobs/{job_id}/export", get(export_job))
        .route("/jobs/{job_id}/review", post(review_job))
        .route("/jobs/{job_id}/log", get(log_job))
        .route("/jobs/{job_id}/diff", get(diff_job))
        .route("/jobs/{job_id}/files", get(files_job))
        .route("/jobs/{job_id}/cat", get(cat_job))
        .route("/jobs/{job_id}/archive", get(archive_job))
        .route("/jobs/{job_id}/result", get(result_job))
        .route("/jobs/{job_id}/events", get(events::events_job))
        .route("/projects", get(projects_cmd))
        .route("/projects/{name}/branches", get(project_branches_cmd))
        .route("/gc", post(gc_job))
        .route("/init", post(init_job))
        .route("/auth/status", get(auth_status))
        .route("/info", get(info_cmd))
        .route("/models", get(models_cmd))
        .route("/quota", get(quota_cmd))
        .route("/quota/refresh", post(quota_refresh))
        .route("/quota/decisions", get(quota_decisions))
        .route("/remote-control/enable", post(remote_control_enable))
        .route("/remote-control/disable", post(remote_control_disable))
        .route("/remote-control/status", get(remote_control_status))
        .route("/auth", post(start_auth))
        .route("/auth/code", post(submit_auth_code))
        .route("/auth/cancel", post(cancel_auth))
        .route("/auth/methods", get(auth_methods))
        .route("/auth/credentials", put(auth_set_credentials))
        .route(
            "/auth/credentials/{provider}",
            delete(auth_delete_credentials),
        )
        .route("/capabilities", get(capabilities::capabilities_handler))
        // E4 run-control endpoints (design 2.5): interrupt/pause/compact/
        // fork/revert/todo, addressed by run id through the shared run
        // registry. In E4 the routes resolve no runs in production (the
        // drivers that populate the registry land in E3/E5); contracts are
        // exercised by tests that register runs directly.
        .route("/runs/{run_id}/interrupt", post(runs::interrupt_run))
        .route("/runs/{run_id}/pause", post(runs::pause_run))
        .route("/runs/{run_id}/compact", post(runs::compact_run))
        .route("/runs/{run_id}/fork", post(runs::fork_run))
        .route("/runs/{run_id}/revert", post(runs::revert_run))
        .route("/runs/{run_id}/todo", get(runs::todo_run))
        .route("/runs/{run_id}/permissions", get(runs::permissions_run))
        // S2: the job-scoped run-control surface (the production
        // counterpart of the run routes -- the run registry resolves no runs
        // in production, but a job row always resolves). Each endpoint gates
        // on the job's recorded engine's reported capability and dispatches
        // through the E4 emulation wrapper, so claude/antigravity jobs answer the
        // control surface with real behaviour.
        .route("/jobs/{job_id}/interrupt", post(runs::interrupt_job))
        .route("/jobs/{job_id}/pause", post(runs::pause_job))
        .route("/jobs/{job_id}/message", post(runs::message_job))
        .route("/jobs/{job_id}/compact", post(runs::compact_job))
        .route("/jobs/{job_id}/fork", post(runs::fork_job))
        .route("/jobs/{job_id}/revert", post(runs::revert_job))
        .route("/jobs/{job_id}/todo", get(runs::todo_job))
        .route("/jobs/{job_id}/permissions", get(runs::permissions_job))
        .layer(Extension(runs))
        .fallback(api_v1_not_found)
        .with_state(state.clone())
        .layer(Extension(state.clone()))
        .layer(Extension(auth))
        .layer(Extension(rc_state))
        .layer(Extension(engines));

    Router::new().nest("/api/v1", api_v1)
}

/// Fallback for the `/api/v1` sub-router: an unknown API path answers the
/// standard JSON error shape instead of an empty 404. This fallback lives
/// INSIDE the authenticated sub-router, so an unauthenticated request to an
/// unknown `/api/v1/*` path is refused by the bearer layer before it reaches
/// this handler.
async fn api_v1_not_found() -> Response {
    (
        StatusCode::NOT_FOUND,
        Json(json!({ "error": "not found", "code": "not_found" })),
    )
        .into_response()
}

// ---------------------------------------------------------------------------
// Response helpers
// ---------------------------------------------------------------------------

/// Finds the first `AgentRunError` in the anyhow error chain (the typed
/// classification the core produces at the originating call site).
fn typed_error(err: &anyhow::Error) -> Option<&crate::core::error::AgentRunError> {
    err.chain()
        .find_map(|e| e.downcast_ref::<crate::core::error::AgentRunError>())
}

/// Converts a core `Err` into the contract's error body
/// (`{"error": "<message>", "code": "<code>"}` + mapped status). The message
/// is the error's Display form (the top-level message) -- never the Debug
/// form -- so any `anyhow` "Caused by:" chain or embedded absolute path stays
/// out of the client-facing body. The FULL chain (including causes) is logged
/// server-side with `tracing::error!` so nothing is lost for operators. Errors
/// carrying an [`AgentRunError`](crate::core::error::AgentRunError)
/// are classified by its `kind` (404/409/400/500) and carry its stable
/// `code`; anything else (unexpected I/O/spawn/DB failures, server
/// misconfiguration) is a 500 with `code: "internal"`.
pub(crate) fn error_to_response(err: anyhow::Error) -> Response {
    let req_ctx = obs::current_request();
    let method = req_ctx.as_ref().map(|c| c.method.as_str());
    let route = req_ctx.as_ref().map(|c| c.route.as_str());
    let request_id = req_ctx.as_ref().map(|c| c.request_id.as_str());
    let err_text = crate::logging::error_value(&format!("{err:#}"));

    let Some(typed) = typed_error(&err) else {
        // Engine-layer errors carry their own response mapping (the 501
        // `{"error", "code":"unsupported", "engine"}` contract body). Nothing
        // routes through the engine trait in E1, so this arm is reached by
        // future endpoint code only; it is tested directly.
        #[cfg(feature = "engine")]
        if let Some(engine_err) = err
            .chain()
            .find_map(|e| e.downcast_ref::<crate::engine::errors::EngineError>())
        {
            let resp = crate::engine::errors::to_response(engine_err);
            let status = resp.status().as_u16();
            if status >= 500 {
                obs::mark_current_request_failure_logged();
                tracing::error!(
                    component = "server",
                    method = method,
                    route = route,
                    request_id = request_id,
                    status = status,
                    action = "gave-up",
                    error = %err_text,
                    "request failed"
                );
            } else {
                tracing::info!(
                    component = "server",
                    method = method,
                    route = route,
                    request_id = request_id,
                    status = status,
                    action = "ignored",
                    error = %err_text,
                    "request rejected"
                );
            }
            return resp;
        }
        obs::mark_current_request_failure_logged();
        tracing::error!(
            component = "server",
            method = method,
            route = route,
            request_id = request_id,
            status = 500u16,
            code = "internal",
            action = "gave-up",
            error = %err_text,
            "request failed"
        );
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": err.to_string(), "code": "internal" })),
        )
            .into_response();
    };
    let message = strip_state_path(&typed.message);
    let status =
        StatusCode::from_u16(typed.kind.status_code()).unwrap_or(StatusCode::INTERNAL_SERVER_ERROR);
    let code_num = status.as_u16();
    if code_num >= 500 {
        obs::mark_current_request_failure_logged();
        tracing::error!(
            component = "server",
            method = method,
            route = route,
            request_id = request_id,
            status = code_num,
            code = %typed.code,
            action = "gave-up",
            error = %err_text,
            "request failed"
        );
    } else if status == StatusCode::CONFLICT {
        tracing::debug!(
            component = "server",
            method = method,
            route = route,
            request_id = request_id,
            status = code_num,
            code = %typed.code,
            action = "ignored",
            error = %err_text,
            "request conflict"
        );
    } else if status == StatusCode::TOO_MANY_REQUESTS {
        tracing::warn!(
            component = "server",
            method = method,
            route = route,
            request_id = request_id,
            status = code_num,
            code = %typed.code,
            action = "retry",
            error = %err_text,
            "request rate limited"
        );
    } else {
        tracing::info!(
            component = "server",
            method = method,
            route = route,
            request_id = request_id,
            status = code_num,
            code = %typed.code,
            action = "ignored",
            error = %err_text,
            "request rejected"
        );
    }
    (
        status,
        Json(json!({ "error": message, "code": typed.code })),
    )
        .into_response()
}

/// The core's "job not found" messages embed the server-side state database
/// path (`(no job record in <state_root>/state.sqlite)`) for operators. The
/// client body must not carry that path; the full message (path included) is
/// already logged above via `{err:#}`, so nothing is lost server-side.
fn strip_state_path(message: &str) -> String {
    match message.find(" (no job record in ") {
        Some(idx) => message[..idx].to_string(),
        None => message.to_string(),
    }
}

/// Runs a blocking core command off the tokio worker threads (the core does
/// file I/O, sqlite, process spawning, and 500ms poll loops).
pub(crate) async fn run_blocking<T>(f: impl FnOnce() -> Result<T> + Send + 'static) -> Result<T>
where
    T: Send + 'static,
{
    tokio::task::spawn_blocking(f)
        .await
        .expect("spawn_blocking task panicked or runtime shut down")
}

// ---------------------------------------------------------------------------
// Request bodies: mirror the clap arg structs (snake_case, unset fields
// omitted by the client -- all optional fields therefore default).
// ---------------------------------------------------------------------------

/// A start request carries the contexts and the patch of the job.
const START_BODY_LIMIT: axum::extract::DefaultBodyLimit =
    axum::extract::DefaultBodyLimit::max(16 * 1024 * 1024);

/// `start` body. Differs from the core `StartArgs` only in `from_patch`:
/// the client sends the patch *content* (`from_patch_content`, resolved
/// against the caller's cwd), which the server materializes to a temp file
/// and passes as `from_patch`.
#[derive(Debug, Deserialize)]
struct StartRequest {
    project: String,
    prompt: String,
    #[serde(default)]
    idempotency_key: Option<String>,
    /// Worker job id whose diff this start request reviews read-only.
    #[serde(default)]
    review_of: Option<String>,
    #[serde(default)]
    git_ref: Option<String>,
    #[serde(default)]
    model: Option<String>,
    #[serde(default)]
    effort: Option<String>,
    #[serde(default)]
    sandbox: bool,
    /// Wire form of `StartArgs.add_dirs` (paths as strings).
    #[serde(default)]
    add_dirs: Vec<String>,
    /// Read-only investigation (antigravity plan mode); the agent must not edit.
    #[serde(default)]
    pub plan: bool,
    #[serde(default)]
    print_timeout: Option<String>,
    /// One flag for all Hindsight activity: `on`, `off`, or absent (server
    /// defaults). Replaces the old per-behaviour bools.
    #[serde(default)]
    pub hindsight: Option<HindsightFlag>,
    #[serde(default)]
    pub hindsight_bank: Option<String>,
    #[serde(default)]
    pub hindsight_query: Option<String>,
    #[serde(default)]
    pub proxy: Option<String>,
    /// Wire form of `StartArgs.from_worktree` (path as string).
    #[serde(default)]
    pub from_worktree: Option<String>,
    /// File contents for `--from-patch` (client resolves the file locally).
    #[serde(default)]
    pub from_patch_content: Option<String>,
    #[serde(default)]
    pub hindsight_turn_sync: Option<bool>,
    /// Whether the agent should compact the conversation before a retry of
    /// this job (from the Job compaction.beforeRetry; unset = agent default).
    #[serde(default)]
    pub compact_before_retry: Option<bool>,
    /// Files and repositories written into the worktree before the launch.
    #[serde(default)]
    pub contexts: crate::core::contexts::JobContexts,
    /// Opt-in max runtime (same syntax as `wait --timeout`), wins over the
    /// server-wide `AGENT_RUN_MAX_RUNTIME` default.
    #[serde(default)]
    pub max_runtime: Option<String>,
    /// Engine to run this job with (E3, selection precedence level 1).
    /// `antigravity` (the default) uses this pod's antigravity job driver; `claude` names the
    /// claude engine this pod does not host yet (501); any other value is an
    /// unregistered engine the server refuses with 400.
    #[serde(default)]
    pub engine: Option<String>,
    /// Kubernetes access credentials the operator issued for this run
    /// (`spec.access`): written to the run's private access directory before
    /// the process starts, renewed over `PUT .../access-token`. Never
    /// serialized back by any API.
    #[serde(default)]
    pub access: Option<crate::core::access_token::AccessTokenPayload>,
    /// Per-run credentials delivered by the operator (`Project/Job.spec.credentials`).
    /// Written to the run's private directory before launch; renewed over
    /// `PUT .../credentials`. Never serialized back by any API.
    #[serde(default)]
    pub credentials: Option<crate::core::run_creds::RunCredsPayload>,
}

/// Per-process sequence for unique temp patch file names.
static PATCH_SEQ: AtomicU64 = AtomicU64::new(0);

/// Writes the client-supplied patch content to a uniquely named temp file
/// under `<state_root>/patches/`. The caller MUST delete it after
/// `start::run` returns (success or error).
fn materialize_patch(config: &Config, content: &str) -> Result<PathBuf> {
    let dir = config.state_root.join("patches");
    std::fs::create_dir_all(&dir)
        .with_context(|| format!("Failed to create patch directory {}", dir.display()))?;
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = PATCH_SEQ.fetch_add(1, Ordering::Relaxed);
    let path = dir.join(format!(
        "incoming-{nanos}-{}-{seq}.patch",
        std::process::id()
    ));
    std::fs::write(&path, content)
        .with_context(|| format!("Failed to write temp patch file {}", path.display()))?;
    Ok(path)
}

/// `log?offset=&limit=&plane=&format=&follow=` query (offset absent or 0 =
/// full log; limit absent = no cap, otherwise at most `limit` bytes cut at a
/// full line).
#[derive(Debug, Deserialize)]
struct LogQuery {
    #[serde(default)]
    offset: Option<u64>,
    #[serde(default)]
    limit: Option<u64>,
    #[serde(default)]
    plane: Option<String>,
    #[serde(default)]
    format: Option<String>,
    #[serde(default)]
    follow: Option<String>,
}

/// Parsed `diff?base=true&stat=true&only=<p>&exclude=<g>` query (only/exclude
/// are repeatable pathspecs).
#[derive(Debug)]
struct DiffQuery {
    base: bool,
    stat: bool,
    only: Vec<String>,
    exclude: Vec<String>,
}

/// Parses the raw `?`-less diff query string. The CLI client sends
/// `only`/`exclude` as REPEATED keys (`?only=a&only=b`), which neither axum's
/// `Query<DiffQuery>` extractor nor a plain `serde` mapping into a struct can
/// express as a `Vec<String>` -- so the raw string is parsed as a flat list of
/// `(key, value)` pairs and the keys are folded by hand. Absent keys keep the
/// historical defaults (`base`/`stat` false, empty selections).
/// Decodes one percent-encoded query key/value. `%XX` is unescaped; a bare
/// `+` is kept as a literal plus (the client percent-encodes spaces as
/// `%20`). Malformed sequences (`%Z`, a trailing `%`) are an error, because
/// the raw bytes no longer describe a valid path selection.
fn percent_decode(segment: &str) -> Result<String, String> {
    fn hex_digit(b: u8) -> Option<u8> {
        match b {
            b'0'..=b'9' => Some(b - b'0'),
            b'a'..=b'f' => Some(b - b'a' + 10),
            b'A'..=b'F' => Some(b - b'A' + 10),
            _ => None,
        }
    }
    let bytes = segment.as_bytes();
    let mut out: Vec<u8> = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' {
            if i + 2 >= bytes.len()
                || hex_digit(bytes[i + 1]).is_none()
                || hex_digit(bytes[i + 2]).is_none()
            {
                return Err(format!(
                    "invalid percent-encoding in query: cannot decode '{}'",
                    segment
                ));
            }
            let hi = hex_digit(bytes[i + 1]).unwrap();
            let lo = hex_digit(bytes[i + 2]).unwrap();
            out.push(hi * 16 + lo);
            i += 3;
        } else {
            out.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8(out).map_err(|_| {
        format!(
            "invalid percent-encoding in query: '{}' is not valid UTF-8",
            segment
        )
    })
}

fn parse_diff_query(raw: Option<&str>) -> Result<DiffQuery, String> {
    fn truthy(value: &str) -> bool {
        matches!(value, "1" | "true" | "True" | "TRUE")
    }
    let mut base = false;
    let mut stat = false;
    let mut only: Vec<String> = Vec::new();
    let mut exclude: Vec<String> = Vec::new();
    if let Some(raw) = raw {
        let raw = raw.trim();
        if !raw.is_empty() {
            // Hand-folded over the raw `&`-separated segments (rather than a
            // struct decode) so that a key may be REPEATED in any position --
            // adjacent OR interleaved with other keys (`?only=a&x=1&only=b`) --
            // and a bare key (`?base`) reads as an empty value.
            for segment in raw.split('&') {
                if segment.is_empty() {
                    continue;
                }
                let (key_raw, value_raw) = match segment.split_once('=') {
                    Some((k, v)) => (k, v),
                    None => (segment, ""),
                };
                let key = percent_decode(key_raw)?;
                let value = percent_decode(value_raw)?;
                match key.as_str() {
                    "base" => base = truthy(&value),
                    "stat" => stat = truthy(&value),
                    "only" => only.push(value),
                    "exclude" => exclude.push(value),
                    // Unknown keys are ignored (an old client that sends no
                    // selection keys, or a new one adding reserved keys, keeps
                    // working).
                    _ => {}
                }
            }
        }
    }
    Ok(DiffQuery {
        base,
        stat,
        only,
        exclude,
    })
}

/// Parsed `export?format=patch|tar&message=&only=<p>&exclude=<g>&allow_large=`
/// query. `only`/`exclude` are repeatable pathspecs (like [`DiffQuery`]);
/// `message` is present only when the client sent a non-empty value, so the
/// server can commit uncommitted changes; an empty `message=` key is treated
/// as "derive a default message" (the core's commit path).
#[derive(Debug)]
struct ExportQuery {
    format: String,
    message: Option<String>,
    only: Vec<String>,
    exclude: Vec<String>,
    allow_large: bool,
}

/// Parses the raw `?`-less export query string like [`parse_diff_query`]
/// (repeatable keys, percent-encoding). Unknown/absent keys keep defaults
/// (`format=patch`, no selection, no size override).
fn parse_export_query(raw: Option<&str>) -> Result<ExportQuery, String> {
    fn truthy(value: &str) -> bool {
        matches!(value, "1" | "true" | "True" | "TRUE")
    }
    let mut format = "patch".to_string();
    let mut message: Option<String> = None;
    let mut saw_message = false;
    let mut only: Vec<String> = Vec::new();
    let mut exclude: Vec<String> = Vec::new();
    let mut allow_large = false;
    if let Some(raw) = raw {
        let raw = raw.trim();
        if !raw.is_empty() {
            for segment in raw.split('&') {
                if segment.is_empty() {
                    continue;
                }
                let (key_raw, value_raw) = match segment.split_once('=') {
                    Some((k, v)) => (k, v),
                    None => (segment, ""),
                };
                let key = percent_decode(key_raw)?;
                let value = percent_decode(value_raw)?;
                match key.as_str() {
                    "format" => format = value,
                    // A bare `message` key (no `=`) means "commit with a
                    // derived message"; `message=` (empty value) is
                    // intentionally treated the same, so the server commits
                    // with a derived summary rather than an empty one.
                    "message" => {
                        saw_message = true;
                        if value.is_empty() {
                            message.get_or_insert(String::new());
                        } else {
                            message = Some(value);
                        }
                    }
                    "only" => only.push(value),
                    "exclude" => exclude.push(value),
                    "allow_large" => allow_large = truthy(&value),
                    _ => {}
                }
            }
        }
    }
    if message.is_none() && saw_message {
        message = Some(String::new());
    }
    Ok(ExportQuery {
        format,
        message,
        only,
        exclude,
        allow_large,
    })
}

/// Parsed `jobs?project=<p>&status=<s>&engine=<e>` list query. `status` is
/// repeatable and each value may itself be a comma-separated list (both
/// shapes collapse to one `Vec<String>`; the core's `--status` parser splits
/// the commas). `engine` is single-valued.
#[derive(Debug)]
struct ListQuery {
    project: Option<String>,
    status: Vec<String>,
    engine: Option<String>,
}

/// Parses the raw `?`-less list query string. The CLI client sends `status`
/// as REPEATED keys (`?status=done&status=failed`) and may also URL-encode a
/// comma-separated list (`?status=done%2Cfailed`), neither of which axum's
/// `Query<ListArgs>` extractor can fold into a `Vec<String>` -- so the raw
/// string is parsed as a flat list of `(key, value)` pairs (like
/// [`parse_diff_query`]). Absent keys keep the historical defaults (no
/// project filter, no status filter, no engine filter). A value's commas are
/// preserved verbatim in the collected vector: the core's status filter
/// splits them.
fn parse_list_query(raw: Option<&str>) -> Result<ListQuery, String> {
    let mut project: Option<String> = None;
    let mut status: Vec<String> = Vec::new();
    let mut engine: Option<String> = None;
    if let Some(raw) = raw {
        let raw = raw.trim();
        if !raw.is_empty() {
            for segment in raw.split('&') {
                if segment.is_empty() {
                    continue;
                }
                let (key_raw, value_raw) = match segment.split_once('=') {
                    Some((k, v)) => (k, v),
                    None => (segment, ""),
                };
                let key = percent_decode(key_raw)?;
                let value = percent_decode(value_raw)?;
                match key.as_str() {
                    // The last occurrence wins (matching the single-valued
                    // extractor's behaviour for a repeated project key).
                    "project" => project = Some(value),
                    // Repeatable: every `status=` occurrence appends, so both
                    // `?status=a&status=b` and `?status=a,b` are honoured.
                    "status" => status.push(value),
                    // Single-valued like `project` (last occurrence wins).
                    "engine" => engine = Some(value),
                    // Unknown keys are ignored (forward-compat with the diff
                    // route), keeping an old client that sends no filter keys
                    // working.
                    _ => {}
                }
            }
        }
    }
    Ok(ListQuery {
        project,
        status,
        engine,
    })
}

/// `files?path=&depth=` query (path defaults to the worktree root, depth is
/// clamped to 1..=4 server-side).
#[derive(Debug, Deserialize)]
struct FilesQuery {
    #[serde(default)]
    path: Option<String>,
    #[serde(default)]
    depth: Option<u32>,
}

/// `cat?path=&lines=&max_bytes=` query (`path` is required -- a missing
/// parameter is a 400 from the query extractor, like `DiffQuery.base`).
#[derive(Debug, Deserialize)]
struct CatQuery {
    path: String,
    #[serde(default)]
    lines: Option<String>,
    #[serde(default)]
    max_bytes: Option<u64>,
}

/// `clean?force=&purge_log=` query.
#[derive(Debug, Deserialize)]
struct CleanQuery {
    #[serde(default)]
    force: bool,
    #[serde(default)]
    purge_log: bool,
}

/// `POST /api/v1/auth/code` body.
#[derive(Debug, Deserialize)]
struct AuthCodeRequest {
    code: String,
}

/// `POST /api/v1/auth` body: the engine-specific login selectors (e.g.
/// opencode's provider id and method label). Both optional: `None` asks the
/// engine for its default / interactive selection. antigravity ignores them.
#[derive(Debug, Default, Deserialize)]
struct AuthStartRequest {
    #[serde(default)]
    provider: Option<String>,
    #[serde(default)]
    method: Option<String>,
}

/// `PUT /api/v1/auth/credentials` body (write-only; deliberately omits `Debug`
/// so secrets are never accidentally formatted into logs).
#[derive(Deserialize)]
struct AuthCredentialsRequest {
    provider: String,
    #[serde(default)]
    method: Option<String>,
    api_key: String,
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

/// `POST /api/v1/jobs` -- start.
async fn start_job(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    #[cfg_attr(not(feature = "a2a"), allow(unused_variables))] headers: axum::http::HeaderMap,
    ApiJson(req): ApiJson<StartRequest>,
) -> Response {
    #[cfg(feature = "a2a")]
    let starter_token = headers
        .get("x-kubeadp-starter-token")
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    // E3/E5: engine selection for this job with the documented
    // precedence -- request (`engine` in the body) > configured default
    // (`default_engine` / `AGENT_RUN_DEFAULT_ENGINE`) > per-role default.
    let resolved_engine = engines.resolve(
        crate::engine::RunKind::Job,
        req.engine.as_deref(),
        config.default_engine.as_deref(),
    );
    let resolved_engine = match resolved_engine {
        Ok(eng) => eng,
        Err(err) => return crate::engine::errors::to_response(&err),
    };
    let _ = resolved_engine;
    // Review jobs created by the operator carry `review_of`: delegate to the
    // native read-only review command with the Job UID as idempotency key so
    // the diff instruction and plan-mode read-only contract stay intact.
    if let Some(target_job_id) = req
        .review_of
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(ToString::to_string)
    {
        let review_args = ReviewArgs {
            job_id: target_job_id,
            reviewer_model: req.model.clone(),
        };
        let idempotency_key = req.idempotency_key.clone();
        let config = Arc::clone(&config);
        let output = run_blocking(move || {
            commands::review::run_with_idempotency(
                &config,
                &review_args,
                idempotency_key.as_deref(),
            )
        })
        .await;
        return match output {
            Ok(output) => Json(output).into_response(),
            Err(err) => error_to_response(err),
        };
    }
    // Materialize --from-patch content before running (the core applies the
    // patch file path, not content); delete it when run returns, success or
    // error.
    let temp_patch = match &req.from_patch_content {
        Some(content) => match materialize_patch(&config, content) {
            Ok(path) => Some(path),
            Err(err) => return error_to_response(err),
        },
        None => None,
    };
    let args = StartArgs {
        project: req.project,
        prompt: req.prompt,
        idempotency_key: req.idempotency_key,
        git_ref: req.git_ref,
        model: req.model,
        effort: req.effort,
        sandbox: req.sandbox,
        add_dirs: req.add_dirs.into_iter().map(PathBuf::from).collect(),
        print_timeout: req.print_timeout,
        hindsight: req.hindsight,
        hindsight_bank: req.hindsight_bank,
        hindsight_query: req.hindsight_query,
        hindsight_turn_sync: req.hindsight_turn_sync,
        compact_before_retry: req.compact_before_retry,
        proxy: req.proxy,
        from_worktree: req.from_worktree.map(PathBuf::from),
        from_patch: temp_patch.clone(),
        plan: req.plan,
        max_runtime: req.max_runtime,
        engine: Some(resolved_engine.id()),
        contexts: req.contexts,
        access: req.access,
        credentials: req.credentials,
    };
    let config = Arc::clone(&config);
    let output = run_blocking(move || commands::start::run(&config, &args)).await;
    if let Some(path) = &temp_patch {
        let _ = std::fs::remove_file(path);
    }
    match output {
        Ok(output) => {
            #[cfg(feature = "a2a")]
            if let Some(tok) = starter_token {
                let job_id = output
                    .data
                    .get("job_id")
                    .and_then(|v| v.as_str())
                    .unwrap_or("");
                if !job_id.is_empty() {
                    let ns = std::env::var("KUBEADP_NAMESPACE")
                        .unwrap_or_else(|_| "default".to_string());
                    if let Err(e) =
                        crate::core::a2a::policy::register_attested_job(job_id, &ns, &tok).await
                    {
                        tracing::warn!(
                            component = "server",
                            job = %job_id,
                            error = %e,
                            action = "degraded",
                            "attested job registration failed"
                        );
                    }
                }
            }
            Json(output).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/info` -- server health + capability snapshot.
async fn info_cmd(State(config): State<AppState>, ApiQuery(_args): ApiQuery<InfoArgs>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::info::run(&config, &_args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs?project=<p>&status=<s>` -- list.
///
/// The query is taken as `RawQuery` (rather than `Query<ListArgs>`) because
/// `status` is a repeatable key (optionally comma-separated per value), which
/// a struct-based extractor cannot fold into `Vec<String>`; see
/// [`parse_list_query`].
async fn list_jobs(State(config): State<AppState>, RawQuery(raw_query): RawQuery) -> Response {
    let query = match parse_list_query(raw_query.as_deref()) {
        Ok(query) => query,
        // A malformed query is a client error: 400 with the parse message
        // (an unparseable query must never silently fall back to no filter).
        Err(message) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": message, "code": "invalid_query" })),
            )
                .into_response()
        }
    };
    let args = ListArgs {
        project: query.project,
        status: query.status,
        engine: query.engine,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::list::run_filtered(&config, &args, &|_job| true)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/projects` -- projects.
async fn projects_cmd(State(config): State<AppState>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::projects::run(&config, &ProjectsArgs {})).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/projects/{name}/branches` -- branches of a single project checkout.
async fn project_branches_cmd(
    State(config): State<AppState>,
    ApiPath(name): ApiPath<String>,
) -> Response {
    let config = Arc::clone(&config);
    let lookup_name = name.clone();
    match run_blocking(move || {
        Ok(commands::projects::branches_for_project(
            &config,
            &lookup_name,
        ))
    })
    .await
    {
        Ok(Some(branches)) => Json(branches).into_response(),
        Ok(None) => (
            StatusCode::NOT_FOUND,
            Json(serde_json::json!({
                "error": {
                    "code": "project_not_found",
                    "message": format!("Project '{}' not found in workspace", name),
                }
            })),
        )
            .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/models` -- list the models the server's active engine can use.
async fn models_cmd(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let config = Arc::clone(&config);
    // The model list must come from the daemon's own engine, never another
    // engine's binary. On an orchestrator that is the Agent's session engine
    // (operator-passed `default_session_engine`); on a worker it is the job
    // default engine. Never a cross-engine fallback.
    let engine_id = config
        .default_session_engine
        .clone()
        .or_else(|| config.default_engine.clone())
        .unwrap_or_else(|| "antigravity".to_string());
    let Some(engine) = engines.engine(&engine_id) else {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({
                "error": format!("engine `{engine_id}` is not registered"),
                "code": "internal"
            })),
        )
            .into_response();
    };
    match run_blocking(move || {
        let models = engine.list_models(&config).map_err(anyhow::Error::new)?;
        Ok(commands::models::format_models_output(models))
    })
    .await
    {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

#[derive(Debug, Deserialize, Default)]
struct QuotaQuery {
    #[serde(default)]
    fresh: bool,
}

fn check_quota_refresh_rate_limit(engine: &str, account_key: &str) -> Result<(), Box<Response>> {
    let key = (engine.to_string(), account_key.to_string());
    let mut guard = QUOTA_REFRESH_LIMITER
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let now = std::time::Instant::now();
    let window = std::time::Duration::from_secs(5);
    guard.retain(|_, ts| now.saturating_duration_since(*ts) < window);
    if let Some(last) = guard.get(&key) {
        let elapsed = now.saturating_duration_since(*last);
        if elapsed < window {
            let retry_after = (5 - elapsed.as_secs()).max(1);
            return Err(Box::new(
                (
                    StatusCode::TOO_MANY_REQUESTS,
                    [("Retry-After", retry_after.to_string())],
                    Json(serde_json::json!({
                        "error": format!("quota refresh rate-limited; retry after {retry_after}s"),
                        "code": "rate_limited",
                    })),
                )
                    .into_response(),
            ));
        }
    }
    guard.insert(key, now);
    Ok(())
}

/// `GET /api/v1/quota` -- cached quota by default (`fresh=false`), or live
/// provider refresh when `fresh=true` (rate-limited 1/5s per account_key).
async fn quota_cmd(
    State(config): State<AppState>,
    ApiQuery(query): ApiQuery<QuotaQuery>,
) -> Response {
    if query.fresh {
        let engine = config
            .default_engine
            .clone()
            .unwrap_or_else(|| "antigravity".to_string());
        let account_key = config.quota.account_key.clone();
        if let Err(resp) = check_quota_refresh_rate_limit(&engine, &account_key) {
            return *resp;
        }
        let config = Arc::clone(&config);
        return match run_blocking(move || {
            quota_refresh_sync(&config, &engine, &account_key)?;
            quota_cached_response_with_refreshed(&config, true)
        })
        .await
        {
            Ok(val) => Json(val).into_response(),
            Err(err) => error_to_response(err),
        };
    }

    let config = Arc::clone(&config);
    match run_blocking(move || quota_cached_response_with_refreshed(&config, false)).await {
        Ok(val) => Json(val).into_response(),
        Err(err) => error_to_response(err),
    }
}

#[derive(Debug, Deserialize, Default)]
struct QuotaRefreshBody {
    #[serde(default)]
    engine: Option<String>,
    #[serde(default)]
    account_key: Option<String>,
}

static QUOTA_REFRESH_LIMITER: std::sync::LazyLock<
    std::sync::Mutex<std::collections::HashMap<(String, String), std::time::Instant>>,
> = std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

/// `POST /api/v1/quota/refresh` -- refresh provider quota snapshots (rate-limited 1/5s per account_key).
async fn quota_refresh(State(config): State<AppState>, body: axum::body::Bytes) -> Response {
    // An empty body means "defaults" (the Go client always sends `{}`), but a
    // non-empty malformed body is a client error, not a silent default.
    let req = if body.is_empty() {
        QuotaRefreshBody::default()
    } else {
        match serde_json::from_slice::<QuotaRefreshBody>(&body) {
            Ok(v) => v,
            Err(e) => {
                return (
                    StatusCode::BAD_REQUEST,
                    Json(serde_json::json!({
                        "error": format!("invalid refresh body: {e}"),
                        "code": "invalid_body",
                    })),
                )
                    .into_response();
            }
        }
    };
    let engine = req
        .engine
        .filter(|e| !e.trim().is_empty())
        .unwrap_or_else(|| {
            config
                .default_engine
                .clone()
                .unwrap_or_else(|| "antigravity".to_string())
        });
    if !matches!(engine.as_str(), "antigravity" | "claude-code" | "opencode") {
        return (
            StatusCode::BAD_REQUEST,
            Json(serde_json::json!({
                "error": format!("unknown engine '{engine}'"),
                "code": "invalid_engine",
            })),
        )
            .into_response();
    }
    let account_key = req
        .account_key
        .filter(|k| !k.trim().is_empty())
        .unwrap_or_else(|| config.quota.account_key.clone());

    if let Err(resp) = check_quota_refresh_rate_limit(&engine, &account_key) {
        return *resp;
    }

    let config = Arc::clone(&config);
    match run_blocking(move || {
        let snaps = quota_refresh_sync(&config, &engine, &account_key)?;
        let now = chrono::Utc::now();
        let decision = crate::core::quota::policy::evaluate_snapshots(
            &config.quota,
            &engine,
            config.default_model.as_deref(),
            &snaps,
            true,
            now,
        );
        let (snapshots_json, _) = quota_snapshots_json(&snaps, config.quota.stale_after_secs, now);
        Ok::<_, anyhow::Error>(serde_json::json!({
            "snapshots": snapshots_json,
            "decision": decision,
            "fetched_at": now.to_rfc3339(),
        }))
    })
    .await
    {
        Ok(val) => Json(val).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/quota/decisions` -- return the last 100 quota admission decisions.
async fn quota_decisions() -> Response {
    Json(serde_json::json!({
        "decisions": crate::core::quota::recent_decisions(),
    }))
    .into_response()
}

/// Builds the JSON value for one quota snapshot in API responses. The snapshot
/// and its windows are annotated with computed staleness: a window is stale
/// when its reset time has already passed, a snapshot when it is older than
/// `stale_after_secs` or any of its windows is stale. Stale snapshots are
/// reported so displays can mark them instead of presenting them as current.
fn quota_snapshot_json(
    snap: &crate::core::quota::model::QuotaSnapshot,
    stale_after_secs: u64,
    now: chrono::DateTime<chrono::Utc>,
) -> serde_json::Value {
    let mut v = serde_json::to_value(snap).unwrap_or_else(|_| serde_json::json!({}));
    if let Some(windows) = v.get_mut("windows").and_then(|w| w.as_array_mut()) {
        for (i, wv) in windows.iter_mut().enumerate() {
            if let Some(w) = snap.windows.get(i) {
                if crate::core::quota::policy::window_reset_passed(w, now) {
                    wv["stale"] = serde_json::json!(true);
                }
            }
        }
    }
    if crate::core::quota::policy::snapshot_is_stale(snap, now, stale_after_secs) {
        v["stale"] = serde_json::json!(true);
    }
    v
}

/// Annotates every snapshot for API responses and returns the time of the
/// newest snapshot (RFC3339) for the top-level `fetched_at` field.
fn quota_snapshots_json(
    snapshots: &[crate::core::quota::model::QuotaSnapshot],
    stale_after_secs: u64,
    now: chrono::DateTime<chrono::Utc>,
) -> (Vec<serde_json::Value>, Option<String>) {
    let annotated: Vec<serde_json::Value> = snapshots
        .iter()
        .map(|s| quota_snapshot_json(s, stale_after_secs, now))
        .collect();
    let fetched_at = snapshots
        .iter()
        .filter_map(|s| {
            chrono::DateTime::parse_from_rfc3339(&s.fetched_at)
                .ok()
                .map(|t| t.with_timezone(&now.timezone()))
        })
        .max()
        .map(|t| t.to_rfc3339_opts(chrono::SecondsFormat::Secs, true));
    (annotated, fetched_at)
}

fn quota_cached_response_with_refreshed(
    config: &Config,
    refreshed: bool,
) -> anyhow::Result<serde_json::Value> {
    let mut snapshots = match crate::core::job::open_state_db(&config.state_root) {
        Ok(conn) => crate::core::quota::ledger::load_all_snapshots(&conn).unwrap_or_default(),
        Err(_) => Vec::new(),
    };
    let engine = config.default_engine.as_deref().unwrap_or("antigravity");
    let account_key = &config.quota.account_key;
    // When budgets are configured, recompute the ledger snapshot live so the
    // cached response reflects usage recorded since the last refresh (the
    // operator's gate may be throttled from a fresh refresh). Persist it so the
    // stored snapshot stays consistent with what is reported.
    if config.quota.budgets.has_any() {
        if let Ok(conn) = crate::core::job::open_state_db(&config.state_root) {
            if let Ok(snap) = crate::core::quota::providers::ledger::snapshot_from_ledger(
                &conn,
                engine,
                account_key,
                &config.quota.budgets,
                chrono::Utc::now(),
            ) {
                let now_ts = chrono::Utc::now().timestamp();
                if let Err(e) = crate::core::quota::ledger::upsert_snapshot(&conn, &snap, now_ts) {
                    tracing::warn!(
                        component = "quota",
                        error = %e,
                        action = "degraded",
                        "failed to persist quota snapshot"
                    );
                }
                if let Some(pos) = snapshots
                    .iter()
                    .position(|s| s.engine == engine && &s.account_key == account_key)
                {
                    snapshots[pos] = snap;
                } else {
                    snapshots.push(snap);
                }
            }
        }
    }
    let now = chrono::Utc::now();
    let (snapshots_json, fetched_at) =
        quota_snapshots_json(&snapshots, config.quota.stale_after_secs, now);
    let decision = crate::core::quota::policy::evaluate_snapshots(
        &config.quota,
        engine,
        config.default_model.as_deref(),
        &snapshots,
        refreshed,
        now,
    );
    let (state, message) = if snapshots.is_empty() {
        match engine {
            "opencode" => (
                Some("unsupported"),
                Some("Quota reporting is not supported for this engine."),
            ),
            _ => (
                Some("not_refreshed"),
                Some("Quota has not been refreshed yet. Trigger a refresh to fetch live usage."),
            ),
        }
    } else {
        (None, None)
    };
    let mut resp = serde_json::json!({
        "buckets": [],
        "fetched_at": fetched_at,
        "pacing": {},
        "snapshots": snapshots_json,
        "decision": decision,
    });
    if let (Some(st), Some(msg)) = (state, message) {
        resp["state"] = serde_json::json!(st);
        resp["message"] = serde_json::json!(msg);
    }
    Ok(resp)
}

fn quota_refresh_sync(
    config: &Config,
    engine: &str,
    account_key: &str,
) -> anyhow::Result<Vec<crate::core::quota::model::QuotaSnapshot>> {
    let conn = crate::core::job::open_state_db(&config.state_root)?;
    let now = chrono::Utc::now();
    let now_ts = now.timestamp();
    let registry = EngineRegistry::with_builtin(config);
    let refresh_key = format!("quota:refresh:{engine}:{account_key}");
    let snaps_res = if let Some(eng) = registry.engine(engine) {
        eng.refresh_quota(config, &conn, account_key)
            .map_err(|e| anyhow::anyhow!(e.to_string()))
    } else {
        crate::core::quota::providers::ledger::snapshot_from_ledger(
            &conn,
            engine,
            account_key,
            &config.quota.budgets,
            now,
        )
        .map(|s| vec![s])
    };
    let snaps = match snaps_res {
        Ok(snaps) => {
            crate::logging::succeeded(&refresh_key);
            snaps
        }
        Err(e) => {
            crate::logging::fail_event(
                tracing::Level::WARN,
                &refresh_key,
                &crate::logging::FailureContext {
                    component: "quota",
                    msg: "quota refresh failed",
                    ..Default::default()
                },
                "retry",
                &format!("{e:#}"),
            );
            return Err(e);
        }
    };
    let snap_key = format!("quota:snapshot:{engine}:{account_key}");
    let mut snap_ok = true;
    for s in &snaps {
        if let Err(e) = crate::core::quota::ledger::upsert_snapshot(&conn, s, now_ts) {
            snap_ok = false;
            crate::logging::fail_event(
                tracing::Level::WARN,
                &snap_key,
                &crate::logging::FailureContext {
                    component: "quota",
                    msg: "failed to persist quota snapshot",
                    ..Default::default()
                },
                "retry",
                &format!("{e:#}"),
            );
        }
    }
    if snap_ok {
        crate::logging::succeeded(&snap_key);
    }
    Ok(snaps)
}

fn unsupported_remote_control_response(engine_id: &str) -> Response {
    (
        StatusCode::NOT_IMPLEMENTED,
        Json(json!({
            "error": format!("remote control is not supported by engine {engine_id}"),
            "code": "unsupported"
        })),
    )
        .into_response()
}

fn unsupported_auth_response(engine_id: &str) -> Response {
    let msg = if engine_id == "opencode" {
        "OpenCode uses provider API keys in its configuration; interactive login is not supported by this engine".to_string()
    } else {
        format!("auth is not supported by engine {engine_id}")
    };
    (
        StatusCode::NOT_IMPLEMENTED,
        Json(json!({
            "error": msg,
            "code": "unsupported"
        })),
    )
        .into_response()
}

/// `POST /api/v1/remote-control/enable` -- enable and start the remote-control daemon.
async fn remote_control_enable(
    State(config): State<AppState>,
    Extension(rc_state): Extension<RemoteControlState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let engine_id = config
        .default_engine
        .as_deref()
        .unwrap_or_else(|| engines.default_for(crate::engine::RunKind::Job).as_str());
    let engine = match engines.engine(engine_id) {
        Some(e) => e,
        None => return unsupported_remote_control_response(engine_id),
    };
    if !engine.supports_remote_control() {
        return unsupported_remote_control_response(engine_id);
    }
    let rc_enabled = config.remote_control;
    let config = Arc::clone(&config);
    match run_blocking(move || {
        engine
            .remote_control_enable(&config)
            .map_err(anyhow::Error::new)
    })
    .await
    {
        Ok(output) => {
            rc_state.suppressed.store(false, Ordering::SeqCst);
            Json(output).into_response()
        }
        Err(err) => {
            if rc_enabled {
                rc_state.suppressed.store(false, Ordering::SeqCst);
            }
            error_to_response(err)
        }
    }
}

/// `POST /api/v1/remote-control/disable` -- stop the remote-control daemon.
async fn remote_control_disable(
    State(config): State<AppState>,
    Extension(rc_state): Extension<RemoteControlState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let engine_id = config
        .default_engine
        .as_deref()
        .unwrap_or_else(|| engines.default_for(crate::engine::RunKind::Job).as_str());
    let engine = match engines.engine(engine_id) {
        Some(e) => e,
        None => return unsupported_remote_control_response(engine_id),
    };
    if !engine.supports_remote_control() {
        return unsupported_remote_control_response(engine_id);
    }
    let config = Arc::clone(&config);
    match run_blocking(move || {
        engine
            .remote_control_disable(&config)
            .map_err(anyhow::Error::new)
    })
    .await
    {
        Ok(output) => {
            rc_state.suppressed.store(true, Ordering::SeqCst);
            Json(output).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/remote-control/status` -- status of the remote-control daemon.
async fn remote_control_status(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let engine_id = config
        .default_engine
        .as_deref()
        .unwrap_or_else(|| engines.default_for(crate::engine::RunKind::Job).as_str());
    let engine = match engines.engine(engine_id) {
        Some(e) => e,
        None => return unsupported_remote_control_response(engine_id),
    };
    if !engine.supports_remote_control() {
        return unsupported_remote_control_response(engine_id);
    }
    let config = Arc::clone(&config);
    match run_blocking(move || {
        engine
            .remote_control_status(&config)
            .map_err(anyhow::Error::new)
    })
    .await
    {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}` -- status (`{id}` may be a unique prefix).
async fn job_status(State(config): State<AppState>, ApiPath(job_id): ApiPath<String>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::status::run(&config, &JobIdArg { job_id })).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `DELETE /api/v1/jobs/{id}/clean?force=&purge_log=` -- clean.
async fn clean_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiQuery(q): ApiQuery<CleanQuery>,
) -> Response {
    let args = CleanArgs {
        job_id,
        force: q.force,
        purge_log: q.purge_log,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::clean::run(&config, &args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/{id}/kill` -- kill (no body; the job ID comes from the
/// path, which wins over any body field).
async fn kill_job(State(config): State<AppState>, ApiPath(job_id): ApiPath<String>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::kill::run(&config, &JobIdArg { job_id })).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `PUT /api/v1/jobs/{id}/access-token` -- the operator delivers or renews
/// the Kubernetes access token of one run. The job must exist; the payload
/// lands in the run's private access directory only (never in the state
/// database, never in a response).
async fn job_access_token_put(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(payload): ApiJson<crate::core::access_token::AccessTokenPayload>,
) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || job_access_token_write(&config, &job_id, &payload)).await {
        Ok(body) => Json(body).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `DELETE /api/v1/jobs/{id}/access-token` -- the run's access was revoked,
/// removed or the run ended; dropping the files is idempotent.
async fn job_access_token_delete(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || {
        crate::core::access_token::remove_job(&config.state_root, &job_id);
        Ok::<_, anyhow::Error>(StatusCode::NO_CONTENT)
    })
    .await
    {
        Ok(status) => status.into_response(),
        Err(err) => error_to_response(err),
    }
}

/// Validates and stores one job access-token payload: the job must exist (a
/// token for an unknown job has no owner) and the files are written through
/// [`crate::core::access_token::install_job`].
fn job_access_token_write(
    config: &Config,
    job_id: &str,
    payload: &crate::core::access_token::AccessTokenPayload,
) -> anyhow::Result<serde_json::Value> {
    let meta = JobMetadata::load(&config.state_root, job_id)
        .or_else(|_| JobMetadata::resolve(&config.state_root, job_id))?;
    crate::core::access_token::install_job(&config.state_root, &meta.job_id, payload)
        .map_err(|e| anyhow::anyhow!("cannot write the run's access credentials: {e}"))?;
    Ok(serde_json::json!({"status": "ok"}))
}

/// `PUT /api/v1/jobs/{id}/credentials` -- the operator delivers or renews
/// the per-run credentials of one job. Refuses finished jobs (409) and bodies
/// larger than [`crate::core::run_creds::MAX_CREDS_BODY_BYTES`] (413).
async fn job_run_creds_put(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    body: axum::body::Bytes,
) -> Response {
    if body.len() > crate::core::run_creds::MAX_CREDS_BODY_BYTES {
        return (
            StatusCode::PAYLOAD_TOO_LARGE,
            Json(serde_json::json!({
                "error": "credentials payload exceeds maximum allowed size",
                "code": "too_large",
                "max_bytes": crate::core::run_creds::MAX_CREDS_BODY_BYTES,
            })),
        )
            .into_response();
    }
    let payload: crate::core::run_creds::RunCredsPayload = match serde_json::from_slice(&body) {
        Ok(p) => p,
        Err(e) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(serde_json::json!({
                    "error": format!("invalid credentials payload: {e}"),
                    "code": "invalid_body",
                })),
            )
                .into_response();
        }
    };
    let config = Arc::clone(&config);
    match run_blocking(move || {
        let meta = JobMetadata::load(&config.state_root, &job_id)
            .or_else(|_| JobMetadata::resolve(&config.state_root, &job_id))?;
        let awaiting =
            crate::core::run_creds::is_job_creds_awaiting(&config.state_root, &meta.job_id);
        if meta.status.is_some_and(|s| s.is_terminal()) && !awaiting {
            return Ok::<_, anyhow::Error>(Err(
                "cannot deliver credentials to a finished job".to_string()
            ));
        }
        if payload.items.is_empty() {
            crate::core::run_creds::remove_job_creds_and_marks(&config.state_root, &meta.job_id);
        } else {
            crate::core::run_creds::install_job_creds(&config.state_root, &meta.job_id, &payload)
                .map_err(|e| anyhow::anyhow!("cannot write the run's credentials: {e}"))?;
            if awaiting {
                if let Err(e) = commands::retry::resume_waiting_job(&config, &meta.job_id) {
                    tracing::warn!(
                        component = "worker",
                        job = %meta.job_id,
                        error = %e,
                        action = "retry",
                        "failed to resume job waiting for credentials"
                    );
                }
            }
        }
        Ok(Ok(serde_json::json!({"status": "ok"})))
    })
    .await
    {
        Ok(Ok(body)) => Json(body).into_response(),
        Ok(Err(msg)) => (
            StatusCode::CONFLICT,
            Json(serde_json::json!({
                "error": msg,
                "code": "job_finished",
            })),
        )
            .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `DELETE /api/v1/jobs/{id}/credentials` -- removes per-run credential files
/// for a job (idempotent).
async fn job_run_creds_delete(ApiPath(job_id): ApiPath<String>) -> Response {
    crate::core::run_creds::remove_job_creds(&job_id);
    StatusCode::NO_CONTENT.into_response()
}

/// `POST /api/v1/jobs/{id}/retry` -- retry.
async fn retry_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(mut body): ApiJson<RetryArgs>,
) -> Response {
    body.job_id = job_id; // path is authoritative
    let config = Arc::clone(&config);
    match run_blocking(move || commands::retry::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/{id}/repair` -- repair one job's orphaned worktree.
async fn repair_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(mut body): ApiJson<RepairArgs>,
) -> Response {
    body.job_id = Some(job_id); // path is authoritative
    let config = Arc::clone(&config);
    match run_blocking(move || commands::repair::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/repair` -- repair every dangling worktree (--all).
async fn repair_all(
    State(config): State<AppState>,
    ApiJson(mut body): ApiJson<RepairArgs>,
) -> Response {
    body.job_id = None;
    body.all = true;
    let config = Arc::clone(&config);
    match run_blocking(move || commands::repair::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/{id}/commit` -- commit.
async fn commit_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(mut body): ApiJson<CommitArgs>,
) -> Response {
    body.job_id = job_id; // path is authoritative
    let config = Arc::clone(&config);
    match run_blocking(move || commands::commit::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/{id}/discard` -- discard.
async fn discard_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(mut body): ApiJson<DiscardArgs>,
) -> Response {
    body.job_id = job_id; // path is authoritative
    let config = Arc::clone(&config);
    match run_blocking(move || commands::discard::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}/export?format=patch|tar` -- raw patch/tar bytes
/// (application/octet-stream) plus the export summary headers. The query is
/// taken as [`RawQuery`] because `only`/`exclude` are repeatable keys (see
/// [`parse_export_query`]).
async fn export_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    RawQuery(raw_query): RawQuery,
) -> Response {
    let q = match parse_export_query(raw_query.as_deref()) {
        Ok(q) => q,
        Err(message) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": message, "code": "invalid_query" })),
            )
                .into_response()
        }
    };
    let args = ExportArgs {
        job_id,
        message: q.message,
        only: q.only,
        exclude: q.exclude,
        out: None,
        tar: q.format == "tar",
        allow_large: q.allow_large,
        force: false,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::export::run(&config, &args)).await {
        Ok(payload) => {
            let mut headers = axum::http::HeaderMap::new();
            headers.insert(
                "Content-Type",
                "application/octet-stream"
                    .parse()
                    .expect("static header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_COMMITS_HEADER,
                payload
                    .commits
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_FILES_HEADER,
                payload
                    .files
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_INSERTIONS_HEADER,
                payload
                    .insertions
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_DELETIONS_HEADER,
                payload
                    .deletions
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_DELETED_PATHS_HEADER,
                payload
                    .deleted_paths
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_COMMITTED_FILES_HEADER,
                payload
                    .committed_files
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            let _ = headers.insert(
                crate::core::commands::export::EXPORT_PROJECT_HEADER,
                payload
                    .project
                    .to_string()
                    .parse()
                    .expect("ascii header value"),
            );
            (StatusCode::OK, headers, payload.bytes).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/{id}/review` -- review.
async fn review_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    ApiJson(mut body): ApiJson<ReviewArgs>,
) -> Response {
    body.job_id = job_id; // path is authoritative
    let config = Arc::clone(&config);
    match run_blocking(move || commands::review::run(&config, &body)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// Reads the job's log file from `offset` (seek) and returns the raw bytes
/// plus the new end offset. The missing-log-file error text is identical to
/// the local `log` command's.
///
/// When `limit` is `Some`, at most that many bytes are returned (clamped to
/// [`LOG_LIMIT_MAX`]), or one whole line when it is longer; `has_more` reports whether log bytes remain past the
/// returned portion. Without a limit the whole rest of the log is returned.
pub(crate) fn read_log_bytes(
    config: &Config,
    job_id: &str,
    offset: u64,
    limit: Option<u64>,
) -> Result<(Vec<u8>, u64, bool)> {
    let meta = JobMetadata::resolve(&config.state_root, job_id)?;
    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
    if !log_path.exists() {
        return Err(crate::core::error::AgentRunError::not_found(
            "log_not_found",
            format!(
                "No log file found for job '{}' at {} (the job may have terminated before logging started, or the log was purged)",
                meta.job_id,
                log_path.display()
            ),
        )
        .into());
    }
    let file = std::fs::File::open(&log_path)
        .with_context(|| format!("Failed to open log file at {}", log_path.display()))?;
    let len = file
        .metadata()
        .with_context(|| format!("Failed to stat log file at {}", log_path.display()))?
        .len();
    let start = offset.min(len);
    let mut reader = std::io::BufReader::new(file);
    reader
        .seek(std::io::SeekFrom::Start(start))
        .with_context(|| format!("Failed to seek in log file at {}", log_path.display()))?;
    let mut bytes = Vec::new();
    let read = match limit {
        Some(limit) => {
            let limit = limit.clamp(1, LOG_LIMIT_MAX);
            let read = (&mut reader).take(limit).read_to_end(&mut bytes);
            if bytes.len() as u64 == limit && !bytes.contains(&b'\n') {
                // One line longer than the limit is never split.
                read.and_then(|_| std::io::BufRead::read_until(&mut reader, b'\n', &mut bytes))
            } else {
                read
            }
        }
        None => reader.read_to_end(&mut bytes),
    };
    read.with_context(|| format!("Failed to read log file at {}", log_path.display()))?;
    let end = start + bytes.len() as u64;
    let has_more = limit.is_some() && end < len;
    Ok((bytes, end, has_more))
}

/// Cuts a log that is still being written after its last complete line and
/// returns the offset the next read starts from.
fn complete_lines(bytes: &mut Vec<u8>, new_offset: u64) -> u64 {
    let end = bytes.iter().rposition(|b| *b == b'\n').map_or(0, |i| i + 1);
    let rest = bytes.len() - end;
    bytes.truncate(end);
    new_offset - rest as u64
}

/// The typed entries of one log line that belong to the wanted plane.
fn line_entries(
    engine: Option<&Arc<dyn crate::engine::Engine>>,
    line: &str,
    job_id: &str,
    plane: Option<crate::engine::logs::LogPlane>,
) -> Vec<crate::engine::logs::LogEntry> {
    let mut entries = match engine {
        Some(engine) => engine.parse_log_line(line, job_id),
        None => vec![crate::engine::logs::parse_plain_control_line(line, job_id)],
    };
    entries.retain(|entry| plane.is_none_or(|p| entry.plane == p));
    entries
}

/// `GET /api/v1/jobs/{id}/log?offset=<n>&plane=data|control|all&format=raw|json&follow=1`
/// Defaults to `plane=data` (transcript only). `plane=all` preserves the
/// combined raw view for legacy tools. `format=json` returns typed `LogEntry`
/// objects. `follow=1` streams SSE events honouring `plane` and `format`.
async fn log_job(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    ApiPath(job_id): ApiPath<String>,
    ApiQuery(q): ApiQuery<LogQuery>,
) -> Response {
    let plane_str = q.plane.as_deref().unwrap_or("data");
    let plane_filter: Option<crate::engine::logs::LogPlane> = match plane_str {
        "data" => Some(crate::engine::logs::LogPlane::Data),
        "control" => Some(crate::engine::logs::LogPlane::Control),
        "all" => None,
        other => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({
                    "error": format!("invalid plane '{other}': expected data, control, or all"),
                    "code": "invalid_query"
                })),
            )
                .into_response();
        }
    };
    let is_json = matches!(q.format.as_deref(), Some("json"));
    let follow = matches!(q.follow.as_deref(), Some("1" | "true"));
    let offset = q.offset.unwrap_or(0);

    if follow {
        use axum::response::sse::{Event, KeepAlive, Sse};
        use std::convert::Infallible;
        use tokio_stream::wrappers::ReceiverStream;

        let (tx, rx) = tokio::sync::mpsc::channel::<Result<Event, Infallible>>(64);
        let cfg = Arc::clone(&config);
        let eng_reg = Arc::clone(&engines);
        let jid = job_id.clone();
        tokio::spawn(async move {
            let mut cur_offset = offset;
            let mut idle_ticks = 0u32;
            loop {
                let c = Arc::clone(&cfg);
                let id = jid.clone();
                let res = run_blocking(move || read_log_bytes(&c, &id, cur_offset, None)).await;
                match res {
                    Ok((mut bytes, new_offset, _)) => {
                        let new_offset = complete_lines(&mut bytes, new_offset);
                        if new_offset > cur_offset {
                            cur_offset = new_offset;
                            idle_ticks = 0;
                            let text = String::from_utf8_lossy(&bytes);
                            // The job's engine comes from the state store
                            // (SQLite): resolve it on the blocking pool so a
                            // busy state store cannot stall a worker thread
                            // for the whole poll interval.
                            let c = Arc::clone(&cfg);
                            let id = jid.clone();
                            let reg = Arc::clone(&eng_reg);
                            let engine = run_blocking(move || {
                                Ok(JobMetadata::resolve(&c.state_root, &id)
                                    .ok()
                                    .and_then(|m| reg.for_job(&m).ok()))
                            })
                            .await
                            .ok()
                            .flatten();
                            for line in text.lines() {
                                if line.trim().is_empty() {
                                    continue;
                                }
                                let entries =
                                    line_entries(engine.as_ref(), line, &jid, plane_filter);
                                let events: Vec<String> = if is_json {
                                    entries
                                        .iter()
                                        .map(|e| serde_json::to_string(e).unwrap_or_default())
                                        .collect()
                                } else if entries.is_empty() {
                                    Vec::new()
                                } else {
                                    vec![line.to_string()]
                                };
                                for data in events {
                                    if tx.send(Ok(Event::default().data(data))).await.is_err() {
                                        return;
                                    }
                                }
                            }
                        } else {
                            idle_ticks += 1;
                            if idle_ticks > 60 {
                                break;
                            }
                        }
                    }
                    Err(_) => break,
                }
                tokio::time::sleep(std::time::Duration::from_millis(500)).await;
            }
        });
        return Sse::new(ReceiverStream::new(rx))
            .keep_alive(KeepAlive::default())
            .into_response();
    }

    let cfg = Arc::clone(&config);
    let eng_reg = Arc::clone(&engines);
    let jid = job_id.clone();
    match run_blocking(move || read_log_bytes(&cfg, &jid, offset, q.limit)).await {
        Ok((mut bytes, new_end, has_more)) => {
            let whole = !is_json && plane_filter.is_none();
            // Raw text keeps an unfinished last line; everything else ends at a full line.
            let new_offset = if whole && !has_more {
                new_end
            } else {
                complete_lines(&mut bytes, new_end)
            };
            let mut headers = axum::http::HeaderMap::new();
            headers.insert(
                LOG_OFFSET_HEADER,
                new_offset
                    .to_string()
                    .parse()
                    .expect("numeric header value"),
            );
            headers.insert(
                LOG_HAS_MORE_HEADER,
                if has_more { "true" } else { "false" }
                    .parse()
                    .expect("static header value"),
            );

            if whole {
                headers.insert(
                    "Content-Type",
                    "text/plain; charset=utf-8"
                        .parse()
                        .expect("static header value"),
                );
                return (StatusCode::OK, headers, bytes).into_response();
            }

            let text = String::from_utf8_lossy(&bytes);
            let engine = JobMetadata::resolve(&config.state_root, &job_id)
                .ok()
                .and_then(|m| eng_reg.for_job(&m).ok());
            let mut entries = Vec::new();
            let mut filtered_lines = Vec::new();
            for line in text.lines() {
                if line.trim().is_empty() {
                    continue;
                }
                let parsed = line_entries(engine.as_ref(), line, &job_id, plane_filter);
                if is_json {
                    entries.extend(parsed);
                } else if !parsed.is_empty() {
                    filtered_lines.push(line);
                }
            }

            if is_json {
                (
                    StatusCode::OK,
                    headers,
                    Json(json!({
                        "entries": entries,
                        "offset": new_offset,
                        "has_more": has_more,
                        "unknown_lines": crate::engine::logs::unknown_log_line_count(),
                    })),
                )
                    .into_response()
            } else {
                headers.insert(
                    "Content-Type",
                    "text/plain; charset=utf-8"
                        .parse()
                        .expect("static header value"),
                );
                let out = if filtered_lines.is_empty() {
                    String::new()
                } else {
                    format!("{}\n", filtered_lines.join("\n"))
                };
                (StatusCode::OK, headers, out.into_bytes()).into_response()
            }
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}/diff?base=true` -- raw diff text (NOT a
/// CommandOutput; mirrors local stdout).
///
/// The query is taken as `RawQuery` (rather than `Query<DiffQuery>`) because
/// `only`/`exclude` are repeatable keys, which a struct-based extractor cannot
/// fold into `Vec<String>` fields; see [`parse_diff_query`].
async fn diff_job(
    State(config): State<AppState>,
    ApiPath(job_id): ApiPath<String>,
    RawQuery(raw_query): RawQuery,
) -> Response {
    let q = match parse_diff_query(raw_query.as_deref()) {
        Ok(q) => q,
        // A malformed query is a client error: 400 with the parse message
        // (an unparseable query must never silently fall back to defaults).
        Err(message) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": message, "code": "invalid_query" })),
            )
                .into_response()
        }
    };
    let args = DiffArgs {
        job_id,
        base: q.base,
        only: q.only,
        exclude: q.exclude,
        stat: q.stat,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::diff::run(&config, &args)).await {
        Ok(output) => {
            // `--stat` is structured: the full CommandOutput (its `data`
            // carries job_id/stat/diff/files) so the CLI can render it
            // human-style or as JSON.
            if q.stat {
                return Json(output).into_response();
            }
            let text = output
                .data
                .get("diff")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_string();
            // With no uncommitted changes, the body is the committed diff
            // against the base: carry the explanatory note in a response
            // header so the body stays a clean, pipeable patch.
            let mut headers = axum::http::HeaderMap::new();
            headers.insert(
                "Content-Type",
                "text/plain; charset=utf-8"
                    .parse()
                    .expect("static header value"),
            );
            if let Some(note) = output.data.get("note").and_then(Value::as_str) {
                if let Ok(value) = note.parse() {
                    headers.insert(crate::core::output::DIFF_NOTE_HEADER, value);
                }
            }
            (StatusCode::OK, headers, text).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}/files?path=&depth=` -- list files in the job's
/// worktree.
async fn files_job(
    State(config): State<AppState>,
    caller: Option<axum::Extension<auth::MeshCaller>>,
    ApiPath(job_id): ApiPath<String>,
    ApiQuery(q): ApiQuery<FilesQuery>,
) -> Response {
    let audit_path = q.path.clone().unwrap_or_default();
    let args = FilesArgs {
        job_id: job_id.clone(),
        path: q.path,
        depth: q.depth,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::files::files(&config, &args)).await {
        Ok(output) => {
            let bytes: usize = output.stdout_lines.iter().map(|l| l.len() + 1).sum();
            auth::audit_cross_job_read(
                caller.as_ref().map(|e| &e.0),
                &job_id,
                "files",
                &audit_path,
                bytes,
            );
            Json(output).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}/cat?path=&lines=&max_bytes=` -- print one file
/// from the job's worktree (text only, size-capped).
async fn cat_job(
    State(config): State<AppState>,
    caller: Option<axum::Extension<auth::MeshCaller>>,
    ApiPath(job_id): ApiPath<String>,
    ApiQuery(q): ApiQuery<CatQuery>,
) -> Response {
    let audit_path = q.path.clone();
    let args = CatArgs {
        job_id: job_id.clone(),
        path: q.path,
        lines: q.lines,
        max_bytes: q.max_bytes,
    };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::files::cat(&config, &args)).await {
        Ok(output) => {
            let bytes: usize = output.stdout_lines.iter().map(|l| l.len() + 1).sum();
            auth::audit_cross_job_read(
                caller.as_ref().map(|e| &e.0),
                &job_id,
                "cat",
                &audit_path,
                bytes,
            );
            Json(output).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

fn percent_decode_query(s: &str) -> String {
    let mut out = Vec::with_capacity(s.len());
    let bytes = s.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let (Some(h), Some(l)) = (
                (bytes[i + 1] as char).to_digit(16),
                (bytes[i + 2] as char).to_digit(16),
            ) {
                out.push(((h << 4) | l) as u8);
                i += 3;
                continue;
            }
        } else if bytes[i] == b'+' {
            out.push(b' ');
            i += 1;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

/// `GET /api/v1/jobs/{id}/archive?path=...` -- stream a tar archive of the
/// job's worktree (read-only, capped, traversal/symlink-rejected, secret-masked).
async fn archive_job(
    State(config): State<AppState>,
    caller: Option<axum::Extension<auth::MeshCaller>>,
    ApiPath(job_id): ApiPath<String>,
    axum::extract::RawQuery(raw_query): axum::extract::RawQuery,
) -> Response {
    let paths: Vec<String> = raw_query
        .as_deref()
        .unwrap_or("")
        .split('&')
        .filter_map(|pair| pair.strip_prefix("path="))
        .filter(|v| !v.is_empty())
        .map(percent_decode_query)
        .collect();
    let audit_path = if paths.is_empty() {
        "*".to_string()
    } else {
        paths.join(",")
    };
    let config = Arc::clone(&config);
    let jid = job_id.clone();
    match run_blocking(move || {
        let meta = crate::core::job::JobMetadata::load(&config.state_root, &jid)?;
        let built = commands::archive::build_worktree_archive(
            &meta.worktree_path,
            &paths,
            commands::archive::ArchiveCaps::default(),
        )
        .map_err(|e| {
            anyhow::Error::new(crate::core::error::AgentRunError::invalid(
                "archive_error",
                e,
            ))
        })?;
        Ok::<_, anyhow::Error>(built)
    })
    .await
    {
        Ok(built) => {
            auth::audit_cross_job_read(
                caller.as_ref().map(|e| &e.0),
                &job_id,
                "archive",
                &audit_path,
                built.total_bytes,
            );
            let masked_hdr = built.omitted_masked.join(",");
            (
                axum::http::StatusCode::OK,
                [
                    (
                        axum::http::header::CONTENT_TYPE,
                        "application/x-tar".to_string(),
                    ),
                    (
                        axum::http::HeaderName::from_static("x-archive-masked"),
                        masked_hdr,
                    ),
                ],
                built.tar_bytes,
            )
                .into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/jobs/{id}/result` -- result. The `data` payload is exactly
/// the object local `result --json` prints; the remote client re-serializes
/// it itself when `--json` was given.
async fn result_job(State(config): State<AppState>, ApiPath(job_id): ApiPath<String>) -> Response {
    let args = ResultArgs { job_id };
    let config = Arc::clone(&config);
    match run_blocking(move || commands::result::run(&config, &args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/jobs/wait` -- one long request: the core blocks (500ms poll
/// loop, deadline math via `gc::parse_duration_string`) until the wait
/// condition is met or the timeout expires. Runs off the worker threads.
async fn wait_jobs(State(config): State<AppState>, ApiJson(args): ApiJson<WaitArgs>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::wait::run(&config, &args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/gc` -- gc.
async fn gc_job(State(config): State<AppState>, ApiJson(args): ApiJson<GcArgs>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::gc::run(&config, &args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/init` -- init. Legacy ACL fields in the request body
/// (`share_auth_from`, `share_auth_user`) are simply ignored: the fields no
/// longer exist on `InitArgs` and serde skips unknown JSON fields.
async fn init_job(State(config): State<AppState>, ApiJson(args): ApiJson<InitArgs>) -> Response {
    let config = Arc::clone(&config);
    match run_blocking(move || commands::init::run(&config, &args)).await {
        Ok(output) => Json(output).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// Resolves the active auth engine (the configured default engine, else the
/// registry's job default) and 501s when that engine has no auth surface.
///
/// Returns the engine and its id so handlers can dispatch and tag responses.
fn auth_engine(
    config: &Config,
    engines: &EngineRegistry,
) -> Result<(Arc<dyn Engine>, String), Box<Response>> {
    let engine_id = config
        .default_engine
        .as_deref()
        .unwrap_or_else(|| engines.default_for(crate::engine::RunKind::Job).as_str());
    match engines.engine(engine_id) {
        Some(engine) if engine.supports_auth() => Ok((engine, engine_id.to_string())),
        _ => Err(Box::new(unsupported_auth_response(engine_id))),
    }
}

/// `GET /api/v1/auth/status` -- whether the server's home already holds
/// valid credentials for the active engine (no engine spawn). 501 when the
/// active engine does not support the auth surface.
async fn auth_status(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    let engine_for_providers = Arc::clone(&engine);
    let config_for_providers = Arc::clone(&config);
    match run_blocking(move || {
        let authenticated = engine.auth_status(&config).map_err(anyhow::Error::from)?;
        let providers = engine_for_providers
            .auth_providers_status(&config_for_providers)
            .unwrap_or_default();
        Ok::<_, anyhow::Error>((authenticated, providers))
    })
    .await
    {
        Ok((authenticated, providers)) => Json(CommandOutput::new(json!({
            "authenticated": authenticated,
            "engine": engine_id,
            "providers": providers,
        })))
        .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /api/v1/auth/methods` -- list providers and supported auth methods for
/// the active engine.
async fn auth_methods(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let (engine, _engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    match run_blocking(move || engine.auth_methods(&config).map_err(anyhow::Error::from)).await {
        Ok(resp) => Json(CommandOutput::new(json!(resp))).into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `PUT /api/v1/auth/credentials` -- store a write-only credential (API key)
/// on the worker home volume (`0600`). Never logs or echoes the secret.
async fn auth_set_credentials(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    ApiJson(req): ApiJson<AuthCredentialsRequest>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    let provider = req.provider;
    let method = req.method;
    let api_key = req.api_key;
    let provider_resp = provider.clone();
    match run_blocking(move || {
        engine
            .auth_set_credentials(&config, &provider, method.as_deref(), &api_key)
            .map_err(anyhow::Error::from)
    })
    .await
    {
        Ok(()) => Json(CommandOutput::new(json!({
            "authenticated": true,
            "engine": engine_id,
            "provider": provider_resp,
        })))
        .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `DELETE /api/v1/auth/credentials/{provider}` -- remove stored credentials
/// for `provider`.
async fn auth_delete_credentials(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    ApiPath(provider): ApiPath<String>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    let provider_resp = provider.clone();
    match run_blocking(move || {
        engine
            .auth_delete_credentials(&config, &provider)
            .map_err(anyhow::Error::from)
    })
    .await
    {
        Ok(()) => Json(CommandOutput::new(json!({
            "deleted": true,
            "engine": engine_id,
            "provider": provider_resp,
        })))
        .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/auth` -- start (or no-op) the active engine's NATIVE login
/// flow. Empty or `{}` body: the engine decides between "already
/// authenticated" and an in-progress interactive flow (`oauth_url`, an
/// optional device `code`, `engine`, and the prompt lines the engine printed
/// so far). `provider`/`method` select the engine-specific login (opencode
/// requires both). A second start while a flow is already in progress -> 409;
/// spawn failure / URL deadline -> 500 with the captured output. 501 when the
/// active engine does not support the auth surface.
async fn start_auth(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    OptionalJson(req): OptionalJson<AuthStartRequest>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    let provider = req.as_ref().and_then(|r| r.provider.clone());
    let method = req.as_ref().and_then(|r| r.method.clone());
    match run_blocking(move || {
        engine
            .auth_start(&config, provider.as_deref(), method.as_deref())
            .map_err(anyhow::Error::from)
    })
    .await
    {
        Err(err) => error_to_response(err),
        Ok(AuthStart::AlreadyAuthenticated) => {
            let mut output = CommandOutput::new(json!({
                "authenticated": true,
                "engine": engine_id,
            }));
            output.push_out("Already authenticated (valid credentials found).".to_string());
            Json(output).into_response()
        }
        Ok(AuthStart::Pending {
            oauth_url,
            code,
            prompt_lines,
            ..
        }) => {
            let flow_type = if code.is_some() { "auto" } else { "code" };
            let mut data = json!({
                "authenticated": false,
                "engine": engine_id,
                "oauth_url": oauth_url,
                "flow_type": flow_type,
            });
            if let Some(code) = code {
                data["code"] = json!(code);
            }
            let mut output = CommandOutput::new(data);
            for line in prompt_lines {
                output.push_out(line);
            }
            Json(output).into_response()
        }
    }
}

/// `POST /api/v1/auth/code` -- relay the user's code to the active engine's
/// in-progress NATIVE flow and wait for it to finish (fixed path, no session
/// id). On success the engine has written its own credential files into the
/// server's home: the post-code output tail is the confirmation, and nothing
/// comes back over the wire. No flow in progress -> 404. 501 when the active
/// engine does not support the auth surface.
async fn submit_auth_code(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
    ApiJson(req): ApiJson<AuthCodeRequest>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    let code = req.code;
    match run_blocking(move || {
        engine
            .auth_submit_code(&config, &code)
            .map_err(anyhow::Error::from)
    })
    .await
    {
        Ok(result) => {
            let mut output = CommandOutput::new(json!({
                "authenticated": true,
                "engine": engine_id,
            }));
            for line in result.stdout_lines {
                output.push_out(line);
            }
            for line in result.stderr_lines {
                output.push_err(line);
            }
            Json(output).into_response()
        }
        Err(err) => error_to_response(err),
    }
}

/// `POST /api/v1/auth/cancel` -- cancel the active engine's in-progress
/// NATIVE flow (kills the parked engine child / device-code poller) and
/// clears the slot so a fresh flow can start. The success payload is
/// `{cancelled: true}`; no flow in progress -> 404. 501 when the active
/// engine does not support the auth surface.
async fn cancel_auth(
    State(config): State<AppState>,
    Extension(engines): Extension<Arc<EngineRegistry>>,
) -> Response {
    let (engine, engine_id) = match auth_engine(&config, &engines) {
        Ok(pair) => pair,
        Err(resp) => return *resp,
    };
    match run_blocking(move || engine.auth_cancel(&config).map_err(anyhow::Error::from)).await {
        Ok(()) => Json(CommandOutput::new(json!({
            "cancelled": true,
            "engine": engine_id,
        })))
        .into_response(),
        Err(err) => error_to_response(err),
    }
}

/// `GET /healthz` -- liveness probe (added to the router by
/// [`obs::add_observability`], never-auth).
#[allow(dead_code)]
async fn healthz() -> Response {
    Json(json!({ "status": "ok" })).into_response()
}

#[cfg(test)]
mod tests {
    use super::*;

    use crate::core::job::{ensure_state_store, JobStatus};
    use chrono::Utc;
    use http_body_util::BodyExt;
    use std::fs;
    use std::path::Path;
    use tempfile::TempDir;
    use tower::ServiceExt; // `oneshot`

    fn test_router() -> Router {
        // The full observable app (as every server builds it): the /api/v1
        // sub-router + an always-ready /readyz and the never-auth /healthz.
        // No bearer token is configured, so the auth layer passes through.
        obs::add_observability(
            router(Arc::new(Config::default()), Arc::new(AuthManager::new())),
            auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    /// A test app with a configured bearer token (for auth-gating tests).
    fn test_router_authed(token: &str) -> Router {
        obs::add_observability(
            router(Arc::new(Config::default()), Arc::new(AuthManager::new())),
            auth::AuthState::token(token.to_string()),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    async fn body_string(body: axum::body::Body) -> String {
        let bytes = body.collect().await.expect("body").to_bytes();
        String::from_utf8_lossy(&bytes).to_string()
    }

    fn get_request(uri: &str) -> axum::http::Request<axum::body::Body> {
        axum::http::Request::builder()
            .uri(uri)
            .body(axum::body::Body::empty())
            .expect("request")
    }

    fn get_request_auth(uri: &str, token: &str) -> axum::http::Request<axum::body::Body> {
        axum::http::Request::builder()
            .uri(uri)
            .header("Authorization", format!("Bearer {token}"))
            .body(axum::body::Body::empty())
            .expect("request")
    }

    fn post_json_request(uri: &str, body: &str) -> axum::http::Request<axum::body::Body> {
        axum::http::Request::builder()
            .method("POST")
            .uri(uri)
            .header("Content-Type", "application/json")
            .body(axum::body::Body::from(body.to_string()))
            .expect("request")
    }

    #[tokio::test]
    async fn test_healthz_returns_ok() {
        let res = test_router()
            .oneshot(get_request("/healthz"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["status"], "ok");
    }

    #[tokio::test]
    async fn test_all_read_routes_gated_by_token_when_configured() {
        // : with a bearer token configured, EVERY /api/v1 route
        // (including the read endpoints /sessions, /jobs, /info) requires the
        // token -- the whole group sits behind one layer.
        let app = test_router_authed("sekret-token");
        for uri in [
            "/api/v1/jobs",
            "/api/v1/info",
            "/api/v1/projects",
            "/api/v1/models",
        ] {
            let res = app.clone().oneshot(get_request(uri)).await.unwrap();
            assert_eq!(
                res.status(),
                StatusCode::UNAUTHORIZED,
                "GET {uri} without token must be 401"
            );
        }
        // 200-with-token: routes whose handler needs no external binary (the
        // `antigravity` binary is absent in tests, so `/models`/`/quota` handlers 500
        // even with valid auth -- their gate is already proven by the 401 above).
        for uri in ["/api/v1/jobs", "/api/v1/info", "/api/v1/projects"] {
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
    async fn test_healthz_stays_open_with_token_configured() {
        // The liveness endpoint is exempt from the bearer layer.
        let app = test_router_authed("sekret-token");
        let res = app.clone().oneshot(get_request("/healthz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        // /readyz likewise never requires the token.
        let res = app.oneshot(get_request("/readyz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_no_token_configured_serves_without_auth() {
        // agent-run-api's model: no token configured -> the auth layer passes
        // through, all routes reachable (responses identical to pre-token).
        let app = test_router();
        for uri in ["/api/v1/jobs", "/api/v1/info", "/api/v1/projects"] {
            let res = app.clone().oneshot(get_request(uri)).await.unwrap();
            assert_eq!(res.status(), StatusCode::OK, "GET {uri} must stay open");
        }
    }

    #[tokio::test]
    async fn test_readyz_ready_and_not_ready() {
        // Ready probe Ok -> 200 {"status":"ready"}
        let app = obs::add_observability(
            router(Arc::new(Config::default()), Arc::new(AuthManager::new())),
            auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        );
        let res = app.oneshot(get_request("/readyz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["status"], "ready");

        // Ready probe Err -> 503 {"error","code":"not_ready"}
        let app = obs::add_observability(
            router(Arc::new(Config::default()), Arc::new(AuthManager::new())),
            auth::AuthState::none(),
            Arc::new(|| Err("state store unreadable".to_string())),
            Arc::new(Vec::new),
        );
        let res = app.oneshot(get_request("/readyz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::SERVICE_UNAVAILABLE);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "not_ready");
    }

    #[tokio::test]
    async fn test_readyz_open_with_token_configured() {
        let app = test_router_authed("sekret-token");
        let res = app.oneshot(get_request("/readyz")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_metrics_format_and_auth() {
        // Without a token (agent-run-api) /metrics is reachable and serves
        // the fixed Prometheus text set.
        let app = obs::add_observability(
            router(Arc::new(Config::default()), Arc::new(AuthManager::new())),
            auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(|| vec![("running".to_string(), 2), ("done".to_string(), 5)]),
        );
        let res = app.oneshot(get_request("/metrics")).await.unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let body = body_string(res.into_body()).await;
        assert!(body.contains("agent_process_uptime_seconds"), "{body}");
        assert!(body.contains("agent_state{status=\"done\"} 5"), "{body}");
        assert!(body.contains("agent_state{status=\"running\"} 2"), "{body}");
        assert!(
            body.contains("agent_requests_total{class=\"2xx\"}"),
            "{body}"
        );
        assert!(
            body.starts_with("# TYPE"),
            "metrics must start with TYPE/HELP: {body}"
        );

        // With a token configured /metrics is behind the same auth as /api/v1.
        let app = test_router_authed("sekret-token");
        let res = app.clone().oneshot(get_request("/metrics")).await.unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unauthorized");
        let res = app
            .oneshot(get_request_auth("/metrics", "sekret-token"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    async fn test_parse_errors_are_json_shaped() {
        let app = test_router();
        // Invalid JSON -> 400 with the standard {error, code} JSON shape.
        let res = app
            .clone()
            .oneshot(post_json_request("/api/v1/jobs", "not json"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_body");
        assert!(value["error"].is_string());

        // Wrong content type -> 415 unsupported media type.
        let req = axum::http::Request::builder()
            .method("POST")
            .uri("/api/v1/jobs")
            .header("Content-Type", "text/plain")
            .body(axum::body::Body::from("hello"))
            .unwrap();
        let res = app.clone().oneshot(req).await.unwrap();
        assert_eq!(res.status(), StatusCode::UNSUPPORTED_MEDIA_TYPE);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_content_type");

        // Well-formed JSON with a missing required field -> 422.
        let res = app
            .clone()
            .oneshot(post_json_request("/api/v1/jobs", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::UNPROCESSABLE_ENTITY);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_body");
    }

    #[tokio::test]
    async fn test_quota_refresh_malformed_body_is_400() {
        // A malformed body must be a client error, not a silent refresh with
        // the default engine/account.
        let app = test_router();
        let res = app
            .oneshot(post_json_request(
                "/api/v1/quota/refresh",
                "{\"engine\":\"claude-code",
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "invalid_body");
        assert!(value["error"].is_string());
    }

    #[tokio::test]
    async fn test_unknown_v1_route_is_404_json() {
        let app = test_router();
        let res = app
            .oneshot(get_request("/api/v1/definitely-not-a-route"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "not_found");
        assert_eq!(value["error"], "not found");
    }

    #[tokio::test]
    async fn test_remote_control_enable_disabled_returns_403() {
        let res = test_router()
            .oneshot(post_json_request("/api/v1/remote-control/enable", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::FORBIDDEN);
        let body = body_string(res.into_body()).await;
        let value: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(value["code"], "remote_control_disabled");
        assert!(value["error"]
            .as_str()
            .unwrap()
            .contains("AGENT_RUN_REMOTE_CONTROL"));
    }

    #[tokio::test]
    async fn test_remote_control_suppression_flag_toggle() {
        let rc_state = RemoteControlState::default();
        assert!(!rc_state.suppressed.load(Ordering::SeqCst));

        let app = router_with_rc(
            Arc::new(Config::default()),
            Arc::new(AuthManager::new()),
            rc_state.clone(),
        );
        let res = app
            .oneshot(post_json_request("/api/v1/remote-control/enable", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::FORBIDDEN);
        assert!(!rc_state.suppressed.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn test_unknown_route_is_404() {
        let res = test_router()
            .oneshot(get_request("/api/v1/nope"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
    }

    #[tokio::test]
    async fn test_malformed_json_body_is_400() {
        let res = test_router()
            .oneshot(post_json_request("/api/v1/jobs", "not json"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
    }

    #[tokio::test]
    async fn test_files_unknown_job_is_404_with_error_body() {
        // A fresh state dir (no jobs) in a temp root, so the unknown-job
        // error path is deterministic instead of touching the developer's
        // `~/.agent-run` database.
        let tmp = tempfile::tempdir().unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: tmp.path().join("state"),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app
            .oneshot(get_request("/api/v1/jobs/nope1234/files?path=src&depth=2"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(value["error"]
            .as_str()
            .unwrap()
            .contains("No such job found"));
    }

    #[tokio::test]
    async fn test_cat_unknown_job_is_404_with_error_body() {
        let tmp = tempfile::tempdir().unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: tmp.path().join("state"),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app
            .oneshot(get_request(
                "/api/v1/jobs/nope1234/cat?path=README.md&lines=1:20&max_bytes=1000",
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(value["error"]
            .as_str()
            .unwrap()
            .contains("No such job found"));
    }

    #[tokio::test]
    async fn test_repair_unknown_job_is_404_with_error_body() {
        // The per-job repair endpoint resolves the job by id/prefix before
        // touching any git state; an unknown id yields the standard 404.
        let tmp = tempfile::tempdir().unwrap();
        ensure_state_store(&tmp.path().join("state")).unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: tmp.path().join("state"),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app
            .oneshot(post_json_request("/api/v1/jobs/nope1234/repair", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "job_not_found");
        assert!(value["error"]
            .as_str()
            .unwrap()
            .contains("No such job found"));
    }

    #[tokio::test]
    async fn test_repair_all_with_no_jobs_is_200_empty_results() {
        // `POST /api/v1/jobs/repair` with an empty state store: the static
        // route (registered before `{job_id}`) wins and reports nothing to
        // repair with the empty-results payload.
        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        ensure_state_store(&state).unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: state,
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app
            .oneshot(post_json_request("/api/v1/jobs/repair", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["exit_code"], 0);
        assert_eq!(
            value["stdout_lines"],
            serde_json::json!(["No jobs found (nothing to repair)."])
        );
        assert_eq!(value["data"]["results"], serde_json::json!([]));
    }

    // -- error body shape ----------------------------------------------------

    #[tokio::test]
    async fn test_error_body_hides_cause_chain() {
        // A typed error buried under an anyhow context chain, built the way the
        // codebase layers context onto a failing call. The old Debug form
        // (`format!("{err:?}")`) turned this into "outer operation
        // failed\nCaused by:\n    0: reading job dir /abs/internal/state\n    1:
        // No such job found: 'x'" and sent that whole chain -- with the
        // internal absolute path -- to the client. The body must carry the
        // typed error's own user-facing message ("No such job found ...",
        // the text the CLI prints), never the context chain: no "Caused by",
        // no newline, no internal path.
        let inner: anyhow::Result<()> = Err(crate::core::error::AgentRunError::not_found(
            "job_not_found",
            "No such job found: 'x'",
        )
        .into());
        let err = inner
            .context("reading job dir /abs/internal/state")
            .context("outer operation failed")
            .expect_err("chained error present");

        let res = error_to_response(err);
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        let msg = value["error"].as_str().expect("error field");
        assert_eq!(
            msg, "No such job found: 'x'",
            "the body must carry the typed message, not the context chain: {msg:?}"
        );
        assert!(
            !msg.contains("Caused by"),
            "body leaked the cause chain: {msg:?}"
        );
        assert!(!msg.contains('\n'), "body leaked newlines: {msg:?}");
        assert!(
            !msg.contains("/abs/internal/state"),
            "body leaked an internal absolute path: {msg:?}"
        );
        // The typed `code` is preserved for programmatic consumers.
        assert_eq!(value["code"], "job_not_found");
    }

    // -- route -> arg mapping ------------------------------------------------

    #[test]
    fn test_start_request_maps_full_client_body() {
        // The exact shape client.rs::start_body emits: the base fields are
        // always present, optionals only when set.
        let body = json!({
            "project": "myrepo",
            "prompt": "Fix the bug",
            "sandbox": false,
            "plan": true,
            "hindsight": "off",
            "hindsight_query": "short query",
            "git_ref": "main",
            "model": "claude-sonnet-4-5",
            "effort": "high",
            "add_dirs": ["/workspace/other"],
            "print_timeout": "30m",
            "from_worktree": "/workspace/myrepo/.agent-jobs/existing",
            "from_patch_content": "diff --git a/x b/x",
        });
        let req: StartRequest = serde_json::from_value(body).expect("start body");
        assert_eq!(req.project, "myrepo");
        assert_eq!(req.prompt, "Fix the bug");
        assert_eq!(req.git_ref.as_deref(), Some("main"));
        assert_eq!(req.model.as_deref(), Some("claude-sonnet-4-5"));
        assert_eq!(req.effort.as_deref(), Some("high"));
        assert!(!req.sandbox);
        assert_eq!(req.add_dirs, vec!["/workspace/other".to_string()]);
        assert!(req.plan);
        assert_eq!(req.print_timeout.as_deref(), Some("30m"));
        assert_eq!(req.hindsight, Some(HindsightFlag::Off));
        assert_eq!(req.hindsight_bank, None);
        assert_eq!(req.hindsight_query.as_deref(), Some("short query"));
        assert_eq!(req.proxy, None);
        assert_eq!(
            req.from_worktree.as_deref(),
            Some("/workspace/myrepo/.agent-jobs/existing")
        );
        assert_eq!(
            req.from_patch_content.as_deref(),
            Some("diff --git a/x b/x")
        );
    }

    #[test]
    fn test_start_request_omitted_optionals_default_like_clap() {
        // Minimal client body (no optionals at all): every omitted field
        // must default exactly like the local clap flags do.
        let req: StartRequest =
            serde_json::from_value(json!({ "project": "p", "prompt": "hi" })).expect("body");
        assert!(!req.plan);
        assert!(!req.sandbox);
        assert!(req.add_dirs.is_empty());
        assert_eq!(req.hindsight, None);
        assert_eq!(req.hindsight_bank, None);
        assert_eq!(req.hindsight_query, None);
        assert_eq!(req.proxy, None);
        assert_eq!(req.git_ref, None);
        assert_eq!(req.model, None);
        assert_eq!(req.effort, None);
        assert_eq!(req.print_timeout, None);
        assert_eq!(req.from_worktree, None);
        assert_eq!(req.from_patch_content, None);
    }

    #[test]
    fn test_wait_gc_retry_bodies_map() {
        let w: WaitArgs = serde_json::from_value(
            json!({ "job_ids": ["a", "b"], "any": false, "all": true, "timeout": "5m" }),
        )
        .expect("wait body");
        assert_eq!(w.job_ids, vec!["a".to_string(), "b".to_string()]);
        assert!(!w.any);
        assert!(w.all);
        assert_eq!(w.timeout.as_deref(), Some("5m"));

        // wait body without timeout (client omits it).
        let w2: WaitArgs =
            serde_json::from_value(json!({ "job_ids": ["a"], "any": false, "all": false }))
                .expect("wait body");
        assert_eq!(w2.timeout, None);

        let g: GcArgs =
            serde_json::from_value(json!({ "older_than": "14d", "project": "p", "max_jobs": 5 }))
                .expect("gc body");
        assert_eq!(g.older_than.as_deref(), Some("14d"));
        assert_eq!(g.project.as_deref(), Some("p"));
        assert_eq!(g.max_jobs, Some(5));
        assert!(!g.dry_run);
        assert!(!g.purge_logs);

        let g2: GcArgs = serde_json::from_value(
            json!({ "older_than": "1d", "dry_run": true, "purge_logs": true }),
        )
        .expect("gc body with dry_run and purge_logs");
        assert_eq!(g2.older_than.as_deref(), Some("1d"));
        assert!(g2.dry_run);
        assert!(g2.purge_logs);

        let r: RetryArgs = serde_json::from_value(json!({ "job_id": "x", "hindsight": "on" }))
            .expect("retry body");
        assert_eq!(r.job_id, "x");
        assert_eq!(r.hindsight, Some(HindsightFlag::On));
        assert_eq!(r.hindsight_query, None);

        let r2: RetryArgs =
            serde_json::from_value(json!({ "job_id": "x", "hindsight_query": "short query" }))
                .expect("retry body with hindsight_query");
        assert_eq!(r2.hindsight_query.as_deref(), Some("short query"));

        let c: CommitArgs =
            serde_json::from_value(json!({ "job_id": "x", "message": "m" })).expect("commit body");
        assert_eq!(c.message.as_deref(), Some("m"));

        // Commit selection (only/exclude arrays; absent in old clients).
        let c2: CommitArgs = serde_json::from_value(
            json!({ "job_id": "x", "only": ["src/main.rs"], "exclude": ["*.log"] }),
        )
        .expect("commit body with selection");
        assert_eq!(c2.only, vec!["src/main.rs".to_string()]);
        assert_eq!(c2.exclude, vec!["*.log".to_string()]);

        let d: DiscardArgs =
            serde_json::from_value(json!({ "job_id": "x", "paths": ["a.txt", "b/c.txt"] }))
                .expect("discard body");
        assert_eq!(d.job_id, "x");
        assert_eq!(d.paths, vec!["a.txt".to_string(), "b/c.txt".to_string()]);

        // A body that OMITS `paths` still deserializes (serde default) -- the
        // wire form is unchanged; the refusal lives in the command, not the
        // deserializer, so this body is rejected at run() time (see the
        // empty-paths test below), not as a 400 from the Json extractor.
        let d_empty: DiscardArgs =
            serde_json::from_value(json!({ "job_id": "x" })).expect("discard body, no paths");
        assert!(d_empty.paths.is_empty());

        let rv: ReviewArgs =
            serde_json::from_value(json!({ "job_id": "x", "reviewer_model": "claude-opus-4-6" }))
                .expect("review body");
        assert_eq!(rv.reviewer_model.as_deref(), Some("claude-opus-4-6"));
    }

    #[test]
    fn test_repair_body_maps() {
        let r: RepairArgs =
            serde_json::from_value(json!({ "job_id": "x" })).expect("repair single body");
        assert_eq!(r.job_id.as_deref(), Some("x"));
        assert!(!r.all);

        // --all mode body (the client omits job_id; the route forces all).
        let a: RepairArgs =
            serde_json::from_value(json!({ "all": true })).expect("repair --all body");
        assert_eq!(a.job_id, None);
        assert!(a.all);

        // Minimal client body: both fields optional on the wire.
        let e: RepairArgs = serde_json::from_value(json!({})).expect("empty repair body");
        assert_eq!(e.job_id, None);
        assert!(!e.all);
    }

    #[test]
    fn test_clean_query_parses_bools() {
        // The client sends ?force=true&purge_log=false (Rust bool Display).
        let q: CleanQuery = serde_urlencoded_test("force=true&purge_log=false");
        assert!(q.force);
        assert!(!q.purge_log);
        let q2: CleanQuery = serde_urlencoded_test("force=false&purge_log=true");
        assert!(!q2.force);
        assert!(q2.purge_log);
        // Absent params default to false (like the local CLI flags).
        let q3: CleanQuery = serde_urlencoded_test("");
        assert!(!q3.force);
        assert!(!q3.purge_log);
    }

    fn serde_urlencoded_test<T: serde::de::DeserializeOwned>(query: &str) -> T {
        serde_urlencoded::from_str(query).expect("query")
    }

    #[test]
    fn test_diff_query_parses_selection_flags() {
        // The diff handler extracts the query as a RawQuery and folds the
        // `(key, value)` pairs by hand (see `parse_diff_query`); the tests
        // below drive that same parser with the raw string the `?`-less
        // extractor yields.

        // Old client: no new params at all.
        let q = parse_diff_query(None).unwrap();
        assert!(!q.base);
        assert!(!q.stat);
        assert!(q.only.is_empty());
        assert!(q.exclude.is_empty());
        let q = parse_diff_query(Some("")).unwrap();
        assert!(!q.base);
        assert!(!q.stat);
        assert!(q.only.is_empty());
        assert!(q.exclude.is_empty());

        // New client: repeated only/exclude values + both bools. The repeated
        // keys are the part a `Query<Struct>` extractor cannot express.
        let q = parse_diff_query(Some(
            "base=true&stat=true&only=src%2Fmain.rs&only=doc%2Fguide.md&exclude=%2A.log",
        ))
        .unwrap();
        assert!(q.base);
        assert!(q.stat);
        assert_eq!(
            q.only,
            vec!["src/main.rs".to_string(), "doc/guide.md".to_string()]
        );
        assert_eq!(q.exclude, vec!["*.log".to_string()]);

        // The client only sends `base`/`stat` when they are true, using Rust
        // bool Display; both `1` and `true` are accepted, and `false` is not
        // truthy.
        let q = parse_diff_query(Some("base=1&stat=True")).unwrap();
        assert!(q.base);
        assert!(q.stat);
        let q = parse_diff_query(Some("base=false&stat=false")).unwrap();
        assert!(!q.base);
        assert!(!q.stat);

        // Unknown keys are ignored; only/exclude are independent of base/stat.
        let q = parse_diff_query(Some("only=a.txt")).unwrap();
        assert!(!q.base);
        assert!(!q.stat);
        assert_eq!(q.only, vec!["a.txt".to_string()]);
        assert!(q.exclude.is_empty());
    }

    #[test]
    fn test_diff_query_accepts_interleaved_and_bare_keys() {
        // Repeated keys in NON-ADJACENT positions (interleaved with other
        // keys) must both survive -- a struct/adjacency-based decode dropped
        // the second occurrence. Unknown keys stay ignored.
        let q = parse_diff_query(Some("only=a&x=1&only=b")).unwrap();
        assert_eq!(q.only, vec!["a".to_string(), "b".to_string()]);
        assert!(!q.base && !q.stat);

        // A BARE key (no `=`) reads as an empty value, not an error: an old
        // client that sends `?base` without a value keeps working.
        let q = parse_diff_query(Some("base&stat=1")).unwrap();
        assert!(!q.base, "bare key is not truthy");
        assert!(q.stat);
    }

    #[test]
    fn test_diff_query_bad_percent_encoding_is_error() {
        // A malformed %-sequence must NOT be silently discarded (the old
        // behaviour reset the whole query to defaults) -- it is a client
        // error, which the handler turns into a 400.
        for bad in ["only=%ZZ", "x=%E0", "only=a&%"] {
            match parse_diff_query(Some(bad)) {
                Err(e) => assert!(e.contains("percent-encoding"), "{bad} -> {e}"),
                Ok(_) => panic!("{bad} should have failed to parse"),
            }
        }
    }

    #[test]
    fn test_list_query_parses_project_and_status() {
        // No query at all: old behaviour -- no project filter, no status
        // filter (the client that predates --status keeps working).
        let q = parse_list_query(None).unwrap();
        assert!(q.project.is_none());
        assert!(q.status.is_empty());
        assert!(q.engine.is_none());
        for empty in ["", "   "] {
            let q = parse_list_query(Some(empty)).unwrap();
            assert!(q.project.is_none());
            assert!(q.status.is_empty());
            assert!(q.engine.is_none());
        }

        // A single status value; the project filter is captured verbatim.
        let q = parse_list_query(Some("project=myrepo&status=done")).unwrap();
        assert_eq!(q.project.as_deref(), Some("myrepo"));
        assert_eq!(q.status, vec!["done".to_string()]);
        assert!(q.engine.is_none());

        // `status` is REPEATED: every occurrence appends (the part a
        // `Query<ListArgs>` extractor cannot fold), in any position and
        // interleaved with other keys.
        let q = parse_list_query(Some("status=done&status=failed")).unwrap();
        assert_eq!(q.status, vec!["done".to_string(), "failed".to_string()]);
        let q = parse_list_query(Some("status=running&project=p&status=done")).unwrap();
        assert_eq!(q.project.as_deref(), Some("p"));
        assert_eq!(q.status, vec!["running".to_string(), "done".to_string()]);

        // A value may itself be comma-separated; the commas are PRESERVED (the
        // core's status filter splits them) and URL-encoding is undone.
        let q = parse_list_query(Some("status=done%2Cfailed")).unwrap();
        assert_eq!(q.status, vec!["done,failed".to_string()]);
        // ...as is a literal comma the client chose not to encode.
        let q = parse_list_query(Some("status=done,failed")).unwrap();
        assert_eq!(q.status, vec!["done,failed".to_string()]);

        // project only (no status) -- a pre-status client with a filter.
        let q = parse_list_query(Some("project=alpha")).unwrap();
        assert_eq!(q.project.as_deref(), Some("alpha"));
        assert!(q.status.is_empty());
        assert!(q.engine.is_none());

        // `engine` is single-valued (last occurrence wins) and combines with
        // the other filters; URL-encoding is undone.
        let q = parse_list_query(Some("engine=claude-code&project=alpha")).unwrap();
        assert_eq!(q.engine.as_deref(), Some("claude-code"));
        assert_eq!(q.project.as_deref(), Some("alpha"));
        let q =
            parse_list_query(Some("status=done&engine=claude-code&engine=antigravity")).unwrap();
        assert_eq!(q.engine.as_deref(), Some("antigravity"));
        assert_eq!(q.status, vec!["done".to_string()]);
        let q = parse_list_query(Some("engine=claude-code")).unwrap();
        assert_eq!(q.engine.as_deref(), Some("claude-code"));
        assert!(q.project.is_none());
        assert!(q.status.is_empty());
    }

    #[test]
    fn test_list_query_bad_percent_encoding_is_error() {
        // A malformed %-sequence is a client error (the handler turns it into
        // a 400), never a silently-dropped filter.
        for bad in ["status=%ZZ", "project=%E0", "status=done&%"] {
            match parse_list_query(Some(bad)) {
                Err(e) => assert!(e.contains("percent-encoding"), "{bad} -> {e}"),
                Ok(_) => panic!("{bad} should have failed to parse"),
            }
        }
    }

    #[tokio::test]
    async fn test_discard_no_paths_is_400() {
        // A discard body that omits `paths` deserializes (serde default) but
        // the command refuses the empty selection -- and it does so BEFORE any
        // job lookup, so this is deterministic on a router with no jobs.
        let res = test_router()
            .oneshot(post_json_request(
                "/api/v1/jobs/some-job/discard",
                r#"{"job_id":"some-job"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(
            value["error"]
                .as_str()
                .unwrap()
                .contains("discard needs at least one path"),
            "error body: {value}"
        );
    }

    // -- list query: real router + seeded state store ------------------------

    fn fake_list_meta(job_id: &str, project: &str) -> JobMetadata {
        JobMetadata {
            job_id: job_id.to_string(),
            project: project.to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/tmp/missing-wt"),
            branch: String::new(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
        }
    }

    // Seeds one deterministic, terminal job: `compute_status` recomputes the
    // status from the (empty) PID + exit code + the structured log line, so
    // the log carries an explicit terminal SUCCESS/ERROR signal. Returns the
    // job id so the caller can assert on the filtered listing.
    fn seed_list_job(state_root: &Path, job_id: &str, project: &str, terminal: bool) {
        let mut meta = fake_list_meta(job_id, project);
        meta.exit_code = Some(if terminal { 0 } else { 1 });
        meta.save(state_root).unwrap();
        let log_dir = JobMetadata::log_dir(state_root);
        fs::create_dir_all(&log_dir).unwrap();
        let log = if terminal {
            r#"{"conversation_id":"c","status":"SUCCESS","response":"ok"}"#
        } else {
            r#"{"conversation_id":"c","status":"ERROR","response":"","error":"boom"}"#
        };
        fs::write(JobMetadata::log_path(state_root, job_id), log).unwrap();
    }

    // Builds a router over a fresh state store rooted in `tmp`, then applies
    // `seed` to it. The tempdir outlives the router within the test body.
    fn list_router_with(tmp: &TempDir, seed: &dyn Fn(&Path)) -> Router {
        let state = tmp.path().join("state");
        ensure_state_store(&state).unwrap();
        seed(&state);
        router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: state,
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        )
    }

    fn list_count(value: &Value) -> usize {
        value["data"]["jobs"]
            .as_array()
            .map(Vec::len)
            .unwrap_or(usize::MAX)
    }

    #[tokio::test]
    async fn test_list_status_query_filters_through_router() {
        let tmp = tempfile::tempdir().unwrap();
        let router = list_router_with(&tmp, &|state| {
            // 3 done + 2 failed (deterministic: terminal logs, no live PID).
            for (i, id) in ["lstjob01", "lstjob02", "lstjob03"].into_iter().enumerate() {
                seed_list_job(state, id, if i == 0 { "otherproj" } else { "proj-a" }, true);
            }
            for id in ["lstjob04", "lstjob05"] {
                seed_list_job(state, id, "proj-a", false);
            }
        });

        // No status key: old behaviour -- every job (all 5).
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            5
        );

        // ?status=done keeps only the done jobs.
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs?status=done"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            3
        );

        // ?status=done,failed (one comma-joined value) -- both sets.
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs?status=done%2Cfailed"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            5
        );

        // ?status=done&status=failed (repeated keys) -- the shape a
        // `Query<ListArgs>` extractor cannot fold.
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs?status=done&status=failed"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            5
        );

        // ?status=failed alone keeps only the failed jobs.
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs?status=failed"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            2
        );

        // ?project ANDs with ?status: the 2 done jobs in proj-a (lstjob01 is
        // in otherproj), the 2 failed excluded.
        let res = router
            .clone()
            .oneshot(get_request("/api/v1/jobs?project=proj-a&status=done"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        assert_eq!(
            list_count(&serde_json::from_str(&body_string(res.into_body()).await).unwrap()),
            2
        );
    }

    #[tokio::test]
    async fn test_list_status_query_unknown_is_400() {
        let tmp = tempfile::tempdir().unwrap();
        let router = list_router_with(&tmp, &|state| {
            seed_list_job(state, "lstjob01", "proj-a", true);
        });
        let res = router
            .oneshot(get_request("/api/v1/jobs?status=bogus"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(
            value["error"]
                .as_str()
                .unwrap()
                .contains("unknown status 'bogus'"),
            "error body: {value}"
        );
    }

    #[tokio::test]
    async fn test_list_bad_query_is_400_with_parse_error() {
        // Route-level: a malformed list query is a 400 with the parse message
        // (the job list is never even read).
        let res = test_router()
            .oneshot(get_request("/api/v1/jobs?status=%ZZ"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(
            value["error"]
                .as_str()
                .unwrap()
                .contains("percent-encoding"),
            "error body: {value}"
        );
    }

    #[tokio::test]
    async fn test_diff_bad_query_is_400_with_parse_error() {
        // Route-level: a malformed diff query is a 400 with the parse message,
        // not a silent default-args diff. (The job is never even resolved.)
        let res = test_router()
            .oneshot(get_request("/api/v1/jobs/some-job/diff?only=%ZZ"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(
            value["error"]
                .as_str()
                .unwrap()
                .contains("percent-encoding"),
            "error body: {value}"
        );
    }

    // -- error mapping -------------------------------------------------------
    //
    // Parity test: for every error the old `status_for_error`/
    // `VALIDATION_MARKERS` classified by TEXT, the equivalent TYPED error the
    // core now produces yields the SAME HTTP status (and a stable `code`).
    // Each row reconstructs the exact `anyhow::Error` the originating site
    // builds today, runs it through `error_to_response`, and asserts the
    // legacy status. The `expected_code` column pins the stable code.

    /// Builds a typed `anyhow::Error` (the same shape the originating core
    /// site builds) and asserts it maps to `status` with code `code`, and that
    /// the `error` field of the body is the untouched message.
    fn assert_typed(
        code: &'static str,
        kind: crate::core::error::ErrorKind,
        msg: &str,
        status: u16,
    ) {
        let err: anyhow::Error = match kind {
            crate::core::error::ErrorKind::NotFound => {
                crate::core::error::AgentRunError::not_found(code, msg).into()
            }
            crate::core::error::ErrorKind::Conflict => {
                crate::core::error::AgentRunError::conflict(code, msg).into()
            }
            crate::core::error::ErrorKind::Invalid => {
                crate::core::error::AgentRunError::invalid(code, msg).into()
            }
            crate::core::error::ErrorKind::Internal => {
                crate::core::error::AgentRunError::internal(code, msg).into()
            }
            crate::core::error::ErrorKind::Forbidden => {
                crate::core::error::AgentRunError::forbidden(code, msg).into()
            }
            crate::core::error::ErrorKind::TooManyRequests => {
                crate::core::error::AgentRunError::quota_denied(msg).into()
            }
        };
        let res = error_to_response(err);
        assert_eq!(res.status().as_u16(), status, "status for '{code}'");
    }

    /// Asserts an UNTYPED error (no `AgentRunError` in the chain) maps to 500
    /// with code "internal" and the message preserved verbatim.
    fn assert_untyped(msg: &str) {
        let message = msg.to_string();
        let res = error_to_response(anyhow::anyhow!("{}", message));
        assert_eq!(res.status().as_u16(), 500, "untyped '{msg}' must stay 500");
    }

    #[test]
    fn test_error_status_mapping_parity() {
        use crate::core::error::ErrorKind;
        // Every row = a message the OLD status_for_error/VALIDATION_MARKERS
        // classified by text. The right-hand side is the TYPED error the core
        // now produces for it; the assertion is that it lands on the SAME
        // legacy status (404/409/400/500).
        // ---- 404 (NotFound) ----
        assert_typed(
            "job_not_found",
            ErrorKind::NotFound,
            "No such job found: 'abc' (no job record in /x/state.sqlite)",
            404,
        );
        assert_typed(
            "log_not_found",
            ErrorKind::NotFound,
            "No log file found for job 'abc' at /x/log.txt (the job may have terminated before logging started, or the log was purged)",
            404,
        );
        assert_typed(
            "auth_not_in_progress",
            ErrorKind::NotFound,
            "no authentication is in progress on this server",
            404,
        );
        // ---- 409 (Conflict) ----
        assert_typed(
            "auth_in_progress",
            ErrorKind::Conflict,
            "authentication is already in progress on this server",
            409,
        );
        // ---- 403 (Forbidden) ----
        assert_typed(
            "remote_control_disabled",
            ErrorKind::Forbidden,
            "remote control is disabled on the server (set AGENT_RUN_REMOTE_CONTROL=1 or true to enable)",
            403,
        );
        // ---- 400 (Invalid / validation refusals) ----
        assert_typed(
            "job_id_ambiguous",
            ErrorKind::Invalid,
            "Job ID prefix 'abc' is ambiguous; matches: ab1, ab2",
            400,
        );
        assert_typed(
            "parallel_limit",
            ErrorKind::Invalid,
            "Cannot start new job: 3 job(s) are already running, which reaches the max-parallel limit of 3. Running jobs: a, b, c. Wait for jobs to finish ('kubeadp-cli job wait <id>'), or raise the limit (--max-parallel / AGENT_RUN_MAX_PARALLEL / max_parallel in config.toml).",
            400,
        );
        assert_typed(
            "job_running",
            ErrorKind::Invalid,
            "Cannot retry job 'x': job is currently running (PID 123). Terminate it first using 'kubeadp-cli job kill x'.",
            400,
        );
        assert_typed(
            "job_running",
            ErrorKind::Invalid,
            "Job 'x' is still running (PID 123). Use 'kubeadp-cli job wait x' or 'kubeadp-cli job tail x' first.",
            400,
        );
        assert_typed(
            "selection_matched_nothing",
            ErrorKind::Invalid,
            "Nothing to commit: the selection matched no changes in wt (check the --only/--exclude paths against `kubeadp-cli job diff x --stat`)",
            400,
        );
        assert_typed(
            "discard_no_paths",
            ErrorKind::Invalid,
            "Refusing to discard: discard needs at least one path (got none)",
            400,
        );
        assert_typed(
            "worktree_not_found",
            ErrorKind::Invalid,
            "Worktree directory for job 'x' does not exist at /workspace/r/.agent-jobs/x",
            400,
        );
        assert_typed(
            "invalid_duration",
            ErrorKind::Invalid,
            "Invalid duration format '14q'. Expected e.g. '14d', '48h', or number of days.",
            400,
        );
        assert_typed(
            "prompt_empty",
            ErrorKind::Invalid,
            "Prompt cannot be empty",
            400,
        );
        // ---- 500 (untyped): unexpected I/O/spawn/DB + misconfiguration ----
        assert_untyped("Failed to read log file at /x");
        assert_untyped("Configured agy binary does not exist at '/usr/local/libexec/agy'");
        assert_untyped("database is locked");
        assert_untyped(
            "Failed to spawn executable (check that the binary exists and is executable, or check configured path)",
        );
    }

    // The typed code carried in the JSON body (checked alongside the status).
    #[tokio::test]
    async fn test_error_body_carries_typed_code() {
        let res = error_to_response(crate_err_not_found(
            "job_not_found",
            "No such job found: 'abc' (no job record in /x/state.sqlite)",
        ));
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "job_not_found");
        // The server-side state path must never leak into the client body.
        assert_eq!(value["error"], "No such job found: 'abc'");
        assert!(!value["error"].as_str().unwrap().contains('/'));

        let res = error_to_response(crate_err_conflict(
            "auth_in_progress",
            "authentication is already in progress on this server",
        ));
        assert_eq!(res.status(), StatusCode::CONFLICT);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "auth_in_progress");
        assert_eq!(
            value["error"],
            "authentication is already in progress on this server"
        );

        let res = error_to_response(crate_err_invalid("prompt_empty", "Prompt cannot be empty"));
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "prompt_empty");
        assert_eq!(value["error"], "Prompt cannot be empty");

        // Untyped errors fall back to code "internal" with a 500.
        let res = error_to_response(anyhow::anyhow!("database is locked"));
        assert_eq!(res.status(), StatusCode::INTERNAL_SERVER_ERROR);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "internal");
        assert_eq!(value["error"], "database is locked");
    }

    fn crate_err_not_found(code: &'static str, msg: &str) -> anyhow::Error {
        crate::core::error::AgentRunError::not_found(code, msg).into()
    }
    fn crate_err_conflict(code: &'static str, msg: &str) -> anyhow::Error {
        crate::core::error::AgentRunError::conflict(code, msg).into()
    }
    fn crate_err_invalid(code: &'static str, msg: &str) -> anyhow::Error {
        crate::core::error::AgentRunError::invalid(code, msg).into()
    }

    // -- patch materialization ------------------------------------------------

    #[test]
    fn test_patch_materialization_unique_and_removable() {
        let temp = tempfile::tempdir().expect("tempdir");
        let config = Config {
            state_root: temp.path().join("state"),
            ..Default::default()
        };

        let p1 = materialize_patch(&config, "patch one").expect("materialize 1");
        let p2 = materialize_patch(&config, "patch two").expect("materialize 2");
        assert_ne!(p1, p2, "consecutive patches must get unique names");
        assert!(
            p1.starts_with(&config.state_root),
            "patch must land under state_root"
        );
        assert_eq!(
            std::fs::read_to_string(&p1).expect("read"),
            "patch one",
            "content must round-trip verbatim"
        );

        // The start handler deletes the temp file after run returns (the
        // cleanup path itself is exercised end-to-end); simulate it here.
        std::fs::remove_file(&p1).expect("remove");
        assert!(!p1.exists());
        std::fs::remove_file(&p2).expect("remove 2");
    }

    // -- auth routes (fake antigravity scripts; per-test temp homes) --------

    fn auth_test_config(tmp: &std::path::Path, antigravity: &std::path::Path) -> Arc<Config> {
        Arc::new(Config {
            workspace_root: tmp.join("ws"),
            state_root: tmp.join("state"),
            home: tmp.join("home"),
            antigravity_path: antigravity.to_path_buf(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        })
    }

    fn fast_auth_manager() -> Arc<AuthManager> {
        Arc::new(AuthManager::with_timeouts(
            std::time::Duration::from_secs(5),
            std::time::Duration::from_secs(5),
        ))
    }

    fn json_lines(value: &Value, key: &str) -> Vec<String> {
        value[key]
            .as_array()
            .expect("line array")
            .iter()
            .map(|v| v.as_str().expect("line").to_string())
            .collect()
    }

    /// Fake `antigravity` for the happy-path auth flow: banner + OAuth URL + paste
    /// prompt, reads one line (the code) from stdin, prints the success
    /// markers, writes the three credential files into its own
    /// `$HOME/.gemini` (antigravity owns its credentials), then keeps running
    /// briefly (like the real antigravity's post-exchange `--print` prompt)
    /// before exiting 0.
    fn write_fake_antigravity_success(path: &std::path::Path) {
        let script = "#!/bin/sh\necho 'Opening the browser for authentication...'\necho 'Please visit https://antigravity.google/auth?session=fake123 and sign in'\necho 'After authenticating, copy the code displayed in the browser and paste it below:'\nread code\necho 'Completing authentication...'\necho 'authentication completed successfully'\nmkdir -p \"$HOME/.gemini/antigravity-cli\"\nprintf '{\"refresh_token\":\"rt-fake\",\"access_token\":\"at-fake\"}' > \"$HOME/.gemini/oauth_creds.json\"\nprintf '[{\"email\":\"dev@example.com\"}]' > \"$HOME/.gemini/google_accounts.json\"\nprintf 'token-fake-bytes' > \"$HOME/.gemini/antigravity-cli/antigravity-oauth-token\"\nsleep 0.2\nexit 0\n";
        crate::core::spawn::write_executable_script(path, script).unwrap();
    }

    /// Fake `antigravity` that prints the URL, reads the code, prints an error, and
    /// exits 1.
    fn write_fake_antigravity_failure(path: &std::path::Path) {
        let script = "#!/bin/sh\necho 'Please visit https://antigravity.google/auth?session=fail123 and sign in'\nread code\necho 'ERROR: the code was rejected'\nexit 1\n";
        crate::core::spawn::write_executable_script(path, script).unwrap();
    }

    /// Fake `antigravity` that only sleeps (never prints a URL) and records its
    /// own PID first (the tests assert the kill actually reached it).
    fn write_fake_antigravity_sleeper(path: &std::path::Path, pid_file: &std::path::Path) {
        let script = format!("#!/bin/sh\necho $$ > {}\nsleep 30\n", pid_file.display());
        crate::core::spawn::write_executable_script(path, &script).unwrap();
    }

    /// Fake `antigravity` that prints the URL, records its PID, and sleeps
    /// (ignoring stdin) -- the in-progress conflict / code-timeout paths.
    fn write_fake_antigravity_url_sleeper(path: &std::path::Path, pid_file: &std::path::Path) {
        let script = format!(
            "#!/bin/sh\necho 'Please visit https://antigravity.google/auth?session=sleep123 and sign in'\necho $$ > {}\nsleep 30\n",
            pid_file.display()
        );
        crate::core::spawn::write_executable_script(path, &script).unwrap();
    }

    /// Polls until `path` exists and is non-empty (the fake antigravity writes
    /// asynchronously and its writes may land after the flow call
    /// returned), up to 10 s in 25 ms steps.
    fn wait_for_file(path: &std::path::Path) -> String {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        loop {
            if let Ok(content) = std::fs::read_to_string(path) {
                if !content.is_empty() {
                    return content.trim().to_string();
                }
            }
            assert!(
                std::time::Instant::now() < deadline,
                "file {} never appeared (or stayed empty) within 10 s: the async antigravity write did not land",
                path.display()
            );
            std::thread::sleep(std::time::Duration::from_millis(25));
        }
    }

    /// Like `wait_for_file`, but additionally requires the file to be
    /// exactly `expected_len` bytes (the token blob is `printf`ed in one
    /// shot, so its final size is known): a partially written file must
    /// not be treated as complete.
    fn wait_for_token_file(path: &std::path::Path, expected_len: usize) {
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        loop {
            if let Ok(len) = std::fs::metadata(path).map(|m| m.len() as usize) {
                if len != 0 && len == expected_len {
                    return;
                }
            }
            assert!(
                std::time::Instant::now() < deadline,
                "token file {} did not reach {} bytes in time (async antigravity write race)",
                path.display(),
                expected_len
            );
            std::thread::sleep(std::time::Duration::from_millis(25));
        }
    }

    fn wait_for_pid_gone(pid: i32) {
        let proc = std::path::Path::new("/proc").join(pid.to_string());
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while proc.exists() {
            assert!(
                std::time::Instant::now() < deadline,
                "child {pid} still alive after the kill"
            );
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
    }

    #[test]
    fn test_auth_status_reflects_home_credentials() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap(); // empty: no server creds

        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_success(&antigravity);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            // Unauthenticated home -> false.
            let res = app
                .clone()
                .oneshot(get_request("/api/v1/auth/status"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["data"]["authenticated"], false);

            // Valid credentials in the home -> true.
            std::fs::create_dir_all(home.join(".gemini")).unwrap();
            std::fs::write(
                home.join(".gemini").join("oauth_creds.json"),
                r#"{"refresh_token":"rt"}"#,
            )
            .unwrap();
            let res = app
                .oneshot(get_request("/api/v1/auth/status"))
                .await
                .unwrap();
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["data"]["authenticated"], true);
        });
    }

    #[test]
    fn test_auth_already_authenticated_noop() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(home.join(".gemini")).unwrap();
        std::fs::write(
            home.join(".gemini").join("oauth_creds.json"),
            r#"{"refresh_token":"rt"}"#,
        )
        .unwrap();

        // A sleeper antigravity proves no child is spawned on the no-op path.
        let pid_file = tmp.path().join("never.pid");
        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_sleeper(&antigravity, &pid_file);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            let res = app
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["exit_code"], 0);
            assert_eq!(
                json_lines(&value, "stdout_lines"),
                vec!["Already authenticated (valid credentials found).".to_string()]
            );
            assert_eq!(value["data"]["authenticated"], true);
            assert!(value["data"].get("oauth_url").is_none());
            assert!(!pid_file.exists(), "no antigravity spawn on the no-op path");
            assert!(
                !tmp.path().join("state").exists(),
                "no state dir created on the no-op path"
            );
        });
    }

    #[test]
    fn test_auth_full_flow_no_credential_bytes_on_wire() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap(); // empty: no server creds

        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_success(&antigravity);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            // 1. Start: OAuth URL (+ the URL line verbatim), no session
            //    id, no credential bytes.
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let start_body = body_string(res.into_body()).await;
            let value: Value = serde_json::from_str(&start_body).unwrap();
            assert_eq!(value["exit_code"], 0);
            assert_eq!(value["data"]["authenticated"], false);
            assert_eq!(
                value["data"]["oauth_url"],
                "https://antigravity.google/auth?session=fake123"
            );
            assert!(
                value["data"].get("session_id").is_none(),
                "no session ids anymore"
            );
            assert!(
                value["data"].get("files").is_none(),
                "no credential files on the wire"
            );
            assert!(json_lines(&value, "stdout_lines")
                .iter()
                .any(|l| l.contains("https://antigravity.google/auth?session=fake123")));

            // 2. Relay the code to the fixed path: success confirmation.
            let res = app
                .clone()
                .oneshot(post_json_request(
                    "/api/v1/auth/code",
                    r#"{"code":"ABC123"}"#,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["exit_code"], 0);
            assert_eq!(value["data"]["authenticated"], true);
            assert!(json_lines(&value, "stdout_lines")
                .iter()
                .any(|l| l.contains("authentication completed successfully")));

            // 3. antigravity wrote its own credentials into the server's home;
            //    neither response carried the credential bytes. The child
            //    wrote them asynchronously (the flow call can return
            //    before the writes land), so wait for each file to be
            //    present and complete before asserting its content.
            let gemini = home.join(".gemini");
            let creds = gemini.join("oauth_creds.json");
            let _ = wait_for_file(&creds);
            assert_eq!(
                std::fs::read_to_string(&creds).unwrap(),
                r#"{"refresh_token":"rt-fake","access_token":"at-fake"}"#
            );
            let accounts = gemini.join("google_accounts.json");
            let _ = wait_for_file(&accounts);
            assert_eq!(
                std::fs::read_to_string(&accounts).unwrap(),
                r#"[{"email":"dev@example.com"}]"#
            );
            let token = gemini
                .join("antigravity-cli")
                .join("antigravity-oauth-token");
            // `printf 'token-fake-bytes'` is exactly 16 bytes: wait for the
            // final size so a partial write is never asserted on.
            wait_for_token_file(&token, 16);
            assert_eq!(std::fs::read(&token).unwrap(), b"token-fake-bytes");
            assert!(
                !start_body.contains("rt-fake") && !start_body.contains("token-fake-bytes"),
                "credential bytes must not cross the wire"
            );

            // 4. The flow only re-runs when the credentials go away:
            //    the home is authenticated now.
            let res = app
                .clone()
                .oneshot(get_request("/api/v1/auth/status"))
                .await
                .unwrap();
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["data"]["authenticated"], true);

            // 5. A second submit (no flow in progress) -> 404.
            let res = app
                .oneshot(post_json_request(
                    "/api/v1/auth/code",
                    r#"{"code":"AGAIN"}"#,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NOT_FOUND);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(
                value["error"],
                "no authentication is in progress on this server"
            );
        });
    }

    #[test]
    fn test_auth_second_start_is_409_conflict() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        let pid_file = tmp.path().join("sleeper.pid");
        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_url_sleeper(&antigravity, &pid_file);
        let auth = Arc::new(AuthManager::with_timeouts(
            std::time::Duration::from_secs(5),
            std::time::Duration::from_millis(500),
        ));
        let app = router(auth_test_config(tmp.path(), &antigravity), auth);

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            // First start parks the child (URL captured, waiting for the
            // code the user would have gotten from the URL).
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);

            // Second start while the flow is in progress -> 409.
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::CONFLICT);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(
                value["error"],
                "authentication is already in progress on this server"
            );

            // End the flow: the sleeper ignores the code, so the code
            // deadline kills the parked child (reaped before the test
            // ends).
            let res = app
                .oneshot(post_json_request("/api/v1/auth/code", r#"{"code":"late"}"#))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::INTERNAL_SERVER_ERROR);
        });
        let pid: i32 = wait_for_file(&pid_file).parse().unwrap();
        wait_for_pid_gone(pid);
    }

    #[tokio::test]
    async fn test_auth_submit_without_flow_is_404() {
        let tmp = tempfile::tempdir().unwrap();
        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_success(&antigravity);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );
        let res = app
            .oneshot(post_json_request("/api/v1/auth/code", r#"{"code":"ABC"}"#))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(
            value["error"],
            "no authentication is in progress on this server"
        );
    }

    #[test]
    fn test_auth_failure_exit_one_is_500_with_output() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_failure(&antigravity);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);

            let res = app
                .oneshot(post_json_request(
                    "/api/v1/auth/code",
                    r#"{"code":"WRONG"}"#,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::INTERNAL_SERVER_ERROR);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            let error = value["error"].as_str().unwrap().to_string();
            assert!(error.contains("exited with code 1"), "unexpected: {error}");
            assert!(
                error.contains("ERROR: the code was rejected"),
                "antigravity's output must be surfaced: {error}"
            );
        });
    }

    #[test]
    fn test_auth_url_timeout_is_server_error() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        // Fake antigravity that never prints a URL.
        let antigravity = tmp.path().join("fake-antigravity");
        crate::core::spawn::write_executable_script(&antigravity, "#!/bin/sh\nsleep 30\n").unwrap();
        let auth = Arc::new(AuthManager::with_timeouts(
            std::time::Duration::from_millis(500),
            std::time::Duration::from_secs(5),
        ));
        let app = router(auth_test_config(tmp.path(), &antigravity), auth);

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            let res = app
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::INTERNAL_SERVER_ERROR);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert!(value["error"]
                .as_str()
                .unwrap()
                .contains("timed out waiting for the OAuth URL"));
        });
    }

    #[tokio::test]
    async fn test_auth_cancel_without_flow_is_404() {
        let tmp = tempfile::tempdir().unwrap();
        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_success(&antigravity);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );
        let res = app
            .oneshot(post_json_request("/api/v1/auth/cancel", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(
            value["error"],
            "no authentication is in progress on this server"
        );
    }

    #[test]
    fn test_auth_cancel_parked_flow_is_200_and_frees_the_slot() {
        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        let pid_file = tmp.path().join("sleeper.pid");
        let antigravity = tmp.path().join("fake-antigravity");
        write_fake_antigravity_url_sleeper(&antigravity, &pid_file);
        let app = router(
            auth_test_config(tmp.path(), &antigravity),
            fast_auth_manager(),
        );

        tokio::runtime::Runtime::new().unwrap().block_on(async {
            // Park a flow.
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);

            // Cancel it.
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/auth/cancel", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(value["data"]["cancelled"], true);

            // The slot is free: cancel again -> 404 with the exact
            // no-flow error text.
            let res = app
                .oneshot(post_json_request("/api/v1/auth/cancel", "{}"))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NOT_FOUND);
            let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(
                value["error"],
                "no authentication is in progress on this server"
            );
        });
        let pid: i32 = wait_for_file(&pid_file).parse().unwrap();
        wait_for_pid_gone(pid); // the parked child was killed
    }

    #[test]
    fn parse_export_query_folds_repeatable_keys_and_defaults() {
        // Absent query: patch, no selection, no commit, no override.
        let q = parse_export_query(None).unwrap();
        assert_eq!(q.format, "patch");
        assert!(q.message.is_none());
        assert!(q.only.is_empty());
        assert!(q.exclude.is_empty());
        assert!(!q.allow_large);

        // Full query: repeated only/exclude, tar format, message, allow_large.
        let q = parse_export_query(Some(
            "format=tar&message=fix%20it&only=a.txt&only=b/c.txt&exclude=x.log&allow_large=true",
        ))
        .unwrap();
        assert_eq!(q.format, "tar");
        assert_eq!(q.message.as_deref(), Some("fix it"));
        assert_eq!(q.only, vec!["a.txt", "b/c.txt"]);
        assert_eq!(q.exclude, vec!["x.log"]);
        assert!(q.allow_large);

        // An empty `message=` key still means "commit" (a derived message).
        let q = parse_export_query(Some("message=")).unwrap();
        assert_eq!(q.message.as_deref(), Some(""));

        // A malformed percent-encoding is an error, never a silent default.
        assert!(parse_export_query(Some("only=a%Zb")).is_err());

        // Unknown keys are ignored.
        let q = parse_export_query(Some("format=tar&bogus=1")).unwrap();
        assert_eq!(q.format, "tar");
        assert!(!q.allow_large);
    }

    // -------------------------------------------------------------------
    // GET /api/v1/capabilities (E1): behind the same bearer layer as
    // every other /api/v1 route; serves the engine capability tables.
    // -------------------------------------------------------------------

    /// A capability router with one registered no-op engine ("testcfg") so
    /// the endpoint reports a real table, not just the empty list.
    #[cfg(feature = "engine")]
    fn capabilities_router(engines: std::sync::Arc<crate::engine::EngineRegistry>) -> Router {
        obs::add_observability(
            crate::server::router_with_engines(
                Arc::new(Config::default()),
                Arc::new(AuthManager::new()),
                RemoteControlState::default(),
                engines,
            ),
            auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    #[cfg(feature = "engine")]
    fn test_noop_engine(id: &'static str) -> std::sync::Arc<dyn crate::engine::Engine> {
        use crate::engine::capability::CapabilityTable;
        use crate::engine::{
            Engine, EngineCtx, EngineError, JobSpec, Run, RunId, SessionSpec, Transport,
        };
        struct TestCfgEngine {
            id: &'static str,
            capabilities: CapabilityTable,
        }
        #[::async_trait::async_trait]
        impl Engine for TestCfgEngine {
            fn id(&self) -> String {
                self.id.to_string()
            }
            async fn start_job(
                &self,
                _spec: JobSpec,
                _ctx: &mut dyn EngineCtx,
            ) -> Result<RunId, EngineError> {
                Ok("cfg-job".to_string())
            }
            async fn resume_job(&self, _run: &Run, _prompt: &str) -> Result<(), EngineError> {
                Ok(())
            }
            async fn job_status(&self, run: &Run) -> Result<crate::engine::RunStatus, EngineError> {
                Ok(run.status)
            }
            async fn start_session(
                &self,
                _spec: SessionSpec,
                _ctx: &mut dyn EngineCtx,
            ) -> Result<RunId, EngineError> {
                Ok("cfg-session".to_string())
            }
            async fn send_message(&self, _run: &Run, _text: &str) -> Result<(), EngineError> {
                Ok(())
            }
            async fn stop_session(&self, _run: &Run, _restart: bool) -> Result<(), EngineError> {
                Ok(())
            }
            fn job_command(
                &self,
                job: &JobMetadata,
                _turn: crate::engine::TurnInput<'_>,
            ) -> Result<crate::engine::LaunchPlan, EngineError> {
                Ok(crate::engine::LaunchPlan {
                    program: PathBuf::from("/bin/true"),
                    args: vec![job.job_id.clone()],
                    env: Vec::new(),
                    stdin: crate::engine::StdinMode::Null,
                    pty: false,
                })
            }
            fn session_command(
                &self,
                session: &crate::engine::SessionDef,
                _resume: crate::engine::ResumeMode,
            ) -> Result<crate::engine::LaunchPlan, EngineError> {
                Ok(crate::engine::LaunchPlan {
                    program: PathBuf::from("/bin/true"),
                    args: vec![session.name.clone()],
                    env: Vec::new(),
                    stdin: crate::engine::StdinMode::Null,
                    pty: true,
                })
            }
            fn classify_exit(
                &self,
                exit: crate::engine::run::ExitInfo,
                _log_tail: &[u8],
            ) -> crate::core::job::JobStatus {
                match exit.code {
                    Some(0) => crate::core::job::JobStatus::Done,
                    _ => crate::core::job::JobStatus::Failed,
                }
            }
            fn conversation_id(&self, job: &JobMetadata) -> Option<crate::engine::ContextId> {
                job.conversation_id.clone()
            }
            fn capabilities(&self) -> CapabilityTable {
                self.capabilities.clone()
            }
        }
        let table = if id == "testcfg" {
            CapabilityTable::builder("testcfg")
                .transport(Transport::StreamJson)
                .native(&["job.start", "job.status", "session.start", "session.stop"])
                .build()
        } else {
            CapabilityTable::builder(id).build()
        };
        std::sync::Arc::new(TestCfgEngine {
            id,
            capabilities: table,
        }) as std::sync::Arc<dyn Engine>
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_capabilities_returns_200_with_tables() {
        let mut registry = crate::engine::EngineRegistry::new();
        registry.register(test_noop_engine("testcfg"));
        let app = capabilities_router(std::sync::Arc::new(registry));
        let res = app
            .oneshot(get_request("/api/v1/capabilities"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert!(value["capabilities"].is_array());
        let list = value["capabilities"].as_array().unwrap();
        assert_eq!(list.len(), 1);
        assert_eq!(list[0]["engine"], "testcfg");
        assert_eq!(list[0]["transport"], "stream_json");
        assert_eq!(list[0]["endpoints"]["job.start"], "native");
        assert_eq!(list[0]["endpoints"]["fork"], "unsupported");
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_capabilities_empty_registry_returns_empty_list() {
        let reg = std::sync::Arc::new(crate::engine::EngineRegistry::new());
        let app = capabilities_router(reg);
        let res = app
            .oneshot(get_request("/api/v1/capabilities"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["capabilities"].as_array().unwrap().len(), 0);
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_models_and_remote_control_engine_aware() {
        struct FakeEngineWithModels {
            id: &'static str,
            models: Vec<(String, String)>,
            rc: bool,
        }
        #[async_trait::async_trait]
        impl crate::engine::Engine for FakeEngineWithModels {
            fn id(&self) -> crate::engine::run::EngineId {
                self.id.into()
            }
            async fn start_job(
                &self,
                _: crate::engine::JobSpec,
                _: &mut dyn crate::engine::EngineCtx,
            ) -> Result<crate::engine::run::RunId, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn resume_job(
                &self,
                _: &crate::engine::run::Run,
                _: &str,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn job_status(
                &self,
                _: &crate::engine::run::Run,
            ) -> Result<crate::engine::run::RunStatus, crate::engine::errors::EngineError>
            {
                unimplemented!()
            }
            async fn start_session(
                &self,
                _: crate::engine::SessionSpec,
                _: &mut dyn crate::engine::EngineCtx,
            ) -> Result<crate::engine::run::RunId, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn send_message(
                &self,
                _: &crate::engine::run::Run,
                _: &str,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn stop_session(
                &self,
                _: &crate::engine::run::Run,
                _: bool,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn job_command(
                &self,
                _: &crate::core::job::JobMetadata,
                _: crate::engine::TurnInput<'_>,
            ) -> Result<crate::engine::LaunchPlan, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn session_command(
                &self,
                _: &crate::engine::SessionDef,
                _: crate::engine::ResumeMode,
            ) -> Result<crate::engine::LaunchPlan, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn classify_exit(
                &self,
                _: crate::engine::ExitInfo,
                _: &[u8],
            ) -> crate::core::job::JobStatus {
                unimplemented!()
            }
            fn conversation_id(
                &self,
                _: &crate::core::job::JobMetadata,
            ) -> Option<crate::engine::ContextId> {
                None
            }
            fn capabilities(&self) -> crate::engine::capability::CapabilityTable {
                crate::engine::capability::CapabilityTable::builder(self.id).build()
            }
            fn list_models(
                &self,
                _: &Config,
            ) -> Result<Vec<(String, String)>, crate::engine::errors::EngineError> {
                Ok(self.models.clone())
            }
            fn supports_remote_control(&self) -> bool {
                self.rc
            }
        }

        let mut reg = crate::engine::EngineRegistry::new();
        reg.register(std::sync::Arc::new(FakeEngineWithModels {
            id: "opencode",
            models: vec![("vllm/qwen-3-8-27b".to_string(), "Qwen 3.8 27B".to_string())],
            rc: false,
        }));
        let config = Config {
            default_engine: Some("opencode".to_string()),
            ..Default::default()
        };
        let app = crate::server::router_with_engines(
            Arc::new(config),
            Arc::new(AuthManager::new()),
            RemoteControlState::default(),
            Arc::new(reg),
        );

        let models_res = app
            .clone()
            .oneshot(get_request("/api/v1/models"))
            .await
            .unwrap();
        assert_eq!(models_res.status(), StatusCode::OK);
        let models_val: Value =
            serde_json::from_str(&body_string(models_res.into_body()).await).unwrap();
        assert_eq!(models_val["data"]["models"][0]["id"], "vllm/qwen-3-8-27b");
        assert_eq!(models_val["data"]["models"][0]["label"], "Qwen 3.8 27B");

        let rc_res = app
            .oneshot(get_request("/api/v1/remote-control/status"))
            .await
            .unwrap();
        assert_eq!(rc_res.status(), StatusCode::NOT_IMPLEMENTED);
        let rc_val: Value = serde_json::from_str(&body_string(rc_res.into_body()).await).unwrap();
        assert_eq!(rc_val["code"], "unsupported");
        assert_eq!(
            rc_val["error"],
            "remote control is not supported by engine opencode"
        );
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_auth_gated_per_engine() {
        struct FakeNoAuthEngine {
            id: &'static str,
        }
        #[async_trait::async_trait]
        impl crate::engine::Engine for FakeNoAuthEngine {
            fn id(&self) -> crate::engine::run::EngineId {
                self.id.into()
            }
            async fn start_job(
                &self,
                _: crate::engine::JobSpec,
                _: &mut dyn crate::engine::EngineCtx,
            ) -> Result<crate::engine::run::RunId, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn resume_job(
                &self,
                _: &crate::engine::run::Run,
                _: &str,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn job_status(
                &self,
                _: &crate::engine::run::Run,
            ) -> Result<crate::engine::run::RunStatus, crate::engine::errors::EngineError>
            {
                unimplemented!()
            }
            async fn start_session(
                &self,
                _: crate::engine::SessionSpec,
                _: &mut dyn crate::engine::EngineCtx,
            ) -> Result<crate::engine::run::RunId, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn send_message(
                &self,
                _: &crate::engine::run::Run,
                _: &str,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            async fn stop_session(
                &self,
                _: &crate::engine::run::Run,
                _: bool,
            ) -> Result<(), crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn job_command(
                &self,
                _: &crate::core::job::JobMetadata,
                _: crate::engine::TurnInput<'_>,
            ) -> Result<crate::engine::LaunchPlan, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn session_command(
                &self,
                _: &crate::engine::SessionDef,
                _: crate::engine::ResumeMode,
            ) -> Result<crate::engine::LaunchPlan, crate::engine::errors::EngineError> {
                unimplemented!()
            }
            fn classify_exit(
                &self,
                _: crate::engine::ExitInfo,
                _: &[u8],
            ) -> crate::core::job::JobStatus {
                unimplemented!()
            }
            fn conversation_id(
                &self,
                _: &crate::core::job::JobMetadata,
            ) -> Option<crate::engine::ContextId> {
                None
            }
            fn capabilities(&self) -> crate::engine::capability::CapabilityTable {
                crate::engine::capability::CapabilityTable::builder(self.id).build()
            }
        }

        // An engine that does not opt into the auth surface: every /auth*
        // endpoint answers 501 `{"code":"unsupported"}`.
        let mut reg = crate::engine::EngineRegistry::new();
        reg.register(std::sync::Arc::new(FakeNoAuthEngine { id: "opencode" }));
        let config = Config {
            default_engine: Some("opencode".to_string()),
            ..Default::default()
        };
        let app = crate::server::router_with_engines(
            Arc::new(config),
            Arc::new(AuthManager::new()),
            RemoteControlState::default(),
            Arc::new(reg),
        );

        for path in ["/api/v1/auth/status", "/api/v1/auth/methods"] {
            let res = app.clone().oneshot(get_request(path)).await.unwrap();
            assert_eq!(res.status(), StatusCode::NOT_IMPLEMENTED, "path {path}");
            let val: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(val["code"], "unsupported", "path {path}");
        }

        for path in ["/api/v1/auth", "/api/v1/auth/code", "/api/v1/auth/cancel"] {
            let body = if path == "/api/v1/auth/code" {
                "{\"code\":\"abc\"}"
            } else {
                "{}"
            };
            let request = post_json_request(path, body);
            let res = app.clone().oneshot(request).await.unwrap();
            assert_eq!(res.status(), StatusCode::NOT_IMPLEMENTED, "path {path}");
            let val: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
            assert_eq!(val["code"], "unsupported", "path {path}");
        }
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_capabilities_requires_token_when_configured() {
        // /capabilities is registered inside the /api/v1 sub-router, so it is
        // behind the same bearer layer as /jobs and /info: 401 without the
        // token, 200 with it.
        let reg = std::sync::Arc::new(crate::engine::EngineRegistry::new());
        let app = obs::add_observability(
            crate::server::router_with_engines(
                Arc::new(Config::default()),
                Arc::new(AuthManager::new()),
                RemoteControlState::default(),
                reg,
            ),
            auth::AuthState::token("sekret-token".to_string()),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        );
        let res = app
            .clone()
            .oneshot(get_request("/api/v1/capabilities"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::UNAUTHORIZED);
        let res = app
            .oneshot(get_request_auth("/api/v1/capabilities", "sekret-token"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_capabilities_worker_router_omits_session_features() {
        let reg = std::sync::Arc::new(crate::engine::EngineRegistry::new());
        let app = capabilities_router(reg);
        let res = app
            .oneshot(get_request("/api/v1/capabilities"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        let features = value["features"].as_array().unwrap();
        assert!(features.iter().any(|v| v == "quota.v2"));
        assert!(!features.iter().any(|v| v == "sessions.apply"));
        assert!(!features.iter().any(|v| v == "session.attach"));
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_capabilities_orchestrator_router_includes_session_features() {
        let reg = std::sync::Arc::new(crate::engine::EngineRegistry::new());
        let base = capabilities_router(reg);
        let st = Arc::new(std::sync::Mutex::new(
            crate::orchestrate::state::SupervisorState::new(0),
        ));
        let logs = Arc::new(crate::orchestrate::session_log::SessionLogs::new(10_000));
        let api_state = super::sessions::SessionsApiState::new(
            st,
            crate::orchestrate::session_control::SessionControlRegistry::new(),
            logs,
        );
        let app = super::router_with_sessions(base, Some(api_state));
        let res = app
            .oneshot(get_request("/api/v1/capabilities"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        let features = value["features"].as_array().unwrap();
        assert!(features.iter().any(|v| v == "quota.v2"));
        assert!(features.iter().any(|v| v == "sessions.apply"));
        assert!(features.iter().any(|v| v == "session.attach"));
    }

    #[tokio::test]
    async fn test_quota_fresh_false_is_cached_and_fresh_true_refreshes() {
        let dir = tempfile::tempdir().unwrap();
        let fake_antigravity = dir.path().join("fake-antigravity");
        let script = r#"#!/bin/sh
printf '%s\n' '{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t80%\t2026-10-05T17:45:53Z\n","duration_seconds":0,"num_turns":0,"usage":{}}'
"#;
        crate::core::spawn::write_executable_script(&fake_antigravity, script).unwrap();

        let mut cfg = Config {
            antigravity_path: fake_antigravity,
            state_root: dir.path().join("state"),
            workspace_root: dir.path().to_path_buf(),
            default_engine: Some("antigravity".to_string()),
            ..Default::default()
        };
        cfg.quota.account_key = format!("test-{}", std::process::id());

        let app = super::router_with_rc(
            Arc::new(cfg),
            Arc::new(crate::core::auth::AuthManager::new()),
            Default::default(),
        );

        // 1. fresh=false never invokes provider -> empty snapshots, refreshed=false
        let res = app
            .clone()
            .oneshot(get_request("/api/v1/quota?fresh=false"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let v: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(v["snapshots"].as_array().unwrap().len(), 0);
        assert_eq!(v["decision"]["refreshed"], false);

        // 2. fresh=true runs provider refresh -> populates snapshots, refreshed=true
        let res = app
            .oneshot(get_request("/api/v1/quota?fresh=true"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let v: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(v["snapshots"].as_array().unwrap().len(), 1);
        assert_eq!(v["snapshots"][0]["engine"], "antigravity");
        assert_eq!(v["decision"]["refreshed"], true);
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn engine_error_unsupported_maps_to_501_body_via_error_to_response() {
        // The error_to_response 501 arm (2.6): an EngineError in the
        // anyhow chain answers 501 {"error","code":"unsupported","engine"}.
        let err = anyhow::Error::new(crate::engine::EngineError::unsupported("testcfg", "fork"));
        let res = super::error_to_response(err);
        assert_eq!(res.status(), StatusCode::NOT_IMPLEMENTED);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unsupported");
        assert_eq!(value["engine"], "testcfg");
        assert!(
            value["error"].as_str().unwrap().contains("testcfg"),
            "501 body should name the engine: {value}"
        );
    }

    // -------------------------------------------------------------------
    // POST /api/v1/jobs engine field (E3): the antigravity engine is the job
    // default; "claude-code" answers 501 (a real engine this pod does not host);
    // any other name answers 400 unknown_engine (a selection error).
    // -------------------------------------------------------------------

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_start_job_claude_request_reaches_command_path() {
        // E5 cross-use: with the `engine` feature the claude engine is a
        // registered job engine, so an explicit `engine: "claude-code"` request is
        // accepted by engine selection (never a 501 because of the engine) and
        // fails later at the command layer for the missing project directory.
        let tmp = tempfile::tempdir().unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: tmp.path().join("state"),
                antigravity_path: tmp.path().join("no-such-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app
            .oneshot(post_json_request(
                "/api/v1/jobs",
                r#"{"project":"p","prompt":"hi","engine":"claude-code"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let text = body_string(res.into_body()).await;
        assert!(
            text.contains("project_not_found"),
            "claude request must pass engine selection and fail later: {text}"
        );
    }

    #[tokio::test]
    #[cfg(not(feature = "engine"))]
    async fn test_start_job_rejects_claude_with_501() {
        let app = test_router();
        let res = app
            .oneshot(post_json_request(
                "/api/v1/jobs",
                r#"{"project":"p","prompt":"hi","engine":"claude-code"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_IMPLEMENTED);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unsupported");
        assert_eq!(value["engine"], "claude-code");
        assert!(
            value["error"].as_str().unwrap().contains("claude-code"),
            "501 body should name the engine: {value}"
        );
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_start_job_rejects_unknown_engine_with_400() {
        let app = test_router();
        let res = app
            .oneshot(post_json_request(
                "/api/v1/jobs",
                r#"{"project":"p","prompt":"hi","engine":"bogus"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unknown_engine");
        assert_eq!(value["engine"], "bogus");
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_start_job_absent_and_antigravity_engine_reach_the_command_path() {
        // `antigravity` (and an absent engine) are not rejected by engine selection:
        // the request proceeds to the real job handler, which answers 400
        // `project_not_found` for the missing project directory -- never the
        // 501 `unsupported` or 400 `unknown_engine` of engine selection.
        let tmp = tempfile::tempdir().unwrap();
        let app = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws"),
                state_root: tmp.path().join("state"),
                antigravity_path: tmp.path().join("no-such-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        for body in [
            r#"{"project":"p","prompt":"hi","engine":"antigravity"}"#,
            r#"{"project":"p","prompt":"hi"}"#,
        ] {
            let res = app
                .clone()
                .oneshot(post_json_request("/api/v1/jobs", body))
                .await
                .unwrap();
            // Engine selection accepted it: the request reached the command
            // layer, which rejects the missing project directory (not the
            // 501 `unsupported` or 400 `unknown_engine` of engine selection).
            let status = res.status();
            let text = body_string(res.into_body()).await;
            assert_eq!(status, StatusCode::BAD_REQUEST, "body {body}: {text}");
            assert!(
                text.contains("project_not_found"),
                "body {body} must pass engine selection and fail later: {text}"
            );
        }
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    async fn test_start_job_config_default_engine_applies_without_request_field() {
        // E5 precedence: request engine > configured default >
        // per-role default. With `default_engine = "claude-code"` and NO engine in
        // the body the job is routed as a claude job (accepted by engine
        // selection, then fails at the command layer for the missing project)
        // -- never a 501. A bogus configured default answers 400
        // `unknown_engine` (a selection error, never a 501).
        let tmp = tempfile::tempdir().unwrap();

        let app_claude_default = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws1"),
                state_root: tmp.path().join("state1"),
                antigravity_path: tmp.path().join("no-such-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                default_engine: Some("claude-code".to_string()),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app_claude_default
            .oneshot(post_json_request(
                "/api/v1/jobs",
                r#"{"project":"p","prompt":"hi"}"#,
            ))
            .await
            .unwrap();
        let status = res.status();
        let text = body_string(res.into_body()).await;
        assert_eq!(status, StatusCode::BAD_REQUEST, "{text}");
        assert!(
            text.contains("project_not_found"),
            "claude default must reach the command layer: {text}"
        );

        let app_bogus = router(
            Arc::new(Config {
                workspace_root: tmp.path().join("ws2"),
                state_root: tmp.path().join("state2"),
                antigravity_path: tmp.path().join("no-such-antigravity"),
                claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
                opencode_path: std::path::PathBuf::from("opencode"),
                default_engine: Some("warp".to_string()),
                ..Default::default()
            }),
            Arc::new(AuthManager::new()),
        );
        let res = app_bogus
            .oneshot(post_json_request(
                "/api/v1/jobs",
                r#"{"project":"p","prompt":"hi"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::BAD_REQUEST);
        let value: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(value["code"], "unknown_engine");
        assert_eq!(value["engine"], "warp");
    }

    #[tokio::test]
    #[cfg(feature = "engine")]
    #[cfg(unix)]
    async fn test_opencode_auth_routes_drive_real_engine() {
        // The opencode engine is NATIVE for auth: with a fake opencode binary
        // the /auth* routes must drive it end to end (status probe, start with
        // provider/method, submit_code self-completing note, cancel).
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        let state = dir.path().join("state");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&state).unwrap();

        // A fake opencode: `auth list` reports 0 credentials; `auth login -p
        // openai -m X` prints a URL + device code and then sleeps
        // (parked flow).
        let opencode = dir.path().join("fake-opencode");
        let script = "#!/bin/sh\ncase \"$1\" in\n  auth)\n    if [ \"$2\" = \"list\" ]; then\n      echo '└  0 credentials'\n      exit 0\n    fi\n    if [ \"$2\" = \"login\" ]; then\n      echo 'Go to https://auth.example/device and sign in'\n      echo '●  Enter code: WXYZ-9876'\n      sleep 30\n    fi\n    ;;\nesac\nexit 0\n";
        crate::core::spawn::write_executable_script(&opencode, script).unwrap();

        let cfg = Config {
            workspace_root: dir.path().join("ws"),
            state_root: state.clone(),
            home: home.clone(),
            antigravity_path: dir.path().join("no-antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: opencode,
            default_engine: Some("opencode".to_string()),
            ..Default::default()
        };
        let mut reg = crate::engine::EngineRegistry::new();
        reg.register(std::sync::Arc::new(
            crate::engine::opencode::OpenCodeEngine::new(Arc::new(cfg.clone())),
        ));
        let app = crate::server::router_with_engines(
            Arc::new(cfg.clone()),
            Arc::new(AuthManager::new()),
            RemoteControlState::default(),
            Arc::new(reg),
        );

        // 1. Status: 0 credentials before login.
        let res = app
            .clone()
            .oneshot(get_request("/api/v1/auth/status"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let v: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(v["data"]["authenticated"], false);
        assert_eq!(v["data"]["engine"], "opencode");

        // 2. Methods list includes opencode providers.
        let res = app
            .clone()
            .oneshot(get_request("/api/v1/auth/methods"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let v: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(v["data"]["engine"], "opencode");
        assert!(!v["data"]["providers"].as_array().unwrap().is_empty());

        // 3. Start OAuth flow returns URL, device code, and flow_type=auto.
        let res = app
            .clone()
            .oneshot(post_json_request(
                "/api/v1/auth",
                r#"{"provider":"openai","method":"ChatGPT Pro/Plus (headless)"}"#,
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
        let v: Value = serde_json::from_str(&body_string(res.into_body()).await).unwrap();
        assert_eq!(v["data"]["oauth_url"], "https://auth.example/device");
        assert_eq!(v["data"]["code"], "WXYZ-9876");
        assert_eq!(v["data"]["flow_type"], "auto");

        // 4. Submit code returns 200 (self-completing guidance).
        let res = app
            .clone()
            .oneshot(post_json_request("/api/v1/auth/code", r#"{"code":"x"}"#))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);

        // 5. Cancel kills the parked child and returns 200.
        let res = app
            .clone()
            .oneshot(post_json_request("/api/v1/auth/cancel", "{}"))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::OK);
    }

    #[test]
    fn quota_snapshots_json_marks_stale_windows_and_sets_fetch_time() {
        use crate::core::quota::model::{ProviderStatus, QuotaSnapshot, QuotaVia, WindowName};

        let now = Utc::now();
        let stale_after = 21_600u64;
        let snap = QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: "default".to_string(),
            source: crate::core::quota::model::QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: now.to_rfc3339(),
            windows: vec![
                crate::core::quota::model::QuotaWindow {
                    name: WindowName::Weekly,
                    group: "Gemini Models".to_string(),
                    used_percent: 33.0,
                    remaining_percent: 67.0,
                    resets_at: (now + chrono::Duration::days(4)).to_rfc3339(),
                    provider_status: ProviderStatus::Allowed,
                    enforced: true,
                },
                crate::core::quota::model::QuotaWindow {
                    name: WindowName::FiveHour,
                    group: "Gemini Models".to_string(),
                    used_percent: 73.0,
                    remaining_percent: 27.0,
                    resets_at: (now - chrono::Duration::hours(3)).to_rfc3339(),
                    provider_status: ProviderStatus::Allowed,
                    enforced: true,
                },
            ],
            provider: None,
            note: None,
        };

        let (annotated, fetched_at) = quota_snapshots_json(&[snap], stale_after, now);
        assert_eq!(annotated.len(), 1);
        let windows = annotated[0]["windows"].as_array().unwrap();
        assert_eq!(windows[0]["stale"], serde_json::Value::Null);
        assert_eq!(windows[1]["stale"], serde_json::json!(true));
        assert_eq!(annotated[0]["stale"], serde_json::json!(true));
        let top = fetched_at.expect("top-level fetched_at from snapshot");
        let snap_time =
            chrono::DateTime::parse_from_rfc3339(annotated[0]["fetched_at"].as_str().unwrap())
                .unwrap();
        assert_eq!(
            chrono::DateTime::parse_from_rfc3339(&top)
                .unwrap()
                .timestamp(),
            snap_time.timestamp(),
            "top-level fetched_at is the snapshot time (second precision)"
        );
    }

    #[tokio::test]
    async fn test_quota_response_marks_expired_windows_stale() {
        use crate::core::quota::model::{ProviderStatus, QuotaSnapshot, QuotaVia, WindowName};

        // Seed the state DB with a snapshot whose weekly window reset three
        // days ago; the response must report the snapshot time and mark the
        // expired window (and the snapshot) stale.
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().join("state");
        ensure_state_store(&state_root).unwrap();
        let conn = crate::core::job::open_state_db(&state_root).unwrap();
        let now = Utc::now();
        let snap = QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: "default".to_string(),
            source: crate::core::quota::model::QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: (now - chrono::Duration::hours(1)).to_rfc3339(),
            windows: vec![crate::core::quota::model::QuotaWindow {
                name: WindowName::Weekly,
                group: "Gemini Models".to_string(),
                used_percent: 73.0,
                remaining_percent: 27.0,
                resets_at: (now - chrono::Duration::days(3)).to_rfc3339(),
                provider_status: ProviderStatus::Allowed,
                enforced: true,
            }],
            provider: None,
            note: None,
        };
        crate::core::quota::ledger::upsert_snapshot(&conn, &snap, now.timestamp()).unwrap();
        drop(conn);

        let config = Config {
            workspace_root: tmp.path().join("ws"),
            state_root,
            ..Default::default()
        };
        let resp = quota_cached_response_with_refreshed(&config, false).unwrap();
        let snaps = resp["snapshots"].as_array().unwrap();
        assert_eq!(snaps.len(), 1);
        assert_eq!(snaps[0]["stale"], serde_json::json!(true));
        assert_eq!(snaps[0]["windows"][0]["stale"], serde_json::json!(true));
        assert!(
            resp["fetched_at"].is_string(),
            "top-level fetched_at reports the snapshot time, got {:?}",
            resp["fetched_at"]
        );
    }

    // -- per-run Kubernetes access credentials --------------------------------

    fn access_router(state_root: &Path) -> Router {
        let config = Config {
            state_root: state_root.to_path_buf(),
            ..Default::default()
        };
        obs::add_observability(
            router(Arc::new(config), Arc::new(AuthManager::new())),
            auth::AuthState::none(),
            Arc::new(|| Ok(())),
            Arc::new(Vec::new),
        )
    }

    fn access_payload_json(token: &str) -> String {
        serde_json::json!({
            "token": token,
            "expires_at": "2026-12-24T12:00:00Z",
            "server": "https://kubernetes.default.svc.cluster.local",
            "ca": "-----BEGIN CERTIFICATE-----\nCA\n-----END CERTIFICATE-----\n",
            "namespace": "team-a"
        })
        .to_string()
    }

    fn access_request(
        method: &str,
        uri: &str,
        body: Option<&str>,
    ) -> axum::http::Request<axum::body::Body> {
        let builder = axum::http::Request::builder()
            .method(method)
            .uri(uri)
            .header("Content-Type", "application/json");
        match body {
            Some(b) => builder.body(axum::body::Body::from(b.to_string())).unwrap(),
            None => builder.body(axum::body::Body::empty()).unwrap(),
        }
    }

    #[tokio::test]
    async fn job_access_token_put_rejects_unknown_job_without_echoing_the_token() {
        let tmp = TempDir::new().unwrap();
        let app = access_router(tmp.path());
        let res = app
            .oneshot(access_request(
                "PUT",
                "/api/v1/jobs/nope/access-token",
                Some(&access_payload_json(
                    "eyJhbGciOiJSUzI1NiJ9.secret-value.sig",
                )),
            ))
            .await
            .unwrap();
        assert_eq!(res.status(), StatusCode::NOT_FOUND);
        let body = body_string(res.into_body()).await;
        assert!(!body.contains("secret-value"), "{body}");
    }

    #[test]
    fn job_access_token_put_writes_files_delete_removes() {
        // A sync test with its own runtime: the env guard for KUBEADP_ACCESS_ROOT
        // must not be held across an await point (clippy await_holding_lock).
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = TempDir::new().unwrap();
        let state_root = tmp.path().join("state");
        std::env::set_var("KUBEADP_ACCESS_ROOT", tmp.path().join("runtime"));
        let run = tokio::runtime::Runtime::new().unwrap();
        run.block_on(async {
            ensure_state_store(&state_root).unwrap();
            let mut meta = fake_list_meta("acc-job", "p");
            meta.status = Some(JobStatus::Running);
            meta.save(&state_root).unwrap();
            let app = access_router(&state_root);

            let res = app
                .clone()
                .oneshot(access_request(
                    "PUT",
                    "/api/v1/jobs/acc-job/access-token",
                    Some(&access_payload_json("eyJhbGciOiJSUzI1NiJ9.first-token.sig")),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            let body = body_string(res.into_body()).await;
            assert!(!body.contains("first-token"), "{body}");

            let dir = crate::core::access_token::job_access_dir("acc-job").unwrap();
            assert_eq!(
                fs::read_to_string(dir.join(crate::core::access_token::TOKEN_FILE)).unwrap(),
                "eyJhbGciOiJSUzI1NiJ9.first-token.sig\n"
            );
            assert!(dir
                .join(crate::core::access_token::KUBECONFIG_FILE)
                .exists());

            // A renewal replaces the file in place.
            let res = app
                .clone()
                .oneshot(access_request(
                    "PUT",
                    "/api/v1/jobs/acc-job/access-token",
                    Some(&access_payload_json(
                        "eyJhbGciOiJSUzI1NiJ9.renewed-token.sig",
                    )),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            assert_eq!(
                fs::read_to_string(dir.join(crate::core::access_token::TOKEN_FILE)).unwrap(),
                "eyJhbGciOiJSUzI1NiJ9.renewed-token.sig\n"
            );

            // Revocation drops the directory, idempotently.
            let res = app
                .clone()
                .oneshot(access_request(
                    "DELETE",
                    "/api/v1/jobs/acc-job/access-token",
                    None,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NO_CONTENT);
            assert!(!dir.exists());
            let res = app
                .oneshot(access_request(
                    "DELETE",
                    "/api/v1/jobs/acc-job/access-token",
                    None,
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::NO_CONTENT);
        });
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }

    #[test]
    fn job_run_creds_router_refuses_finished_allows_awaiting_and_clears_on_empty() {
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = TempDir::new().unwrap();
        let state = tmp.path().join("state");
        let root = tmp.path().join("runtime");
        crate::core::job::ensure_state_store(&state).unwrap();
        let mut meta = JobMetadata {
            job_id: "cred-job".to_string(),
            compact_before_retry: None,
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: tmp.path().join("wt"),
            branch: "agent-run/cred-job".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: Some(1),
            exit_code: None,
            status: Some(crate::core::job::JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            hindsight_turn_sync: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: Some(chrono::Utc::now()),
            hindsight_query: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        };
        meta.save(&state).unwrap();

        let body = serde_json::json!({
            "items": [{
                "name": "api",
                "env": "API_TOKEN",
                "value_b64": "c2VjcmV0LXYx"
            }]
        })
        .to_string();

        std::env::set_var("KUBEADP_ACCESS_ROOT", &root);
        let rt = tokio::runtime::Runtime::new().unwrap();
        rt.block_on(async {
            let app = access_router(&state);

            // 1. Finished job without awaiting marker => 409 Conflict.
            let res = app
                .clone()
                .oneshot(access_request(
                    "PUT",
                    "/api/v1/jobs/cred-job/credentials",
                    Some(&body),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::CONFLICT);

            // 2. Retry without credentials while expected marker is set => refused and marks awaiting.
            crate::core::run_creds::set_job_creds_expected_for_test(&state, "cred-job");
            let res = app
                .clone()
                .oneshot(access_request(
                    "POST",
                    "/api/v1/jobs/cred-job/retry",
                    Some(r#"{"prompt":"continue"}"#),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::BAD_REQUEST);
            assert!(crate::core::run_creds::is_job_creds_awaiting(
                &state, "cred-job"
            ));

            // 3. PUT while awaiting => 200 OK, installs credentials, clears awaiting.
            let res = app
                .clone()
                .oneshot(access_request(
                    "PUT",
                    "/api/v1/jobs/cred-job/credentials",
                    Some(&body),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            assert!(!crate::core::run_creds::is_job_creds_awaiting(
                &state, "cred-job"
            ));
            assert_eq!(
                crate::core::run_creds::load_job_env("cred-job"),
                vec![("API_TOKEN".to_string(), "secret-v1".to_string())]
            );

            // 4. Empty payload on a running job clears expected marker and removes files.
            meta.status = Some(crate::core::job::JobStatus::Running);
            meta.save(&state).unwrap();
            let res = app
                .clone()
                .oneshot(access_request(
                    "PUT",
                    "/api/v1/jobs/cred-job/credentials",
                    Some(r#"{"items":[]}"#),
                ))
                .await
                .unwrap();
            assert_eq!(res.status(), StatusCode::OK);
            assert!(!crate::core::run_creds::has_job_creds_expected(
                &state, "cred-job"
            ));
            assert!(crate::core::run_creds::load_job_env("cred-job").is_empty());
        });
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }
}
