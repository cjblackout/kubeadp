//! HTTP server for the supervisor: merges the shared `crate::core::server`
//! router (identical `/api/v1` routes and schemas so the `kubeadp-cli`'s
//! `/workspace` client works unchanged) with the supervisor's own
//! `/api/v1/sessions` control group.
//!
//! Runs on its own tokio runtime in a background thread so it never blocks
//! the supervisor's (blocking, std::thread based) session loop. The listen
//! address defaults to `127.0.0.1:8002` and is overridable with
//! `AGENT_ORCHESTRATE_LISTEN`; it is intended to be reachable only from
//! inside the cluster (NetworkPolicy), never through an ingress.
//!
//! Optional bearer auth for the WHOLE `/api/v1` group (kubeadp-agent AND
//! sessions routes alike): when `AGENT_ORCHESTRATE_TOKEN_FILE` (or
//! `AGENT_ORCHESTRATE_TOKEN`) is set, every `/api/v1/*` route requires
//! `Authorization: Bearer <token>` -- enforced once by the shared
//! [`crate::core::server::obs::add_observability`] layer, so a route added to
//! either router is authenticated automatically. `/healthz` and `/readyz`
//! are never gated by the token.

use std::net::SocketAddr;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;

use anyhow::{Context, Result};
use axum::Router;

use crate::daemon::Hosts;
#[cfg(not(feature = "engine"))]
use crate::orchestrate::server::router_with_rc;
use crate::orchestrate::session_control::SessionControlRegistry;
use crate::orchestrate::session_log::SessionLogs;
use crate::orchestrate::state::SupervisorState;
use crate::server::sessions::{bearer_token_from_env, SessionsApiState};

pub const DEFAULT_LISTEN: &str = "127.0.0.1:8002";

/// Builds the merged router: kubeadp-agent routes + sessions group, all behind
/// one shared bearer-auth layer (`/readyz`, `/healthz` and `/metrics` are
/// added by [`crate::core::server::obs::add_observability`]; `/metrics` is
/// behind the same auth as `/api/v1` when a token is configured).
pub fn build_router(
    state: Arc<std::sync::Mutex<SupervisorState>>,
    controls: SessionControlRegistry,
    session_logs: Arc<SessionLogs>,
) -> Result<Router> {
    let api_state = SessionsApiState::new(state, controls, session_logs);
    build_router_with_state(api_state)
}

pub fn build_router_with_state(api_state: Arc<SessionsApiState>) -> Result<Router> {
    let config = load_core_config();
    build_router_for(api_state, config, Hosts::SESSIONS)
}

fn load_core_config() -> Arc<crate::core::config::Config> {
    Arc::new(crate::core::config::Config::load().unwrap_or_else(|e| {
        tracing::warn!(
            component = "orchestrator",
            error = %e,
            action = "degraded",
            "kubeadp-agent config load failed; using defaults"
        );
        crate::core::config::Config::default()
    }))
}

