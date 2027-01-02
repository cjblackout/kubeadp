//! gVisor sandbox backend using unprivileged Linux namespaces.
//!
//! Mechanisms:
//! - unshare(CLONE_NEWUSER): uid/gid map 1000->1000, setgroups deny.
//! - unshare(CLONE_NEWNS | CLONE_NEWPID | CLONE_NEWIPC | CLONE_NEWUTS).
//! - Fresh `/proc` mount.
//! - Full filesystem policy enforcement via the bubblewrap plan builder
//!   (`bwrap::bwrap_plan`): a private tmpfs over `/tmp` and `/dev/shm` (so
//!   programs that hard-code `/tmp` cannot share files with other agents),
//!   read-only bind-remounts for every `ro` path, and an empty-tmpfs
//!   overmount of every `hide` dir (policy-driven, including the derived state
//!   root, the agent job-dir root and the bare-repo root) that preserves the
//!   agent's own `rw` sub-paths. A policy `rw` path nested under a `ro` path
//!   (e.g. an `a2a-inbox/<job>/injected` marker dir under a read-only inbox)
//!   stays writable. The plan finishes with a whole-tree default-deny write
//!   lock. EVERY mount is fail-closed: any failure aborts the sandbox with
//!   exit code 125.
//! - PID 1 = small init shim (reaps zombies, forwards SIGTERM/SIGINT, propagates exit code, kills descendants).
//! - Sets `PR_SET_NO_NEW_PRIVS`.
//! - Writes secret from fd to `<tmp>/<dest>` mode 0400.
//! - Opt-in `net: relay`: the shim unshares a fresh CLONE_NEWNET (loopback
//!   only) for the agent, bind-mounts the outer proxy's unix socket into the
//!   sandbox and starts the `relay-inner` loopback relay before the agent
//!   process; the launcher runs the outer HTTP CONNECT proxy in the pod's
//!   network namespace (see [`super::relay`]). `net: host` (the default) and
//!   the legacy `shared` alias keep today's behaviour byte-for-byte.

use super::bwrap;
use super::exec::exec_target;
use super::init_shim::{block_shim_signals, wait_for_bwrap_with_signal_forwarding};
use super::policy::{NetMode, SandboxPolicy};
use super::relay as relay_lib;
use std::env;
use std::ffi::CString;
use std::fs;
use std::os::unix::io::{AsRawFd, FromRawFd};
use std::path::{Path, PathBuf};

/// Applies a session's path grants to the policy so the mount plan enforces them (matching the Kata backend, which applies the same grants through Landlock).
pub fn apply_grants(policy: SandboxPolicy) -> Result<SandboxPolicy, String> {
    let mut policy = policy;
    if let Some(ref g) = policy.grants {
        for p in &g.ro_paths {
            crate::sandbox::policy::validate_policy_grant_path(p, "ro_paths")?;
            if !policy.ro.iter().any(|existing| existing == p) {
                policy.ro.push(p.clone());
            }
        }
        for p in &g.rw_paths {
            crate::sandbox::policy::validate_policy_grant_path(p, "rw_paths")?;
            if !policy.rw.iter().any(|existing| existing == p) {
                policy.rw.push(p.clone());
            }
        }
    }
    Ok(policy)
}

