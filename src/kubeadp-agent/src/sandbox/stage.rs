// Copyright Contributors to the kubeadp project

//! The in-sandbox second stage of the bubblewrap-backed gVisor backend.
//!
//! Runs as PID 1 of the bubblewrap sandbox (`bwrap --as-pid-1 --unshare-pid`).
//! bwrap has already applied every namespace, mount, hide overmount, secret and
//! the final `--ro-bind / /` default-deny write lock. This stage only:
//!   - loads the transformed policy file (written into the private tmp by bwrap
//!     `--file`),
//!   - hardens itself (parent-death signal to the bwrap monitor, non-dumpable),
//!   - verifies the hides and closes inherited descriptors,
//!   - forks the inner relay (for `net: relay`) and then the agent process, and
//!   - runs the init-shim loop (reaping, signal forwarding, exit-code
//!     propagation, descendant tree-kill).
//!
//! The agent receives EXACTLY the environment the launcher had set on the bwrap
//! child (bwrap passes `environ` through unchanged): the filtered, TMPDIR-forced,
//! relay-injected set. Landlock is not used on this path.

use std::env;
use std::path::PathBuf;

use super::exec::{default_path, exec_target, verify_hidden_paths};
use super::init_shim::{
    arm_pdeathsig, block_shim_signals, close_fds_above_2, pending_end_signal, reset_child_signals,
    run_init_shim,
};
use super::policy::SandboxPolicy;
use super::relay as relay_lib;

/// Parsed argv of the second stage.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct StageArgs {
    /// Path of the transformed policy file inside the sandbox.
    pub policy: PathBuf,
    /// The launcher binary that the inner relay is exec'd with (`--relay-exe`).
    pub relay_exe: Option<PathBuf>,
    /// The bind-mounted outer proxy socket path (`--relay-socket`).
    pub relay_socket: Option<PathBuf>,
    /// Command to run (after `--`).
    pub cmd: String,
    /// Arguments of the command.
    pub cmd_args: Vec<String>,
}

/// Parses the stage argv: `--policy <path> [--relay-exe <path> --relay-socket
/// <path>] -- <cmd> [args...]`. Returns an error string on bad usage or when
/// `--relay-socket` is given without `--relay-exe`.
pub fn parse_stage_args(args: &[String]) -> Result<StageArgs, String> {
    let mut policy: Option<PathBuf> = None;
    let mut relay_exe: Option<PathBuf> = None;
    let mut relay_socket: Option<PathBuf> = None;
    let mut i = 0;
    while i < args.len() {
        match args[i].as_str() {
            "--policy" => {
                let v = args.get(i + 1).ok_or("--policy needs a path")?;
                policy = Some(PathBuf::from(v));
                i += 2;
            }
            "--relay-exe" => {
                let v = args.get(i + 1).ok_or("--relay-exe needs a path")?;
                relay_exe = Some(PathBuf::from(v));
                i += 2;
            }
            "--relay-socket" => {
                let v = args.get(i + 1).ok_or("--relay-socket needs a path")?;
                relay_socket = Some(PathBuf::from(v));
                i += 2;
            }
            "--" => {
                let rest = &args[i + 1..];
                let Some(first) = rest.first() else {
                    return Err("no command after '--'".to_string());
                };
                return Ok(StageArgs {
                    policy: policy.ok_or("--policy is required")?,
                    relay_exe,
                    relay_socket,
                    cmd: first.clone(),
                    cmd_args: rest[1..].to_vec(),
                });
            }
            other => {
                return Err(format!("unrecognized option '{other}'"));
            }
        }
    }
    Err("missing '--' separator".to_string())
}