/// `hosts.jobs` adds the A2A delivery to jobs and the job counts; the job
/// routes themselves are always there.
fn build_router_for(
    api_state: Arc<SessionsApiState>,
    core_config: Arc<crate::core::config::Config>,
    hosts: Hosts,
) -> Result<Router> {
    let state = api_state.supervisor_state.clone();
    #[cfg(feature = "a2a")]
    let controls = api_state.controls.clone();
    let auth = Arc::new(crate::core::auth::AuthManager::new());
    #[cfg(feature = "a2a")]
    let state_root = core_config.state_root.clone();
    // The escalation ladder (design §7.14, phase 2): the session
    // inboxes live under the shared agent-run state root, and the ladder
    // knobs are the shared a2a_ack_secs / a2a_force_secs / inbox TTL keys
    // (captured before the config moves into the core router).
    #[cfg(feature = "a2a")]
    let a2a_ladder = crate::core::a2a::delivery::LadderConfig {
        ack_secs: core_config.a2a_ack_secs,
        force_secs: core_config.a2a_force_secs,
        ttl_secs: core_config.a2a_inbox_ttl_secs,
    };
    #[cfg(not(feature = "engine"))]
    let base = router_with_rc(core_config.clone(), auth.clone());

    // The same engines and routes as an agent that hosts jobs only.
    #[cfg(feature = "engine")]
    let base = {
        let engines = crate::daemon::job_engines(
            &core_config,
            &auth,
            core_config.default_session_engine.as_deref(),
        );
        crate::core::server::router_with_engines(core_config.clone(), auth, engines)
    };

    let base = crate::server::router_with_sessions(base, Some(api_state.clone()));
    // The operator bearer token guards the WHOLE /api/v1 group (agent-run AND
    // sessions routes) plus, under `a2a`, the A2A routes. It is resolved once
    // at startup: the raw value lives only long enough to be hashed into the
    // AuthState digest, and is never logged. Without a token the server
    // refuses to start unless api_allow_unauthenticated is set. The legacy
    // AGENT_ORCHESTRATE_TOKEN(_FILE) (bearer_token_from_env) is folded in as
    // a fallback so existing deployments keep working unchanged.
    let auth_state = resolve_startup_auth_fallback()?;

    #[cfg(feature = "a2a")]
    // Audit + text retention (SPEC §7.15): purge the expired `a2a_audit` rows
    // and the text-less inbox rows 14 days after their timestamp. A pass runs
    // at startup and then at least hourly on a background thread.
    crate::core::a2a::inbox::start_purge_task(state_root.clone());

    // Audit streaming (SPEC §7.15, M5): batch the local metadata-only audit
    // rows to the operator audit sink in the background. Best effort; idles
    // when no operator URL / mesh token is configured.
    #[cfg(feature = "a2a")]
    crate::core::a2a::stream::start_audit_stream_task(state_root.clone());

    #[cfg(feature = "a2a")]
    let (a2a_routes, a2a_session_deliver) = {
        // One `SessionMessageSink` shared by the mesh router AND the
        // server-routed deliver endpoint (both enqueue into the same session
        // inboxes through the same ladder), built once from `orchestrator_parts`.
        let (model, backend, session_sink) = crate::orchestrate::a2a::orchestrator_parts(
            state.clone(),
            controls.clone(),
            api_state.clone(),
            crate::core::a2a::inbox::inbox_state_root(),
            a2a_ladder,
            hosts,
        );
        // The server-routed session delivery endpoint sits behind the SAME
        // operator bearer layer that guards `/api/v1`: the kubeadp server
        // holds each agent's credential and POSTs with it (matching the
        // worker role, entry.rs). It carries its own layer because the A2A
        // REST routes carry their own operator-bearer verifier and must not
        // be wrapped in it.
        let (backend, sink, deliver) = if hosts.jobs {
            let job_sink = Arc::new(crate::worker::a2a::JobMessageSink::new(core_config.clone()));
            let runs = Arc::new(crate::orchestrate::a2a::AgentRuns {
                state: api_state.clone(),
                session_backend: backend,
                session_sink,
                job_backend: crate::worker::a2a::JobTaskBackend::new(core_config.clone()),
                job_sink: Arc::clone(&job_sink),
            });
            job_sink.recover_pending_where(|run| !runs.is_session(run));
            (
                Arc::clone(&runs) as Arc<dyn crate::core::a2a::TaskBackend>,
                Arc::clone(&runs) as Arc<dyn crate::core::a2a::MessageSink>,
                crate::orchestrate::a2a::deliver_router(runs),
            )
        } else {
            (
                backend as Arc<dyn crate::core::a2a::TaskBackend>,
                Arc::clone(&session_sink) as Arc<dyn crate::core::a2a::MessageSink>,
                crate::orchestrate::a2a::session_deliver_router(session_sink),
            )
        };
        (
            crate::core::a2a::a2a_router(
                model,
                backend,
                Some(sink),
                crate::server::auth::auth_verifier_from_state(&auth_state),
            ),
            deliver.layer(crate::server::auth::BearerAuthLayer::new(&auth_state)),
        )
    };

    let ready = {
        let state = Arc::clone(&state);
        let state_root = core_config.state_root.clone();
        Arc::new(move || -> Result<(), String> {
            if hosts.jobs {
                crate::core::job::ensure_state_store(&state_root).map_err(|e| e.to_string())?;
            }
            let st = state.lock().map_err(|e| e.to_string())?;
            crate::orchestrate::state::check_daemon_readiness(&st, 60.0)
                .map_err(|e| format!("{e:?}"))
        })
    };
    let state_metrics = {
        let state = Arc::clone(&state);
        let state_root = core_config.state_root.clone();
        Arc::new(move || {
            let jobs = if hosts.jobs {
                crate::daemon::job_counts(&state_root)
            } else {
                Vec::new()
            };
            let st = state.lock().unwrap_or_else(|e| e.into_inner());
            let mut counts: std::collections::BTreeMap<String, u64> =
                std::collections::BTreeMap::new();
            for sess in st.sessions.values() {
                *counts.entry(sess.status.to_string()).or_default() += 1;
            }
            counts.into_iter().chain(jobs).collect()
        })
    };

    let app = base;
    // The operator bearer layer guards `/api/v1` (and `/metrics`) only. The A2A
    // REST routes carry their own operator-bearer verifier (the same operator
    // credential as the `/api/v1` layer, plus the public agent card), so they
    // are merged AFTER the bearer layer: wrapping them in it is redundant.
    let app = crate::core::server::obs::add_observability(app, auth_state, ready, state_metrics);
    #[cfg(feature = "a2a")]
    let app = app.merge(a2a_routes);
    // The server-routed session delivery endpoint carries its own operator
    // bearer layer (applied at its build site above), so it is merged AFTER
    // the A2A REST routes without wrapping them.
    #[cfg(feature = "a2a")]
    let app = app.merge(a2a_session_deliver);
    // The sandboxed session's inbox API: reachable pod-locally by the run's
    // own process under a per-run token, NEVER the operator bearer (a
    // sandboxed agent has no operator token). Mounted after the bearer layer
    // exactly like the A2A routes.
    #[cfg(feature = "a2a")]
    let app = {
        let state = crate::core::a2a::http::InboxHttpState::resolve(
            crate::core::a2a::inbox::inbox_state_root(),
        )
        .map_err(|e| anyhow::anyhow!("failed to resolve the A2A inbox token key: {e}"))?;
        app.merge(crate::core::a2a::http::inbox_http_router(state))
    };

    Ok(app)
}

