//! Entry point for the agent-run API worker role (the former
//! `agent-run-api` crate main). Kept in the library so both the
//! `kubeadp-agent` role dispatcher and the thin `agent-run-api` binary
//! wrapper run identical code with identical behaviour.

use std::net::SocketAddr;
use std::sync::Arc;

use anyhow::{Context, Result};

use super::{antigravity_home, antigravity_plugin, opencode_config, recovery, server, supervisor};
use crate::core::auth::AuthManager;
use crate::core::config::Config;
use crate::core::runner::mark_child_subreaper;

const DEFAULT_LISTEN: &str = "0.0.0.0:8002";

/// The former agent-run-api `main`, preserved verbatim as an async
/// entry function.
pub async fn run() -> Result<()> {
    // defaults. Loading also ensures the state store (state.sqlite +
    // logs/) exists, so no command needs an explicit `init`.
    let config = Config::load_skipping_startup_scan()
        .context("failed to load kubeadp-agent configuration")?;

    // Liveness heartbeat: a task on this (main) runtime keeps ticking an
    // atomic that the dedicated liveness thread serves on its own port. A
    // merely busy runtime keeps ticking, so a busy agent never fails its
    // liveness probe; a stuck one stops ticking and the probe catches it.
    let liveness_heartbeat = Arc::new(crate::liveness::Heartbeat::new());
    {
        let heartbeat = Arc::clone(&liveness_heartbeat);
        tokio::spawn(async move {
            heartbeat.tick();
            let mut iv = tokio::time::interval(crate::liveness::TICK_INTERVAL);
            iv.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            loop {
                iv.tick().await;
                heartbeat.tick();
            }
        });
    }

    // The single engine this worker serves by default. Only this engine's home
    // is prepared at startup; the other engines are prepared on-demand before
    // a job or session that runs them (opencode through
    // `opencode_config::prepare_opencode_home` and its lock, antigravity
    // through `antigravity_home::prepare_antigravity_home`).
    let engine = default_engine_for(&config);

    // The shared opencode database size check (a warning only) is
    // opencode-specific: it applies to the engine that reads that database.
    if engine == "opencode" {
        crate::core::job_data::check_shared_opencode_db(&config.sandbox_home);
    }

    // The core's `start::run` resolves relative `@prompt` files (and
    // relative patch paths) against the caller's cwd. For remote requests
    // the "caller" is this server, so the workspace root is the right cwd.
    if let Err(e) = std::env::set_current_dir(&config.workspace_root) {
        tracing::warn!(
            component = "worker",
            workspace_root = %config.workspace_root.display(),
            error = %e,
            action = "degraded",
            "could not chdir to workspace root"
        );
    }

    // Migrate a pre-upgrade ("flat") workspace to the projects/ layout: move
    // repositories still checked out directly under the workspace root into
    // projects/ (keeping a compat symlink at the old path). Best effort, never
    // fatal; repo-sync checkouts are re-pointed, data is never deleted.
    match crate::core::workspace_layout::migrate_workspace_layout(&config.workspace_root) {
        Ok(0) => {}
        Ok(n) => tracing::info!(
            component = "worker",
            count = n,
            projects_dir = %crate::core::workspace_layout::projects_dir(&config.workspace_root).display(),
            "migrated project checkout(s) into projects directory"
        ),
        Err(e) => {
            tracing::warn!(
                component = "worker",
                error = %e,
                action = "degraded",
                "workspace layout migration failed"
            )
        }
    }

    // Only the worker's configured default engine is prepared here. Each
    // engine's home is prepared once at startup so the first job or session
    // does not pay for it; engines this worker does not serve by default are
    // prepared on-demand before a job or session that runs them (opencode
    // through `opencode_config::prepare_opencode_home`, antigravity through
    // `antigravity_home::prepare_antigravity_home`), so nothing here blocks or
    // logs for an engine the worker will never start.
    prepare_default_engine_home(&config, engine, &config.home);
    tracing::info!(
        component = "worker",
        engine = engine,
        "prepared default engine home"
    );

    // Process-wide orphan-reparenting target for antigravity's own `cmd &` children
    // (the flag lives in the process signal struct, so this one call covers
    // every runner thread -- see mark_child_subreaper's docs).
    mark_child_subreaper();

    // This pod has no init (no tini): the server is PID 1, so orphaned
    // children that antigravity (or the black-box/fake-antigravity test harness) leaves
    // behind -- e.g. its background `sleep 1 &` -- would linger as
    // `[sleep] <defunct>` zombies for the pod's lifetime. Start the
    // in-server reaper (background thread, `waitpid(-1, WNOHANG)`, skips the
    // pids the job monitors `wait()` on themselves). Only when PID 1: in
    // local dev/test runs the parent reaps for us and the loop would only
    // race test-owned children. Never touches the graceful-shutdown path.
    // (Alternative considered and rejected: a tini ENTRYPOINT -- it would
    // also change signal delivery, the container image, and still could not
    // reap children this server already owns; see DOCS.md.)
    if crate::core::reaper::is_pid1() {
        crate::core::reaper::start_reaper_thread();
        tracing::info!(
            component = "worker",
            stall_minutes = config.stall_minutes,
            "running as PID 1 without init; in-server zombie reaper enabled"
        );
    }

    // Continue the jobs a restart interrupted. This needs the engine home and
    // the reaper, and comes before anything that persists job statuses: a
    // stored `running` row without a process is what marks such a job.
    let continued = recovery::continue_interrupted_jobs(&config);
    if continued > 0 {
        tracing::info!(
            component = "worker",
            count = continued,
            "continued job(s) interrupted by a restart"
        );
    }

    // Drop per-run Kubernetes access credentials of jobs that no longer
    // exist or have finished (covers what a restart left behind: the runtime
    // directory may have been wiped, the markers live in the state root).
    let swept = crate::core::access_token::sweep_jobs(&config.state_root);
    let swept_creds = crate::core::run_creds::sweep_job_creds(&config.state_root);
    if swept > 0 || swept_creds > 0 {
        tracing::info!(
            component = "worker",
            access_tokens = swept,
            run_creds = swept_creds,
            "dropped credentials of finished jobs"
        );
    }

    // Periodic access-credential sweep: the token of a finished or deleted
    // job is dropped at most a minute after the run ends.
    {
        let sweep_config: Arc<crate::core::config::Config> = Arc::new(config.clone());
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(std::time::Duration::from_secs(60));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            loop {
                ticker.tick().await;
                let cfg = std::sync::Arc::clone(&sweep_config);
                let _ = tokio::task::spawn_blocking(move || {
                    let a = crate::core::access_token::sweep_jobs(&cfg.state_root);
                    let c = crate::core::run_creds::sweep_job_creds(&cfg.state_root);
                    a + c
                })
                .await;
            }
        });
    }

    // Opt-in max-runtime enforcement: no limit is set anywhere by default, so
    // this never changes the unbounded behavior of ordinary runs -- when a
    // job carries no limit (per-job or default) each pass is a few cheap
    // SELECTs every 10 s and does nothing. A job with a limit -- whether that
    // came from `start --max-runtime` or the server default -- is terminated
    // the same way `kill` does once its wall time exceeds the limit, and the
    // persisted start anchor means a restart does not reset the clock.
    {
        let enforcer_config: Arc<crate::core::config::Config> = Arc::new(config.clone());
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(std::time::Duration::from_secs(10));
            loop {
                ticker.tick().await;
                let cfg = std::sync::Arc::clone(&enforcer_config);
                if let Ok(killed) = tokio::task::spawn_blocking(move || {
                    crate::core::max_runtime::enforce_once(&cfg)
                })
                .await
                {
                    for id in killed {
                        tracing::info!(
                            component = "worker",
                            job = %id,
                            reason = "max_runtime_exceeded",
                            "job terminated: exceeded max runtime"
                        );
                    }
                }
            }
        });
    }

    if let Err(e) = crate::core::storage_usage::spawn_timer(config.clone()) {
        tracing::warn!(
            component = "worker",
            error = %e,
            action = "degraded",
            "storage use is not measured"
        );
    }

    // Periodic hindsight retain-queue flush: retries any waiting retain items
    // about once a minute (rate-limited to 10/min upstream), so items a 5xx or
    // 429 response left queued are sent in the background even when no job ends.
    // A restart is already covered by the startup flush.
    {
        let flush_config: Arc<crate::core::config::Config> = Arc::new(config.clone());
        tokio::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_secs(60)).await;
            loop {
                let cfg = std::sync::Arc::clone(&flush_config);
                let _ = tokio::task::spawn_blocking(move || {
                    let exec = crate::core::hindsight_queue::HttpRetainExecutor {
                        url: cfg.hindsight_url.as_deref(),
                        api_key: cfg.hindsight_api_key.as_deref(),
                        config: Some(&cfg),
                        job_proxy: None,
                    };
                    match crate::core::hindsight_queue::drain_queued(&cfg.state_root, &exec) {
                        Ok(report) => {
                            crate::logging::succeeded("hindsight:retain-queue");
                            if report.sent > 0 {
                                tracing::info!(
                                    component = "hindsight",
                                    sent = report.sent,
                                    remaining = report.remaining,
                                    "hindsight retain queue flushed"
                                );
                            }
                        }
                        Err(e) => {
                            crate::logging::fail_event(
                                tracing::Level::WARN,
                                "hindsight:retain-queue",
                                &crate::logging::FailureContext {
                                    component: "hindsight",
                                    msg: "hindsight retain queue flush failed",
                                    ..Default::default()
                                },
                                "retry",
                                &format!("{e:#}"),
                            );
                        }
                    }
                })
                .await;
                tokio::time::sleep(std::time::Duration::from_secs(60)).await;
            }
        });
    }

    // Periodic GC: the worker runs the same cleanup the `kubeadp-cli gc` /
    // `POST /api/v1/gc` path performs (jobs older than `gc_max_age_days`,
    // orphaned logs and per-job data, and stale engine-home logs) on a timer so
    // storage stays bounded without anyone invoking it by hand. It runs shortly
    // after start (a random delay of up to 10 minutes so a fleet of workers does
    // not all sweep at once), then every 6 hours, off the async threads, one run
    // at a time. It never prunes a running, paused or queued job, nor a job with
    // uncommitted or unpushed work -- that is enforced by the cleanup itself.
    // Set `gc_max_age_days: 0` to switch the timer off.
    if config.gc_max_age_days > 0 {
        let gc_config: Arc<crate::core::config::Config> = Arc::new(config.clone());
        tokio::spawn(async move {
            // Initial random delay of up to 10 minutes.
            let delay = std::time::Duration::from_secs(rand::random::<u64>() % 600);
            tokio::time::sleep(delay).await;
            loop {
                let cfg = std::sync::Arc::clone(&gc_config);
                // Awaiting the blocking task before the next tick keeps runs
                // from ever overlapping (one at a time).
                match tokio::task::spawn_blocking(move || crate::core::commands::gc::gc_tick(&cfg))
                    .await
                {
                    Ok(Ok(out)) => {
                        crate::logging::succeeded("gc:periodic");
                        tracing::info!(component = "gc", detail = %out.data, "periodic GC completed")
                    }
                    Ok(Err(e)) => {
                        crate::logging::fail_event(
                            tracing::Level::ERROR,
                            "gc:periodic",
                            &crate::logging::FailureContext {
                                component: "gc",
                                msg: "periodic GC failed",
                                ..Default::default()
                            },
                            "retry",
                            &e.to_string(),
                        );
                    }
                    Err(e) => {
                        crate::logging::fail_event(
                            tracing::Level::WARN,
                            "gc:periodic",
                            &crate::logging::FailureContext {
                                component: "gc",
                                msg: "periodic GC task was cancelled",
                                ..Default::default()
                            },
                            "retry",
                            &e.to_string(),
                        );
                    }
                }
                // Every 6 hours.
                tokio::time::sleep(std::time::Duration::from_secs(6 * 3600)).await;
            }
        });
    }

    let listen: SocketAddr = std::env::var("AGENT_RUN_API_LISTEN")
        .unwrap_or_else(|_| DEFAULT_LISTEN.to_string())
        .parse()
        .with_context(|| {
            format!("AGENT_RUN_API_LISTEN must be a host:port address (default {DEFAULT_LISTEN})")
        })?;

    // The liveness listener runs on its own OS thread, runtime and port so
    // the probe answers even when every worker thread of the main runtime is
    // blocked by job work (see crate::liveness). The controller sets
    // AGENT_RUN_LIVENESS_LISTEN; without it the port is derived from the API
    // port the same way the controller derives it.
    let liveness_listen: SocketAddr = std::env::var(crate::liveness::LIVENESS_LISTEN_ENV)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or_else(|| {
            format!(
                "0.0.0.0:{}",
                listen.port().saturating_add(crate::liveness::PORT_OFFSET)
            )
            .parse()
            .expect("derived liveness address is a valid SocketAddr")
        });
    match crate::liveness::spawn(
        liveness_listen,
        Arc::clone(&liveness_heartbeat),
        crate::liveness::MAX_HEARTBEAT_AGE,
        None,
    ) {
        Ok(_) => {
            tracing::info!(component = "worker", listen = %liveness_listen, "liveness listener started")
        }
        Err(e) => {
            tracing::error!(
                component = "worker",
                listen = %liveness_listen,
                error = %e,
                action = "degraded",
                "failed to start liveness listener"
            )
        }
    }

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
    let rc_state = server::RemoteControlState::default();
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
        Arc::new(move || {
            let Ok(jobs) = crate::core::job::list_jobs(&state.state_root, None) else {
                return Vec::new();
            };
            let mut counts: std::collections::BTreeMap<&'static str, u64> =
                std::collections::BTreeMap::new();
            for job in jobs {
                // Fast path for terminal rows: avoid per-job /proc checks and
                // run_meta SQLite opens on every metrics scrape.
                let status = if let Some(s) = job.status.filter(|s| s.is_terminal()) {
                    s.as_str()
                } else {
                    crate::core::job::compute_status(&job, &state.state_root).as_str()
                };
                *counts.entry(status).or_default() += 1;
            }
            counts
                .into_iter()
                .map(|(k, v)| (k.to_string(), v))
                .collect()
        })
    };
    let app = {
        #[cfg(feature = "engine")]
        {
            // Register the antigravity engine (the per-role default for jobs) and the
            // claude engine (E5 cross-use: claude drives jobs through
            // the engine-aware runner and reports its capabilities) so
            // /api/v1/jobs and /api/v1/capabilities resolve them through the
            // trait (E3/E5).
            let mut registry = crate::engine::AntigravityEngine::build_registry_with_auth(
                Arc::clone(&state),
                Arc::clone(&auth),
            );
            // The claude job engine's capabilities and registry presence come
            // from the trait; the launcher is the engine-aware runner
            // (`meta.engine == "claude-code"`), not the trait's in-memory driver.
            registry.register(std::sync::Arc::new(
                crate::engine::claude_code::ClaudeCodeEngine::new(
                    state.claude_code_path.clone(),
                    None,
                )
                .with_config(std::sync::Arc::clone(&state)),
            ));
            // The opencode job engine: the same trait surface as the
            // antigravity/claude job engines, driven by the engine-aware runner
            // (`meta.engine == "opencode"`); it reports its capabilities and
            // resolves via request/config through the registry.
            registry.register(std::sync::Arc::new(
                crate::engine::opencode::OpenCodeEngine::new(Arc::clone(&state)),
            ));
            // The emulation layer drives job-mode control against the real job
            // rows, so the wrappers get the host config (S2: the
            // emulated interrupt terminates the job's child process group).
            registry.attach_config(Arc::clone(&state));
            // Arm the E4 emulation for every control endpoint each inner
            // engine lacks: claude interrupt/pause/fork/compact/revert and antigravity
            // fork/compact/revert become emulated (never unsupported), so no
            // /api/v1/jobs control route answers 501 because of the engine.
            registry.enable_all_emulated();
            let engines = std::sync::Arc::new(registry);
            // The opencode models cache is warmed at startup only when
            // opencode is the configured default engine (see
            // `prepare_default_engine_home`), so a worker that serves another
            // engine does not pay for a cold-start probe of opencode.
            server::obs::add_observability(
                server::router_with_engines(state.clone(), auth, rc_state.clone(), engines),
                auth_state.clone(),
                ready,
                state_metrics,
            )
        }
        #[cfg(not(feature = "engine"))]
        {
            server::obs::add_observability(
                server::router_with_rc(state.clone(), auth, rc_state.clone()),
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

    let (start_supervisor, warning) = supervisor::should_start_supervisor(
        state.remote_control,
        state.remote_control_autostart,
        state.default_engine.as_deref(),
    );
    if let Some(msg) = warning {
        tracing::warn!(
            component = "supervisor",
            error = %msg,
            action = "degraded",
            "remote-control warning"
        );
    }
    let supervisor_handle = if start_supervisor {
        Some(supervisor::start_supervisor(
            state.clone(),
            rc_state.suppressed.clone(),
        ))
    } else {
        None
    };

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

    if let Some(handle) = supervisor_handle {
        handle.abort();
    }

    let grace = std::time::Duration::from_secs(state.shutdown_grace_secs);
    let drained = crate::core::commands::shutdown::terminate_running_jobs_gracefully(&state, grace);
    if !drained.is_empty() {
        tracing::info!(
            component = "worker",
            count = drained.len(),
            jobs = %drained.join(", "),
            "graceful shutdown: sent SIGTERM to running job(s)"
        );
    }
    Ok(())
}

/// Resolves the worker's configured default engine. When unset it falls back
/// to the per-role default for jobs (`antigravity`), mirroring the engine
/// selection precedence a job uses when it names no engine. The returned id is
/// the stable engine identifier string, so this does not depend on the
/// optional `engine` feature (the worker compiles in both feature sets).
pub(crate) fn default_engine_for(config: &Config) -> &str {
    config
        .default_engine
        .as_deref()
        .filter(|e| !e.trim().is_empty())
        .unwrap_or("antigravity")
}

/// Prepares the home of the worker's configured default engine at startup.
///
/// Only the named engine is prepared; the others are prepared on-demand before
/// a job or session that runs them, so a worker that serves one engine never
/// prepares (or logs for) the engines it will never start. Every step is
/// best-effort and never fatal: a missing binary or an unreadable mount only
/// degrades the affected channel (the A2A hook never fires) and the worker
/// still starts. The slow parts run in the background so `/healthz` binds
/// immediately: the opencode home (`prepare_opencode_home`, waited on by the
/// job/session start via its flock) and the antigravity `plugin install`
/// (external binary, up to `INSTALL_TIMEOUT`). The fast antigravity home
/// directory is still created synchronously.
pub(crate) fn prepare_default_engine_home(config: &Config, engine: &str, home: &std::path::Path) {
    match engine {
        "antigravity" => {
            // antigravity's home (~/.gemini/config) is created here as the
            // server's uid, so a root-owned directory created by a kubelet
            // subPath mount cannot block antigravity. This is fast (a directory
            // plus an optional mcp_config.json) and stays synchronous; the
            // `antigravity plugin install` below is the slow part (it shells out
            // to the antigravity binary and can take up to INSTALL_TIMEOUT), so
            // it runs in the background and /healthz binds immediately.
            if let Err(e) = antigravity_home::prepare_antigravity_home(
                home,
                config.antigravity_mcp_source.as_deref(),
            ) {
                tracing::error!(
                    component = "worker",
                    engine = "antigravity",
                    error = %e,
                    action = "degraded",
                    "antigravity home setup failed"
                );
            }
            // The A2A hook channel (phase 2): install the NATIVE antigravity
            // plugin (flat PreInvocation/PostInvocation/Stop handler lists) via
            // `antigravity plugin install`. The content is run-independent
            // (each hook reads the run's inbox from the environment), so one
            // install covers every run; it never touches the user's other
            // plugins. Best effort, never fatal, and backgrounded so it cannot
            // delay the /healthz bind.
            let state_root = config.state_root.clone();
            let antigravity_path = config.antigravity_path.clone();
            let home = home.to_path_buf();
            std::thread::spawn(move || {
                match antigravity_plugin::install(&state_root, &antigravity_path, &home) {
                    Ok(()) => tracing::info!(
                        component = "a2a",
                        engine = "antigravity",
                        plugin_dir = %antigravity_plugin::plugin_dir_for(&state_root).display(),
                        "antigravity A2A plugin installed, hook channel armed"
                    ),
                    Err(e) => {
                        tracing::warn!(
                            component = "a2a",
                            engine = "antigravity",
                            error = %e,
                            action = "degraded",
                            "antigravity A2A plugin install failed"
                        )
                    }
                }
            });
        }
        "opencode" => {
            // The A2A injection channels and prebaked dependency
            // seeding run in the background so /healthz binds immediately;
            // opencode job/session starts and probes call prepare_opencode_home
            // and wait on the same flock before launching opencode.
            let home = home.to_path_buf();
            std::thread::spawn(move || {
                if let Err(e) = opencode_config::prepare_opencode_home(&home) {
                    tracing::warn!(
                        component = "a2a",
                        engine = "opencode",
                        error = %e,
                        action = "degraded",
                        "opencode A2A setup failed"
                    );
                } else {
                    tracing::info!(
                        component = "a2a",
                        engine = "opencode",
                        config_dir = %opencode_config::config_dir_for(&home).display(),
                        "opencode A2A plugin and config written, hook/tool_result channels armed"
                    );
                }
            });
            // Warm the opencode models cache in the background so the first
            // client /api/v1/models call does not pay a cold-start probe. The
            // cache is an engine-layer facility, so it is only warmed when the
            // engine feature is compiled in.
            #[cfg(feature = "engine")]
            crate::engine::opencode::warm_opencode_models_cache(config);
        }
        _ => {
            // claude-code (and any future engine) has no home directory to
            // prepare at startup: its configuration is written per session
            // (`claude_code_config::ensure_a2a_hooks`), so there is nothing to
            // prepare eagerly.
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;
    use std::path::Path;
    use std::time::{Duration, Instant};

    /// Polls for `path` to exist (the opencode startup prep runs on a
    /// background thread without a join handle, so the test waits for its
    /// deterministic artifact).
    fn poll_exists(path: &Path, timeout: Duration) -> bool {
        let start = Instant::now();
        while start.elapsed() < timeout {
            if path.exists() {
                return true;
            }
            std::thread::sleep(Duration::from_millis(50));
        }
        path.exists()
    }

    /// A Config that points every engine binary and the state root at a
    /// throwaway temp location, so no real binary is ever probed or written.
    fn test_config(engine: Option<&str>, temp: &Path, home: &Path) -> Config {
        Config {
            default_engine: engine.map(|e| e.to_string()),
            state_root: temp.join("state"),
            home: home.to_path_buf(),
            antigravity_mcp_source: None,
            antigravity_path: temp.join("bin").join("antigravity"),
            opencode_path: temp.join("bin").join("opencode"),
            ..Default::default()
        }
    }

    #[test]
    fn default_engine_for_returns_the_configured_engine() {
        for engine in ["opencode", "claude-code", "antigravity"] {
            let config = Config {
                default_engine: Some(engine.to_string()),
                ..Default::default()
            };
            assert_eq!(default_engine_for(&config), engine);
        }
    }

    #[test]
    fn default_engine_for_falls_back_to_antigravity() {
        let none = Config::default();
        assert_eq!(default_engine_for(&none), "antigravity");
        for blank in [Some(""), Some("   ")] {
            let config = Config {
                default_engine: blank.map(|b| b.to_string()),
                ..Default::default()
            };
            assert_eq!(
                default_engine_for(&config),
                "antigravity",
                "blank default_engine falls back to the per-role job default"
            );
        }
    }

    #[test]
    fn startup_opencode_prepares_only_the_opencode_home() {
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        let config = test_config(Some("opencode"), t.path(), &home);
        fs::create_dir_all(&home).unwrap();

        prepare_default_engine_home(&config, default_engine_for(&config), &home);

        // The opencode home carries the merged opencode.json (the plugin
        // entry and the a2a MCP server) once the background prep finishes.
        let opencode_config = home.join(".config").join("opencode").join("opencode.json");
        assert!(
            poll_exists(&opencode_config, Duration::from_secs(30)),
            "opencode.json was not prepared: {}",
            opencode_config.display()
        );
        // The antigravity home is never created by an opencode worker.
        assert!(
            !home.join(".gemini").exists(),
            "an opencode worker must not prepare the antigravity home"
        );
    }

    #[test]
    fn startup_antigravity_prepares_only_the_antigravity_home() {
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        let config = test_config(Some("antigravity"), t.path(), &home);
        fs::create_dir_all(&home).unwrap();

        prepare_default_engine_home(&config, default_engine_for(&config), &home);

        // The antigravity home (~/.gemini/config) is created synchronously.
        assert!(
            home.join(".gemini").join("config").is_dir(),
            "the antigravity home must be prepared"
        );
        // The opencode home is never created by an antigravity worker.
        assert!(
            !home.join(".config").join("opencode").exists(),
            "an antigravity worker must not prepare the opencode home"
        );
    }

    #[test]
    fn startup_claude_code_prepares_no_engine_home() {
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        let config = test_config(Some("claude-code"), t.path(), &home);
        fs::create_dir_all(&home).unwrap();

        prepare_default_engine_home(&config, default_engine_for(&config), &home);

        assert!(
            !home.join(".gemini").exists(),
            "a claude-code worker must not prepare the antigravity home"
        );
        assert!(
            !home.join(".config").join("opencode").exists(),
            "a claude-code worker must not prepare the opencode home"
        );
    }

    #[test]
    fn parallel_home_preparation_is_isolated_across_threads() {
        let handles: Vec<_> = (0..12)
            .map(|i| {
                std::thread::spawn(move || {
                    let t = tempfile::tempdir().unwrap();
                    let home = t.path().join("home");
                    fs::create_dir_all(&home).unwrap();
                    let engine = if i % 2 == 0 {
                        "opencode"
                    } else {
                        "antigravity"
                    };
                    let config = test_config(Some(engine), t.path(), &home);
                    prepare_default_engine_home(&config, engine, &home);
                    if engine == "opencode" {
                        let oc = home.join(".config").join("opencode").join("opencode.json");
                        assert!(
                            poll_exists(&oc, Duration::from_secs(30)),
                            "thread {i}: opencode.json was not prepared"
                        );
                        assert!(
                            !home.join(".gemini").exists(),
                            "thread {i}: opencode worker must not create .gemini"
                        );
                    } else {
                        assert!(
                            home.join(".gemini").join("config").is_dir(),
                            "thread {i}: antigravity worker must create .gemini/config"
                        );
                        assert!(
                            !home.join(".config").join("opencode").exists(),
                            "thread {i}: antigravity worker must not create .config/opencode"
                        );
                    }
                })
            })
            .collect();
        for h in handles {
            h.join().unwrap();
        }
    }
}