/// Runs the second stage as PID 1. Never returns.
pub fn sandbox_stage_main(argv: &[String]) -> ! {
    let parsed = match parse_stage_args(argv) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("kubeadp-agent sandbox-stage: {e}");
            unsafe { libc::_exit(125) };
        }
    };
    if parsed.relay_socket.is_some() && parsed.relay_exe.is_none() {
        eprintln!("kubeadp-agent sandbox-stage: --relay-socket requires --relay-exe");
        unsafe { libc::_exit(125) };
    }
    let policy = match SandboxPolicy::load_from_file_or_stdin(&parsed.policy.to_string_lossy()) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("kubeadp-agent sandbox-stage: failed to load policy: {e}");
            unsafe { libc::_exit(125) };
        }
    };
    // Establish the shim signal state (noop handlers + blocked mask) while the
    // stage is still single-threaded, so the init-shim loop below can receive
    // SIGTERM/SIGINT via sigtimedwait instead of dropping them (the kernel
    // ignores PID 1's default-disposition termination signals).
    block_shim_signals();
    // If the bwrap monitor (our parent) dies, take the whole sandbox down.
    arm_pdeathsig(libc::SIGKILL, unsafe { libc::getppid() });
    // Protect /proc/1/{environ,mem} and ptrace from same-uid children.
    unsafe {
        libc::prctl(libc::PR_SET_DUMPABLE, 0, 0, 0, 0);
    }
    // The launcher set our environment to the final agent environment (bwrap
    // passes `environ` through unchanged), so this IS what the agent gets
    // (the inner relay below additionally gets a hardcoded PATH).
    let final_env: Vec<(String, String)> = env::vars().collect();
    // bwrap already applied every mount and hide; verify none is readable.
    verify_hidden_paths(&policy);
    // Drop every inherited descriptor (the policy/secret/info fds) so nothing
    // leaks into the agent.
    close_fds_above_2();
    if let Some(sig) = pending_end_signal() {
        unsafe { libc::_exit(128 + sig) };
    }

    let shim_pid = unsafe { libc::getpid() };

    // Relay mode: start the inner relay (a subcommand of this binary) in a
    // child before the agent, listening on 127.0.0.1:3128 in the agent's
    // (private) network namespace. The exe/socket come via argv; the loopback
    // proxy environment was already applied by the launcher.
    if let (Some(sock), Some(exe)) = (&parsed.relay_socket, &parsed.relay_exe) {
        let relay_pid = unsafe { libc::fork() };
        if relay_pid < 0 {
            eprintln!("kubeadp-agent sandbox-stage: fork relay-inner failed");
            unsafe { libc::_exit(125) };
        }
        if relay_pid == 0 {
            // If the stage (our parent, PID 1) dies, take the relay down too.
            arm_pdeathsig(libc::SIGKILL, shim_pid);
            reset_child_signals();
            close_fds_above_2();
            let argv = relay_lib::relay_inner_argv(exe, sock);
            let inner_env = vec![("PATH".to_string(), default_path().to_string())];
            exec_target(&argv[0], &argv[1..], &inner_env);
        }
    }

    if let Some(sig) = pending_end_signal() {
        unsafe { libc::_exit(128 + sig) };
    }

    // Fork the actual agent root process.
    let agent_pid = unsafe { libc::fork() };
    if agent_pid < 0 {
        eprintln!("kubeadp-agent sandbox-stage: fork agent process failed");
        unsafe { libc::_exit(125) };
    }
    if agent_pid == 0 {
        // --- INSIDE THE AGENT ROOT PROCESS ---
        // If the stage (our parent, PID 1) dies, take ourselves down too.
        arm_pdeathsig(libc::SIGKILL, shim_pid);
        reset_child_signals();
        close_fds_above_2();
        // The agent receives EXACTLY our inherited environment (final_env).
        exec_target(&parsed.cmd, &parsed.cmd_args, &final_env);
    }

    // PID 1: reap adopted processes, forward signals, propagate the exit code
    // and kill the namespace tree on exit.
    let code = run_init_shim(agent_pid);
    unsafe { libc::_exit(code) };
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parse_minimal_command() {
        let args = vec![
            "--policy".into(),
            "/tmp/agent-sandbox-job1/policy.json".into(),
            "--".into(),
            "/bin/true".into(),
            "a".into(),
            "b".into(),
        ];
        let p = parse_stage_args(&args).unwrap();
        assert_eq!(
            p.policy,
            PathBuf::from("/tmp/agent-sandbox-job1/policy.json")
        );
        assert!(p.relay_exe.is_none());
        assert!(p.relay_socket.is_none());
        assert_eq!(p.cmd, "/bin/true");
        assert_eq!(p.cmd_args, vec!["a".to_string(), "b".to_string()]);
    }

    #[test]
    fn parse_relay_options() {
        let args = vec![
            "--policy".into(),
            "/p/policy.json".into(),
            "--relay-exe".into(),
            "/usr/local/bin/kubeadp-agent".into(),
            "--relay-socket".into(),
            "/tmp/agent-sandbox-job1/.relay.sock".into(),
            "--".into(),
            "echo".into(),
            "hi".into(),
        ];
        let p = parse_stage_args(&args).unwrap();
        assert_eq!(
            p.relay_exe,
            Some(PathBuf::from("/usr/local/bin/kubeadp-agent"))
        );
        assert_eq!(
            p.relay_socket,
            Some(PathBuf::from("/tmp/agent-sandbox-job1/.relay.sock"))
        );
        assert_eq!(p.cmd, "echo");
        assert_eq!(p.cmd_args, vec!["hi".to_string()]);
    }

    #[test]
    fn parse_rejects_bad_usage() {
        // no `--` separator
        assert!(parse_stage_args(&["--policy".into(), "/p".into()]).is_err());
        // no command after `--`
        assert!(parse_stage_args(&["--".into()]).is_err());
        // missing --policy
        assert!(parse_stage_args(&["--".into(), "cmd".into()]).is_err());
        // unknown option
        assert!(parse_stage_args(&["--nope".into()]).is_err());
        // option missing its value
        assert!(parse_stage_args(&["--policy".into()]).is_err());
    }
}
