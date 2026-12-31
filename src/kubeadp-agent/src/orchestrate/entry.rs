//! Entry point for the agent-orchestrate role (the former
//! `agent-orchestrate` crate main). Kept in the library so both the
//! `kubeadp-agent` role dispatcher and the thin `agent-orchestrate`
//! binary wrapper run identical code with identical behaviour.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

use crate::orchestrate::config::SupervisorConfig;
use crate::orchestrate::logging::{log_error, log_event};
use crate::orchestrate::session::run_session_loop;
use crate::orchestrate::session_control::{take_restart, SessionControl, SessionControlRegistry};
use crate::orchestrate::session_log::SessionLogs;
use crate::orchestrate::state::{
    check_status, import_legacy_state, load_supervisor_state, save_shared_state, SessionState,
    SessionStatus, StatusCheckError, SupervisorState,
};

static SHUTDOWN: AtomicBool = AtomicBool::new(false);

extern "C" fn signal_handler(sig: libc::c_int) {
    if sig == libc::SIGTERM || sig == libc::SIGINT || sig == libc::SIGHUP {
        SHUTDOWN.store(true, Ordering::SeqCst);
    }
}

fn register_signals() {
    unsafe {
        let mut sa: libc::sigaction = std::mem::zeroed();
        sa.sa_sigaction = signal_handler as *const () as usize;
        sa.sa_flags = libc::SA_RESTART;
        libc::sigemptyset(&mut sa.sa_mask);

        libc::sigaction(libc::SIGTERM, &sa, std::ptr::null_mut());
        libc::sigaction(libc::SIGINT, &sa, std::ptr::null_mut());
        libc::sigaction(libc::SIGHUP, &sa, std::ptr::null_mut());
    }
}

fn print_help() {
    eprintln!(
        "Usage:
  kubeadp-agent orchestrator [run] [--config <path>]
  kubeadp-agent orchestrator print-config [--config <path>]
  kubeadp-agent orchestrator status [--config <path>] [--state-file <path>] [--stale-threshold-secs <secs>]
  kubeadp-agent orchestrator --help
"
    );
}

/// Runs the supervisor or one of its commands. `hosts.jobs` makes the agent
/// host jobs next to the sessions.
pub fn run_with_args(args: &[String], hosts: crate::daemon::Hosts) {
    let mut cmd = "run";
    let mut config_path: Option<PathBuf> = None;
    let mut state_file_override: Option<PathBuf> = None;
    let mut stale_thresh_override: Option<f64> = None;

    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "run" => {
                cmd = "run";
                i += 1;
            }
            "print-config" => {
                cmd = "print-config";
                i += 1;
            }
            "status" => {
                cmd = "status";
                i += 1;
            }
            "--config" | "-c" => {
                if i + 1 < args.len() {
                    config_path = Some(PathBuf::from(&args[i + 1]));
                    i += 2;
                } else {
                    eprintln!("Error: --config requires a path argument");
                    std::process::exit(1);
                }
            }
            "--state-file" | "-s" => {
                if i + 1 < args.len() {
                    state_file_override = Some(PathBuf::from(&args[i + 1]));
                    i += 2;
                } else {
                    eprintln!("Error: --state-file requires a path argument");
                    std::process::exit(1);
                }
            }
            "--stale-threshold-secs" => {
                if i + 1 < args.len() {
                    if let Ok(v) = args[i + 1].parse::<f64>() {
                        stale_thresh_override = Some(v);
                        i += 2;
                    } else {
                        eprintln!("Error: --stale-threshold-secs requires a number");
                        std::process::exit(1);
                    }
                } else {
                    eprintln!("Error: --stale-threshold-secs requires a number argument");
                    std::process::exit(1);
                }
            }
            "--help" | "-h" => {
                print_help();
                std::process::exit(0);
            }
            other => {
                eprintln!("Unknown argument: {}", other);
                print_help();
                std::process::exit(1);
            }
        }
    }

    match cmd {
        "print-config" => print_supervisor_config(config_path),
        "run" => run_supervisor(config_path, hosts),
        "status" => {
            check_supervisor_status(config_path, state_file_override, stale_thresh_override)
        }
        _ => {
            print_help();
            std::process::exit(1);
        }
    }
}