/// Executes a command in the gVisor backend through bubblewrap.
///
/// Mechanisms (the bubblewrap consolidation of the namespace/mount path):
/// - bwrap applies the user namespace (or the launcher unshares it first, for a
///   private `net: relay` / `net: none`), the PID/IPC/UTS namespaces, a fresh
///   `/proc` and `/dev`, every filesystem-policy mount (private tmp, hides,
///   writable and read-only binds, `/dev/null` file-hides, and the run secret
///   and the transformed policy via `--file`) and finishes with the whole-tree
///   `--ro-bind / /` default-deny write lock.
/// - The in-sandbox second stage (`sandbox-stage`, this binary) runs as PID 1
///   (`bwrap --as-pid-1`): it loads the policy, verifies the hides, forks the
///   inner relay (for `net: relay`) and the agent, and runs the init-shim loop.
///   The agent receives exactly the filtered, TMPDIR-forced, relay-injected
///   environment (bwrap passes `environ` through unchanged).
/// - The launcher forks bwrap with an `--info-fd` pipe to learn the stage pid,
///   then forwards SIGTERM/SIGINT to it while bwrap's monitor propagates the
///   exit status.
pub fn execute_gvisor(
    policy: &SandboxPolicy,
    cmd: &str,
    args: &[String],
    env: &[(String, String)],
) -> Result<i32, String> {
    // Session grants are applied as mounts before the policy is serialized and
    // planned, matching the other backends.
    let policy_owned = apply_grants(policy.clone())?;
    let policy = &policy_owned;
    let net = NetMode::parse(&policy.net)?;
    let relay = net == NetMode::Relay;
    let private_net = net.is_private();

    // Resolve the bwrap binary while the launcher environment is intact.
    let launcher_env: Vec<(String, String)> = std::env::vars().collect();
    let bwrap_path = super::exec::resolve_exec_path("bwrap", &launcher_env)
        .ok_or("bwrap executable not found on PATH for the gvisor backend")?;

    // Relay pre-flight in the launcher (before any unshare/fork): the outer
    // proxy, the private socket dir and the launcher-exe path the inner relay
    // needs. The proxy keeps the pod's network namespace and never holds the
    // run secret.
    let relay_setup = if relay {
        Some(relay_lib::setup_relay_launcher(policy)?)
    } else {
        None
    };
    // Guard the relay setup: every later error path and the successful exit
    // stop the proxy and remove its socket dir.
    let _relay_scope = relay_setup.as_ref().map(relay_lib::RelayScope::new);

    // A private network (`relay` / `none`): the launcher unshares the user and
    // network namespaces and brings loopback up, because bwrap's own
    // `--unshare-net` fails on gVisor (loopback RTM_NEWADDR). bwrap therefore
    // must NOT `--unshare-user` or `--unshare-net` for these modes.
    if private_net {
        let uid = unsafe { libc::getuid() };
        let gid = unsafe { libc::getgid() };
        unsafe {
            if libc::unshare(libc::CLONE_NEWUSER) != 0 {
                let err = std::io::Error::last_os_error();
                return Err(format!("gvisor unshare(CLONE_NEWUSER) failed: {err}"));
            }
        }
        fs::write("/proc/self/setgroups", "deny\n")
            .map_err(|e| format!("write setgroups failed: {e}"))?;
        fs::write("/proc/self/uid_map", format!("{uid} {uid} 1\n"))
            .map_err(|e| format!("write uid_map failed: {e}"))?;
        fs::write("/proc/self/gid_map", format!("{gid} {gid} 1\n"))
            .map_err(|e| format!("write gid_map failed: {e}"))?;
        unsafe {
            if libc::unshare(libc::CLONE_NEWNET) != 0 {
                let err = std::io::Error::last_os_error();
                return Err(format!("gvisor unshare(CLONE_NEWNET) failed: {err}"));
            }
        }
        if relay {
            relay_lib::bring_loopback_up()?;
        }
    }

    // Resolve the pod roots while the pod environment is still present, and
    // derive the pure bwrap mount plan from them.
    let spec = MountSpec::from_policy(policy.clone());

    // Create a writeable path that does not exist yet (restored behaviour):
    // the mount plan binds it back read-write, and a missing writable path
    // would otherwise make bwrap fail. Fails closed (exit 125) when a path
    // cannot be created.
    policy
        .ensure_writable_dirs(policy.private_tmp_path().as_deref())
        .map_err(|e| format!("kubeadp-agent sandbox setup error: {e}"))?;

    // A root that does not exist yet could appear later and would then be
    // visible: create it so that the hide has something to cover.
    for root in [&spec.state_root, &spec.jobs_root, &spec.repos_root] {
        let _ = std::fs::create_dir_all(root);
    }

    for bind in &policy.ro_binds {
        create_mountpoint(&bind.source, &bind.dest)?;
    }

    let mut plan = bwrap::bwrap_plan(policy, &spec.state_root, &spec.jobs_root, &spec.repos_root);
    plan.drop_absent_hides();
    let pt = plan.private_tmp.clone();

    // The agent environment: build + filter + TMPDIR-force it in the launcher,
    // then apply the relay proxy injection. bwrap passes `environ` through to
    // the stage unchanged, so the stage's inherited environment IS final_env.
    let agent_env = build_agent_env(policy, env, pt.as_deref());
    let final_env = relay_lib::apply_relay_env(
        policy,
        agent_env,
        relay_setup.as_ref().map(|s| s.exe.as_path()),
    );

    // Write the transformed policy to a temp file; keep the handle alive so the
    // fd stays open in the bwrap child for `--file`.
    let (policy_tmp, policy_fd) = write_policy_temp(policy)?;

    // ssh staging: user-owned copies of the pod ssh client config.
    let (_ssh_stage, ssh_pairs) = match super::ssh_config::ssh_pairs_for_run() {
        Some((stage, pairs)) => (Some(stage), Some(pairs)),
        None => (None, None),
    };

    // The relay socket bind (outer socket -> private tmp target).
    let relay_sock: Option<(PathBuf, PathBuf)> = if relay {
        let setup = relay_setup
            .as_ref()
            .ok_or("relay setup missing for net=relay")?;
        let Some(p) = &pt else {
            return Err("net=relay requires a private tmp to hold the relay socket".to_string());
        };
        Some((setup.sock.clone(), relay_lib::relay_socket_target(p)))
    } else {
        None
    };
    // The transformed policy file lands under the private tmp (or at the root
    // when there is none), written by bwrap `--file` before the final lock.
    let policy_dest = match &pt {
        Some(p) => p.join("policy.json"),
        None => PathBuf::from("/policy.json"),
    };
    // Keep the temp file alive at least until the fork below has handed its fd
    // to bwrap.
    let _policy_tmp_alive = &policy_tmp;

    let opts = bwrap::BwrapOpts {
        unshare_user: !private_net,
        unshare_pid: true,
        unshare_ipc: true,
        unshare_uts: true,
        unshare_net: false,
        fresh_proc: true,
        secret_fd: policy.secret.as_ref().map(|s| s.fd),
        secret_dest: policy.secret.as_ref().map(|s| s.dest.clone()),
        policy_file: Some((policy_fd, policy_dest.clone())),
        relay_socket: relay_sock.clone(),
        ssh: ssh_pairs,
    };
    let bwrap_args = bwrap::bwrap_argv(&plan, &opts);

    // The in-sandbox program: our binary's `sandbox-stage` subcommand.
    let launcher_exe = super::find_launcher_exe();
    let mut stage_argv: Vec<String> = vec![
        "sandbox-stage".to_string(),
        "--policy".to_string(),
        policy_dest.to_string_lossy().into_owned(),
    ];
    if let (Some(exe), Some((_, target))) = (
        relay_setup.as_ref().map(|s| s.exe.clone()),
        relay_sock.as_ref(),
    ) {
        stage_argv.push("--relay-exe".to_string());
        stage_argv.push(exe.to_string_lossy().into_owned());
        stage_argv.push("--relay-socket".to_string());
        stage_argv.push(target.to_string_lossy().into_owned());
    }
    stage_argv.push("--".to_string());
    stage_argv.push(cmd.to_string());
    stage_argv.extend(args.iter().cloned());

    // A `--json-status-fd` pipe: bwrap's monitor writes `{"child-pid": N}` as
    // soon as the sandbox child is created (so the launcher learns the stage pid
    // for signal forwarding) and later a `{"exit-code": M}` only if the command
    // really started. The read end stays open across the wait so the launcher can
    // see whether an exit-code ever appeared.
    let mut status_pipe = [0 as libc::c_int; 2];
    if unsafe { libc::pipe2(status_pipe.as_mut_ptr(), libc::O_CLOEXEC) } != 0 {
        let err = std::io::Error::last_os_error();
        return Err(format!("gvisor pipe2(json-status-fd) failed: {err}"));
    }
    let (status_read, status_write) = (status_pipe[0], status_pipe[1]);

    // Block the shim signals in the launcher so the wait loop can receive them
    // via sigtimedwait (the bwrap child inherits the mask; the stage re-arms
    // its own signal state).
    block_shim_signals();

    let monitor_pid = unsafe { libc::fork() };
    if monitor_pid < 0 {
        let err = std::io::Error::last_os_error();
        unsafe {
            libc::close(status_read);
            libc::close(status_write);
        }
        return Err(format!("gvisor fork bubblewrap failed: {err}"));
    }

    if monitor_pid == 0 {
        // --- INSIDE THE BUBBLEWRAP CHILD ---
        // The parent owns the outer proxy; never stop it from here.
        std::mem::forget(_relay_scope);
        unsafe {
            libc::close(status_read);
            // The policy temp fd, the status write end and the secret fd must
            // survive bwrap's execve so `--file` and `--json-status-fd` can use
            // them inside bwrap.
            libc::fcntl(policy_fd, libc::F_SETFD, 0);
            libc::fcntl(status_write, libc::F_SETFD, 0);
            if let Some(fd) = opts.secret_fd {
                libc::fcntl(fd, libc::F_SETFD, 0);
            }
        }
        // Give bwrap (and so the stage) EXACTLY the final agent environment,
        // never the launcher's raw env.
        clear_and_set_environ(&final_env);
        // Build: bwrap-argv + --json-status-fd N + -- + program + stage-argv.
        let mut cmd_argv: Vec<String> = vec![bwrap_path.to_string_lossy().into_owned()];
        cmd_argv.extend(bwrap_args);
        cmd_argv.push("--json-status-fd".to_string());
        cmd_argv.push(status_write.to_string());
        cmd_argv.push("--".to_string());
        cmd_argv.push(launcher_exe.to_string_lossy().into_owned());
        cmd_argv.extend(stage_argv);
        exec_argv(&cmd_argv);
    }

    // --- PARENT (the launcher) ---
    let stage_pid = read_bwrap_child_pid(status_read)?;
    let code = wait_for_bwrap_with_signal_forwarding(monitor_pid, stage_pid, Some(status_read));
    unsafe {
        libc::close(status_read);
    }
    // Clean up the private tmp dir (a plain directory in the shared /tmp now
    // that the sandbox has gone; the relay scope drops below, stopping the
    // outer proxy and removing its socket dir).
    if policy.tmp == "auto" {
        if let Some(dir) = pt.as_deref() {
            let _ = fs::remove_dir(dir);
        }
    }
    Ok(code)
}

