//! The daemon of an agent (`kubeadp-agent run`): one program for an agent that
//! hosts jobs, sessions or both.
//!
//! `KUBEADP_HOSTS` (`jobs`, `sessions` or `jobs,sessions`; empty means both)
//! selects the parts that are started:
//!
//! - jobs only: the job API ([`crate::worker::entry`]);
//! - sessions: the session supervisor with the same API plus the sessions
//!   routes ([`crate::orchestrate::entry`]), and with `jobs` also everything
//!   an agent with jobs does at start, in the background and at shutdown.
//!
//! That part exists once, here: [`prepare_jobs`], [`spawn_job_timers`],
//! [`drain_jobs`], [`job_engines`] and [`job_counts`].

use std::net::SocketAddr;
use std::path::Path;
use std::sync::Arc;

use crate::core::config::Config;
use crate::core::runner::mark_child_subreaper;
use crate::worker::{antigravity_home, antigravity_plugin, opencode_config, recovery};

/// Selects what the agent hosts (set by the operator from `spec.hosts`).
pub const HOSTS_ENV: &str = "KUBEADP_HOSTS";

/// What an agent hosts.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Hosts {
    pub jobs: bool,
    pub sessions: bool,
}

impl Hosts {
    pub const JOBS: Hosts = Hosts {
        jobs: true,
        sessions: false,
    };
    pub const SESSIONS: Hosts = Hosts {
        jobs: false,
        sessions: true,
    };
    pub const BOTH: Hosts = Hosts {
        jobs: true,
        sessions: true,
    };

    /// Parses a comma-separated list; an empty one means both.
    pub fn parse(value: &str) -> Result<Hosts, String> {
        let mut hosts = Hosts {
            jobs: false,
            sessions: false,
        };
        let mut named = false;
        for item in value.split(',').map(str::trim).filter(|s| !s.is_empty()) {
            named = true;
            match item {
                "jobs" => hosts.jobs = true,
                "sessions" => hosts.sessions = true,
                other => {
                    return Err(format!(
                        "{HOSTS_ENV}: unknown value '{other}' (expected 'jobs' or 'sessions')"
                    ))
                }
            }
        }
        Ok(if named { hosts } else { Hosts::BOTH })
    }

    pub fn from_env() -> Result<Hosts, String> {
        match std::env::var(HOSTS_ENV) {
            Ok(value) => Hosts::parse(&value),
            Err(std::env::VarError::NotPresent) => Ok(Hosts::BOTH),
            Err(e) => Err(format!("{HOSTS_ENV}: {e}")),
        }
    }
}