fn check_supervisor_status(
    config_path: Option<PathBuf>,
    _state_file_override: Option<PathBuf>,
    stale_thresh_override: Option<f64>,
) {
    let cfg = load_base_config(config_path);
    let stale_threshold = stale_thresh_override.unwrap_or(cfg.stale_heartbeat_secs);

    // The supervisor state lives in the shared per-pod state database
    // (`<state_root>/state.sqlite`, next to the jobs table); the deprecated
    // `--state-file` flag and the `state_file` config key are accepted but
    // ignored. The state root comes from the shared core config resolution
    // (AGENT_RUN_STATE_ROOT / config.toml / default).
    let state_root = match crate::core::config::Config::load() {
        Ok(c) => c.state_root,
        Err(e) => {
            eprintln!("Failed to resolve the supervisor state store: {:#}", e);
            std::process::exit(3);
        }
    };
    let state = match load_supervisor_state(&state_root) {
        Ok(Some(s)) => s,
        // Inside a supervised session the state root is the session's own and
        // holds no supervisor state: ask the daemon on its loopback address.
        Ok(None) => {
            let listen = crate::orchestrate::http_server::listen_addr_from_env();
            let addr = probe_addr_from_listen(&listen);
            match query_local_readyz(&addr) {
                Ok((code, body)) => {
                    println!("{}", format_readyz_output(&addr, code, &body));
                    if code == 200 {
                        std::process::exit(0);
                    }
                    eprintln!("Probe check failed: http://{addr}/readyz returned HTTP {code}");
                    std::process::exit(1);
                }
                Err(e) => {
                    eprintln!(
                        "Failed to read supervisor status: no supervisor state in {} and http://{addr}/readyz is unreachable ({e})",
                        crate::core::job::state_db_path(&state_root).display()
                    );
                    std::process::exit(3);
                }
            }
        }
        Err(e) => {
            eprintln!("Failed to read supervisor state: {}", e);
            std::process::exit(3);
        }
    };

    // Print state JSON to stdout
    if let Ok(json_str) = serde_json::to_string_pretty(&state) {
        println!("{}", json_str);
    }

    // A dead supervisor process is never healthy: a SIGKILLed supervisor
    // leaves no final heartbeat write, so liveness is checked alongside the
    // heartbeat age. The check reads the /proc process STATE, which treats a
    // zombie (killed but not yet reaped by its parent) as dead — a
    // kill(pid, 0) liveness probe would keep answering "alive" for a zombie
    // and make the verdict depend on the child being reaped. The stopped
    // statuses (a graceful stop writes `stopped`) keep their own exit code 4.
    let any_session_stopped = state
        .sessions
        .values()
        .any(|s| s.status == SessionStatus::Stopped);
    if state.status != "stopped"
        && !any_session_stopped
        && !supervisor_process_alive(state.supervisor_pid)
    {
        eprintln!(
            "Probe check failed: supervisor process {} is not running (dead or zombie)",
            state.supervisor_pid
        );
        std::process::exit(1);
    }

    match check_status(&state, stale_threshold) {
        Ok(()) => {
            std::process::exit(0);
        }
        Err(StatusCheckError::StaleHeartbeat {
            age_secs,
            threshold_secs,
        }) => {
            eprintln!(
                "Probe check failed: heartbeat is stale (age: {:.1}s > threshold: {:.1}s)",
                age_secs, threshold_secs
            );
            std::process::exit(1);
        }
        Err(StatusCheckError::SessionFailed { failed_sessions }) => {
            eprintln!(
                "Probe check failed: session(s) in failed state: {:?}",
                failed_sessions
            );
            std::process::exit(2);
        }
        Err(StatusCheckError::Stopped { reason }) => {
            eprintln!("Probe check failed: {}", reason);
            std::process::exit(4);
        }
    }
}

/// Converts a bind address (such as `0.0.0.0:8002` or `[::]:8002`) into a
/// loopback address suitable for probing the local daemon.
fn probe_addr_from_listen(listen: &str) -> String {
    if let Some(port) = listen.strip_prefix("0.0.0.0:") {
        format!("127.0.0.1:{port}")
    } else if let Some(port) = listen.strip_prefix("[::]:") {
        format!("[::1]:{port}")
    } else if let Some(port) = listen.strip_prefix(':') {
        format!("127.0.0.1:{port}")
    } else {
        listen.to_string()
    }
}

/// Sends a plain HTTP/1.1 `GET /readyz` request to `addr` and returns
/// `(status_code, body)`.
fn query_local_readyz(addr: &str) -> std::io::Result<(u16, String)> {
    use std::io::{Read, Write};
    use std::net::{TcpStream, ToSocketAddrs};
    let sock_addr = addr.to_socket_addrs()?.next().ok_or_else(|| {
        std::io::Error::new(std::io::ErrorKind::InvalidInput, "no socket address")
    })?;
    let mut stream = TcpStream::connect_timeout(&sock_addr, Duration::from_secs(2))?;
    let _ = stream.set_read_timeout(Some(Duration::from_secs(2)));
    let _ = stream.set_write_timeout(Some(Duration::from_secs(2)));
    let req = format!("GET /readyz HTTP/1.1\r\nHost: {addr}\r\nConnection: close\r\n\r\n");
    stream.write_all(req.as_bytes())?;
    let mut buf = String::new();
    stream.read_to_string(&mut buf)?;
    let (head, body) = buf
        .split_once("\r\n\r\n")
        .or_else(|| buf.split_once("\n\n"))
        .unwrap_or((buf.as_str(), ""));
    let code = head
        .lines()
        .next()
        .and_then(|line| line.split_whitespace().nth(1))
        .and_then(|tok| tok.parse::<u16>().ok())
        .ok_or_else(|| {
            std::io::Error::new(std::io::ErrorKind::InvalidData, "invalid HTTP status")
        })?;
    Ok((code, body.trim().to_string()))
}

fn format_readyz_output(addr: &str, code: u16, body: &str) -> String {
    if let Ok(val) = serde_json::from_str::<serde_json::Value>(body) {
        if let Ok(pretty) = serde_json::to_string_pretty(&val) {
            return pretty;
        }
    }
    serde_json::to_string_pretty(&serde_json::json!({
        "status": if code == 200 { "ok" } else { "error" },
        "httpStatus": code,
        "endpoint": format!("http://{}/readyz", addr),
        "detail": body,
    }))
    .unwrap_or_else(|_| body.to_string())
}

/// Whether the process `pid` is running: a missing /proc entry or a zombie
/// (process state `Z`, killed but not yet reaped by its parent) is a dead
/// process. A zombie still answers `kill(pid, 0)` like a live process, so
/// the /proc state read is what keeps the status probe independent of the
/// child being reaped.
fn supervisor_process_alive(pid: u32) -> bool {
    match crate::core::reaper::proc_pid_state(pid) {
        Some('Z') => false,
        Some(_) => true,
        None => false,
    }
}

fn load_base_config(config_path: Option<PathBuf>) -> SupervisorConfig {
    let env_config = std::env::var("AGENT_ORCHESTRATE_CONFIG")
        .ok()
        .or_else(|| std::env::var("CLAUDE_SUPERVISOR_CONFIG").ok());
    let etc_path = Path::new("/etc/agent-orchestrate/config.json");
    let mut cfg = match crate::orchestrate::config::resolve_base_config_from_sources(
        config_path.as_deref(),
        env_config.as_deref(),
        etc_path,
    ) {
        Ok(c) => c,
        Err(e) => {
            log_error(
                "supervisor",
                "gave-up",
                &e.to_string(),
                "configuration error",
            );
            std::process::exit(1);
        }
    };
    if let Err(e) = cfg.validate_durations() {
        log_error("supervisor", "gave-up", &e, "configuration error");
        std::process::exit(1);
    }
    cfg.use_binaries_of_env(|name| std::env::var_os(name));
    for s in &mut cfg.sessions {
        if let Err(e) = s.validate_durations() {
            log_error("supervisor", "gave-up", &e, "configuration error");
            std::process::exit(1);
        }
        // A forbidden grant is dropped, not fatal: the session still starts.
        let name = s.name.clone();
        if let Some(g) = s.grants.as_mut() {
            for w in g.sanitize(&name) {
                log_event(&name, &w);
            }
        }
    }
    cfg
}

