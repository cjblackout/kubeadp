//! The job API of an agent that hosts jobs only. What an agent with jobs does
//! at start, in the background and at shutdown lives in [`crate::daemon`].

use std::net::SocketAddr;
use std::sync::Arc;

use anyhow::{Context, Result};

use super::server;
use crate::core::auth::AuthManager;
use crate::core::config::Config;

const DEFAULT_LISTEN: &str = "0.0.0.0:8002";

pub async fn run() -> Result<()> {
    // defaults. Loading also ensures the state store (state.sqlite +
    // logs/) exists, so no command needs an explicit `init`.
    let config = Config::load_skipping_startup_scan()
        .context("failed to load kubeadp-agent configuration")?;

    crate::daemon::prepare_jobs(&config);
    crate::daemon::spawn_shared_timers(&config);
    crate::daemon::spawn_job_timers(&config);

    let listen: SocketAddr = std::env::var("AGENT_RUN_API_LISTEN")
        .unwrap_or_else(|_| DEFAULT_LISTEN.to_string())
        .parse()
        .with_context(|| {
            format!("AGENT_RUN_API_LISTEN must be a host:port address (default {DEFAULT_LISTEN})")
        })?;

    crate::daemon::spawn_liveness(Some(listen));

    // The queue supervisor stores messages parked in a run's queue into the
    // conversation of a RUNNING OpenCode job as soon as the job's private
    // serve child answers (the run starting, the serve not up yet), and
    // re-enters the queue at startup for messages parked before a restart.
    // Only active where the engine (and its per-run queue) exist.
    #[cfg(feature = "engine")]
    crate::worker::queue_supervisor::start(config.state_root.clone());

    // Startup config summary: which settings are actually active.
    tracing::info!(
        component = "worker",
        workspace_root = %config.workspace_root.display(),
        state_root = %config.state_root.display(),
        antigravity = %config.antigravity_path.display(),
        max_parallel = config.max_parallel,
        default_model = config.default_model.as_deref().unwrap_or("(none)"),
        default_effort = config.default_effort.as_deref().unwrap_or("(none)"),
        default_base_branch = %config.default_base_branch,
        gc_max_age_days = config.gc_max_age_days,
        hindsight = config.hindsight_enabled,
        "worker configuration loaded"
    );

    #[cfg(feature = "a2a")]
    let state_root = config.state_root.clone();
    let state = Arc::new(config);
    // One global auth manager (at most one in-progress OAuth flow) for
    // the auth routes.
    let auth = Arc::new(AuthManager::new());
    // The operator bearer token guards the WHOLE /api/v1 surface (kubeadp-agent
    // routes) plus, under `a2a`, the A2A routes. It is resolved once at
    // startup: the raw value exists only long enough to be hashed into the
    // AuthState digest, and is never logged. Without a token the server
    // refuses to start unless api_allow_unauthenticated is set.
    let auth_state = server::auth::resolve_startup_auth()
        .with_context(|| "kubeadp-agent: refusing to start".to_string())?;
    let ready = {
        let state = Arc::clone(&state);
        Arc::new(move || {
            crate::core::job::ensure_state_store(&state.state_root).map_err(|e| e.to_string())
        })
    };
    let state_metrics = {
        let state = Arc::clone(&state);
        Arc::new(move || crate::daemon::job_counts(&state.state_root))
    };
    let app = {
        #[cfg(feature = "engine")]
        {
            let engines = crate::daemon::job_engines(&state, &auth, None);
            // The opencode models cache is warmed at startup only when
            // opencode is the configured default engine (see
            // `prepare_default_engine_home`), so a worker that serves another
            // engine does not pay for a cold-start probe of opencode.
            server::obs::add_observability(
                server::router_with_engines(state.clone(), auth, engines),
                auth_state.clone(),
                ready,
                state_metrics,
            )
        }
        #[cfg(not(feature = "engine"))]
        {
            server::obs::add_observability(
                server::router_with_rc(state.clone(), auth),
                auth_state.clone(),
                ready,
                state_metrics,
            )
        }
    };

    #[cfg(feature = "a2a")]
    let app = {
        // The agent card identifies the RUNNING POD (not the retired
        // agent-run-api image): the name is the pod's own name, the
        // description and skills name the worker role, the version is the
        // crate version, and the advertised URL is the cluster Service DNS
        // (KUBEADP_A2A_URL) when set, else the listen address.
        let advertised = crate::core::a2a::advertised_url(&format!("http://{listen}"));
        let a2a_model = crate::core::a2a::A2aModel {
            name: crate::core::a2a::pod_name(crate::core::a2a::ROLE_WORKER),
            description: crate::core::a2a::role_description(crate::core::a2a::ROLE_WORKER)
                .to_string(),
            version: crate::build_version().to_string(),
            skills: crate::core::a2a::role_skills(crate::core::a2a::ROLE_WORKER),
            url: advertised,
        };
        let a2a_backend = Arc::new(crate::worker::a2a::JobTaskBackend::new(state.clone()));
        // SendMessage resumes the addressed job's conversation with the framed
        // message as the next turn (interrupt-and-resume): the sink stops a
        // running attempt cleanly, then continues the same conversation through
        // the retry follow-up path.
        let a2a_sink = Arc::new(crate::worker::a2a::JobMessageSink::new(state.clone()));
        // Messages queued before a restart have no ladder watcher: start one
        // per run that still holds an uninjected message.
        a2a_sink.recover_pending();
        // Audit + text retention (SPEC §7.15): purge the expired `a2a_audit`
        // rows and the text-less inbox rows 14 days after their timestamp. A
        // pass runs at startup and then at least hourly on a background thread.
        crate::core::a2a::inbox::start_purge_task(state_root.clone());
        // Audit streaming (SPEC §7.15, M5): batch the local metadata-only
        // audit rows to the operator audit sink in the background. Best
        // effort; idles when no operator URL / mesh token is configured.
        crate::core::a2a::stream::start_audit_stream_task(state_root.clone());
        // Server-routed delivery (`POST /api/v1/a2a/deliver`, feature
        // `a2a.deliver`): the kubeadp server delivers an inbound
        // message to THIS agent by POSTing to this endpoint with the agent's
        // own credential (the bearer layer already guards the whole /api/v1
        // surface). The server-stamped sender is enqueued into the addressed
        // job's inbox by the same sink the mesh ingest uses, so server-routed
        // and mesh messages follow the identical escalation ladder.
        let a2a_deliver = crate::worker::a2a::deliver_router(std::sync::Arc::clone(&a2a_sink));
        let a2a_routes = crate::core::a2a::a2a_router(
            a2a_model,
            a2a_backend,
            Some(a2a_sink),
            crate::server::auth::auth_verifier_from_state(&auth_state),
        );
        // The sandboxed run's inbox API: reachable pod-locally by the run's
        // own process under a per-run token, NEVER the operator bearer
        // (a sandboxed agent has no operator token). Mounted after the
        // bearer layer exactly like the A2A routes.
        let state = crate::core::a2a::http::InboxHttpState::resolve(state.state_root.clone())
            .map_err(|e| anyhow::anyhow!("failed to resolve the A2A inbox token key: {e}"))?;
        let a2a_inbox_http = crate::core::a2a::http::inbox_http_router(state);
        // The deliver route guards itself with the agent's own operator
        // bearer credential (the kubeadp server holds each agent's credential
        // and POSTs with it), mirroring how the shared /api/v1 surface is
        // protected -- never mounted open.
        let a2a_deliver = a2a_deliver.layer(server::auth::BearerAuthLayer::new(&auth_state));
        app.merge(a2a_routes)
            .merge(a2a_inbox_http)
            .merge(a2a_deliver)
    };
    tracing::info!(component = "worker", listen = %listen, "worker listening");

    let listeners = crate::server::bind::bind_listen(&listen.to_string())
        .with_context(|| format!("failed to bind {listen}"))?;

    // Graceful shutdown on SIGTERM/SIGINT: stop accepting new connections,
    // then give running antigravity jobs a clean SIGTERM so each one writes its final
    // structured JSON line (conversation id + status) to its job log instead
    // of a pod death leaving the row without a conversation id. The in-process
    // job monitor threads then persist the final status themselves; the drain
    // only waits for the antigravity processes plus a short monitor tail. Never
    // SIGKILL -- the pod's own termination grace period does that if needed.
    let _tap_port = crate::core::quota::tap::spawn_opencode_tap_if_enabled(&state).await;

    let mut server_tasks = Vec::new();
    for listener in listeners {
        let app = app.clone();
        server_tasks.push(async move {
            axum::serve(listener, app)
                .with_graceful_shutdown(async {
                    #[cfg(unix)]
                    {
                        use tokio::signal::unix::{signal, SignalKind};
                        let mut sigterm = signal(SignalKind::terminate())
                            .expect("failed to register SIGTERM handler");
                        tokio::select! {
                            _ = sigterm.recv() => {}
                            _ = tokio::signal::ctrl_c() => {}
                        }
                    }
                    #[cfg(not(unix))]
                    {
                        let _ = tokio::signal::ctrl_c().await;
                    }
                })
                .await
                .context("worker HTTP server error")
        });
    }
    crate::server::bind::run_join_set(server_tasks).await?;

    crate::daemon::drain_jobs(&state);
    Ok(())
}