/// Prepares the agent for jobs: engine home, workspace layout, reaper,
/// continuation of the jobs a restart interrupted, credentials of finished
/// jobs. `config` must come from [`Config::load_skipping_startup_scan`], and
/// nothing may persist job statuses before this ran.
pub fn prepare_jobs(config: &Config) {
    // The single engine this worker serves by default. Only this engine's home
    // is prepared at startup; the other engines are prepared on-demand before
    // a job or session that runs them (opencode through
    // `opencode_config::prepare_opencode_home` and its lock, antigravity
    // through `antigravity_home::prepare_antigravity_home`).
    let engine = default_engine_for(config);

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

    // Only the worker's configured default engine is prepared here. Each
    // engine's home is prepared once at startup so the first job or session
    // does not pay for it; engines this worker does not serve by default are
    // prepared on-demand before a job or session that runs them (opencode
    // through `opencode_config::prepare_opencode_home`, antigravity through
    // `antigravity_home::prepare_antigravity_home`), so nothing here blocks or
    // logs for an engine the worker will never start.
    prepare_default_engine_home(config, engine, &config.home);
    tracing::debug!(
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
    let continued = recovery::continue_interrupted_jobs(config);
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

    // Remove the message-socket folders of finished runs left behind by a
    // launcher that died (or an agent restart) while a run was live.
    #[cfg(feature = "a2a")]
    {
        let swept_socks =
            crate::core::a2a::delivery_sock::sweep_orphan_delivery_dirs(&config.state_root);
        if swept_socks > 0 {
            tracing::info!(
                component = "worker",
                count = swept_socks,
                "removed message socket folders of finished runs"
            );
        }
    }
}

/// Starts the background work every agent has, whatever it hosts. Must be called
/// inside a tokio runtime.
pub fn spawn_shared_timers(config: &Config) {
    if let Err(e) = crate::core::storage_usage::spawn_timer(config.clone()) {
        tracing::warn!(
            component = "worker",
            error = %e,
            action = "degraded",
            "storage use is not measured"
        );
    }

    // Unified per-agent sign-in synchroniser: runs once per agent for all
    // sessions and jobs together, checking file stamps every 3 s and skipping
    // unchanged files so idle agents do no parsing work.
    {
        let sync_config: Arc<crate::core::config::Config> = Arc::new(config.clone());
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(std::time::Duration::from_secs(3));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            let watcher = Arc::new(std::sync::Mutex::new(
                crate::core::run_home::SignInWatcher::new(),
            ));
            loop {
                ticker.tick().await;
                let cfg = Arc::clone(&sync_config);
                let w = Arc::clone(&watcher);
                let _ = tokio::task::spawn_blocking(move || {
                    let mut guard = w.lock().unwrap_or_else(|e| e.into_inner());
                    if let Err(e) = guard.sync_if_changed(
                        &cfg.sandbox_home,
                        &cfg.state_root,
                        crate::core::run_home::SIGN_IN,
                    ) {
                        tracing::warn!(
                            component = "sign-in",
                            error = %format!("{e:#}"),
                            action = "retry",
                            "failed to synchronise sign-in copies across runs"
                        );
                    }
                })
                .await;
            }
        });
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
}

/// Starts the background work of an agent with jobs. Must be called inside a
/// tokio runtime.
pub fn spawn_job_timers(config: &Config) {
    // Messages parked in the queue of a run (the engine was still starting, or
    // the agent restarted) go into the conversation once it is reachable.
    #[cfg(feature = "engine")]
    crate::worker::queue_supervisor::start(config.state_root.clone());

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
                    // Leave the message-socket folders of finished runs to the
                    // periodic sweep too, not just startup.
                    #[cfg(feature = "a2a")]
                    let _ = crate::core::a2a::delivery_sock::sweep_orphan_delivery_dirs(
                        &cfg.state_root,
                    );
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
}

/// Ends the running jobs at shutdown: each gets SIGTERM and up to the
/// configured grace period to write its final state; a restart continues it.
pub fn drain_jobs(config: &Config) {
    let grace = std::time::Duration::from_secs(config.shutdown_grace_secs);
    let drained = crate::core::commands::shutdown::terminate_running_jobs_gracefully(config, grace);
    if !drained.is_empty() {
        tracing::info!(
            component = "worker",
            count = drained.len(),
            jobs = %drained.join(", "),
            "graceful shutdown: sent SIGTERM to running job(s)"
        );
    }
}

/// Starts the liveness listener with a heartbeat of the current tokio
/// runtime. The address is `AGENT_RUN_LIVENESS_LISTEN`; without it the port is
/// derived from `api`, and without both there is no listener.
pub fn spawn_liveness(api: Option<SocketAddr>) {
    // The liveness listener runs on its own OS thread, runtime and port so
    // the probe answers even when every worker thread of the main runtime is
    // blocked (see crate::liveness).
    let Some(listen) = std::env::var(crate::liveness::LIVENESS_LISTEN_ENV)
        .ok()
        .and_then(|v| v.parse::<SocketAddr>().ok())
        .or_else(|| {
            api.map(|a| {
                SocketAddr::from((
                    [0, 0, 0, 0],
                    a.port().saturating_add(crate::liveness::PORT_OFFSET),
                ))
            })
        })
    else {
        return;
    };
    // Liveness heartbeat: a task on this runtime keeps ticking an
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
    match crate::liveness::spawn(
        listen,
        Arc::clone(&liveness_heartbeat),
        crate::liveness::MAX_HEARTBEAT_AGE,
        None,
    ) {
        Ok(_) => {
            tracing::debug!(component = "worker", listen = %listen, "liveness listener started")
        }
        Err(e) => {
            tracing::error!(
                component = "worker",
                listen = %listen,
                error = %e,
                action = "degraded",
                "failed to start liveness listener"
            )
        }
    }
}