fn print_supervisor_config(config_path: Option<PathBuf>) {
    let base = load_base_config(config_path);
    let resolved = match crate::orchestrate::workspaces::resolve_supervisor_config(base) {
        Ok(c) => c,
        Err(e) => {
            eprintln!("Configuration error: {}", e);
            std::process::exit(1);
        }
    };
    match serde_json::to_string_pretty(&resolved) {
        Ok(json_str) => {
            println!("{}", json_str);
            std::process::exit(0);
        }
        Err(e) => {
            eprintln!("Failed to serialize config to JSON: {}", e);
            std::process::exit(1);
        }
    }
}

/// Spawns a single session thread, returning the join handle (or `None` on
/// spawn failure). `control` provides the paused flag the session loop
/// watches; its `running`/`restart` flags are set on respawn paths.
#[allow(clippy::too_many_arguments)]
fn spawn_session_thread(
    name: &str,
    config: &SupervisorConfig,
    state_root: &Path,
    state: &Arc<Mutex<SupervisorState>>,
    _shutdown_flag: &Arc<AtomicBool>,
    control: &Arc<SessionControl>,
    session_logs: &Arc<SessionLogs>,
    events: crate::orchestrate::session_events::SessionEvents,
) -> Option<thread::JoinHandle<()>> {
    // The session thread reads its config from the shared slot at the start
    // of every iteration, so a live remote-control switch (which updates the
    // slot in place) is picked up by the next engine spawn.
    control
        .config_slot
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .use_supervisor_binaries(config);
    let cfg_clone = config.clone();
    let state_root_clone = state_root.to_path_buf();
    let state_clone = Arc::clone(state);
    let shut_clone = Arc::clone(&control.stop_requested);
    control.running.store(true, Ordering::SeqCst);
    let session_logs = session_logs.clone();
    let control_clone = Arc::clone(control);
    let events = events.clone();

    let handle = thread::Builder::new()
        .name(format!("session-{name}"))
        .spawn(move || {
            run_session_loop(
                control_clone,
                cfg_clone,
                state_root_clone,
                state_clone,
                shut_clone,
                session_logs,
                events,
            );
        });

    match handle {
        Ok(h) => Some(h),
        Err(e) => {
            control.running.store(false, Ordering::SeqCst);
            log_error(
                "supervisor",
                "gave-up",
                &e.to_string(),
                "failed to spawn the session thread",
            );
            None
        }
    }
}

struct SupervisorDynamicManager {
    config: SupervisorConfig,
    state_root: PathBuf,
    state: Arc<Mutex<SupervisorState>>,
    shutdown_flag: Arc<AtomicBool>,
    controls: SessionControlRegistry,
    session_logs: Arc<SessionLogs>,
    events: crate::orchestrate::session_events::SessionEvents,
    handles: Arc<Mutex<HashMap<String, thread::JoinHandle<()>>>>,
}

impl SupervisorDynamicManager {
    /// Stops the running session and waits for its end. A session that is still
    /// running after `timeout` is an error: two of them would share one folder.
    /// The caller tries again; the stop stays requested.
    fn stop_and_join(&self, name: &str, timeout: Duration) -> Result<(), String> {
        if let Some(old) = self.controls.get(name) {
            old.stop_requested.store(true, Ordering::SeqCst);
            old.paused.store(true, Ordering::SeqCst);
        }
        let handle = self.handles.lock().unwrap().remove(name);
        if let Some(h) = handle {
            let deadline = Instant::now() + timeout;
            while !h.is_finished() && Instant::now() < deadline {
                thread::sleep(Duration::from_millis(20));
            }
            if h.is_finished() {
                let _ = h.join();
            } else {
                self.handles.lock().unwrap().insert(name.to_string(), h);
                return Err(format!("session {name} is still stopping, try again"));
            }
        }
        Ok(())
    }
}

/// True when the only difference between the two configs is the remote
/// control setting and its name. Such a change is applied to a running
/// session without restarting it (see `SupervisorDynamicManager::apply_session`).
pub(crate) fn differs_only_in_remote_control(
    old: &crate::orchestrate::config::SessionConfig,
    new: &crate::orchestrate::config::SessionConfig,
) -> bool {
    if old.remote_control == new.remote_control && old.remote_name == new.remote_name {
        return false;
    }
    let mut probe = old.clone();
    probe.remote_control = new.remote_control;
    probe.remote_name = new.remote_name.clone();
    probe.config_hash().ok() == new.config_hash().ok()
}