/// Pure: extracts the `child-pid` value from a bubblewrap `--json-status-fd`
/// object (e.g. `{"child-pid": 42, ...}`). Returns `None` when the value is not
/// present or still partial.
fn parse_child_pid(json: &str) -> Option<i32> {
    const KEY: &str = "\"child-pid\"";
    let after = json.find(KEY)? + KEY.len();
    let rest = &json[after..];
    let colon = rest.find(':')?;
    let digits = rest[colon + 1..]
        .trim_start()
        .chars()
        .take_while(|c| c.is_ascii_digit())
        .collect::<String>();
    digits.parse::<i32>().ok()
}

/// Pure: extracts the `exit-code` value from a bubblewrap `--json-status-fd`
/// object (e.g. `{"exit-code": 42}`). bubblewrap only emits this once the command
/// really started (after setup succeeded), so its absence after the monitor exits
/// means bwrap failed during setup. Returns `None` when not present or partial.
pub(crate) fn parse_status_exit_code(json: &str) -> Option<i32> {
    const KEY: &str = "\"exit-code\"";
    let after = json.find(KEY)? + KEY.len();
    let rest = &json[after..];
    let colon = rest.find(':')?;
    let digits = rest[colon + 1..]
        .trim_start()
        .chars()
        .take_while(|c| c.is_ascii_digit())
        .collect::<String>();
    digits.parse::<i32>().ok()
}

/// Reads bwrap's `--json-status-fd` output (searching for the `child-pid` value)
/// from the launcher's read end of the pipe. Fails closed on EOF or timeout.
fn read_bwrap_child_pid(fd: i32) -> Result<i32, String> {
    let mut buf = Vec::new();
    let mut chunk = [0u8; 128];
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(10);
    loop {
        if let Some(pid) = parse_child_pid(&String::from_utf8_lossy(&buf)) {
            return Ok(pid);
        }
        if std::time::Instant::now() >= deadline {
            return Err("timed out waiting for bubblewrap child-pid".to_string());
        }
        let n = unsafe { libc::read(fd, chunk.as_mut_ptr() as *mut libc::c_void, chunk.len()) };
        if n > 0 {
            buf.extend_from_slice(&chunk[..n as usize]);
        } else if n == 0 {
            return Err("bubblewrap closed the status pipe without a child-pid".to_string());
        } else {
            let e = std::io::Error::last_os_error();
            if e.kind() != std::io::ErrorKind::Interrupted {
                return Err(format!("read bubblewrap status pipe: {e}"));
            }
        }
    }
}

/// Creates the place where a credential is mounted, for example below the home
/// folder: bubblewrap cannot, its tree is read-only by then. The folder for
/// the credentials of a run and /tmp are fresh in the sandbox and need nothing.
fn create_mountpoint(source: &Path, dest: &Path) -> Result<(), String> {
    let fresh = [
        Path::new(super::policy::RUN_CREDENTIALS_DIR),
        Path::new("/tmp"),
    ];
    if dest.exists() || fresh.iter().any(|f| dest.starts_with(f)) {
        return Ok(());
    }
    let created = if source.is_dir() {
        std::fs::create_dir_all(dest)
    } else {
        dest.parent()
            .map_or(Ok(()), std::fs::create_dir_all)
            .and_then(|()| std::fs::File::create(dest).map(drop))
    };
    created.map_err(|e| format!("create the mountpoint {}: {e}", dest.display()))
}

/// Writes the transformed policy to a temp file, returning the (alive) handle
/// and its raw fd, handed to bwrap via `--file`.
fn write_policy_temp(policy: &SandboxPolicy) -> Result<(tempfile::NamedTempFile, i32), String> {
    use std::io::{Seek, Write};
    let json = serde_json::to_vec(policy)
        .map_err(|e| format!("failed to serialize the transformed policy: {e}"))?;
    let mut file = tempfile::Builder::new()
        .prefix("kubeadp-policy-")
        .tempfile_in(std::env::temp_dir())
        .map_err(|e| format!("failed to create policy temp file: {e}"))?;
    file.write_all(&json)
        .map_err(|e| format!("failed to write policy temp file: {e}"))?;
    // bubblewrap copies from the present position of the descriptor.
    file.rewind()
        .map_err(|e| format!("failed to rewind policy temp file: {e}"))?;
    let fd = file.as_file().as_raw_fd();
    Ok((file, fd))
}

/// In the forked child, before exec'ing bubblewrap: replaces the process
/// environment with exactly `env`, so bwrap and the in-sandbox stage inherit
/// ONLY the agent environment.
fn clear_and_set_environ(env: &[(String, String)]) {
    unsafe {
        libc::clearenv();
    }
    for (k, v) in env {
        if let (Ok(kc), Ok(vc)) = (CString::new(k.as_str()), CString::new(v.as_str())) {
            unsafe {
                libc::setenv(kc.as_ptr(), vc.as_ptr(), 1);
            }
        }
    }
}

/// Execs `argv` (argv[0] is the program) via execvp. Only returns on failure,
/// exiting 125 then.
fn exec_argv(argv: &[String]) -> ! {
    let c_args: Vec<CString> = argv
        .iter()
        .map(|a| CString::new(a.as_str()).expect("argv entries cannot contain NUL"))
        .collect();
    let mut ptrs: Vec<*const libc::c_char> = c_args.iter().map(|c| c.as_ptr()).collect();
    ptrs.push(std::ptr::null());
    unsafe {
        libc::execvp(ptrs[0], ptrs.as_ptr());
    }
    let err = std::io::Error::last_os_error();
    eprintln!("kubeadp-agent gvisor: exec bubblewrap failed: {err}");
    unsafe { libc::_exit(125) };
}

