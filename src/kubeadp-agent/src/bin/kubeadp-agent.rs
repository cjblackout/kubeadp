//! kubeadp-agent: the daemon of an agent and its helper commands.
//!
//! `run` starts the daemon. `KUBEADP_HOSTS` (`jobs`, `sessions` or both, the
//! default) says what the agent hosts, see [`kubeadp_agent::daemon`].
//!
//! `worker` and `orchestrator` (also through `KUBEADP_ROLE`) start one part
//! alone: the job API, or the session supervisor without the background work
//! for jobs.
//!
//! The `mcp-a2a` subcommand (first argument) runs the A2A **sending** side as
//! a stdio MCP server (feature `a2a`) and does not require `KUBEADP_ROLE`.
//!
//! The `a2a-hook` subcommand (first argument, feature `a2a`) is the hook
//! entry of the A2A injection framework (design §7.14):
//! `a2a-hook <PostToolUse|UserPromptSubmit|Stop|pre-invocation|post-invocation|stop|transform>`
//! reads the run's durable A2A inbox (`KUBEADP_A2A_INBOX_DIR`), marks the
//! queued messages injected and prints the hook JSON that puts them into the
//! model's context (the opencode `transform` event prints the joined framed
//! text instead).
//!
//! The `a2a-wait` subcommand (first argument, feature `a2a`) is the async-wake
//! waiter of a Claude Code session in a terminal: it long-polls the run's
//! durable A2A inbox and, on a message, prints the joined framed text to
//! stderr and exits 2 (the `asyncRewake` wake event).
//!
//! The `repo-sync` subcommand (first argument) runs the internal git-sync
//! replacement ([`kubeadp_agent::core::reposync`]) for all configured
//! repositories; it does not require `KUBEADP_ROLE`.
//!
//! The `relay-inner` / `relay-connect` subcommands (first argument) run the
//! in-sandbox loopback relay and the ssh ProxyCommand helper for the opt-in
//! `net: relay` sandbox policy (see [`kubeadp_agent::sandbox::relay`]); they
//! do not require `KUBEADP_ROLE`.
//!
//! `KUBEADP_ROLE` unset or set to any other value exits with code 2 and a
//! clear message. Each role runs exactly the code that the corresponding old
//! crate's `main()` ran, honouring the same env vars and CLI.

use kubeadp_agent::config_file::{apply_to_env_for_role, config_file_map};
use kubeadp_agent::daemon::Hosts;
use std::process::exit;

/// Minimum number of tokio worker threads for the worker role's runtime.
///
/// Without this the multi-thread runtime sizes its worker pool from
/// `available_parallelism()`, which reports 1 inside a container with a CPU
/// quota of 1 (the production deployment). A single worker thread means one
/// blocking call on a worker (a PTY write, a subprocess wait, a synchronous
/// opencode HTTP poll) stalls every other async task on the runtime --
/// including the /healthz and /readyz handlers the kubelet probes -- so the
/// kubelet liveness-kills the container. Keep the pool at a fixed floor so
/// the HTTP surface stays responsive even while a job command blocks inside
/// `spawn_blocking`.
const WORKER_MIN_WORKER_THREADS: usize = 4;

/// Applies the TOML configuration file for the given role: `[common]` plus
/// the role's own section (and for `orchestrator`, only `hindsight_*` keys
/// from `[worker]`). The environment always wins; an absent file is
/// environment-only configuration. Any configuration error is fatal.
fn apply_config_for(role: &str) {
    if let Err(e) = config_file_map().map(|map| apply_to_env_for_role(&map, role)) {
        kubeadp_agent::logging::init("config");
        tracing::error!(
            component = "config",
            error = %e,
            action = "gave-up",
            "configuration error"
        );
        exit(1);
    }
}

/// `kubeadp-agent run`: the daemon of an agent; `KUBEADP_HOSTS` says what it
/// hosts.
fn run_agent(args: &[String]) -> ! {
    match Hosts::from_env() {
        Ok(Hosts {
            sessions: false, ..
        }) => {
            if let Some(arg) = args.first() {
                eprintln!("kubeadp-agent run: unexpected argument '{arg}' (no sessions hosted)");
                exit(2);
            }
            run_worker()
        }
        Ok(hosts) => run_orchestrator(args, hosts),
        Err(e) => {
            eprintln!("kubeadp-agent: {e}");
            exit(2);
        }
    }
}