impl crate::server::sessions::DynamicSessionManager for SupervisorDynamicManager {
    fn apply_session(
        &self,
        name: &str,
        session_cfg: crate::orchestrate::config::SessionConfig,
    ) -> Result<(), String> {
        // A change of the remote-control setting alone must not restart the
        // session: update the shared config slot and let the running session
        // thread switch the engine live (the engine's remote-control command
        // once it is quiet, or an engine process restart after a timeout).
        if let Some(ctrl) = self.controls.get(name) {
            let mut cfg = session_cfg.clone();
            cfg.use_supervisor_binaries(&self.config);
            // The slot holds the setting in force; the config of the control
            // is the one the session was applied with.
            let mut slot = ctrl.config_slot.lock().unwrap_or_else(|e| e.into_inner());
            let mut current = slot.clone();
            current.use_supervisor_binaries(&self.config);
            if differs_only_in_remote_control(&current, &cfg) {
                *slot = cfg;
                drop(slot);
                // The hash is that of the config as applied, without the paths
                // of the engine programs, like after every other apply.
                *ctrl.config_hash.lock().unwrap_or_else(|e| e.into_inner()) =
                    session_cfg.config_hash().unwrap_or_default();
                ctrl.rc_switch.store(true, Ordering::SeqCst);
                return Ok(());
            }
        }
        let timeout = Duration::from_secs_f64(
            (session_cfg.kill_wait_secs + session_cfg.kill_grace_secs + 2.0).max(5.0),
        );
        self.stop_and_join(name, timeout)?;

        // The start of the session makes the folder of one with a repository.
        if session_cfg.repository.is_none() {
            crate::orchestrate::session::ensure_session_workdir(&session_cfg.workdir)?;
        }

        let ctrl = Arc::new(SessionControl::with_source(
            session_cfg.clone(),
            crate::orchestrate::session_control::SessionSource::Api,
        ));
        self.controls.insert(ctrl.clone());
        {
            let mut st = self.state.lock().unwrap();
            st.sessions
                .entry(name.to_string())
                .or_insert_with(|| crate::orchestrate::state::SessionState::new(name.to_string()));
        }

        if let Some(h) = spawn_session_thread(
            name,
            &self.config,
            &self.state_root,
            &self.state,
            &self.shutdown_flag,
            &ctrl,
            &self.session_logs,
            self.events.clone(),
        ) {
            self.handles.lock().unwrap().insert(name.to_string(), h);
        }
        Ok(())
    }

    fn remove_session(&self, name: &str) -> Result<(), String> {
        let timeout = self
            .controls
            .get(name)
            .map(|c| {
                Duration::from_secs_f64(
                    (c.config.kill_wait_secs + c.config.kill_grace_secs + 2.0).max(5.0),
                )
            })
            .unwrap_or(Duration::from_secs(5));
        let session = self.controls.get(name).map(|c| c.config.clone());
        self.stop_and_join(name, timeout)?;
        self.controls.remove(name);
        self.state.lock().unwrap().sessions.remove(name);
        if let Some(session) = session {
            crate::orchestrate::session::remove_policy_files(&self.state_root, &session);
            let removed = crate::core::config::Config::load()
                .and_then(|config| crate::orchestrate::session_repo::remove(&config, &session));
            if let Err(e) = removed {
                tracing::warn!(
                    component = "session",
                    session = %name,
                    error = %format!("{e:#}"),
                    action = "degraded",
                    "the folder of the deleted session is left over"
                );
            }
        }
        // The session is gone; its access credentials must not outlive it.
        crate::core::access_token::remove_session(name);
        crate::engine::setup::remove_engine_setup(name);
        Ok(())
    }
}