/// Pure environment builder for the gVisor agent root process.
///
/// Returns EXACTLY the `env_allow`-filtered variables, with `TMPDIR` forced to
/// the private tmp when one is configured. This is the only environment the
/// agent may see: the shim's own environment is cleared, so nothing inherited
/// can leak into the sandbox. Factored out (pure, no side effects) so the
/// filtering behaviour can be unit-tested without a live namespace.
fn build_agent_env(
    policy: &SandboxPolicy,
    env: &[(String, String)],
    private_tmp: Option<&std::path::Path>,
) -> Vec<(String, String)> {
    let mut final_env: Vec<(String, String)> =
        policy.filter_env(env.iter().map(|(k, v)| (k.as_str(), v.as_str())));
    if let Some(tmp_path) = private_tmp {
        final_env.retain(|(k, _)| k != "TMPDIR");
        final_env.push(("TMPDIR".to_string(), tmp_path.to_string_lossy().to_string()));
    }
    final_env
}

#[allow(dead_code)]
fn read_secret_fd(fd: i32) -> Result<Vec<u8>, String> {
    use std::io::Read;

    // Duplicate fd so we don't accidentally close the original during read
    let dup_fd = unsafe { libc::dup(fd) };
    if dup_fd < 0 {
        let err = std::io::Error::last_os_error();
        return Err(format!("failed to dup secret fd {fd}: {err}"));
    }
    let mut file = unsafe { fs::File::from_raw_fd(dup_fd) };
    let mut data = Vec::new();
    file.read_to_end(&mut data)
        .map_err(|e| format!("failed to read secret fd {fd}: {e}"))?;
    Ok(data)
}

/// The derived agent roots the launcher resolves from its own configuration.
///
/// The `*_root` fields carry the derived agent roots that the launcher knows
/// from its (the agent's own) configuration. In production they are resolved
/// the same way the worker resolves them (`AGENT_RUN_*` env > defaults), so
/// the policy file itself never has to name them; they feed the bubblewrap
/// plan builder (`MountSpec::from_policy` output used by [`execute_gvisor`]).
#[derive(Debug, Clone)]
pub struct MountSpec {
    pub policy: SandboxPolicy,
    /// Agent state root (`~/.agent-run`), overmounted so other agents' state
    /// is hidden while this agent's own paths remain visible.
    pub state_root: PathBuf,
    /// Agent job-dir root (`<workspace>/.agent-jobs`), the root that owns this
    /// agent's `rw` worktree and every other agent's worktrees.
    pub jobs_root: PathBuf,
    /// Bare-repo root (`<workspace>/.agent-repos`).
    pub repos_root: PathBuf,
}

impl MountSpec {
    /// Builds a spec using the worker's own root resolution for the derived
    /// roots (env overrides, then the built-in defaults). Used by the backend
    /// at launch time.
    pub fn from_policy(policy: SandboxPolicy) -> Self {
        let state_root = env_path(
            "AGENT_RUN_STATE_ROOT",
            crate::core::config::DEFAULT_STATE_ROOT,
        );
        let jobs_root = env_dir_name(
            "AGENT_RUN_JOBS_DIR_NAME",
            crate::core::config::DEFAULT_JOBS_DIR_NAME,
        );
        let repos_root = env_path(
            "AGENT_RUN_REPOS_ROOT",
            crate::core::config::DEFAULT_REPOS_ROOT_TEMPLATE,
        );
        Self {
            policy,
            state_root,
            jobs_root,
            repos_root,
        }
    }
}

/// Resolves the workspace root from `AGENT_RUN_WORKSPACE_ROOT` (or its
/// built-in default), expanding `~`.
fn workspace_root() -> PathBuf {
    let ws = env::var("AGENT_RUN_WORKSPACE_ROOT")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| crate::core::config::DEFAULT_WORKSPACE_ROOT.to_string());
    crate::core::config::expand_path(&ws, Path::new("/"))
}

/// Reads an env var (as a path template); falls back to `fallback` when the
/// variable is unset or empty, then expands `{workspace_root}` and `~` using
/// the workspace root.
fn env_path(var: &str, fallback: &str) -> PathBuf {
    let raw = env::var(var)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let template = raw.unwrap_or_else(|| fallback.to_string());
    crate::core::config::expand_path(&template, &workspace_root())
}

/// Reads an env var that names a directory under the workspace root (it is a
/// directory name, not a path template); falls back to `fallback` when the
/// variable is unset or empty.
fn env_dir_name(var: &str, fallback: &str) -> PathBuf {
    let name = env::var(var)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| fallback.to_string());
    workspace_root().join(name)
}

/// Writes the secret (already read from its fd) into the private tmp as a
/// 0400 file, after the private tmp has been mounted. Fails closed if no
/// private tmp is configured, if the destination already exists, or if the
/// write fails -- a secret that cannot be placed must never let the launch
/// proceed.
#[allow(dead_code)]
fn write_secret(
    private_tmp: &Option<PathBuf>,
    policy: &SandboxPolicy,
    secret_bytes: &[u8],
) -> Result<(), String> {
    let Some(sec) = &policy.secret else {
        return Ok(());
    };
    let Some(tmp_path) = private_tmp else {
        return Err(
            "policy configures a secret but no private tmp is available to hold it".to_string(),
        );
    };
    use std::io::Write;
    let dest_path = tmp_path.join(&sec.dest);
    if let Some(parent) = dest_path.parent() {
        fs::create_dir_all(parent)
            .map_err(|e| format!("failed to create secret parent dir: {e}"))?;
    }
    let dest_c = dest_path
        .to_str()
        .and_then(|s| CString::new(s).ok())
        .ok_or_else(|| format!("secret destination is not valid UTF-8: {dest_path:?}"))?;
    let fd = unsafe {
        libc::open(
            dest_c.as_ptr(),
            libc::O_WRONLY | libc::O_CREAT | libc::O_EXCL | libc::O_CLOEXEC,
            0o400,
        )
    };
    if fd < 0 {
        let err = std::io::Error::last_os_error();
        return Err(format!(
            "failed to create secret file {dest_path:?} with O_EXCL mode 0400: {err}"
        ));
    }
    let mut file = unsafe { std::fs::File::from_raw_fd(fd) };
    file.write_all(secret_bytes)
        .map_err(|e| format!("failed to write secret to {dest_path:?}: {e}"))?;
    Ok(())
}