/// Resolves the operator-token auth state for the supervisor's HTTP API.
///
/// The shared `KUBEADP_API_TOKEN_FILE` (config `api_token_file`) is the
/// primary source for both roles; when it is not set, the legacy
/// `AGENT_ORCHESTRATE_TOKEN_FILE` / `AGENT_ORCHESTRATE_TOKEN` is honoured so
/// existing deployments keep working unchanged. With no token configured the
/// server refuses to start unless `api_allow_unauthenticated` is set (a
/// missing/empty legacy token is never a valid reason to serve open: the
/// caller must pass the explicit flag).
fn resolve_startup_auth_fallback() -> anyhow::Result<crate::core::server::auth::AuthState> {
    // If the shared env is configured as a _FILE, that is authoritative and
    // error-prone (unreadable = fatal) exactly like resolve_operator_token.
    if std::env::var_os(crate::core::server::token::API_TOKEN_FILE_ENV).is_some() {
        return crate::core::server::auth::resolve_startup_auth();
    }
    // Otherwise fold the legacy orchestrator token in as the fallback token.
    if let Some(token) = bearer_token_from_env() {
        return Ok(crate::core::server::auth::AuthState::token(token));
    }
    // No shared and no legacy token: apply the startup gate.
    crate::core::server::auth::resolve_startup_auth()
}

/// Listen address of the API: `AGENT_ORCHESTRATE_LISTEN`, else the address the
/// job API uses (`AGENT_RUN_API_LISTEN`).
pub fn listen_addr_from_env() -> String {
    std::env::var("AGENT_ORCHESTRATE_LISTEN")
        .or_else(|_| std::env::var("AGENT_RUN_API_LISTEN"))
        .unwrap_or_else(|_| DEFAULT_LISTEN.to_string())
}

/// Runs the HTTP server on a dedicated background thread (tokio multi-thread
/// runtime) so the supervisor's blocking session loop never starves handlers.
/// The background work of the agent, with `hosts.jobs` also that of its jobs,
/// runs on the same runtime.
pub fn spawn_http_server_with_state(
    api_state: Arc<SessionsApiState>,
    shutdown: Arc<AtomicBool>,
    config: Arc<crate::core::config::Config>,
    hosts: Hosts,
) -> Result<std::thread::JoinHandle<()>> {
    let listen = listen_addr_from_env();
    let listen_log = listen.clone();

    let thread = std::thread::Builder::new()
        .name("http-server".to_string())
        .spawn(move || {
            // A fixed worker-thread floor (like the worker role): the queries
            // here -- /healthz, /readyz, /metrics and the kubelet probes --
            // must not stall because `available_parallelism()` reports 1 under
            // a CPU quota and one handler (a session PTY delivery, a blocking
            // opencode HTTP poll) wedges the sole worker. Serve the merged
            // agent-run + sessions surface on >=4 workers.
            let rt = match tokio::runtime::Builder::new_multi_thread()
                .worker_threads(4)
                .enable_all()
                .build()
            {
                Ok(rt) => rt,
                Err(e) => {
                    tracing::error!(
                        component = "orchestrator",
                        error = %e,
                        action = "gave-up",
                        "failed to start tokio runtime for HTTP server"
                    );
                    return;
                }
            };
            rt.block_on(async move {
                if let Err(e) =
                    run_server_with_state(api_state, shutdown, &listen, config, hosts).await
                {
                    tracing::error!(
                        component = "orchestrator",
                        error = %format!("{e:#}"),
                        action = "gave-up",
                        "HTTP server error"
                    );
                }
            });
        })
        .with_context(|| "failed to spawn HTTP server thread")?;

    tracing::info!(
        component = "orchestrator",
        listen = %listen_log,
        "sessions HTTP API listening"
    );
    Ok(thread)
}