fn run_supervisor(config_path: Option<PathBuf>, hosts: crate::daemon::Hosts) {
    register_signals();
    if crate::core::reaper::is_pid1() {
        crate::core::reaper::start_reaper_thread();
    }

    let base_config = load_base_config(config_path);
    let config = match crate::orchestrate::workspaces::resolve_supervisor_config(base_config) {
        Ok(c) => c,
        Err(e) => {
            log_error(
                "supervisor",
                "gave-up",
                &e.to_string(),
                "configuration error",
            );
            std::process::exit(1);
        }
    };

    let shutdown_flag = Arc::new(AtomicBool::new(false));

    // The shared per-pod state root: the state database that holds the jobs
    // table AND the supervisor/session state next to it (one db per pod).
    // The supervisor is the only writer of the supervisor/session rows.
    // Loaded once; a store that cannot be opened (corrupt database, bad core
    // config) is a clear fatal error instead of silent state loss.
    // With jobs, the jobs a restart interrupted are continued below; the scan
    // that ends them must not run before that.
    let loaded = if hosts.jobs {
        crate::core::config::Config::load_skipping_startup_scan()
    } else {
        crate::core::config::Config::load()
    };
    let core_config = match loaded {
        Ok(c) => c,
        Err(e) => {
            let mut msg = format!("{e:#}");
            if let Some(hint) = crate::core::job::permission_denied_hint(
                &e,
                std::path::Path::new("the state directory"),
            ) {
                msg.push_str(&format!(" ({hint})"));
            }
            log_error(
                "supervisor",
                "gave-up",
                &msg,
                "failed to open the state store",
            );
            std::process::exit(1);
        }
    };
    let state_root = core_config.state_root.clone();
    if hosts.jobs {
        crate::daemon::prepare_jobs(&core_config);
    }

    // Periodic engine-home log sweep: without jobs there is no per-job data
    // (with jobs their own cleanup does this too), so this only removes
    // the stale engine logs the engines write into the shared HOME (for example
    // the Antigravity CLI logs). It runs shortly after start (a random delay of
    // up to 10 minutes), then every 6 hours, on its own thread (off any async
    // runtime). It never touches sign-in files, settings or session data.
    // Set `gc_max_age_days: 0` to switch the timer off.
    if core_config.gc_max_age_days > 0 && !hosts.jobs {
        let sweep_config = core_config.clone();
        let sweep_max_age_days = core_config.gc_max_age_days;
        thread::Builder::new()
            .name("gc-log-sweep".to_string())
            .spawn(move || {
                thread::sleep(Duration::from_secs(rand::random::<u64>() % 600));
                loop {
                    if SHUTDOWN.load(Ordering::SeqCst) {
                        break;
                    }
                    let cutoff = chrono::Utc::now()
                        - chrono::Duration::days(sweep_max_age_days as i64);
                    let removed = crate::core::commands::gc::sweep_engine_home_logs(
                        &sweep_config,
                        cutoff,
                        false,
                        &mut |_stderr, _line| {},
                    );
                    match removed {
                        Ok(n) if n > 0 => {
                            log_event(
                                "supervisor",
                                &format!(
                                    "Periodic engine log sweep removed {n} stale log file(s) (gc_max_age_days = {}d)",
                                    sweep_max_age_days
                                ),
                            );
                        }
                        Err(e) => {
                            log_error("supervisor", "retry", &e.to_string(), "engine log sweep failed");
                        }
                        _ => {}
                    }
                    // Sleep in small steps so the sweep thread notices shutdown
                    // promptly instead of blocking for a full 6 hours.
                    for _ in 0..(6 * 3600) {
                        if SHUTDOWN.load(Ordering::SeqCst) {
                            break;
                        }
                        thread::sleep(Duration::from_secs(1));
                    }
                }
            })
            .ok();
    }

    // Initialize session states. There is no per-session engine and no silent
    // fallback: every session runs on the Agent's resolved engine, passed by
    // the operator as `AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE` (core config
    // `default_session_engine`). This is the single source of truth that
    // `run_session_iteration` resolves against at spawn time, so the seed
    // below always agrees with the engine actually launched.
    let agent_session_engine = core_config.default_session_engine.clone();

    tracing::info!(
        component = "supervisor",
        version = crate::build_version(),
        hosts_jobs = hosts.jobs,
        hosts_sessions = hosts.sessions,
        engine = agent_session_engine.as_deref().unwrap_or("default"),
        sessions = config.sessions.len(),
        "session supervisor started",
    );

    // One-time import of the legacy JSON state file (the deprecated
    // `state_file` config key): imported once into the state db, then
    // renamed to `*.migrated`.
    match import_legacy_state(&config.state_file, &state_root) {
        Ok(Some(_)) => {
            log_event(
                "supervisor",
                "Imported the legacy JSON state file into the state database",
            );
        }
        Ok(None) => {}
        Err(e) => {
            log_error(
                "supervisor",
                "ignored",
                &e.to_string(),
                "legacy state import skipped",
            );
        }
    }

    let (state, recorded_session_engines) = {
        // Base state: restore the previous supervisor/session state (the
        // state survives a pod restart -- the real gain over the wiped /tmp
        // JSON file) or start fresh.
        let mut restored = match load_supervisor_state(&state_root) {
            Ok(Some(prev)) => {
                tracing::debug!(
                    component = "supervisor",
                    "restored the previous session state from the state database"
                );
                prev
            }
            Ok(None) => SupervisorState::new(std::process::id()),
            Err(e) => {
                log_error(
                    "supervisor",
                    "gave-up",
                    &e.to_string(),
                    "failed to read the supervisor state",
                );
                std::process::exit(1);
            }
        };
        // Refresh the supervisor identity and heartbeat for THIS run; each
        // configured session keeps its crash accounting (restart counts, last
        // exit reason) but gets a fresh attempt (no child process in this pod
        // yet, status Starting until its thread moves it forward).
        restored.supervisor_pid = std::process::id();
        restored.update_heartbeat();
        restored.status = "running".to_string();
        // Capture the engine each persisted session was last recorded on,
        // BEFORE the retain below drops state rows of API-applied sessions.
        // An API session whose recorded engine differs from the Agent's engine
        // is restarted on the Agent's engine with a fresh conversation (its
        // engine-specific transcript is untouched -- nothing is deleted).
        let recorded_session_engines: std::collections::HashMap<String, Option<String>> = restored
            .sessions
            .iter()
            .map(|(name, s)| (name.clone(), s.engine.clone()))
            .collect();
        restored
            .sessions
            .retain(|name, _| config.sessions.iter().any(|s| &s.name == name));
        for sess in &config.sessions {
            let session_state = restored
                .sessions
                .entry(sess.name.clone())
                .or_insert_with(|| SessionState::new(sess.name.clone()));
            session_state.pid = None;
            session_state.start_time = None;
            session_state.start_time_epoch = None;
            session_state.uptime_secs = None;
            session_state.last_health_result = None;
            session_state.status = SessionStatus::Starting;
            session_state.engine = agent_session_engine
                .clone()
                .filter(|s| !s.trim().is_empty());
        }
        (Arc::new(Mutex::new(restored)), recorded_session_engines)
    };

    // Write initial state (into the state database)
    save_shared_state(&state_root, &state);

    // Terminal output of the sessions goes to their own ring buffers (read by
    // the sessions REST API), never to the output of the daemon.
    let session_logs = Arc::new(SessionLogs::from_env());

    // Registry of live per-session control handles, shared with the sessions
    // REST API (pause / resume / restart / tail).
    let controls = SessionControlRegistry::new();
    for session in &config.sessions {
        controls.insert(Arc::new(SessionControl::new(session.clone())));
    }

    // Load persisted API-applied sessions; file-defined sessions take precedence.
    let session_store = crate::state::StateDb::open(&state_root)
        .map(|db| Arc::new(crate::state::sessions::SessionStore::new(db)))
        .map_err(|e| {
            log_error(
                "supervisor",
                "degraded",
                &format!("{e:#}"),
                "failed to open the session store; applied sessions are not restored",
            );
            e
        })
        .ok();
    let mut shadowed_sessions: Vec<String> = Vec::new();
    if let Some(ref store) = session_store {
        match store.list_applied_sessions() {
            Ok(rows) => {
                for row in rows {
                    if controls.contains_key(&row.name) {
                        log_event(
                        "supervisor",
                        &format!(
                            "API-applied session '{}' is shadowed by a file-defined session; ignoring",
                            row.name
                        ),
                    );
                        shadowed_sessions.push(row.name);
                        continue;
                    }
                    match serde_json::from_str::<crate::orchestrate::config::SessionConfig>(
                        &row.config_json,
                    ) {
                        Ok(cfg) => {
                            // Engine isolation: a persisted session recorded on
                            // another engine is restarted on the Agent's engine
                            // with a fresh conversation. Its engine-specific
                            // transcript is left on disk untouched (no data is
                            // deleted); because transcripts are per-engine, the
                            // new engine simply has no conversation to resume.
                            if let Some(recorded) = recorded_session_engines
                                .get(&row.name)
                                .and_then(|e| e.clone())
                                .filter(|e| !e.trim().is_empty())
                            {
                                let agent_eng = agent_session_engine
                                    .clone()
                                    .filter(|s| !s.trim().is_empty());
                                if let Some(agent_eng) = agent_eng {
                                    if recorded != agent_eng {
                                        log_event(
                                            &row.name,
                                            &format!(
                                                "Persisted session '{}' was recorded on engine '{}' but the Agent's engine is '{}'; restarting on '{}' with a new conversation (previous conversation kept, not deleted)",
                                                row.name, recorded, agent_eng, agent_eng
                                            ),
                                        );
                                    }
                                }
                            }
                            controls.insert(Arc::new(
                                crate::orchestrate::session_control::SessionControl::with_source(
                                    cfg,
                                    crate::orchestrate::session_control::SessionSource::Api,
                                ),
                            ));
                        }
                        Err(e) => {
                            log_error(
                                "supervisor",
                                "gave-up",
                                &format!("session '{}': {e}", row.name),
                                "failed to read a persisted session; it is skipped",
                            );
                        }
                    }
                }
            }
            Err(e) => {
                log_error(
                    "supervisor",
                    "degraded",
                    &e.to_string(),
                    "failed to load the persisted sessions",
                );
            }
        }
    }

    // Live session threads, keyed by name.
    let handles: Arc<Mutex<HashMap<String, thread::JoinHandle<()>>>> =
        Arc::new(Mutex::new(HashMap::new()));

    // The persistent, per-session *event* log (facts, not terminal output),
    // shared by every session thread and the sessions API.
    let session_events =
        crate::orchestrate::session_events::SessionEvents::from_store(session_store.clone());

    // Spawn the initial thread for each session (file + persisted API).
    for ctrl in controls.all() {
        let name = ctrl.config.name.clone();
        let handle = spawn_session_thread(
            &name,
            &config,
            &state_root,
            &state,
            &shutdown_flag,
            &ctrl,
            &session_logs,
            session_events.clone(),
        );
        if let Some(h) = handle {
            handles.lock().unwrap().insert(name, h);
        }
    }

    // New commits of the Git server reach the copies of the sessions here.
    {
        let controls = controls.clone();
        let config = core_config.clone();
        thread::Builder::new()
            .name("session-pass-on".to_string())
            .spawn(move || {
                let mut passed = std::collections::HashMap::new();
                loop {
                    thread::sleep(crate::orchestrate::session_repo::PASS_ON_INTERVAL);
                    if SHUTDOWN.load(Ordering::SeqCst) {
                        break;
                    }
                    let sessions: Vec<_> =
                        controls.all().iter().map(|c| c.config.clone()).collect();
                    crate::orchestrate::session_repo::pass_on(&config, &sessions, &mut passed);
                }
            })
            .ok();
    }

    // Periodic per-session access-credential sweep: the token directory of a
    // session the supervisor no longer knows (deleted while the API was down,
    // or left behind by a crashed run) is dropped at most a minute later.
    {
        let sweep_controls = controls.clone();
        thread::Builder::new()
            .name("access-token-sweep".to_string())
            .spawn(move || loop {
                thread::sleep(Duration::from_secs(60));
                if SHUTDOWN.load(Ordering::SeqCst) {
                    break;
                }
                let active: std::collections::HashSet<String> = sweep_controls
                    .all()
                    .into_iter()
                    .map(|c| c.config.name.clone())
                    .collect();
                let removed = crate::core::access_token::sweep_sessions(&active);
                if removed > 0 {
                    log_event(
                        "supervisor",
                        &format!("Dropped access credentials of {removed} unknown session(s)"),
                    );
                }
            })
            .ok();
    }

    let dynamic_manager: Arc<dyn crate::server::sessions::DynamicSessionManager> =
        Arc::new(SupervisorDynamicManager {
            config: config.clone(),
            state_root: state_root.clone(),
            state: state.clone(),
            shutdown_flag: shutdown_flag.clone(),
            controls: controls.clone(),
            session_logs: session_logs.clone(),
            events: session_events.clone(),
            handles: handles.clone(),
        });

    let api_state = crate::server::sessions::SessionsApiState::with_dynamic(
        state.clone(),
        controls.clone(),
        session_logs.clone(),
        session_store,
        Some(dynamic_manager),
        shadowed_sessions,
    );

    // Start the HTTP API: the copied kubeadp-agent router plus the sessions group,
    // on its own tokio runtime in a background thread.
    let http_shutdown = Arc::new(AtomicBool::new(false));
    let _http_thread = match crate::orchestrate::http_server::spawn_http_server_with_state(
        api_state,
        http_shutdown.clone(),
        Arc::new(core_config.clone()),
        hosts,
    ) {
        Ok(t) => Some(t),
        Err(e) => {
            tracing::error!(
                component = "orchestrator",
                error = %format!("{e:#}"),
                action = "gave-up",
                "failed to start HTTP server"
            );
            None
        }
    };

    // Main coordinator heartbeat loop
    let heartbeat_interval = Duration::from_secs_f64(config.heartbeat_interval_secs);
    let mut last_heartbeat = Instant::now();

    while !SHUTDOWN.load(Ordering::SeqCst) {
        // 1. Session lifecycle: detect finished threads (a session thread only
        //    exits on shutdown or a STOP, both recorded as Stopped by the
        //    session loop; anything else under the current handle that ended is
        //    an unexpected exit -> Failed), then respawn any session that asks
        //    for a restart (START-after-stop / RESTART from the sessions API).
        for control in controls.all() {
            let name = control.config.name.clone();

            // Thread completion: the handle is the source of truth. The session
            // loop never exits on a crash (it self-heals with backoff), so a
            // finished thread means STOP or shutdown.
            let finished = handles
                .lock()
                .unwrap()
                .get(&name)
                .is_some_and(|h| h.is_finished());
            if finished {
                let changed = {
                    let mut st = state.lock().unwrap_or_else(|e| e.into_inner());
                    if let Some(sess_st) = st.sessions.get_mut(&name) {
                        if sess_st.status != SessionStatus::Stopped
                            && sess_st.status != SessionStatus::Failed
                        {
                            tracing::error!(
                                component = "supervisor",
                                session = %name,
                                error = "session thread exited unexpectedly",
                                action = "gave-up",
                                "session thread exited unexpectedly; marking session failed"
                            );
                            sess_st.status = SessionStatus::Failed;
                            sess_st.pid = None;
                            sess_st.last_exit_reason = Some("thread-exited".to_string());
                        }
                        true
                    } else {
                        false
                    }
                };
                if changed {
                    save_shared_state(&state_root, &state);
                }
                handles.lock().unwrap().remove(&name);
                control.running.store(false, Ordering::SeqCst);
            }

            // Explicit restart request (START after a stop, or RESTART).
            if take_restart(&control) && !handles.lock().unwrap().contains_key(&name) {
                log_event(&name, "Restart requested; spawning fresh session thread.");
                // Fresh control: the paused flag is an Arc that cannot be
                // swapped in place, so the fresh thread gets its own.
                // The fresh control starts from the shared slot, so a live
                // remote-control switch that updated it is kept across the
                // respawn.
                let fresh = Arc::new(control.respawned());
                if let Some(h) = spawn_session_thread(
                    &name,
                    &config,
                    &state_root,
                    &state,
                    &shutdown_flag,
                    &fresh,
                    &session_logs,
                    session_events.clone(),
                ) {
                    controls.insert(fresh);
                    handles.lock().unwrap().insert(name.clone(), h);
                } else {
                    tracing::error!(
                        component = "supervisor",
                        session = %name,
                        error = "thread spawn failed",
                        action = "gave-up",
                        "failed to spawn fresh session thread"
                    );
                }
            }
        }

        // 2. Periodic heartbeat write + stale-handle sweep.
        if last_heartbeat.elapsed() >= heartbeat_interval {
            {
                let mut st = state.lock().unwrap_or_else(|e| e.into_inner());
                st.update_heartbeat();
            }
            save_shared_state(&state_root, &state);
            last_heartbeat = Instant::now();
        }

        // Small sleep interval for fast shutdown response
        thread::sleep(Duration::from_millis(100));
    }

    // Shutdown initiated
    log_event(
        "supervisor",
        "Shutdown signal received (SIGTERM/SIGINT). Draining sessions...",
    );
    shutdown_flag.store(true, Ordering::SeqCst);

    // Ask the HTTP server (own tokio runtime) to drain and stop accepting.
    http_shutdown.store(true, Ordering::SeqCst);
    if let Some(t) = _http_thread {
        let _ = t.join();
    }

    // The jobs get their own grace period, at the same time as the sessions.
    let job_drain = hosts.jobs.then(|| {
        let config = core_config.clone();
        thread::spawn(move || crate::daemon::drain_jobs(&config))
    });

    // Collect all active child PIDs and their start times from controls / state
    let active_targets: Vec<(u32, Option<u64>)> = {
        let st = state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .iter()
            .filter_map(|(name, s)| {
                let pid = s.pid?;
                let start_time = controls
                    .get(name)
                    .and_then(|c| {
                        let ticks = c.child_start_tracker.load(Ordering::SeqCst);
                        (ticks > 0).then_some(ticks)
                    })
                    .or_else(|| crate::core::job::get_process_start_time(pid));
                Some((pid, start_time))
            })
            .collect()
    };

    // Send SIGTERM to all child process groups with process identity verification
    for &(pid, start_time) in &active_targets {
        crate::orchestrate::pty::signal_process_group_if_target(pid, start_time, libc::SIGTERM);
    }

    // Wait up to shutdown_grace_secs for threads to finish (bounded, never blocking indefinitely on join)
    let grace_start = Instant::now();
    let shutdown_grace = Duration::from_secs_f64(config.shutdown_grace_secs);

    for ctrl in controls.all() {
        ctrl.stop_requested.store(true, Ordering::SeqCst);
    }
    let mut remaining_handles: Vec<thread::JoinHandle<()>> =
        handles.lock().unwrap().drain().map(|(_, h)| h).collect();
    while grace_start.elapsed() < shutdown_grace {
        remaining_handles.retain(|h| !h.is_finished());
        if remaining_handles.is_empty() {
            break;
        }
        thread::sleep(Duration::from_millis(50));
    }

    // Escalate with SIGKILL only to child processes still tracked as live in
    // session state after the grace window (processes reaped during
    // shutdown_grace cleared their `pid` in state and must not be signaled
    // again, avoiding PID reuse hazards). Re-verify process identity immediately
    // before signaling.
    let tracked_targets: Vec<(u32, Option<u64>)> = {
        let st = state.lock().unwrap_or_else(|e| e.into_inner());
        st.sessions
            .iter()
            .filter_map(|(name, s)| {
                let pid = s.pid?;
                let start_time = controls
                    .get(name)
                    .and_then(|c| {
                        let ticks = c.child_start_tracker.load(Ordering::SeqCst);
                        (ticks > 0).then_some(ticks)
                    })
                    .or_else(|| {
                        active_targets
                            .iter()
                            .find(|(p, _)| *p == pid)
                            .and_then(|(_, st)| *st)
                    });
                Some((pid, start_time))
            })
            .collect()
    };

    for &(pid, start_time) in &tracked_targets {
        crate::orchestrate::pty::signal_process_group_if_target(pid, start_time, libc::SIGKILL);
    }

    let tracked_pids: Vec<u32> = tracked_targets.iter().map(|(p, _)| *p).collect();

    // Fix #7: Reap only tracked child processes (never waitpid(-1) because session
    // threads may still be running and own their own children).
    let reap_deadline = Instant::now() + Duration::from_millis(500);
    while Instant::now() < reap_deadline {
        let mut any_pending = false;
        for &pid in &tracked_pids {
            let mut status: libc::c_int = 0;
            let res = unsafe { libc::waitpid(pid as libc::pid_t, &mut status, libc::WNOHANG) };
            if res == 0 {
                any_pending = true;
            }
        }
        if !any_pending {
            break;
        }
        thread::sleep(Duration::from_millis(20));
    }

    // Update state to stopped
    {
        let mut st = state.lock().unwrap_or_else(|e| e.into_inner());
        st.status = "stopped".to_string();
        for sess in st.sessions.values_mut() {
            if sess.status != SessionStatus::Failed {
                sess.status = SessionStatus::Stopped;
            }
            sess.pid = None;
        }
        st.update_heartbeat();
    }
    save_shared_state(&state_root, &state);
    if let Some(drain) = job_drain {
        let _ = drain.join();
    }

    log_event("supervisor", "Shutdown complete. Clean exit.");
    std::process::exit(0);
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::reaper::lock_proc_child_tests;
    use crate::orchestrate::state::{evaluate_status_at, now_epoch_millis};

    #[test]
    fn a_session_that_does_not_end_in_time_is_not_started_twice() {
        let manager = SupervisorDynamicManager {
            config: SupervisorConfig::default(),
            state_root: PathBuf::from("/nonexistent"),
            state: Arc::new(Mutex::new(SupervisorState::new(1))),
            shutdown_flag: Arc::new(AtomicBool::new(false)),
            controls: SessionControlRegistry::new(),
            session_logs: Arc::new(SessionLogs::new(1024)),
            events: crate::orchestrate::session_events::SessionEvents::disabled(),
            handles: Arc::new(Mutex::new(HashMap::new())),
        };
        let (end, wait) = std::sync::mpsc::channel::<()>();
        let old = thread::spawn(move || {
            let _ = wait.recv();
        });
        manager.handles.lock().unwrap().insert("s".to_string(), old);
        let short = Duration::from_millis(50);
        assert!(manager.stop_and_join("s", short).is_err());
        assert!(manager.handles.lock().unwrap().contains_key("s"));
        end.send(()).unwrap();
        assert!(manager.stop_and_join("s", Duration::from_secs(10)).is_ok());
        assert!(manager.handles.lock().unwrap().is_empty());
    }

    /// The dead-supervisor check must not depend on the child being reaped:
    /// a live child is alive, a SIGKILLed-but-unreaped child (zombie, which
    /// still answers kill(pid, 0)) is dead, and a reaped pid is dead.
    /// Serialized against the other /proc-touching tests and the reaper's
    /// waitpid(-1) drain with the crate env lock and the proc-child lock.
    #[test]
    fn test_supervisor_process_alive_live_zombie_and_reaped() {
        let _env_lock = crate::test_env_lock();
        let _proc_lock = lock_proc_child_tests();

        // This test's own process is alive.
        assert!(supervisor_process_alive(std::process::id()));

        let mut child = std::process::Command::new("sleep")
            .arg("30")
            .spawn()
            .expect("spawning a live child must succeed");
        assert!(supervisor_process_alive(child.id()));

        // SIGKILL without reaping: the kernel keeps a zombie entry that
        // answers kill(pid, 0), but the process state is 'Z'. Poll with a
        // generous deadline: the kernel still has to schedule the child's
        // death on a loaded CI box.
        unsafe {
            libc::kill(child.id() as libc::pid_t, libc::SIGKILL);
        }
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
        let mut zombie = false;
        while std::time::Instant::now() < deadline {
            if crate::core::reaper::proc_pid_state(child.id()) == Some('Z') {
                zombie = true;
                break;
            }
            assert!(
                std::path::Path::new(&format!("/proc/{}", child.id())).exists(),
                "the killed child must stay a zombie while unreaped and unreaped-locked"
            );
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        assert!(zombie, "the killed child must be a zombie before the reap");
        assert!(
            !supervisor_process_alive(child.id()),
            "a zombie (not yet reaped) must be reported dead"
        );

        // After the reap the /proc entry is gone: still dead.
        child.wait().expect("reaping the child must succeed");
        assert!(
            !supervisor_process_alive(child.id()),
            "a reaped pid must be reported dead"
        );
    }

    /// The status evaluation at a live but stale heartbeat and at a dead
    /// supervisor: `evaluate_status_at` is the pure age check; the
    /// dead-supervisor verdict is layered on top of it in the status path.
    #[test]
    fn test_evaluate_status_at_sub_second_freshness() {
        let now_ms = now_epoch_millis();
        let mut state = SupervisorState::new(1234);
        state.heartbeat_epoch_ms = now_ms - 400; // written 0.4 s ago
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        assert_eq!(evaluate_status_at(&state, 1.0, now_ms), Ok(()));
        assert_eq!(check_status(&state, 1.0), Ok(()));

        state.heartbeat_epoch_ms = now_ms - 1500; // written 1.5 s ago
        state.heartbeat_epoch = state.heartbeat_epoch_ms / 1000;
        assert!(matches!(
            evaluate_status_at(&state, 1.0, now_ms),
            Err(StatusCheckError::StaleHeartbeat { .. })
        ));
    }

    #[test]
    fn test_probe_addr_from_listen_maps_wildcards_to_loopback() {
        assert_eq!(probe_addr_from_listen("0.0.0.0:8002"), "127.0.0.1:8002");
        assert_eq!(probe_addr_from_listen("[::]:8002"), "[::1]:8002");
        assert_eq!(probe_addr_from_listen(":8002"), "127.0.0.1:8002");
        assert_eq!(probe_addr_from_listen("127.0.0.1:9000"), "127.0.0.1:9000");
    }

    #[test]
    fn test_query_local_readyz_reads_status_and_body() {
        use std::io::{Read, Write};
        use std::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap().to_string();
        let handle = std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let mut buf = [0u8; 512];
            let _ = stream.read(&mut buf);
            let body = r#"{"status":"ready"}"#;
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            stream.write_all(resp.as_bytes()).unwrap();
        });

        let (code, body) = query_local_readyz(&addr).unwrap();
        handle.join().unwrap();
        assert_eq!(code, 200);
        assert_eq!(body, r#"{"status":"ready"}"#);
        let formatted = format_readyz_output(&addr, code, &body);
        assert!(formatted.contains("\"ready\""));
    }
}