#[allow(dead_code)]
fn execute_target(cmd: &str, args: &[String], env: &[(String, String)]) -> ! {
    exec_target(cmd, args, env)
}

#[cfg(test)]
mod tests {
    use super::super::init_shim::close_fds_above_2;
    use super::super::policy::SandboxPolicy;
    use super::{apply_grants, build_agent_env, execute_gvisor, parse_child_pid, MountSpec};
    use std::collections::BTreeMap;
    use std::env;
    use std::fs;
    use std::os::fd::{AsRawFd, FromRawFd};
    use std::path::{Path, PathBuf};

    #[test]
    fn a_credential_gets_its_mountpoint() {
        // Not below /tmp, which is fresh in the sandbox.
        let dir = tempfile::tempdir_in(env!("CARGO_MANIFEST_DIR")).unwrap();
        let (file, folder) = (dir.path().join("token"), dir.path().join("keys"));
        fs::write(&file, "x").unwrap();
        fs::create_dir(&folder).unwrap();
        let home = dir.path().join("home/.config");
        super::create_mountpoint(&file, &home.join("token")).unwrap();
        super::create_mountpoint(&folder, &home.join("keys")).unwrap();
        assert!(home.join("token").is_file() && home.join("keys").is_dir());
        // Under the folders that are fresh in the sandbox nothing is made outside.
        let run = Path::new(crate::sandbox::policy::RUN_CREDENTIALS_DIR).join("no-such-name");
        super::create_mountpoint(&file, &run).unwrap();
        assert!(!run.exists());
    }

    #[test]
    fn the_policy_descriptor_stands_at_the_start() {
        use std::io::Read;
        let (file, _fd) = super::write_policy_temp(&SandboxPolicy::default()).unwrap();
        let mut text = String::new();
        file.as_file().read_to_string(&mut text).unwrap();
        serde_json::from_str::<SandboxPolicy>(&text).expect("the whole policy");
    }

    #[test]
    fn test_build_agent_env_is_exactly_the_filtered_set() {
        let policy = SandboxPolicy {
            env_allow: vec![
                "PATH".to_string(),
                "HOME".to_string(),
                "A2A_*".to_string(),
                "KUBEADP_*".to_string(),
            ],
            ..Default::default()
        };
        // A launcher environment full of sensitive variables the sandbox must
        // NOT receive (token, secret, etc.), mixed with the allowed ones.
        let launcher_env = vec![
            ("PATH".to_string(), "/usr/bin".to_string()),
            ("HOME".to_string(), "/home/agent".to_string()),
            ("A2A_BASE".to_string(), "http://a2a".to_string()),
            ("KUBEADP_ROLE".to_string(), "worker".to_string()),
            ("EXAMPLE_API_TOKEN".to_string(), "supersecret".to_string()),
            ("SECRET_BYTES".to_string(), "abc".to_string()),
        ];
        let out = build_agent_env(&policy, &launcher_env, None);
        let got: BTreeMap<&str, &str> = out.iter().map(|(k, v)| (k.as_str(), v.as_str())).collect();
        let want: BTreeMap<&str, &str> = [
            ("PATH", "/usr/bin"),
            ("HOME", "/home/agent"),
            ("A2A_BASE", "http://a2a"),
            ("KUBEADP_ROLE", "worker"),
        ]
        .iter()
        .copied()
        .collect();
        assert_eq!(
            got, want,
            "agent env must be exactly the env_allow-filtered set"
        );
        assert!(
            !out.iter().any(|(k, _)| k == "EXAMPLE_API_TOKEN"),
            "non-allowed variable leaked into agent env"
        );
        assert!(
            !out.iter().any(|(k, _)| k == "SECRET_BYTES"),
            "secret variable leaked into agent env"
        );
    }

    #[test]
    fn test_build_agent_env_forces_tmpdir_to_private_tmp() {
        let policy = SandboxPolicy {
            env_allow: vec!["PATH".to_string(), "TMPDIR".to_string()],
            ..Default::default()
        };
        // An inherited TMPDIR (a launcher value) must be replaced, not passed
        // through, when a private tmp is configured.
        let launcher_env = vec![
            ("PATH".to_string(), "/usr/bin".to_string()),
            ("TMPDIR".to_string(), "/some/other/tmp".to_string()),
        ];
        let tmp = PathBuf::from("/tmp/agent-sandbox-job1");
        let out = build_agent_env(&policy, &launcher_env, Some(&tmp));
        let m: BTreeMap<&str, &str> = out.iter().map(|(k, v)| (k.as_str(), v.as_str())).collect();
        assert_eq!(m.get("PATH"), Some(&"/usr/bin"));
        assert_eq!(m.get("TMPDIR"), Some(&"/tmp/agent-sandbox-job1"));
        assert_eq!(m.len(), 2, "unexpected extra variables in agent env");
    }

    // The process's C `environ` array (the in-memory environment). Accessing it
    // through a raw pointer is not safe in Rust, so it is exposed via FFI and
    // only ever read (never written) here. (A doc comment cannot be attached to
    // an extern block, so this uses plain comments.)
    extern "C" {
        static environ: *mut *mut std::ffi::c_char;
    }

    /// Walks the C `environ` array and reports whether any entry contains an
    /// `=` byte, i.e. at least one "KEY=VALUE" variable is present. Uses only
    /// raw pointers and stack work (no allocation), so it is safe inside a
    /// forked child.
    fn environ_has_entry() -> bool {
        let mut ptr = unsafe { environ };
        while !ptr.is_null() {
            let val = unsafe { *ptr };
            if val.is_null() {
                break;
            }
            let cstr = unsafe { std::ffi::CStr::from_ptr(val) };
            if cstr.to_bytes().contains(&b'=') {
                return true;
            }
            ptr = unsafe { ptr.add(1) };
        }
        false
    }