fn run_orchestrator(args: &[String], hosts: Hosts) -> ! {
    apply_config_for(if hosts.jobs { "agent" } else { "orchestrator" });
    let is_cli_subcommand = matches!(
        args.first().map(String::as_str),
        Some("print-config" | "status" | "--help" | "-h")
    );
    if is_cli_subcommand {
        kubeadp_agent::logging::init_plain();
    } else {
        kubeadp_agent::logging::init("orchestrator");
    }
    kubeadp_agent::orchestrate::entry::run_with_args(args, hosts);
    exit(0);
}

/// Builds the worker role's tokio runtime with a fixed worker-thread floor.
///
/// Factored out of [`run_worker`] so the pool sizing is unit-testable: the
/// test asserts that a worker-thread blocking load does not starve a
/// concurrently spawned async task (the failure mode of a single-worker
/// runtime under a CPU quota of 1).
fn build_worker_runtime() -> tokio::runtime::Runtime {
    tokio::runtime::Builder::new_multi_thread()
        // The container's CPU quota is 1, so `available_parallelism()` would
        // give the runtime a single worker thread: one blocking call on a
        // worker (a PTY write, a subprocess wait, a sync HTTP poll) would
        // then stall every other async task -- including the /healthz and
        // /readyz handlers the kubelet probes. Pin the worker pool to a
        // fixed minimum so the HTTP surface stays responsive even while a
        // job command blocks inside `spawn_blocking`.
        .worker_threads(WORKER_MIN_WORKER_THREADS)
        .enable_all()
        .build()
        .expect("failed to build tokio runtime")
}

fn run_worker() -> ! {
    apply_config_for("worker");
    kubeadp_agent::logging::init("worker");
    let rt = build_worker_runtime();
    if let Err(e) = rt.block_on(kubeadp_agent::worker::entry::run()) {
        tracing::error!(
            component = "worker",
            error = %kubeadp_agent::logging::error_value(&format!("{e:#}")),
            action = "gave-up",
            "worker exited with error"
        );
        exit(1);
    }
    exit(0);
}

/// glibc gives every thread a memory pool of its own and never returns what
/// was freed in it: on a node with many cores the daemon holds ten times the
/// memory it uses, in a pod whose limit its jobs need.
#[cfg(target_env = "gnu")]
fn limit_memory_pools() {
    // SAFETY: mallopt only sets a number of the allocator; no thread runs yet.
    unsafe { libc::mallopt(libc::M_ARENA_MAX, 2) };
}

fn main() {
    #[cfg(target_env = "gnu")]
    limit_memory_pools();
    // Subcommands handled before the role dispatch: explicit, self-describing
    // entries that need no KUBEADP_ROLE.
    let first_arg = std::env::args().nth(1);
    match first_arg.as_deref() {
        Some("--version") | Some("-V") | Some("version") => {
            println!("kubeadp-agent {}", kubeadp_agent::build_version());
            return;
        }
        Some("run") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            run_agent(&args);
        }
        Some("orchestrator") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            run_orchestrator(&args, Hosts::SESSIONS);
        }
        Some("worker") => {
            run_worker();
        }
        Some("sandbox-exec") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            kubeadp_agent::sandbox::cli::run_sandbox_exec(&args);
            return;
        }
        Some("sandbox-probe") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            kubeadp_agent::sandbox::cli::run_sandbox_probe(&args);
            return;
        }
        Some("relay-inner") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            kubeadp_agent::sandbox::cli::run_relay_inner(&args);
            return;
        }
        Some("relay-connect") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            kubeadp_agent::sandbox::cli::run_relay_connect(&args);
            return;
        }
        Some("sandbox-stage") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            kubeadp_agent::sandbox::cli::run_sandbox_stage(&args);
            return;
        }
        Some("mcp-a2a") => {
            run_mcp_a2a();
            return;
        }
        #[cfg(feature = "a2a")]
        Some("a2a-hook") => {
            let args: Vec<String> = std::env::args().skip(2).collect();
            let code = kubeadp_agent::core::a2a::inject::run_a2a_hook(&args);
            exit(code);
        }
        #[cfg(feature = "a2a")]
        Some("a2a-wait") => {
            let code = kubeadp_agent::core::a2a::inject::run_a2a_wait();
            exit(code);
        }
        Some("repo-sync") => {
            kubeadp_agent::logging::init("repo-sync");
            match run_repo_sync() {
                Ok(code) => exit(code),
                Err(e) => {
                    tracing::error!(
                        component = "repo-sync",
                        error = %kubeadp_agent::logging::error_value(&format!("{e:#}")),
                        action = "gave-up",
                        "repo-sync exited with error"
                    );
                    exit(1);
                }
            }
        }
        _ => {}
    }

    match std::env::var("KUBEADP_ROLE").as_deref() {
        Ok("orchestrator") => {
            let args: Vec<String> = std::env::args().skip(1).collect();
            run_orchestrator(&args, Hosts::SESSIONS);
        }
        Ok("worker") => {
            run_worker();
        }
        Ok(other) => {
            eprintln!(
                "kubeadp-agent: unknown KUBEADP_ROLE '{other}' (expected 'orchestrator' or 'worker')"
            );
            exit(2);
        }
        Err(_) if std::env::var_os("KUBEADP_ROLE").is_none() => {
            eprintln!(
                "kubeadp-agent: KUBEADP_ROLE is not set (expected 'orchestrator' or 'worker')"
            );
            exit(2);
        }
        Err(_) => {
            eprintln!(
                "kubeadp-agent: KUBEADP_ROLE is not a valid UTF-8 string (expected 'orchestrator' or 'worker')"
            );
            exit(2);
        }
    }
}