/// Jobs per status, for `/metrics`.
pub fn job_counts(state_root: &Path) -> Vec<(String, u64)> {
    let Ok(jobs) = crate::core::job::list_jobs(state_root, None) else {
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
            crate::core::job::compute_status(&job, state_root).as_str()
        };
        *counts.entry(status).or_default() += 1;
    }
    counts
        .into_iter()
        .map(|(k, v)| (k.to_string(), v))
        .collect()
}

/// The engines of the agent, with the emulated controls armed.
/// `session_engine` is the default for sessions.
#[cfg(feature = "engine")]
pub fn job_engines(
    config: &Arc<Config>,
    auth: &Arc<crate::core::auth::AuthManager>,
    session_engine: Option<&str>,
) -> Arc<crate::engine::EngineRegistry> {
    // Register the antigravity engine (the per-role default for jobs) and the
    // claude engine (E5 cross-use: claude drives jobs through
    // the engine-aware runner and reports its capabilities) so
    // /api/v1/jobs and /api/v1/capabilities resolve them through the
    // trait (E3/E5).
    let mut registry = crate::engine::AntigravityEngine::build_registry_with_auth(
        Arc::clone(config),
        Arc::clone(auth),
    );
    // The claude job engine's capabilities and registry presence come
    // from the trait; the launcher is the engine-aware runner
    // (`meta.engine == "claude-code"`), not the trait's in-memory driver.
    registry.register(std::sync::Arc::new(
        crate::engine::claude_code::ClaudeCodeEngine::new(config.claude_code_path.clone(), None)
            .with_config(std::sync::Arc::clone(config)),
    ));
    // The opencode job engine: the same trait surface as the
    // antigravity/claude job engines, driven by the engine-aware runner
    // (`meta.engine == "opencode"`); it reports its capabilities and
    // resolves via request/config through the registry.
    registry.register(std::sync::Arc::new(
        crate::engine::opencode::OpenCodeEngine::new(Arc::clone(config)),
    ));
    // The emulation layer drives job-mode control against the real job
    // rows, so the wrappers get the host config (S2: the
    // emulated interrupt terminates the job's child process group).
    registry.attach_config(Arc::clone(config));
    // Arm the E4 emulation for every control endpoint each inner
    // engine lacks: claude interrupt/pause/fork/compact/revert and antigravity
    // fork/compact/revert become emulated (never unsupported), so no
    // /api/v1/jobs control route answers 501 because of the engine.
    registry.enable_all_emulated();
    if let Some(engine) = session_engine.filter(|s| !s.trim().is_empty()) {
        registry.set_default(crate::engine::RunKind::Session, engine.to_string());
    }
    std::sync::Arc::new(registry)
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

    #[test]
    fn hosts_are_read_from_a_list_and_default_to_both() {
        assert_eq!(Hosts::parse(""), Ok(Hosts::BOTH));
        assert_eq!(Hosts::parse("jobs"), Ok(Hosts::JOBS));
        assert_eq!(Hosts::parse(" sessions "), Ok(Hosts::SESSIONS));
        assert_eq!(Hosts::parse("jobs,sessions"), Ok(Hosts::BOTH));
        assert!(Hosts::parse("worker").is_err());
    }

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