    #[test]
    fn test_shim_environment_is_cleared() {
        // Mirror the shim's own action (libc::clearenv) in a forked child and
        // assert its in-memory environment (C `environ`) is empty afterwards:
        // the shim is a fork of the launcher and must not retain the launcher's
        // variables. (The kernel's /proc/1/environ and /proc/1/mem, plus ptrace,
        // are separately blocked for a same-uid agent by PR_SET_DUMPABLE(0), set
        // by the shim in the same hardening block.) Everything in the child is
        // allocation-free.
        //
        // The child inherits the test process's (non-empty) environment, so we
        // first assert it actually has entries before clearing; otherwise the
        // "empty after" check would be a vacuous pass.
        // The check runs in a fresh single-threaded subprocess (the same test
        // binary re-executed with a helper marker) rather than a forked child:
        // `libc::clearenv` takes glibc's environment lock, and a child forked
        // from this multi-threaded test process can deadlock on that lock if
        // another test thread held it at the moment of the fork. In a freshly
        // exec'd process no other thread can hold it. The real shim clears its
        // environment after forking too, but the launcher forks it while
        // single-threaded (see the fork audit), so it cannot deadlock either.
        const HELPER: &str = "KUBEADP_TEST_SHIM_ENV_HELPER";
        if std::env::var_os(HELPER).is_some() {
            // HELPER PROCESS: mirror the shim's clearenv action directly. The
            // helper inherits this (non-empty) environment; confirm it has
            // entries first, otherwise the "empty after" check would be a
            // vacuous pass.
            unsafe {
                libc::_exit(if !environ_has_entry() {
                    2 // started empty: test is meaningless
                } else {
                    libc::clearenv();
                    if environ_has_entry() {
                        1
                    } else {
                        0
                    }
                });
            }
        }
        let status = std::process::Command::new(std::env::current_exe().expect("test binary"))
            .arg("--exact")
            .arg("sandbox::backend_gvisor::tests::test_shim_environment_is_cleared")
            .args(["--test-threads", "1"])
            .env(HELPER, "1")
            .status()
            .expect("run shim-environment helper");
        assert!(
            status.success(),
            "shim environment must be non-empty before, empty after clearenv (helper exit {})",
            status.code().unwrap_or(-1)
        );
    }

    // `from_policy` resolves the derived roots like the worker does:
    // `AGENT_RUN_JOBS_DIR_NAME` names a directory under the workspace root, it
    // is not a path template, so the jobs root must come out absolute.
    #[test]
    fn test_mount_spec_from_policy_jobs_root_under_workspace() {
        let _lock = crate::test_env_lock();
        let old_ws = env::var_os("AGENT_RUN_WORKSPACE_ROOT");
        let old_jobs = env::var_os("AGENT_RUN_JOBS_DIR_NAME");
        env::set_var("AGENT_RUN_WORKSPACE_ROOT", "/agent-ws");
        env::remove_var("AGENT_RUN_JOBS_DIR_NAME");

        let spec = MountSpec::from_policy(SandboxPolicy::default());
        assert_eq!(
            spec.jobs_root,
            PathBuf::from("/agent-ws/.agent-jobs"),
            "default env must resolve the jobs root under the workspace root, got {}",
            spec.jobs_root.display()
        );
        assert_eq!(
            spec.repos_root,
            PathBuf::from("/agent-ws/.agent-repos"),
            "repos root must resolve under the workspace root too"
        );

        // The env var overrides the directory NAME, it does not replace the
        // workspace root.
        env::set_var("AGENT_RUN_JOBS_DIR_NAME", "custom-jobs");
        let spec2 = MountSpec::from_policy(SandboxPolicy::default());
        assert_eq!(spec2.jobs_root, PathBuf::from("/agent-ws/custom-jobs"));

        match old_ws {
            Some(v) => env::set_var("AGENT_RUN_WORKSPACE_ROOT", v),
            None => env::remove_var("AGENT_RUN_WORKSPACE_ROOT"),
        }
        match old_jobs {
            Some(v) => env::set_var("AGENT_RUN_JOBS_DIR_NAME", v),
            None => env::remove_var("AGENT_RUN_JOBS_DIR_NAME"),
        }
    }

    #[test]
    fn test_gvisor_refuses_unknown_net_value() {
        // An unknown net value fails closed before any namespace is unshared.
        let policy = SandboxPolicy {
            net: "bridged".to_string(),
            ..Default::default()
        };
        let err = execute_gvisor(&policy, "true", &[], &[]).unwrap_err();
        assert!(err.contains("unknown net value"), "err: {err}");
    }