async fn run_server_with_state(
    api_state: Arc<SessionsApiState>,
    shutdown: Arc<AtomicBool>,
    listen: &str,
    config: Arc<crate::core::config::Config>,
    hosts: Hosts,
) -> Result<()> {
    crate::daemon::spawn_liveness(None);
    crate::daemon::spawn_shared_timers(&config);
    let app = if hosts.jobs {
        crate::daemon::spawn_job_timers(&config);
        build_router_for(api_state, Arc::clone(&config), Hosts::BOTH)?
    } else {
        build_router_with_state(api_state)?
    };

    let listeners = crate::server::bind::bind_listen(listen)
        .with_context(|| format!("failed to bind sessions HTTP API on {listen}"))?;
    if hosts.jobs {
        crate::core::quota::tap::spawn_opencode_tap_if_enabled(&config).await;
    }

    let mut server_tasks = Vec::new();
    for listener in listeners {
        let app = app.clone();
        let shutdown = shutdown.clone();
        server_tasks.push(async move {
            axum::serve(
                listener,
                app.into_make_service_with_connect_info::<SocketAddr>(),
            )
            .with_graceful_shutdown(async move {
                while !shutdown.load(Ordering::SeqCst) {
                    tokio::time::sleep(std::time::Duration::from_millis(100)).await;
                }
            })
            .await
            .context("sessions HTTP server error")
        });
    }
    let res: Result<()> = crate::server::bind::run_join_set(server_tasks).await;
    res
}

#[cfg(test)]
mod tests {
    use super::*;

    fn with_env_lock<R>(f: impl FnOnce() -> R) -> R {
        let _guard = crate::test_env_lock();
        f()
    }

    #[test]
    fn test_resolve_startup_auth_shared_token_file_wins() {
        with_env_lock(|| {
            let dir = tempfile::tempdir().unwrap();
            let path = dir.path().join("api-token");
            std::fs::write(&path, "shared-token").unwrap();
            unsafe {
                std::env::set_var(crate::core::server::token::API_TOKEN_FILE_ENV, &path);
                std::env::remove_var("AGENT_ORCHESTRATE_TOKEN_FILE");
                std::env::remove_var("AGENT_ORCHESTRATE_TOKEN");
            }
            let state = resolve_startup_auth_fallback().unwrap();
            assert!(state.digest().is_some());
            unsafe {
                std::env::remove_var(crate::core::server::token::API_TOKEN_FILE_ENV);
            }
        });
    }

    #[test]
    fn test_resolve_startup_auth_legacy_orchestrator_token_fallback() {
        with_env_lock(|| {
            unsafe {
                std::env::remove_var(crate::core::server::token::API_TOKEN_FILE_ENV);
                std::env::set_var("AGENT_ORCHESTRATE_TOKEN", "legacy-token");
            }
            let state = resolve_startup_auth_fallback().unwrap();
            assert!(state.digest().is_some());
            unsafe {
                std::env::remove_var("AGENT_ORCHESTRATE_TOKEN");
            }
        });
    }

    #[test]
    fn test_resolve_startup_auth_refused_without_any_token() {
        with_env_lock(|| {
            unsafe {
                std::env::remove_var(crate::core::server::token::API_TOKEN_FILE_ENV);
                std::env::remove_var("AGENT_ORCHESTRATE_TOKEN_FILE");
                std::env::remove_var("AGENT_ORCHESTRATE_TOKEN");
            }
            // With the allow flag explicitly false, no token is fatal.
            unsafe {
                std::env::set_var(
                    crate::core::server::token::ALLOW_UNAUTHENTICATED_ENV,
                    "false",
                );
            }
            let refused = resolve_startup_auth_fallback();
            assert!(
                refused.is_err(),
                "no token + flag false must refuse to start"
            );

            // With the flag true the server starts open (digest None).
            unsafe {
                std::env::set_var(
                    crate::core::server::token::ALLOW_UNAUTHENTICATED_ENV,
                    "true",
                );
            }
            let open = resolve_startup_auth_fallback();
            assert!(open.unwrap().digest().is_none());

            unsafe {
                std::env::remove_var(crate::core::server::token::ALLOW_UNAUTHENTICATED_ENV);
            }
        });
    }
}