/// Runs the `mcp-a2a` stdio MCP server (the A2A sending side, feature `a2a`).
#[cfg(feature = "a2a")]
fn run_mcp_a2a() {
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .expect("failed to build tokio runtime");
    if let Err(e) = rt.block_on(async {
        // The operator directory URL: `A2A_KUBE_API` (test-hooks only) overrides
        // `KUBEADP_A2A_OPERATOR_URL`, which the controller injects into pods.
        let operator_url = {
            #[cfg(feature = "test-hooks")]
            {
                std::env::var("A2A_KUBE_API").ok()
            }
            #[cfg(not(feature = "test-hooks"))]
            {
                None
            }
        };
        let server = kubeadp_agent::mcp_a2a::build_server(operator_url).await?;
        kubeadp_agent::mcp_a2a::run_stdio(server).await
    }) {
        eprintln!("kubeadp-agent (mcp-a2a): {e:#}");
        exit(1);
    }
}

/// Non-a2a build: the subcommand is not compiled in.
#[cfg(not(feature = "a2a"))]
fn run_mcp_a2a() {
    eprintln!("kubeadp-agent: the 'mcp-a2a' subcommand requires the 'a2a' cargo feature");
    exit(2);
}

/// Runs the `repo-sync` subcommand (the internal git-sync replacement, see
/// [`kubeadp_agent::core::reposync`]). Arguments: `--once` runs one cycle
/// over every configured repo (exits 1 on failure); `--loop` (the default)
/// runs the periodic loop. Exits 0 on success.
fn run_repo_sync() -> Result<i32, anyhow::Error> {
    use kubeadp_agent::core::reposync;
    let mut once = false;
    for arg in std::env::args().skip(2) {
        match arg.as_str() {
            "--once" => once = true,
            "--loop" => once = false,
            other => {
                anyhow::bail!("unknown repo-sync argument '{other}' (expected --once or --loop)")
            }
        }
    }
    let cfg = reposync::load_config()?;
    if once {
        reposync::run_once(&cfg)?;
        Ok(0)
    } else {
        reposync::run_loop(&cfg)?;
        Ok(0)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::{AtomicBool, Ordering};
    use std::sync::Arc;
    use std::time::{Duration, Instant};

    /// The /healthz-in-live-service invariant, proven at the runtime level:
    /// while N-1 workers sit in a direct blocking call, an async task (the
    /// healthz handler's future) must still be scheduled on the remaining
    /// worker. A single-worker runtime (the pre-fix `available_parallelism()`
    /// default under a CPU quota of 1) stalls that task for the whole sleep.
    #[test]
    fn worker_runtime_serves_async_tasks_while_workers_are_blocked() {
        let rt = build_worker_runtime();
        let heartbeat = Arc::new(AtomicBool::new(false));
        let hb = Arc::clone(&heartbeat);
        // Occupy all but one worker thread with a long direct `thread::sleep`
        // (simulating a blocking closure a handler runs inline). With the
        // pool pinned to WORKER_MIN_WORKER_THREADS the last worker stays free
        // to poll the heartbeat task.
        for _ in 0..(WORKER_MIN_WORKER_THREADS.saturating_sub(1)) {
            rt.spawn(async {
                std::thread::sleep(Duration::from_secs(60));
            });
        }
        rt.spawn(async move {
            hb.store(true, Ordering::SeqCst);
        });
        let deadline = Instant::now() + Duration::from_secs(5);
        while !heartbeat.load(Ordering::SeqCst) {
            assert!(
                Instant::now() < deadline,
                "no worker thread was free to run the async task while {} workers were blocked \
                 (the runtime's worker pool has no floor)",
                WORKER_MIN_WORKER_THREADS - 1
            );
            std::thread::sleep(Duration::from_millis(10));
        }
    }
}