    #[test]
    fn test_parse_child_pid_extracts_the_bwrap_info_pid() {
        // The bwrap monitor writes `{"child-pid": N, ...}` to --info-fd; the
        // launcher parses the first integer after the key.
        assert_eq!(parse_child_pid(r#"{"child-pid": 42}"#), Some(42));
        assert_eq!(
            parse_child_pid(r#"{"child-pid": 1234, "squashfs-fd": -1}"#),
            Some(1234)
        );
        assert_eq!(
            parse_child_pid(r#"{ "child-pid" : 7 }"#),
            Some(7),
            "whitespace around the value is tolerated"
        );
        // Missing or partial: no pid yet (the launcher keeps reading).
        assert_eq!(parse_child_pid(r#"{}"#), None);
        assert_eq!(parse_child_pid(r#"{"child-pid":"#), None);
        assert_eq!(parse_child_pid(""), None);
    }

    #[test]
    fn test_gvisor_applies_path_grants_to_the_policy() {
        // Path grants are applied as mounts (not dropped): ro_paths and
        // rw_paths are merged into the policy's ro/rw lists (deduped).
        use super::super::policy::GrantsConfig;
        let grants = GrantsConfig {
            ro_paths: vec![PathBuf::from("/opt/tools"), PathBuf::from("/opt/tools")],
            rw_paths: vec![PathBuf::from("/scratch/writable")],
            env: vec!["GH_TOKEN".to_string(), "EXAMPLE_*".to_string()],
        };
        let policy = SandboxPolicy::for_session("s-grant", Path::new("/tmp/workdir"), Some(grants));
        let policy = apply_grants(policy).expect("grants must apply");
        // The ro grant is merged exactly once (deduped)...
        let ro_count = policy
            .ro
            .iter()
            .filter(|p| p.as_path() == Path::new("/opt/tools"))
            .count();
        assert_eq!(
            ro_count, 1,
            "the ro grant must be merged exactly once: {policy:?}"
        );
        // ...the rw grant is merged...
        assert!(
            policy
                .rw
                .iter()
                .any(|p| p.as_path() == Path::new("/scratch/writable")),
            "the rw grant must be merged: {policy:?}"
        );
        // A grant-free policy is unchanged.
        let plain = SandboxPolicy::for_session("s-plain", Path::new("/tmp/workdir"), None);
        let plain = apply_grants(plain.clone()).expect("no grants: must apply");
        assert_eq!(
            plain,
            SandboxPolicy::for_session("s-plain", Path::new("/tmp/workdir"), None)
        );
        // An invalid grant path fails the launch (fail closed).
        let bad = SandboxPolicy::for_session(
            "s-bad",
            Path::new("/tmp/workdir"),
            Some(GrantsConfig {
                rw_paths: vec![PathBuf::from("relative/path")],
                ..Default::default()
            }),
        );
        assert!(
            apply_grants(bad).is_err(),
            "a relative grant path must fail closed"
        );
    }

    #[test]
    fn test_gvisor_build_agent_env_keeps_env_grants() {
        // Env grants ARE applied by the gVisor backend: build_agent_env filters
        // through is_env_allowed, which honours grants.env on top of env_allow.
        use super::super::policy::GrantsConfig;
        let policy = SandboxPolicy {
            env_allow: vec!["PATH".to_string()],
            grants: Some(GrantsConfig {
                env: vec!["GH_TOKEN".to_string()],
                ..Default::default()
            }),
            ..Default::default()
        };
        let launcher_env = vec![
            ("PATH".to_string(), "/usr/bin".to_string()),
            ("GH_TOKEN".to_string(), "tok".to_string()),
            ("SECRET_BYTES".to_string(), "abc".to_string()),
        ];
        let out = build_agent_env(&policy, &launcher_env, None);
        let got: BTreeMap<&str, &str> = out.iter().map(|(k, v)| (k.as_str(), v.as_str())).collect();
        assert_eq!(got.get("PATH"), Some(&"/usr/bin"));
        assert_eq!(
            got.get("GH_TOKEN"),
            Some(&"tok"),
            "env grant must be applied"
        );
        assert_eq!(
            got.get("SECRET_BYTES"),
            None,
            "ungranted var must stay filtered"
        );
    }
    // Lists the open file descriptors of this process by stat-ing
    // /proc/self/fd (a readdir fd of the directory itself would
    // self-reference and corrupt a read_dir-based list).
    fn fd_list() -> String {
        let mut out = String::new();
        // A wide range: the test process (with its parallel test threads)
        // may hold many fds, and the planted ones are the highest.
        for n in 0..=4096 {
            if Path::new(format!("/proc/self/fd/{n}").as_str()).exists() {
                if !out.is_empty() {
                    out.push(' ');
                }
                out.push_str(&n.to_string());
            }
        }
        out
    }

    // The sandboxed program must inherit no path handles (open files,
    // directory handles) beyond its stdio: the shim closes every fd > 2
    // before the agent fork (close_fds_above_2), so an inherited handle
    // cannot reach the tree below the mounts or a hidden directory. The
    // test plants a file and a directory handle on a secret, proves the
    // plant is live (control), applies the real production close, and
    // checks that the program then sees exactly its stdio and every
    // planted handle is dead.
    #[test]
    fn test_program_inherits_no_handles_into_the_sandbox() {
        let home = env::var("HOME")
            .map(PathBuf::from)
            .unwrap_or_else(|_| env::current_dir().expect("current dir for the fd audit root"));
        let root = home.join(format!(".kubeadp-sbx-fd-audit-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        let token = root.join("secrets/api-token");
        fs::create_dir_all(token.parent().unwrap()).expect("create the secrets dir");
        fs::write(&token, "secret-token").expect("write the secret token");
        // The planted handles: an append fd on the secret file and a
        // directory fd on the secrets dir (both would reach the hidden
        // secret if inherited by the sandboxed program).
        let plant_file = fs::OpenOptions::new()
            .append(true)
            .open(&token)
            .expect("open the planted file handle");
        let plant_dir = fs::OpenOptions::new()
            .read(true)
            .open(root.join("secrets"))
            .expect("open the planted dir handle");
        let file_fd = plant_file.as_raw_fd();
        let dir_fd = plant_dir.as_raw_fd();

        let mut fds = [0i32; 2];
        assert_eq!(unsafe { libc::pipe(fds.as_mut_ptr()) }, 0, "pipe");
        let child = unsafe { libc::fork() };
        assert!(child >= 0, "fork for the fd audit");
        if child == 0 {
            unsafe {
                let fd = fds[1]; // the pipe's write end (the child only writes)
                let write = |msg: &str| {
                    let _ = libc::write(fd, msg.as_ptr().cast(), msg.len());
                };
                // Control: the planted handles are live in the child
                // before the close (the plant works).
                write(if libc::fchdir(dir_fd) == 0 {
                    "CONTROL:fchdir:ok\n"
                } else {
                    "CONTROL:fchdir:fail\n"
                });
                write(if libc::write(file_fd, b"x".as_ptr().cast(), 1) == 1 {
                    "CONTROL:write:ok\n"
                } else {
                    "CONTROL:write:fail\n"
                });
                write(&format!("PLANTED:{}\n", fd_list()));
                // The real production call: close every fd > 2.
                close_fds_above_2();
                // The program's view after the close, reported over a file
                // (the pipe fds were closed too).
                let after = fd_list();
                let e2 = if libc::write(file_fd, b"x".as_ptr().cast(), 1) != 1 {
                    std::io::Error::last_os_error().raw_os_error().unwrap_or(-1)
                } else {
                    0
                };
                let e3 = if libc::fchdir(dir_fd) != 0 {
                    std::io::Error::last_os_error().raw_os_error().unwrap_or(-1)
                } else {
                    0
                };
                let _ = fs::write(
                    root.join("fd-audit.txt"),
                    format!("AFTER:{after}\nPOSTWRITE:{e2}\nPOSTFCHDIR:{e3}\n"),
                );
                libc::_exit(0);
            }
        }
        // The parent keeps its copies of the planted handles open until
        // after the waitpid (they drop at the end of the function).
        let mut out = Vec::new();
        unsafe { libc::close(fds[1]) }; // write end; the child's copy keeps the pipe open until it exits (the read loop then ends at EOF)
        {
            let f = unsafe { fs::File::from_raw_fd(fds[0]) }; // the read end
            let mut buf = [0u8; 1024];
            loop {
                let n = unsafe { libc::read(f.as_raw_fd(), buf.as_mut_ptr().cast(), buf.len()) };
                if n <= 0 {
                    break;
                }
                out.extend_from_slice(&buf[..n as usize]);
            }
        }
        let mut status = 0i32;
        assert_eq!(
            unsafe { libc::waitpid(child, &mut status, 0) },
            child,
            "waitpid"
        );
        let text = String::from_utf8_lossy(&out).to_string();
        let report = fs::read_to_string(root.join("fd-audit.txt"))
            .unwrap_or_else(|e| panic!("the audit child did not report: {e}; pipe: {text}"));
        // End-to-end control: the live planted write reached the secret
        // file (one appended byte).
        let token_after = fs::read_to_string(&token).expect("read the secret token");
        let _ = fs::remove_dir_all(&root);
        assert_eq!(
            token_after, "secret-tokenx",
            "the plant must have been live"
        );
        // The plant was live in the child before the close (control), and
        // the child inherited the parent's handles (fork copies the table).
        assert!(
            text.contains("CONTROL:fchdir:ok"),
            "the planted dir handle must be live before the close: {text}"
        );
        assert!(
            text.contains("CONTROL:write:ok"),
            "the planted file handle must be live before the close: {text}"
        );
        let planted = text
            .lines()
            .find_map(|l| l.strip_prefix("PLANTED:"))
            .expect("the planted fd list: {text}")
            .split_whitespace()
            .collect::<Vec<&str>>();
        assert!(
            planted.contains(&file_fd.to_string().as_str()),
            "the child must inherit the parent's file handle: {planted:?}"
        );
        assert!(
            planted.contains(&dir_fd.to_string().as_str()),
            "the child must inherit the parent's dir handle: {planted:?}"
        );
        // After the real close the program sees exactly its stdio, and
        // both planted handles are dead (a write or fchdir through them
        // fails with EBADF).
        let eb = libc::EBADF.to_string();
        assert!(
            report.lines().any(|l| l == "AFTER:0 1 2"),
            "the program must see exactly its stdio after the close: {report}"
        );
        assert!(
            report.lines().any(|l| l == format!("POSTWRITE:{eb}")),
            "the planted file handle must be dead after the close: {report}"
        );
        assert!(
            report.lines().any(|l| l == format!("POSTFCHDIR:{eb}")),
            "the planted dir handle must be dead after the close: {report}"
        );
    }
    /// End-to-end: a real `sandbox-exec` run sees a user-owned, read-only
    /// copy of the pod's ssh client configuration in place of the original
    /// (the user remap of the sandbox would otherwise make OpenSSH refuse
    /// the root-owned files with "Bad owner or permissions"), and the run
    /// cannot change the copy.
    ///
    /// Skips with a named reason when this platform cannot isolate or when
    /// the image has no ssh client configuration.
    #[test]
    fn test_sandbox_run_sees_user_owned_ssh_client_config() {
        use super::super::ssh_config;
        use std::process::Command;

        // Spawns real children; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();

        // Probe with the same code `sandbox-exec` uses to decide a backend;
        // when no mechanism is available here the test is meaningless (the
        // wrapper would fail closed with exit 125).
        let runtime = crate::sandbox::detect_runtime();
        let probe = crate::sandbox::probe_environment(None);
        if let Err(reason) = crate::sandbox::cli::validate_backend_probe(runtime, &probe) {
            eprintln!(
                "skipped: sandbox isolation unavailable on this platform ({reason}); \
                 the test runs only where the sandbox can run"
            );
            return;
        }

        let ssh_dir = Path::new(ssh_config::SSH_CLIENT_DIR);
        let has_config = ssh_config::is_regular_file(&ssh_dir.join(ssh_config::SSH_CLIENT_CONFIG));
        let has_config_d = ssh_config::is_dir(&ssh_dir.join(ssh_config::SSH_CLIENT_CONFIG_D));
        if !has_config && !has_config_d {
            eprintln!("skipped: this image has no ssh client configuration under /etc/ssh");
            return;
        }

        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let wt = tmp.path().join("wt");
        let home = tmp.path().join("home");
        for p in [&state_root, &wt, &home] {
            fs::create_dir_all(p).unwrap();
        }

        let euid = unsafe { libc::geteuid() };

        // A real job policy: the worktree writable, a temp home shared
        // read-write (the production default /home/agent is not creatable
        // on a test host).
        let policy = SandboxPolicy::for_job(
            &format!("sbxssh{}", std::process::id()),
            &wt,
            None,
            None,
            Some(vec![home]),
        );
        let policy_path = state_root.join("policy.json");
        SandboxPolicy::write_policy_file(&policy, &policy_path).unwrap();

        // The run writes its observations into its (writable) worktree.
        let probe_file = wt.join("ssh-probe.txt");
        let script = format!(
            "{{ id -u; \
             if [ -e /etc/ssh/ssh_config ]; then stat -c 'cfg %u %a' /etc/ssh/ssh_config; fi; \
             if [ -d /etc/ssh/ssh_config.d ]; then stat -c 'cfgd %u %a' /etc/ssh/ssh_config.d; \
             if touch /etc/ssh/ssh_config.d/probe-w 2>/dev/null; then echo WRITABLE; rm -f /etc/ssh/ssh_config.d/probe-w; \
             else echo NOTWRITABLE; fi; \
             ls /etc/ssh/ssh_config.d | sort | sed 's/^/snip /'; fi; \
             }} > {probe} 2>&1",
            probe = probe_file.display(),
        );

        let launcher = crate::sandbox::find_launcher_exe();
        let out_file = tmp.path().join("sbx-ssh-out.txt");
        let err_file = tmp.path().join("sbx-ssh-err.txt");
        let status = Command::new(&launcher)
            .arg("sandbox-exec")
            .arg("--policy")
            .arg(&policy_path)
            .arg("--")
            .arg("/bin/sh")
            .arg("-c")
            .arg(&script)
            .current_dir(&wt)
            .stdout(fs::File::create(&out_file).unwrap())
            .stderr(fs::File::create(&err_file).unwrap())
            .spawn()
            .expect("the sandbox wrapper must spawn")
            .wait()
            .expect("waiting on the sandbox wrapper must succeed");
        assert!(
            status.success(),
            "the sandboxed probe must exit 0; wrapper exit: {status}; stderr: {}",
            fs::read_to_string(&err_file).unwrap_or_default()
        );

        let obs = fs::read_to_string(&probe_file).unwrap_or_default();
        let lines: Vec<&str> = obs.lines().collect();
        // The run is the launcher's own uid, mapped 1:1.
        assert_eq!(
            lines.first().copied(),
            Some(euid.to_string().as_str()),
            "the run must be the launcher's own uid: {obs}"
        );
        // The exposed copy belongs to the run: mode 644 (file) / 755 (dir).
        if has_config {
            assert!(
                lines.contains(&format!("cfg {euid} 644").as_str()),
                "the ssh_config copy must be owned by the run with mode 644: {obs}"
            );
        }
        if has_config_d {
            assert!(
                lines.contains(&format!("cfgd {euid} 755").as_str()),
                "the ssh_config.d copy must be owned by the run with mode 755: {obs}"
            );
            assert!(
                lines.contains(&"NOTWRITABLE"),
                "the run must not be able to write into the copy: {obs}"
            );
            assert!(
                !lines.iter().any(|l| l.trim() == "WRITABLE"),
                "the copy must be read-only for the run: {obs}"
            );
            // Only client configuration is exposed: no key or sshd file.
            for line in lines.iter().filter_map(|l| l.strip_prefix("snip ")) {
                assert!(
                    !ssh_config::is_key_like_name(line),
                    "a key or sshd file must never reach the run: {line} in {obs}"
                );
            }
        }
    }
}
