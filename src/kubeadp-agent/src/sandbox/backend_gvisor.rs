//! gVisor sandbox backend using unprivileged Linux namespaces.
//!
//! Mechanisms:
//! - unshare(CLONE_NEWUSER): uid/gid map 1000->1000, setgroups deny.
//! - unshare(CLONE_NEWNS | CLONE_NEWPID | CLONE_NEWIPC | CLONE_NEWUTS).
//! - Fresh `/proc` mount.
//! - Full filesystem policy enforcement (the `plan_mounts` / `apply_mount_plan`
//!   pair): a private tmpfs over `/tmp` and `/dev/shm` (so programs that
//!   hard-code `/tmp` cannot share files with other agents), read-only
//!   bind-remounts for every `ro` path, and an empty-tmpfs overmount of every
//!   `hide` dir (policy-driven, including the derived state root, the agent
//!   job-dir root and the bare-repo root) that preserves the agent's own `rw`
//!   sub-paths. A policy `rw` path nested under a `ro` path (e.g. an
//!   `a2a-inbox/<job>/injected` marker dir under a read-only inbox) stays
//!   writable: after every ro bind-remount the plan re-binds each such nested
//!   `rw` path onto itself as its own writable mount, ordered by path depth so
//!   a deeper path is applied after its parent. EVERY mount is fail-closed:
//!   any failure aborts the sandbox with exit code 125.
//! - PID 1 = small init shim (reaps zombies, forwards SIGTERM/SIGINT, propagates exit code, kills descendants).
//! - Sets `PR_SET_NO_NEW_PRIVS`.
//! - Writes secret from fd to `<tmp>/<dest>` mode 0400.
//! - Opt-in `net: relay`: the shim unshares a fresh CLONE_NEWNET (loopback
//!   only) for the agent, bind-mounts the outer proxy's unix socket into the
//!   sandbox and starts the `relay-inner` loopback relay before the agent
//!   process; the launcher runs the outer HTTP CONNECT proxy in the pod's
//!   network namespace (see [`super::relay`]). `net: host` (the default) and
//!   the legacy `shared` alias keep today's behaviour byte-for-byte.

use super::exec::exec_target;
use super::init_shim::{
    arm_pdeathsig, block_shim_signals, close_fds_above_2, pending_end_signal, reset_child_signals,
    run_init_shim, zeroize_bytes,
};
use super::policy::SandboxPolicy;
use super::relay as relay_lib;
use std::env;
use std::ffi::CString;
use std::fs;
use std::os::unix::io::FromRawFd;
use std::path::{Path, PathBuf};

// tmpfs mount data (size + mode) for the private scratch mounts. The agent's
// private tmp and `/dev/shm` are owner-only.
const AGENT_TMP_OPTS: &str = "size=64m,mode=0700";
const SHM_PRIVATE_OPTS: &str = "size=64m,mode=0700";

/// Applies a session's path grants to the policy so the mount plan enforces
/// them (matching the Kata backend, which applies grants through Landlock):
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

/// Executes a command in the gVisor sandbox backend.
/// Returns the exit code or error string.
pub fn execute_gvisor(
    policy: &SandboxPolicy,
    cmd: &str,
    args: &[String],
    env: &[(String, String)],
) -> Result<i32, String> {
    // Session grants are applied as mounts (matching the Kata backend):
    // ro_paths stay readable (the tree is read-only), rw_paths are re-opened
    let policy_owned = apply_grants(policy.clone())?;
    let policy = &policy_owned;
    // The staging tmpfs is mounted over /var/tmp before the default-deny
    // remount and would hide any granted path living there for the whole
    {
        let staging = staging_root_path();
        let pt = policy.private_tmp_path();
        let clashes = policy
            .rw
            .iter()
            .chain(policy.shared_rw.iter())
            .chain(policy.ro.iter())
            .chain(policy.hide.iter())
            .map(|p| policy.normalize_policy_path(p, pt.as_deref()))
            .any(|p| p == staging || p.starts_with(&staging));
        if pt.as_deref() == Some(staging.as_path()) || clashes {
            return Err(format!(
                "a policy path collides with the staging root {staging:?} (fail closed)"
            ));
        }
    }
    // Network mode: fail closed on an unknown value; `relay` opts into the
    // private network namespace + unix-socket relay (see super::relay).
    let relay = match policy.net.as_str() {
        "relay" => true,
        "host" | "shared" => false,
        other => {
            return Err(format!(
                "unknown net value '{other}' (accepted: host, shared, relay)"
            ))
        }
    };
    // 1. Prepare secret if configured: read secret bytes before unsharing if fd is inherited
    let mut secret_bytes = if let Some(ref sec) = policy.secret {
        read_secret_fd(sec.fd)?
    } else {
        Vec::new()
    };

    // 2. Unshare user namespace first (capture outer uid/gid before unsharing)
    let uid = unsafe { libc::getuid() };
    let gid = unsafe { libc::getgid() };

    unsafe {
        if libc::unshare(libc::CLONE_NEWUSER) != 0 {
            let err = std::io::Error::last_os_error();
            return Err(format!("gvisor unshare(CLONE_NEWUSER) failed: {err}"));
        }
    }

    // Write uid/gid maps
    fs::write("/proc/self/setgroups", "deny\n")
        .map_err(|e| format!("write setgroups failed: {e}"))?;
    fs::write("/proc/self/uid_map", format!("{uid} {uid} 1\n"))
        .map_err(|e| format!("write uid_map failed: {e}"))?;
    fs::write("/proc/self/gid_map", format!("{gid} {gid} 1\n"))
        .map_err(|e| format!("write gid_map failed: {e}"))?;

    // 3. Unshare Mount, PID, IPC, UTS namespaces
    unsafe {
        let flags =
            libc::CLONE_NEWNS | libc::CLONE_NEWPID | libc::CLONE_NEWIPC | libc::CLONE_NEWUTS;
        if libc::unshare(flags) != 0 {
            let err = std::io::Error::last_os_error();
            return Err(format!("gvisor unshare(NS|PID|IPC|UTS) failed: {err}"));
        }
    }

    // 3b. Relay pre-flight, in the launcher process: the private socket dir,
    // the outer proxy (one thread per connection) and the launcher exe path
    // the shim needs. This MUST happen after the unshares above and before
    // the PID 1 fork: the proxy threads would make this process
    // multithreaded, and unshare(CLONE_NEWUSER) fails on a multithreaded
    // process, while the proxy itself must run in the pod's network namespace
    // (which this launcher process keeps -- only the shim below unshares
    // CLONE_NEWNET for the sandbox side).
    block_shim_signals();
    let relay_setup = if relay {
        Some(relay_lib::setup_relay_launcher(policy)?)
    } else {
        None
    };

    // 3c. Resolve the mount spec HERE, in the launcher, while this process
    // still has the pod's environment: MountSpec::from_policy reads the
    let mount_spec = MountSpec::from_policy(policy.clone());

    // 4. Fork child process which will be PID 1 in the new PID namespace
    let pid1 = unsafe { libc::fork() };
    if pid1 < 0 {
        let err = std::io::Error::last_os_error();
        return Err(format!("gvisor fork PID 1 failed: {err}"));
    }

    if pid1 > 0 {
        // Parent outside PID ns: wait for PID 1 to exit with signal forwarding.
        let code = super::init_shim::wait_with_signal_forwarding(pid1);
        // Remove the relay socket dir (best-effort): a crashed launcher leaves
        // a stale dir behind, which the next launch reuses (owner-checked).
        if let Some(setup) = &relay_setup {
            let _ = fs::remove_dir_all(&setup.dir);
        }
        return Ok(code);
    }

    // --- INSIDE PID 1 of the new PID namespace (the shim) ---
    // The shim is a fork of the launcher, so it carries the launcher's full
    // (unfiltered) environment and the secret bytes on its heap. Because the
    // agent is a child of PID 1 in the same user namespace (same uid), the
    // agent could otherwise read /proc/1/environ (bypassing env_allow) or
    // /proc/1/mem / ptrace to recover the launcher environment and secret.
    // Harden PID 1 before anything agent-related runs:
    //
    // 1. If the launcher (our parent, outside the namespace) dies abnormally,
    //    take the whole sandbox down with us.
    //
    arm_pdeathsig(libc::SIGKILL, unsafe { libc::getppid() });

    // 2. Stop /proc/1/{mem,environ} and ptrace from exposing us to same-uid
    //    children. (The fresh /proc mount + non-root dumpable already blocks
    //    most paths; this makes it explicit.)
    unsafe {
        libc::prctl(libc::PR_SET_DUMPABLE, 0, 0, 0, 0);
    }

    // 3. Drop the launcher's environment: the shim keeps nothing, and the agent
    //    receives ONLY the env_allow-filtered set (built explicitly below), so
    //    no inherited variable can leak into the sandbox. Remember the shim's
    //    own (in-namespace) pid: it is PID 1 of the namespace and the parent of
    //    the agent, which the agent's death-signal re-check needs.
    let shim_pid = unsafe { libc::getpid() };
    unsafe {
        libc::clearenv();
    }

    // Relay mode: this shim (and everything forked from it -- the relay-inner
    // and the agent) gets its OWN network namespace, loopback only. The
    // unshare must happen here, in the forked shim: the launcher (our parent)
    // keeps the pod's network namespace and runs the outer proxy there. The
    // namespace is owned by the user namespace unshared above, where this
    // process holds the capabilities, so the loopback interface can be
    // brought up afterwards.
    if relay {
        unsafe {
            if libc::unshare(libc::CLONE_NEWNET) != 0 {
                let err = std::io::Error::last_os_error();
                eprintln!("kubeadp-agent relay: unshare(CLONE_NEWNET) failed: {err}");
                libc::_exit(125);
            }
        }
        if let Err(e) = relay_lib::bring_loopback_up() {
            eprintln!("kubeadp-agent sandbox setup error: {e}");
            unsafe { libc::_exit(125) };
        }
    }

    // Ensure every writable policy path (rw / shared_rw / the private tmp
    // itself) exists before the mount plan is built and applied: the hide
    // overmounts preserve these paths by bind-back, so a missing writable dir
    // would silently vanish behind the hide and the agent would lose its own
    // rw / shared_rw access (R09: uncreatable rw must fail closed, exit 125).
    let private_tmp_hint = policy.private_tmp_path();
    if let Err(e) = policy.ensure_writable_dirs(private_tmp_hint.as_deref()) {
        eprintln!("kubeadp-agent sandbox setup error: {e}");
        unsafe { libc::_exit(125) };
    }

    // Perform mount setup: the full filesystem policy (private /tmp + /dev/shm,
    // ro binds, hide overmounts incl. the derived state/jobs/repos roots).
    // The spec was resolved by the launcher while the pod environment was
    // still present (see step 3c); re-resolving it here, after clearenv,
    // would pick the built-in default roots instead of the pod's real ones.
    // Any failure aborts the launch (exit 125) -- isolation is never partial.
    let spec = mount_spec;
    // A root that does not exist yet could appear later and would then be
    // visible: create it so that the hide has something to cover.
    for root in [&spec.state_root, &spec.jobs_root, &spec.repos_root] {
        let _ = fs::create_dir_all(root);
    }
    let (plan, private_tmp) = plan_mounts(&spec);
    // The working directory still refers to the tree below the new mounts: it
    // would stay read-only, and could lie in a hidden directory. Enter the
    // same path again.
    let applied = env::current_dir()
        .map_err(|e| format!("read the working directory: {e}"))
        .and_then(|cwd| {
            apply_mount_plan(&plan)?;
            env::set_current_dir(&cwd)
                .map_err(|e| format!("enter {} inside the sandbox: {e}", cwd.display()))
        });
    if let Err(e) = applied {
        eprintln!("kubeadp-agent sandbox setup error: {e}");
        unsafe { libc::_exit(125) };
    }

    // Relay mode: bind-mount the outer proxy's unix socket into the sandbox,
    // under the agent's private tmpfs (fresh per sandbox, so the bind target
    // is created without touching the pod's shared filesystem). Fails closed.
    let relay_socket_target = if let (true, Some(setup)) = (relay, &relay_setup) {
        match private_tmp.as_ref() {
            Some(tmp) => {
                let target = relay_lib::relay_socket_target(tmp);
                if let Err(e) = fs::write(&target, b"") {
                    eprintln!("kubeadp-agent relay: cannot create socket bind target: {e}");
                    unsafe { libc::_exit(125) };
                }
                if let Err(e) = apply_mount_plan(&relay_mount_plan(&setup.sock, &target)) {
                    eprintln!("kubeadp-agent sandbox setup error: {e}");
                    unsafe { libc::_exit(125) };
                }
                Some(target)
            }
            None => {
                // The bind target lives under the private tmp; without one
                // there is no in-sandbox path for the outer socket.
                eprintln!(
                    "kubeadp-agent relay: net=relay requires a private tmp to hold the relay socket"
                );
                unsafe { libc::_exit(125) };
            }
        }
    } else {
        None
    };

    // Set PR_SET_NO_NEW_PRIVS
    unsafe {
        if libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != 0 {
            eprintln!("kubeadp-agent: prctl(PR_SET_NO_NEW_PRIVS) failed");
            libc::_exit(125);
        }
    }

    // Write the secret (if configured) into the (now private) tmp as a 0400
    // file. Fails closed: a secret that cannot be placed is a launch failure.
    if let Err(e) = write_secret(&private_tmp, &spec.policy, &secret_bytes) {
        eprintln!("kubeadp-agent private tmp secret setup error: {e}");
        unsafe { libc::_exit(125) };
    }

    // The secret has now been durably written to its 0400 destination file.
    // Wipe the in-memory copy so it cannot be recovered from the shim's heap
    // via /proc/1/mem / ptrace by a same-uid child.
    zeroize_bytes(&mut secret_bytes);

    // Close every fd > 2 (the secret fd and all other launcher fds) so the
    // shim -- and the agent forked from it -- inherit none of them.
    close_fds_above_2();

    // Relay mode: start the inner relay (a subcommand of this binary) before
    // the agent process. It listens on 127.0.0.1:3128 in the agent's network
    // namespace and copies each TCP connection to the bind-mounted outer
    // proxy socket. It dies with the namespace: the shim's tree-kill reaps it
    // when the agent exits.
    if let (true, Some(setup), Some(target)) = (relay, &relay_setup, &relay_socket_target) {
        let argv = relay_lib::relay_inner_argv(&setup.exe, target);
        let inner_env = vec![("PATH".to_string(), super::exec::default_path().to_string())];
        let relay_pid = unsafe { libc::fork() };
        if relay_pid < 0 {
            eprintln!("kubeadp-agent relay: fork relay-inner failed");
            unsafe { libc::_exit(125) };
        }
        if relay_pid == 0 {
            // --- INSIDE RELAY-INNER ---
            // If the shim (our parent, PID 1) dies, take ourselves down.
            arm_pdeathsig(libc::SIGKILL, shim_pid);
            reset_child_signals();
            execute_target(&argv[0], &argv[1..], &inner_env);
        }
    }

    // Asked to end before the program exists: there is nobody to pass it on to.
    if let Some(sig) = pending_end_signal() {
        unsafe { libc::_exit(128 + sig) };
    }

    // Fork the actual agent root process
    let agent_pid = unsafe { libc::fork() };
    if agent_pid < 0 {
        eprintln!("kubeadp-agent failed to fork agent process");
        unsafe { libc::_exit(125) };
    }

    if agent_pid == 0 {
        // --- INSIDE AGENT ROOT PROCESS ---
        // If the shim (our parent, PID 1 of the namespace) dies, take ourselves
        // down too: close the race by re-checking the parent after the prctl.
        arm_pdeathsig(libc::SIGKILL, shim_pid);
        reset_child_signals();
        // The shim's environment was already cleared and its fds closed; drop
        // any inherited fds once more here (belt and suspenders for the exec).
        close_fds_above_2();

        // The agent receives EXACTLY the env_allow-filtered variables (the shim
        // environment is empty), so nothing inherited can leak through. With
        // `net: relay` the loopback proxy env is injected on top (a no-op for
        // the host mode, which keeps the filtered set byte-for-byte).
        let final_env = relay_lib::apply_relay_env(
            policy,
            build_agent_env(policy, env, private_tmp.as_deref()),
            relay_setup.as_ref().map(|s| s.exe.as_path()),
        );
        // Verify post-condition that no hidden files remain readable
        super::exec::verify_hidden_paths(policy);

        // Exec the agent command
        execute_target(cmd, args, &final_env);
    }

    // PID 1 runs the init shim: reaps zombies, forwards signals, kills namespace on exit
    let exit_code = run_init_shim(agent_pid);
    unsafe { libc::_exit(exit_code) };
}

/// Pure relay mount plan: bind-mount the outer proxy's unix socket onto the
/// in-sandbox target path (under the agent's private tmpfs). Applied by the
/// shim after the main mount plan; any failure aborts the launch (exit 125).
pub fn relay_mount_plan(outer_socket: &Path, target: &Path) -> Vec<MountOp> {
    vec![MountOp::BindRec {
        src: outer_socket.to_path_buf(),
        target: target.to_path_buf(),
    }]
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

// --- Mount planning (pure) + execution (fail-closed) -----------------------
//
// The full filesystem policy of the gVisor sandbox is expressed as an ordered
// list of mount operations computed by the pure function [`plan_mounts`] (no
// I/O, fully unit-testable), then applied by [`apply_mount_plan`] which fails
// closed on the FIRST error so the sandbox never comes up with a weaker-than-
// policy mount set (isolation is always applied; a partial setup is a launch
// failure, exit 125).

/// A single mount operation in the plan, in execution order.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum MountOp {
    /// Make the root mount tree private so our mounts do not propagate out.
    RootPrivate,
    /// Mount a fresh procfs over `/proc` (only PIDs in our namespace are visible).
    Proc,
    /// Remount every read-write mount of this namespace read-only
    /// (default-deny), one mount at a time. This is the gVisor equivalent of
    TreeReadOnly { writable: Vec<PathBuf> },
    /// Mount a private tmpfs over `target` (optionally capped with `size`).
    Tmpfs {
        target: PathBuf,
        size: Option<String>,
    },
    /// Bind-mount `src` onto `target`, recursively.
    BindRec { src: PathBuf, target: PathBuf },
    /// Remount the filesystem at `target` read-only (must follow a bind).
    RemountRo { target: PathBuf },
    /// Rebinds `target` (a policy `rw` / `shared_rw` path) onto itself as its
    /// own mount and remounts it read-write
    RemountRw { target: PathBuf },
    /// Bind-mount the real `src` into a staging mountpoint `stage` (used to
    /// preserve an `rw` path that lives inside a hidden directory).
    PreserveBind { src: PathBuf, stage: PathBuf },
    /// Hide `target`'s real contents from the agent. When `target` is a
    /// directory (or does not exist yet) an empty tmpfs is mounted over it,
    /// then for each preserved entry `hide/rel` is recreated and the staging
    /// mount bound back so the agent keeps access to its own paths. When
    /// `target` is a regular file (e.g. the operator token file) the empty
    /// tmpfs cannot be mounted over it (a mountpoint must be a directory), so
    /// `/dev/null` is bind-mounted over the file instead; a file target must
    /// then carry no `preserved` entries (fail closed).
    Hide {
        target: PathBuf,
        preserved: Vec<Preserved>,
    },
    /// Detach (unmount) a staging mount that is no longer needed.
    Umount { target: PathBuf },
}

/// A policy `rw` path that lives inside a hidden directory and must stay
/// visible through the empty-tmpfs overmount.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Preserved {
    /// Real path (on the original mount tree) to bind from.
    pub src: PathBuf,
    /// Path, relative to the hidden directory, at which to re-expose it.
    pub rel: PathBuf,
    /// Staging mountpoint holding the `src` bind while the hide is built.
    pub stage: PathBuf,
}

/// Everything [`plan_mounts`] needs to compute the mount plan for one sandbox.
///
/// The `*_root` fields carry the derived agent roots that the launcher knows
/// from its (the agent's own) configuration. In production they are resolved
/// the same way the worker resolves them (`AGENT_RUN_*` env > defaults), so
/// the policy file itself never has to name them; in unit tests they are set
/// explicitly so the plan is fully hermetic.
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

/// Computes the ordered mount plan for the sandbox. Pure: no syscalls, no
/// allocation of shared state, no clock reads -- so it can be unit-tested
/// hermetically. Returns the plan plus the private tmp path (used by the
/// secret writer and the agent `TMPDIR`).
pub fn plan_mounts(spec: &MountSpec) -> (Vec<MountOp>, Option<PathBuf>) {
    let private_tmp = spec.policy.private_tmp_path();
    let mut plan = Vec::new();
    let norm = |p: &Path| spec.policy.normalize_policy_path(p, private_tmp.as_deref());

    let mut next_stage = 0usize;

    // ------------------------------------------------------------------
    // Compute (pure): the derived path sets the plan is built from.

    // 1. Paths that live under the pod's shared /tmp and must stay visible
    //    to the agent: its rw / shared_rw / ro policy paths (a worktree, the
    let mut tmp_preserved: Vec<(PathBuf, PathBuf)> = Vec::new();
    {
        let mut cands: Vec<PathBuf> = Vec::new();
        for p in spec
            .policy
            .rw
            .iter()
            .chain(spec.policy.shared_rw.iter())
            .chain(spec.policy.ro.iter())
        {
            let r = norm(p);
            if !cands.contains(&r) {
                cands.push(r);
            }
        }
        cands.sort();
        for p in cands {
            if p == Path::new("/tmp") || !p.starts_with(Path::new("/tmp")) {
                continue;
            }
            if private_tmp.as_ref() == Some(&p) {
                continue;
            }
            let stage = staging_path(next_stage);
            next_stage += 1;
            tmp_preserved.push((p, stage));
        }
    }

    // 2. Hide: policy hide + derived roots (state root, jobs root, repos
    //    root), with the preserved children of each (computed here so every
    let mut hide_targets: Vec<PathBuf> = spec.policy.hide.clone();
    for cand in [&spec.state_root, &spec.jobs_root, &spec.repos_root] {
        if !hide_targets.iter().any(|h| h == cand) {
            hide_targets.push(cand.clone());
        }
    }
    let ro_sources: std::collections::HashSet<PathBuf> =
        spec.policy.ro.iter().map(|p| norm(p)).collect();
    // The writable policy paths (rw + shared_rw), normalized: decide which
    // paths preserved through a hide must be re-opened writable after the
    let writable_sources: std::collections::HashSet<PathBuf> = spec
        .policy
        .rw
        .iter()
        .chain(spec.policy.shared_rw.iter())
        .map(|p| norm(p))
        .collect();
    let mut hides: Vec<(PathBuf, Vec<Preserved>)> = Vec::new();
    for hide in &hide_targets {
        let hide_real = norm(hide);
        // If ANY path the agent must keep (rw, shared_rw, or ro) equals the
        // hide target itself, the whole hide is skipped: overmounting it with
        // an empty tmpfs would remove the agent's own access to that path.
        let equals_hide = spec
            .policy
            .rw
            .iter()
            .chain(spec.policy.shared_rw.iter())
            .chain(spec.policy.ro.iter())
            .any(|p| norm(p) == hide_real);
        if equals_hide {
            continue;
        }
        // Paths under the hide that must stay visible through the empty-tmpfs
        // overmount: the agent's own rw paths (write access) plus its shared_rw
        // paths (writable by design) and its ro paths (readable by design).
        // Without the shared_rw/ro preservation, a shared or read-only path
        // living under a hidden parent would be wiped for this agent (F4).
        let mut preserved: Vec<Preserved> = Vec::new();
        let mut all: Vec<(usize, &PathBuf)> = spec
            .policy
            .rw
            .iter()
            .enumerate()
            .chain(
                spec.policy
                    .shared_rw
                    .iter()
                    .enumerate()
                    .map(|(i, p)| (spec.policy.rw.len() + i, p)),
            )
            .chain(
                spec.policy
                    .ro
                    .iter()
                    .enumerate()
                    .map(|(i, p)| (spec.policy.rw.len() + spec.policy.shared_rw.len() + i, p)),
            )
            .collect();
        // Stable order (rw first, then shared_rw, then ro). Preserve paths may
        // repeat across the lists; dedupe by source path keeping first.
        all.sort_by_key(|(idx, _)| *idx);
        let mut seen = std::collections::HashSet::new();
        for (_idx, p) in all {
            let real = norm(p);
            if let Ok(rel) = real.strip_prefix(&hide_real) {
                if !rel.as_os_str().is_empty() && seen.insert(real.clone()) {
                    let stage = staging_path(next_stage);
                    next_stage += 1;
                    preserved.push(Preserved {
                        src: real.clone(),
                        rel: rel.to_path_buf(),
                        stage,
                    });
                }
            }
        }
        hides.push((hide.clone(), preserved));
    }

    // 3. Every writable policy path (rw + shared_rw), deduped and ordered
    //    shallowest-first: after the recursive read-only remount every mount
    let writable: Vec<PathBuf> = {
        let mut out: Vec<PathBuf> = Vec::new();
        for p in spec.policy.rw.iter().chain(spec.policy.shared_rw.iter()) {
            let r = norm(p);
            if r == Path::new("/tmp") || out.contains(&r) {
                continue;
            }
            out.push(r);
        }
        // Shallowest first: the parent's writable bind must precede any mount
        // under it, so the deeper bind lands on top of the re-opened parent.
        out.sort_by_key(|p| p.components().count());
        out
    };

    // ------------------------------------------------------------------
    // Emit the plan in execution order.

    // 1. Root private: no mount of the plan leaves this namespace.
    plan.push(MountOp::RootPrivate);

    // 2. Mount the staging tmpfs (owner-only) over /var/tmp while the tree
    //    is still writable. A bind creates its own mountpoint there.
    plan.push(MountOp::Tmpfs {
        target: staging_root_path(),
        size: Some(AGENT_TMP_OPTS.to_string()),
    });

    // 3. Bind the /tmp-resident policy paths into the staging root while the
    //    real /tmp is still visible.
    for (p, stage) in &tmp_preserved {
        plan.push(MountOp::BindRec {
            src: p.clone(),
            target: stage.clone(),
        });
    }

    // 3b. Bind every hide-preserved path into its staging mountpoint while
    //     the staging tmpfs is still writable: a bind onto a read-only mount
    for (_hide, preserved) in &hides {
        for pre in preserved {
            plan.push(MountOp::PreserveBind {
                src: pre.src.clone(),
                stage: pre.stage.clone(),
            });
        }
    }

    // 3c. Bind every explicit read-only source -> dest pair (per-run mountPath
    //     credentials) while the root tree is still writable so missing
    //     mountpoints can be created, then lock each target read-only. Because
    //     Linux keeps the underlying inode bound even after step 8 hides the
    //     source directory, renewals (in-place for files, rename for dirs)
    //     remain visible at dest.
    for bind in &spec.policy.ro_binds {
        plan.push(MountOp::BindRec {
            src: bind.source.clone(),
            target: bind.dest.clone(),
        });
        plan.push(MountOp::RemountRo {
            target: bind.dest.clone(),
        });
    }

    // 4. Default-deny (the Kata equivalent): remount every mount in the tree
    //    read-only, one mount at a time (a recursive MS_REMOUNT is a no-op
    plan.push(MountOp::TreeReadOnly {
        writable: writable.clone(),
    });

    // 4b. The fresh /proc comes after the default-deny: mounted before it, it
    //     covers the /proc of the pod, a remount by path then reaches only the
    //     upper mount, and the covered one stays read-write in mountinfo.
    plan.push(MountOp::Proc);

    // 5. A fresh, empty tmpfs over the pod's shared /tmp: the agent only ever
    //    sees its own temp files there (other jobs' scratch is wiped). The
    plan.push(MountOp::Tmpfs {
        target: PathBuf::from("/tmp"),
        size: Some(AGENT_TMP_OPTS.to_string()),
    });
    if let Some(pt) = private_tmp.as_ref() {
        if pt != Path::new("/tmp") {
            plan.push(MountOp::Tmpfs {
                target: pt.clone(),
                size: Some(AGENT_TMP_OPTS.to_string()),
            });
        }
    }
    plan.push(MountOp::Tmpfs {
        target: PathBuf::from("/dev/shm"),
        size: Some(SHM_PRIVATE_OPTS.to_string()),
    });

    // 6. Re-expose the /tmp-resident policy paths on the fresh /tmp (a path
    //    under the private tmp lands on the private tmpfs, which is mounted
    for (p, stage) in &tmp_preserved {
        plan.push(MountOp::BindRec {
            src: stage.clone(),
            target: p.clone(),
        });
    }

    // 7. Re-open every writable policy path: after the default-deny remount
    //    every mount is read-only, so each rw / shared_rw path is re-bound
    for p in &writable {
        if hides.iter().any(|(h, _)| {
            let hr = norm(h);
            p == &hr || p.starts_with(&hr)
        }) {
            continue;
        }
        plan.push(MountOp::RemountRw { target: p.clone() });
    }

    // 8. Hides (computed above; their preserved paths are already bound into
    //    their staging mountpoints in step 3b): overmount the hide target
    for (hide, preserved) in &hides {
        let preserved_ro: Vec<&Preserved> = preserved
            .iter()
            .filter(|pre| ro_sources.contains(&pre.src))
            .collect();
        plan.push(MountOp::Hide {
            target: hide.clone(),
            preserved: preserved.clone(),
        });
        // ro paths that were preserved through the hide must be re-mounted
        // read-only after the bind-back so the agent cannot write them.
        for pre in &preserved_ro {
            plan.push(MountOp::RemountRo {
                target: hide.join(&pre.rel),
            });
        }
        // Writable paths preserved through the hide are re-opened AFTER the
        // hide: their bind-back instance starts with the read-only flags of
        let mut preserved_rw: Vec<&Preserved> = preserved
            .iter()
            .filter(|pre| writable_sources.contains(&pre.src))
            .collect();
        preserved_rw.sort_by_key(|pre| pre.rel.components().count());
        for pre in &preserved_rw {
            plan.push(MountOp::RemountRw {
                target: hide.join(&pre.rel),
            });
        }
        for pre in preserved {
            plan.push(MountOp::Umount {
                target: pre.stage.clone(),
            });
        }
    }

    // 9. Drop the /tmp re-exposure staging mounts and detach the staging
    //    tmpfs itself: the original, now read-only, /var/tmp reappears (the
    for (_p, stage) in &tmp_preserved {
        plan.push(MountOp::Umount {
            target: stage.clone(),
        });
    }
    plan.push(MountOp::Umount {
        target: staging_root_path(),
    });

    (plan, private_tmp)
}

/// The staging root for the sandbox's internal mount machinery: a staging
/// tmpfs (see the plan) mounted over a directory that exists in every
fn staging_root_path() -> PathBuf {
    PathBuf::from("/var/tmp")
}

/// A unique staging mountpoint under the staging root, used to hold binds
/// while the fresh /tmp is built and while hide overmounts are being built.
fn staging_path(idx: usize) -> PathBuf {
    staging_root_path().join(idx.to_string())
}

fn cstr(p: &Path) -> Result<CString, String> {
    CString::new(
        p.to_str()
            .ok_or_else(|| format!("non-UTF-8 path: {:?}", p))?,
    )
    .map_err(|e| format!("NUL byte in path {:?}: {e}", p))
}

/// Decides, at apply time, how a `hide` target is to be hidden. Returns
/// `true` when `target` exists on the current mount tree and is NOT a
/// directory (a regular file or a symlink to a regular file, such as the operator token
/// file behind `KUBEADP_API_TOKEN_FILE`): a mountpoint must be a directory, so such a
/// target cannot be overmounted with an empty tmpfs and is instead hidden by
/// bind-mounting `/dev/null` over it. `false` for a directory or a target that
/// does not exist (the current empty-tmpfs behaviour applies).
fn hide_is_file(target: &Path) -> bool {
    // If metadata follows symlinks and succeeds:
    if let Ok(m) = std::fs::metadata(target) {
        return !m.is_dir();
    }
    // If metadata failed (e.g. broken symlink or special file), check symlink_metadata
    match std::fs::symlink_metadata(target) {
        Ok(m) => !m.is_dir(),
        Err(_) => false,
    }
}

/// Applies the mount plan in order. Returns `Err` on the first failure so the
/// caller aborts the launch (exit 125) instead of running with a weaker-than-
/// policy mount set.
pub fn apply_mount_plan(plan: &[MountOp]) -> Result<(), String> {
    for op in plan {
        apply_mount_op(op)?;
    }
    Ok(())
}

/// One entry of `/proc/self/mountinfo`: the mount point and the flags the
/// mount carries that the default-deny remount must preserve.
struct MountEntry {
    mount_point: PathBuf,
    rw: bool,
    has_nosuid: bool,
    has_nodev: bool,
    has_noexec: bool,
}

impl MountEntry {
    /// The flags a remount must repeat: a user namespace may not clear them.
    fn kept_flags(&self) -> libc::c_ulong {
        let mut flags = 0;
        if self.has_nosuid {
            flags |= libc::MS_NOSUID;
        }
        if self.has_nodev {
            flags |= libc::MS_NODEV;
        }
        if self.has_noexec {
            flags |= libc::MS_NOEXEC;
        }
        flags
    }
}

/// The flags to repeat when the mount at `target` is remounted.
fn kept_flags(target: &Path) -> Result<libc::c_ulong, String> {
    let real = fs::canonicalize(target).unwrap_or_else(|_| target.to_path_buf());
    Ok(read_mountinfo()?
        .iter()
        .find(|m| m.mount_point == real)
        .map_or(0, MountEntry::kept_flags))
}

/// Creates the mountpoint for a bind of `src`: a file for a file, a directory
/// for a directory. An existing target stays as it is.
fn prepare_mountpoint(src: &Path, target: &Path) -> Result<(), String> {
    let err = |e: std::io::Error| format!("prepare mountpoint {target:?} for {src:?}: {e}");
    if target.exists() {
        return Ok(());
    }
    let is_dir = fs::metadata(src).map_err(err)?.is_dir();
    if is_dir {
        return fs::create_dir_all(target).map_err(err);
    }
    if let Some(parent) = target.parent() {
        fs::create_dir_all(parent).map_err(err)?;
    }
    fs::File::create(target).map(drop).map_err(err)
}

/// Decodes the octal-escaped mount point of a `/proc/self/mountinfo` line
/// (`\040` space, `\011` tab, `\012` newline, `\134` backslash). The escapes
fn decode_mountinfo_path(s: &str) -> Result<String, String> {
    let bytes = s.as_bytes();
    let mut out: Vec<u8> = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'\\' && i + 3 < bytes.len() {
            let digit = |c: u8| (c as char).to_digit(8);
            if let (Some(a), Some(b), Some(c)) = (
                digit(bytes[i + 1]),
                digit(bytes[i + 2]),
                digit(bytes[i + 3]),
            ) {
                let v = a * 64 + b * 8 + c;
                if v > u8::MAX as u32 {
                    return Err(format!("invalid octal escape in mount point: {s:?}"));
                }
                out.push(v as u8);
                i += 4;
                continue;
            }
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8(out).map_err(|e| format!("non-UTF-8 mount point: {e}"))
}

/// Reads the current mount tree of this (private) mount namespace from
/// `/proc/self/mountinfo`. Fails closed: an unreadable or empty file means
fn read_mountinfo() -> Result<Vec<MountEntry>, String> {
    let data = fs::read_to_string("/proc/self/mountinfo")
        .map_err(|e| format!("read /proc/self/mountinfo: {e}"))?;
    parse_mountinfo(&data)
}

/// Returns the topmost mount of every mount point. A mount below it cannot be
/// reached, and a remount by path always changes the topmost one: with the
/// flags of the covered mount it is refused (autofs below binfmt_misc).
fn parse_mountinfo(data: &str) -> Result<Vec<MountEntry>, String> {
    let mut out: Vec<MountEntry> = Vec::new();
    for line in data.lines() {
        // Fields before " - ": id, parent_id, major:minor, root,
        // mount_point, options (comma list). The raw mount point is escaped
        let Some(head) = line.split(" - ").next() else {
            continue;
        };
        let fields: Vec<&str> = head.split_whitespace().collect();
        if fields.len() < 6 {
            continue;
        }
        let mount_point = decode_mountinfo_path(fields[4])?;
        let mut rw = false;
        let mut nosuid = false;
        let mut nodev = false;
        let mut noexec = false;
        for opt in fields[5].split(',') {
            match opt {
                "rw" => rw = true,
                "nosuid" => nosuid = true,
                "nodev" => nodev = true,
                "noexec" => noexec = true,
                _ => {}
            }
        }
        let mount_point = PathBuf::from(mount_point);
        out.retain(|m| m.mount_point != mount_point);
        out.push(MountEntry {
            mount_point,
            rw,
            has_nosuid: nosuid,
            has_nodev: nodev,
            has_noexec: noexec,
        });
    }
    if out.is_empty() {
        return Err("empty /proc/self/mountinfo".to_string());
    }
    Ok(out)
}

/// Applies a single mount operation, failing closed on the first error.
fn apply_mount_op(op: &MountOp) -> Result<(), String> {
    match op {
        MountOp::RootPrivate => unsafe {
            if libc::mount(
                c"none".as_ptr(),
                c"/".as_ptr(),
                std::ptr::null(),
                libc::MS_REC | libc::MS_PRIVATE,
                std::ptr::null(),
            ) != 0
            {
                return Err(format!(
                    "mount(/, MS_PRIVATE) failed: {}",
                    std::io::Error::last_os_error()
                ));
            }
        },
        MountOp::Proc => unsafe {
            if libc::mount(
                c"proc".as_ptr(),
                c"/proc".as_ptr(),
                c"proc".as_ptr(),
                0,
                std::ptr::null(),
            ) != 0
            {
                return Err(format!(
                    "mount fresh /proc failed: {}",
                    std::io::Error::last_os_error()
                ));
            }
        },
        MountOp::TreeReadOnly { writable } => unsafe {
            // Per-mount read-only remount (the default-deny). A recursive
            // remount of `/` is not a valid operation for this: `MS_REC` has
            const EXEMPT: [&str; 4] = ["/dev", "/dev/pts", "/sys", "/sys/fs/cgroup"];
            for m in read_mountinfo()? {
                let name = m.mount_point.to_str().unwrap_or("");
                if EXEMPT.contains(&name) {
                    continue;
                }
                if !m.rw {
                    continue;
                }
                let flags = libc::MS_REMOUNT | libc::MS_BIND | libc::MS_RDONLY | m.kept_flags();
                let mp = cstr(&m.mount_point)?;
                if libc::mount(
                    std::ptr::null(),
                    mp.as_ptr(),
                    std::ptr::null(),
                    flags,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "remount {} read-only failed (fail closed): {}",
                        m.mount_point.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
            // Post-check: re-read the tree and refuse the start if any mount
            // outside the exempt list and outside the policy's writable paths
            for m in read_mountinfo()? {
                if !m.rw {
                    continue;
                }
                let name = m.mount_point.to_str().unwrap_or("");
                if EXEMPT.contains(&name) {
                    continue;
                }
                if writable
                    .iter()
                    .any(|w| &m.mount_point == w || m.mount_point.starts_with(w))
                {
                    continue;
                }
                return Err(format!(
                    "mount {} is still read-write after the default-deny remount (fail closed)",
                    m.mount_point.display()
                ));
            }
        },
        MountOp::Tmpfs { target, size } => {
            // Ensure the mountpoint exists on the current tree before
            // mounting (idempotent; the target is created on whatever the
            // parent mount currently is, so the ordering is robust).
            fs::create_dir_all(target)
                .map_err(|e| format!("prepare tmpfs target {target:?}: {e}"))?;
            let target_c = cstr(target)?;
            let data = match size {
                Some(s) => CString::new(s.clone()).map_err(|e| e.to_string())?,
                None => CString::new("").map_err(|e| e.to_string())?,
            };
            unsafe {
                if libc::mount(
                    c"tmpfs".as_ptr(),
                    target_c.as_ptr(),
                    c"tmpfs".as_ptr(),
                    0,
                    data.as_ptr() as *const libc::c_void,
                ) != 0
                {
                    return Err(format!(
                        "mount tmpfs over {} failed: {}",
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::BindRec { src, target } => {
            prepare_mountpoint(src, target)?;
            let src_c = cstr(src)?;
            let target_c = cstr(target)?;
            unsafe {
                if libc::mount(
                    src_c.as_ptr(),
                    target_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_BIND | libc::MS_REC,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "bind mount {} -> {} failed: {}",
                        src.display(),
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::RemountRo { target } => {
            let target_c = cstr(target)?;
            unsafe {
                if libc::mount(
                    std::ptr::null(),
                    target_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_REMOUNT | libc::MS_BIND | libc::MS_RDONLY | kept_flags(target)?,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "remount read-only {} failed: {}",
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::RemountRw { target } => {
            // Ensure the mountpoint exists on the current (already remounted)
            // tree: the writable dirs were created by `ensure_writable_dirs`
            // before the plan ran, but on a path under a ro/hide ancestor the
            // overmount may hide a pre-existing dir -- re-creating it on the
            // ro tree is a no-op that never leaks (and a failure must fail
            // closed, matching every other mount).
            if !target.exists() {
                fs::create_dir_all(target)
                    .map_err(|e| format!("prepare writable mount target {target:?}: {e}"))?;
            }
            let target_c = cstr(target)?;
            // Rebind the path onto itself as its own mount so the read/write
            // remount below only ever touches this mount, never the (ro)
            // ancestor's filesystem.
            unsafe {
                if libc::mount(
                    target_c.as_ptr(),
                    target_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_BIND | libc::MS_REC,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "bind {} onto itself failed: {}",
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
            // Remount without MS_RDONLY to re-open the write path. Verified
            // in real gVisor pods: `MS_REMOUNT|MS_BIND` re-opens the mount
            unsafe {
                if libc::mount(
                    std::ptr::null(),
                    target_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_REMOUNT | libc::MS_BIND | kept_flags(target)?,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "remount read-write {} failed: {}",
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::PreserveBind { src, stage } => {
            prepare_mountpoint(src, stage)?;
            let src_c = cstr(src)?;
            let stage_c = cstr(stage)?;
            unsafe {
                if libc::mount(
                    src_c.as_ptr(),
                    stage_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_BIND | libc::MS_REC,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "preserve bind {} -> {} failed: {}",
                        src.display(),
                        stage.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::Hide { target, preserved } => {
            // A hide target that exists as a regular file (the operator token
            // file behind KUBEADP_API_TOKEN_FILE) cannot be overmounted with
            // an empty tmpfs: a mountpoint must be a directory, and
            // `fs::create_dir_all` on an existing file fails with EEXIST.
            // Hide it instead by bind-mounting /dev/null over it, which makes
            // any read of the file return EOF. Fail closed: the bind must
            // succeed or the launch is refused.
            if hide_is_file(target) {
                if !preserved.is_empty() {
                    return Err(format!(
                        "hide target {target:?} is a file but the plan preserves {preserved:?} \
                         sub-paths; a file cannot preserve children (fail closed)"
                    ));
                }
                let target_c = cstr(target)?;
                unsafe {
                    if libc::mount(
                        c"/dev/null".as_ptr(),
                        target_c.as_ptr(),
                        std::ptr::null(),
                        libc::MS_BIND,
                        std::ptr::null(),
                    ) != 0
                    {
                        return Err(format!(
                            "hide file {target:?}: bind /dev/null over it failed: {}",
                            std::io::Error::last_os_error()
                        ));
                    }
                }
                return Ok(());
            }
            if !target.exists() {
                // Nothing to hide, and the tree is read-only by now. The agent
                // roots were created before the plan ran.
                return Ok(());
            }
            let target_c = cstr(target)?;
            // Mount an empty tmpfs over the hidden dir, hiding its real
            // contents.
            unsafe {
                if libc::mount(
                    c"tmpfs".as_ptr(),
                    target_c.as_ptr(),
                    c"tmpfs".as_ptr(),
                    0,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "mount empty tmpfs over {target:?} failed: {}",
                        std::io::Error::last_os_error()
                    ));
                }
            }
            for pre in preserved {
                let dest = target.join(&pre.rel);
                prepare_mountpoint(&pre.stage, &dest)?;
                let stage_c = cstr(&pre.stage)?;
                let dest_c = cstr(&dest)?;
                unsafe {
                    if libc::mount(
                        stage_c.as_ptr(),
                        dest_c.as_ptr(),
                        std::ptr::null(),
                        libc::MS_BIND | libc::MS_REC,
                        std::ptr::null(),
                    ) != 0
                    {
                        return Err(format!(
                            "bind back preserved {dest:?} failed: {}",
                            std::io::Error::last_os_error()
                        ));
                    }
                }
            }
            // The empty tmpfs over the hidden root must itself be read-only:
            // default-deny refuses writes anywhere under a hidden root, not
            unsafe {
                if libc::mount(
                    std::ptr::null(),
                    target_c.as_ptr(),
                    std::ptr::null(),
                    libc::MS_REMOUNT | libc::MS_RDONLY,
                    std::ptr::null(),
                ) != 0
                {
                    return Err(format!(
                        "remount hide tmpfs {} read-only failed: {}",
                        target.display(),
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
        MountOp::Umount { target } => {
            let target_c = cstr(target)?;
            unsafe {
                if libc::umount2(target_c.as_ptr(), libc::MNT_DETACH) != 0 {
                    return Err(format!(
                        "umount staging {target:?} failed: {}",
                        std::io::Error::last_os_error()
                    ));
                }
            }
        }
    }
    Ok(())
}

/// Writes the secret (already read from its fd) into the private tmp as a
/// 0400 file, after the private tmp has been mounted. Fails closed if no
/// private tmp is configured, if the destination already exists, or if the
/// write fails -- a secret that cannot be placed must never let the launch
/// proceed.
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

fn execute_target(cmd: &str, args: &[String], env: &[(String, String)]) -> ! {
    exec_target(cmd, args, env)
}

#[cfg(test)]
mod tests {
    use super::super::init_shim::status_to_exit_code;
    use super::super::policy::SandboxPolicy;
    use super::{
        apply_grants, build_agent_env, execute_gvisor, hide_is_file, plan_mounts, relay_mount_plan,
        staging_root_path, MountOp, MountSpec, AGENT_TMP_OPTS, SHM_PRIVATE_OPTS,
    };
    use std::collections::BTreeMap;
    use std::env;
    use std::fs;
    use std::path::{Path, PathBuf};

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
        let child = unsafe { libc::fork() };
        assert!(child >= 0, "fork clearenv child");
        if child == 0 {
            unsafe {
                if !environ_has_entry() {
                    libc::_exit(2); // child started empty: test is meaningless
                }
                libc::clearenv();
                libc::_exit(if environ_has_entry() { 1 } else { 0 });
            }
        }
        let mut st = 0;
        let r = unsafe { libc::waitpid(child, &mut st, 0) };
        assert_eq!(r, child, "waitpid(clearenv child)");
        assert_eq!(
            status_to_exit_code(st),
            0,
            "shim environment must be non-empty before, empty after clearenv"
        );
    }

    // ---- mount-plan tests (H1) ---------------------------------------------
    //
    // `plan_mounts` is pure (no syscalls), so these are fully hermetic. They
    // pin down the gVisor filesystem policy: private tmpfs over /tmp and
    // /dev/shm, read-only binds, and the hide overmounts (including the
    // derived state root, the job-dir root and the bare-repo root), each with
    // the agent's own `rw` paths preserved through the hide.

    fn spec(policy: SandboxPolicy) -> MountSpec {
        MountSpec {
            policy,
            state_root: PathBuf::from("/home/agent/.agent-run"),
            jobs_root: PathBuf::from("/workspace/.agent-jobs"),
            repos_root: PathBuf::from("/workspace/.agent-repos"),
        }
    }

    fn tmpfs_targets(plan: &[MountOp]) -> Vec<PathBuf> {
        plan.iter()
            .filter_map(|op| match op {
                MountOp::Tmpfs { target, .. } => Some(target.clone()),
                _ => None,
            })
            .collect()
    }

    fn ro_targets(plan: &[MountOp]) -> Vec<PathBuf> {
        plan.iter()
            .filter_map(|op| match op {
                MountOp::RemountRo { target } => Some(target.clone()),
                _ => None,
            })
            .collect()
    }

    fn hide_targets(plan: &[MountOp]) -> Vec<PathBuf> {
        plan.iter()
            .filter_map(|op| match op {
                MountOp::Hide { target, .. } => Some(target.clone()),
                _ => None,
            })
            .collect()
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

    // The launcher resolves the mount spec while the pod environment is still
    // present (before the shim's clearenv). This test follows that exact
    #[test]
    fn test_launcher_order_state_root_hidden_despite_clearenv() {
        let _lock = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let real_state_root = dir.path().join(".agent-run");
        std::fs::create_dir_all(&real_state_root).unwrap();
        let job_data_dir = real_state_root.join("job-data").join("job-l");

        let old_state = env::var_os("AGENT_RUN_STATE_ROOT");
        env::set_var("AGENT_RUN_STATE_ROOT", &real_state_root);

        // 1. Launcher: the spec is resolved while the pod env is present.
        let mut policy = SandboxPolicy::for_job(
            "job-l",
            Path::new("/agent-ws/.agent-jobs/job-l"),
            None,
            None,
            Some(vec![PathBuf::from("/home/agent")]),
        );
        policy.rw.push(job_data_dir.clone());
        let spec = MountSpec::from_policy(policy.clone());
        assert_eq!(spec.state_root, real_state_root);

        // 2. Shim: the environment is dropped before the plan is applied.
        env::remove_var("AGENT_RUN_STATE_ROOT");

        // 3. The plan from the launcher's spec hides the real root...
        let (plan, _) = plan_mounts(&spec);
        let hides = hide_targets(&plan);
        assert!(
            hides.iter().any(|t| t == &real_state_root),
            "the launcher-resolved state root must be hidden: {hides:?}"
        );
        // ...and the job's own data dir under it survives as a preserved
        // child of the hide.
        let preserved = hide_preserved(&plan, &real_state_root);
        assert!(
            preserved.iter().any(|p| p == &job_data_dir),
            "the job's own data dir must be preserved through the hide: {preserved:?}"
        );
        // ...while the default root a post-clearenv resolution would pick is
        // not hidden by the plan at all.
        let default_root = MountSpec::from_policy(policy).state_root;
        assert_ne!(
            default_root, real_state_root,
            "the cleared env must resolve a different (default) root"
        );
        assert!(
            !hides.iter().any(|t| t == &default_root),
            "the post-clearenv default root must not be hidden: {hides:?}"
        );

        match old_state {
            Some(v) => env::set_var("AGENT_RUN_STATE_ROOT", v),
            None => env::remove_var("AGENT_RUN_STATE_ROOT"),
        }
    }

    fn hide_preserved(plan: &[MountOp], hide: &Path) -> Vec<PathBuf> {
        plan.iter()
            .filter_map(|op| match op {
                MountOp::Hide { target, preserved } if target == hide => Some(
                    preserved
                        .iter()
                        .map(|p| target.join(&p.rel))
                        .collect::<Vec<_>>(),
                ),
                _ => None,
            })
            .next()
            .unwrap_or_default()
    }

    #[test]
    fn test_plan_has_private_agent_tmp_and_shm() {
        let policy = SandboxPolicy {
            tmp: "auto".to_string(),
            agent_id: Some("job1".to_string()),
            ..Default::default()
        };
        let (plan, private_tmp) = plan_mounts(&spec(policy));
        assert_eq!(private_tmp, Some(PathBuf::from("/tmp/agent-sandbox-job1")));

        let t = tmpfs_targets(&plan);
        // The agent's own private tmp and /dev/shm are private tmpfs.
        assert!(
            t.contains(&PathBuf::from("/tmp/agent-sandbox-job1")),
            "no private agent tmp: {t:?}"
        );
        assert!(
            t.contains(&PathBuf::from("/dev/shm")),
            "no private /dev/shm: {t:?}"
        );
        // /tmp IS overmounted with a fresh tmpfs: the agent only ever sees
        // its own temp files in the shared /tmp (other jobs' scratch is
        let tmp_root_opts = plan
            .iter()
            .find_map(|op| match op {
                MountOp::Tmpfs { target, size } if target == Path::new("/tmp") => size.clone(),
                _ => None,
            })
            .unwrap_or_else(|| panic!("a fresh tmpfs over /tmp is missing: {plan:?}"));
        assert_eq!(
            tmp_root_opts.as_str(),
            AGENT_TMP_OPTS,
            "/tmp opts: {tmp_root_opts:?}"
        );

        // The private agent tmp and /dev/shm are both owner-only.
        let s = &plan[..];
        let tmp_opts = s
            .iter()
            .find_map(|op| match op {
                MountOp::Tmpfs { target, size }
                    if target == Path::new("/tmp/agent-sandbox-job1") =>
                {
                    size.clone()
                }
                _ => None,
            })
            .unwrap();
        assert_eq!(
            tmp_opts.as_str(),
            AGENT_TMP_OPTS,
            "agent tmp opts: {tmp_opts:?}"
        );
        let shm_opts = s
            .iter()
            .find_map(|op| match op {
                MountOp::Tmpfs { target, size } if target == Path::new("/dev/shm") => size.clone(),
                _ => None,
            })
            .unwrap();
        assert_eq!(
            shm_opts.as_str(),
            SHM_PRIVATE_OPTS,
            "shm opts: {shm_opts:?}"
        );
    }

    // The fresh /tmp tmpfs keeps the pod's shared /tmp out of reach: without
    // /tmp-resident policy paths nothing from it is re-exposed (a job only
    #[test]
    fn test_plan_fresh_tmp_has_no_foreign_reexposure() {
        let (plan, _) = plan_mounts(&spec(SandboxPolicy::default()));
        assert!(
            plan.iter().any(
                |op| matches!(op, MountOp::Tmpfs { target, .. } if target == Path::new("/tmp"))
            ),
            "a fresh tmpfs over the shared /tmp is required: {plan:?}"
        );
        let reexposed: Vec<&Path> = plan
            .iter()
            .filter_map(|op| match op {
                MountOp::BindRec { target, .. } if target.starts_with(Path::new("/tmp")) => {
                    Some(target.as_path())
                }
                _ => None,
            })
            .collect();
        assert!(
            reexposed.is_empty(),
            "no path from the pod's shared /tmp may be re-exposed: {reexposed:?}"
        );
    }

    // A worktree under the pod's shared /tmp must keep working through the
    // fresh /tmp tmpfs: staged out while the real /tmp is visible, re-exposed
    #[test]
    fn test_plan_preserves_tmp_resident_rw_path_through_fresh_tmp() {
        let worktree = PathBuf::from("/tmp/ws/.agent-jobs/job1");
        let policy = SandboxPolicy {
            rw: vec![worktree.clone()],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let tmp_pos = plan
            .iter()
            .position(
                |op| matches!(op, MountOp::Tmpfs { target, .. } if target == Path::new("/tmp")),
            )
            .unwrap_or_else(|| panic!("a fresh tmpfs over /tmp is required: {plan:?}"));
        // The worktree is bound out of the real /tmp into staging BEFORE the
        // fresh /tmp covers it...
        let out_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::BindRec { src, .. } if src == worktree.as_path()))
            .unwrap_or_else(|| panic!("the /tmp worktree must be staged out: {plan:?}"));
        assert!(
            out_pos < tmp_pos,
            "the staging bind must precede the fresh /tmp"
        );
        // ...and is re-exposed at the same path on the fresh /tmp (a bind
        // from the staging mountpoint back to the original path).
        let back_pos = plan
            .iter()
            .position(
                |op| matches!(op, MountOp::BindRec { target, .. } if target == worktree.as_path()),
            )
            .unwrap_or_else(|| panic!("the /tmp worktree must be re-exposed: {plan:?}"));
        assert!(
            tmp_pos < back_pos,
            "the re-exposure must follow the fresh /tmp"
        );
        // ...and is re-opened writable (the rw declaration wins over the tree
        // remount).
        assert!(
            rw_rescue_targets(&plan).contains(&worktree),
            "the /tmp worktree must be re-opened writable: {plan:?}"
        );
    }

    // The staging root is a fresh tmpfs over a directory every image
    // provides (/var/tmp): it is mounted while the tree is still writable
    #[test]
    fn test_plan_staging_root_mounted_before_remount_and_detached() {
        assert_eq!(
            staging_root_path(),
            PathBuf::from("/var/tmp"),
            "the staging root must be a directory every image provides"
        );
        let (plan, _) = plan_mounts(&spec(SandboxPolicy::default()));
        let staging = staging_root_path();
        let tmpfs_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::Tmpfs { target, .. } if target == &staging))
            .unwrap_or_else(|| panic!("the staging tmpfs must be mounted: {plan:?}"));
        let tree_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .unwrap_or_else(|| panic!("the tree remount is missing: {plan:?}"));
        assert!(
            tmpfs_pos < tree_pos,
            "the staging tmpfs must be mounted before the tree is read-only"
        );
        let umount_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::Umount { target } if target == &staging))
            .unwrap_or_else(|| panic!("the staging tmpfs must be detached: {plan:?}"));
        assert!(
            umount_pos > tree_pos,
            "the staging tmpfs must be detached after the tree remount"
        );
        // The staging root is a tmpfs target and is detached
        // (never hidden): the agent only ever sees the original, read-only
        assert!(
            !plan
                .iter()
                .any(|op| matches!(op, MountOp::Hide { target, .. } if target == &staging)),
            "the staging root must not be hidden: {plan:?}"
        );
    }

    // Every staging bind (PreserveBind) must be applied while the staging
    // tmpfs is still writable: a bind onto a read-only mount fails, so all
    #[test]
    fn test_plan_preserve_binds_precede_the_tree_remount() {
        // A hidden root with a preserved writable child (the state-root
        // shape: a worktree under the auto-hidden state root).
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from(
                "/home/agent/.agent-run/a2a-inbox/job1/injected",
            )],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let tree_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .unwrap_or_else(|| panic!("the tree remount is missing: {plan:?}"));
        let binds: Vec<usize> = plan
            .iter()
            .enumerate()
            .filter_map(|(i, op)| match op {
                MountOp::PreserveBind { .. } => Some(i),
                _ => None,
            })
            .collect();
        assert!(
            !binds.is_empty(),
            "the preserved child must be staged: {plan:?}"
        );
        for &b in &binds {
            assert!(
                b < tree_pos,
                "a staging bind ({b}) must precede the tree remount ({tree_pos}): {plan:?}"
            );
        }
    }

    #[test]
    fn test_plan_enforces_ro_paths_through_tree_remount() {
        // Read-only is now a property of the whole tree (TreeReadOnly), not a
        // per-path bind-remount: an ro path needs no mount of its own and
        let policy = SandboxPolicy {
            ro: vec![
                PathBuf::from("/usr"),
                PathBuf::from("/etc"),
                PathBuf::from("/opt/tools"),
            ],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        assert!(
            plan.iter()
                .any(|op| matches!(op, MountOp::TreeReadOnly { .. })),
            "the whole tree must be remounted read-only: {plan:?}"
        );
        // No per-ro self-bind or remount anymore: the tree remount covers
        // every ro path.
        for p in ["/usr", "/etc", "/opt/tools"] {
            assert!(
                !plan
                    .iter()
                    .any(|op| matches!(op, MountOp::BindRec { src, .. } if src == Path::new(p))),
                "no per-ro self-bind for {p}: {plan:?}"
            );
            assert!(
                !plan.iter().any(
                    |op| matches!(op, MountOp::RemountRo { target } if target == Path::new(p))
                ),
                "no per-ro remount for {p}: {plan:?}"
            );
        }
    }

    #[test]
    fn test_plan_ro_shadows_rw_path_rw_stays_writable() {
        // A read-only path that is an ancestor of an rw path: the tree
        // remount makes the ancestor read-only, and the rw path is re-opened
        let policy = SandboxPolicy {
            ro: vec![
                // ancestor of the rw worktree -> read-only via the tree
                PathBuf::from("/scratch"),
                // unrelated ro path -> read-only via the tree
                PathBuf::from("/usr"),
            ],
            rw: vec![PathBuf::from("/scratch/ws/.agent-jobs/job1")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let tree_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .unwrap_or_else(|| panic!("the tree remount is missing: {plan:?}"));
        let rw_pos = plan
            .iter()
            .position(|op| {
                matches!(
                    op,
                    MountOp::RemountRw { target }
                        if target == Path::new("/scratch/ws/.agent-jobs/job1")
                )
            })
            .unwrap_or_else(|| {
                panic!("the rw path under the ro ancestor must be re-opened writable: {plan:?}")
            });
        assert!(
            tree_pos < rw_pos,
            "the tree remount must precede the writable re-open"
        );
    }

    fn rw_rescue_targets(plan: &[MountOp]) -> Vec<PathBuf> {
        plan.iter()
            .filter_map(|op| match op {
                MountOp::RemountRw { target } => Some(target.clone()),
                _ => None,
            })
            .collect()
    }

    // A policy `rw` path nested under a `ro` path stays inside the read-only
    // tree. The rw declaration is explicit policy, so a nested rw path must be
    #[test]
    fn test_plan_reopens_nested_rw_under_ro_after_tree_remount() {
        // The a2a-inbox shape: the inbox dir is ro, the `injected` marker dir
        // is a rw CHILD of it (both under the state root, which is hidden).
        // The rw child is re-opened writable AFTER the hide: the hide covers
        let policy = SandboxPolicy {
            ro: vec![PathBuf::from("/home/agent/.agent-run/a2a-inbox/job1")],
            rw: vec![PathBuf::from(
                "/home/agent/.agent-run/a2a-inbox/job1/injected",
            )],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let injected = Path::new("/home/agent/.agent-run/a2a-inbox/job1/injected");
        let inbox = Path::new("/home/agent/.agent-run/a2a-inbox/job1");
        let tree_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .unwrap_or_else(|| panic!("the tree remount is missing: {plan:?}"));
        let rw_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRw { target } if target == injected))
            .unwrap_or_else(|| panic!("nested rw must be re-opened writable: {plan:?}"));
        // The state-root hide covers the rw child; its re-open must come
        // AFTER the hide (the agent sees the bind-back instance), not before.
        let hide_pos = plan
            .iter()
            .position(|op| {
                matches!(op, MountOp::Hide { target, .. } if target == Path::new("/home/agent/.agent-run"))
            })
            .unwrap_or_else(|| panic!("state root must be hidden: {plan:?}"));
        assert!(
            tree_pos < hide_pos,
            "the default-deny remount must precede the hide"
        );
        assert!(
            hide_pos < rw_pos,
            "the writable re-open must follow the hide (the agent sees the bind-back instance)"
        );
        assert!(
            plan.iter()
                .take(hide_pos)
                .all(|op| !matches!(op, MountOp::RemountRw { target } if target == injected)),
            "the nested rw must not be re-opened before its hide: {plan:?}"
        );
        // The preserved ro inbox is remounted read-only after the hide op
        // (the bind-back).
        let ro_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRo { target } if target == inbox))
            .unwrap_or_else(|| panic!("preserved ro inbox must be remounted read-only: {plan:?}"));
        assert!(
            hide_pos < ro_pos,
            "the ro remount must follow the hide bind-back"
        );
    }

    #[test]
    fn test_plan_reopens_every_writable_path_after_tree_remount() {
        // After the recursive read-only remount EVERY writable policy path
        // (both `rw` and `shared_rw`) needs a re-open, ro ancestor or not
        let policy = SandboxPolicy {
            ro: vec![PathBuf::from("/usr"), PathBuf::from("/opt/tools")],
            rw: vec![PathBuf::from("/workspace/some-project")],
            shared_rw: vec![PathBuf::from("/workspace/some-project/shared")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let reopens = rw_rescue_targets(&plan);
        assert!(
            reopens.contains(&PathBuf::from("/workspace/some-project")),
            "a plain rw path must be re-opened writable: {reopens:?}"
        );
        assert!(
            reopens.contains(&PathBuf::from("/workspace/some-project/shared")),
            "a shared_rw path must be re-opened writable: {reopens:?}"
        );
    }

    #[test]
    fn test_plan_two_levels_of_nesting_ordered_by_depth() {
        // Two nested rw paths under the same ro root: the shallowest is
        // re-opened first, the deeper one after it (so the deeper bind mounts
        // on top of the re-opened parent).
        let policy = SandboxPolicy {
            ro: vec![PathBuf::from("/data/ro-root")],
            rw: vec![
                PathBuf::from("/data/ro-root/a"),
                PathBuf::from("/data/ro-root/a/b"),
            ],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let rescue = rw_rescue_targets(&plan);
        let a = rescue
            .iter()
            .position(|p| p == &PathBuf::from("/data/ro-root/a"))
            .unwrap_or_else(|| panic!("shallow rw not re-opened: {rescue:?}"));
        let b = rescue
            .iter()
            .position(|p| p == &PathBuf::from("/data/ro-root/a/b"))
            .unwrap_or_else(|| panic!("deep rw not re-opened: {rescue:?}"));
        assert!(
            a < b,
            "nested rw rescues must be ordered shallowest-first: {rescue:?}"
        );
    }

    // The default-deny op carries the set of writable policy paths (rw +
    // shared_rw): its post-remount check refuses to start when a mount that
    #[test]
    fn test_plan_tree_read_only_carries_the_writable_set() {
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from("/workspace/proj-a")],
            shared_rw: vec![PathBuf::from("/workspace/proj-a/shared")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let writable = plan
            .iter()
            .find_map(|op| match op {
                MountOp::TreeReadOnly { writable } => Some(writable.clone()),
                _ => None,
            })
            .unwrap_or_else(|| panic!("the default-deny op is missing: {plan:?}"));
        assert!(
            writable.contains(&PathBuf::from("/workspace/proj-a")),
            "the rw path must be in the writable set: {writable:?}"
        );
        assert!(
            writable.contains(&PathBuf::from("/workspace/proj-a/shared")),
            "the shared_rw path must be in the writable set: {writable:?}"
        );
        assert_eq!(writable.len(), 2, "unexpected writable set: {writable:?}");
    }

    // A writable path preserved through a hide is re-opened AFTER the hide
    // (at the bind-back location, which is the instance the agent sees),
    #[test]
    fn test_plan_preserved_rw_under_hide_reopened_post_hide() {
        let policy = SandboxPolicy {
            rw: vec![
                // under the state root (a derived hide root) -> re-opened by the hide
                PathBuf::from("/home/agent/.agent-run/a2a-inbox/job1/injected"),
                // plain path -> re-opened before the hides
                PathBuf::from("/workspace/proj-a"),
            ],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let injected = Path::new("/home/agent/.agent-run/a2a-inbox/job1/injected");
        let plain = Path::new("/workspace/proj-a");
        let hide_pos = plan
            .iter()
            .position(|op| {
                matches!(op, MountOp::Hide { target, .. } if target == Path::new("/home/agent/.agent-run"))
            })
            .unwrap_or_else(|| panic!("state root must be hidden: {plan:?}"));
        let plain_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRw { target } if target == plain))
            .unwrap_or_else(|| panic!("plain rw path must be re-opened: {plan:?}"));
        assert!(
            plain_pos < hide_pos,
            "a plain rw path is re-opened before the hides: {plan:?}"
        );
        let rw_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRw { target } if target == injected))
            .unwrap_or_else(|| panic!("preserved rw path must be re-opened: {plan:?}"));
        assert!(
            rw_pos > hide_pos,
            "a preserved rw path is re-opened after its hide: {plan:?}"
        );
        assert!(
            plan.iter()
                .take(hide_pos)
                .all(|op| !matches!(op, MountOp::RemountRw { target } if target == injected)),
            "the preserved rw path must not be re-opened before its hide: {plan:?}"
        );
    }

    #[test]
    fn test_plan_nested_rw_under_hide_preserved_ro_stays_writable() {
        // The a2a shape in a derived-root hide (the live failure): the state
        // root is auto-hidden, the inbox ro path is preserved through the
        // hide and re-mounted read-only after the bind-back, and the nested
        // `injected` rw path must be re-opened writable AFTER the hide: the
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from(
                "/home/agent/.agent-run/a2a-inbox/job1/injected",
            )],
            ro: vec![PathBuf::from("/home/agent/.agent-run/a2a-inbox/job1")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let injected = Path::new("/home/agent/.agent-run/a2a-inbox/job1/injected");
        let inbox = Path::new("/home/agent/.agent-run/a2a-inbox/job1");
        // The ro inbox is preserved through the state-root hide and remounted
        // read-only after the hide's bind-back.
        let ro_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRo { target } if target == inbox))
            .unwrap_or_else(|| {
                panic!("the preserved ro inbox must be remounted read-only: {plan:?}")
            });
        // The nested rw path is re-opened writable AFTER the hide (its
        // bind-back instance); the ro remount above targets the inbox, not
        let rw_pos = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRw { target } if target == injected))
            .unwrap_or_else(|| panic!("nested rw must be re-opened writable: {plan:?}"));
        let hide_pos = plan
            .iter()
            .position(|op| {
                matches!(op, MountOp::Hide { target, .. } if target == Path::new("/home/agent/.agent-run"))
            })
            .unwrap_or_else(|| panic!("state root must be hidden: {plan:?}"));
        assert!(
            rw_pos > hide_pos,
            "the writable re-open must follow the hide (the agent sees the bind-back instance)"
        );
        assert!(
            hide_pos < ro_pos,
            "the preserved-ro remount must follow the hide bind-back"
        );
    }

    #[test]
    fn test_plan_hides_derived_roots_and_preserves_own_rw() {
        let policy = SandboxPolicy {
            rw: vec![
                // this agent's own worktree, inside the job-dir root
                PathBuf::from("/workspace/.agent-jobs/project-a/job1"),
            ],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let hides = hide_targets(&plan);
        // The derived roots are hidden even though they are not in policy.hide.
        assert!(
            hides.contains(&PathBuf::from("/home/agent/.agent-run")),
            "state root not hidden: {hides:?}"
        );
        assert!(
            hides.contains(&PathBuf::from("/workspace/.agent-jobs")),
            "job-dir root not hidden: {hides:?}"
        );
        assert!(
            hides.contains(&PathBuf::from("/workspace/.agent-repos")),
            "repos root not hidden: {hides:?}"
        );
        // The policy-declared hide dir is hidden too.
        assert!(
            hides.contains(&PathBuf::from("/workspace/.agent-jobs")),
            "policy hide missing: {hides:?}"
        );
        // The agent's own rw worktree survives through the job-dir-root hide.
        let preserved = hide_preserved(&plan, Path::new("/workspace/.agent-jobs"));
        assert_eq!(
            preserved,
            vec![PathBuf::from("/workspace/.agent-jobs/project-a/job1")],
            "preserved under job root: {preserved:?}"
        );
        // A rw path that is a direct child of a hidden root must also bind back.
        // (state root has no rw child here, so it is an empty hide.)
        assert!(
            hide_preserved(&plan, Path::new("/home/agent/.agent-run")).is_empty(),
            "state root hide should have no preserved path here"
        );
    }

    #[test]
    fn test_plan_does_not_hide_a_whole_rw_path() {
        // When a hidden dir is itself one of the agent's rw paths, hiding it
        // would remove the agent's own write access, so it must be skipped.
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from("/workspace/.agent-repos")],
            hide: vec![PathBuf::from("/workspace/.agent-repos")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        assert!(
            !hide_targets(&plan).contains(&PathBuf::from("/workspace/.agent-repos")),
            "a whole-rw hide dir must not be hidden: {plan:?}"
        );
    }

    // F4: a shared_rw path living under a hidden parent must be preserved
    // through the hide overmount (writable by design), not wiped for this
    // agent.
    #[test]
    fn test_plan_preserves_shared_rw_under_hide() {
        let policy = SandboxPolicy {
            rw: vec![PathBuf::from("/workspace/.agent-jobs/project-a/job1")],
            shared_rw: vec![PathBuf::from(
                "/workspace/.agent-jobs/project-a/job1/shared",
            )],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let preserved = hide_preserved(&plan, Path::new("/workspace/.agent-jobs"));
        for p in [
            PathBuf::from("/workspace/.agent-jobs/project-a/job1"),
            PathBuf::from("/workspace/.agent-jobs/project-a/job1/shared"),
        ] {
            assert!(
                preserved.contains(&p),
                "preserved missing {p:?}: {preserved:?}"
            );
        }
        // The shared_rw path is NOT in the ro list, so no RemountRo for it.
        let ro = ro_targets(&plan);
        assert!(
            !ro.contains(&PathBuf::from(
                "/workspace/.agent-jobs/project-a/job1/shared"
            )),
            "shared_rw preserved path must stay writable: {ro:?}"
        );
    }

    // F4: a ro path living under a hidden parent must be preserved through the
    // hide overmount AND re-mounted read-only after the bind-back, so the agent
    // can read it but never write it.
    #[test]
    fn test_plan_preserves_ro_under_hide_with_remount_ro() {
        let policy = SandboxPolicy {
            ro: vec![PathBuf::from("/workspace/.agent-jobs/tools/docs")],
            rw: vec![PathBuf::from("/workspace/.agent-jobs/project-a/job1")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let hide = Path::new("/workspace/.agent-jobs");
        let preserved = hide_preserved(&plan, hide);
        assert!(
            preserved.contains(&PathBuf::from("/workspace/.agent-jobs/tools/docs")),
            "ro path under hide must be preserved: {preserved:?}"
        );
        // After the preserve-bind, the bind-back target must be remounted ro.
        let ro = ro_targets(&plan);
        assert!(
            ro.contains(&hide.join("tools/docs")),
            "preserved ro path must be remounted ro through the hide: {ro:?}"
        );
    }

    // F4 (guard): hiding is skipped entirely when a shared_rw path equals the
    // hide target itself (overmounting it would remove the agent's shared write
    // access).
    #[test]
    fn test_plan_does_not_hide_a_whole_shared_rw_path() {
        let policy = SandboxPolicy {
            shared_rw: vec![PathBuf::from("/workspace/.agent-jobs")],
            hide: vec![PathBuf::from("/workspace/.agent-jobs")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        assert!(
            !hide_targets(&plan).contains(&PathBuf::from("/workspace/.agent-jobs")),
            "a whole-shared_rw hide dir must not be hidden: {plan:?}"
        );
    }

    // F4 (guard): hiding is skipped entirely when a ro path equals the hide
    // target itself (overmounting it would remove the agent's read access).
    #[test]
    fn test_plan_does_not_hide_a_whole_ro_path() {
        let policy = SandboxPolicy {
            ro: vec![PathBuf::from("/workspace/.agent-jobs")],
            hide: vec![PathBuf::from("/workspace/.agent-jobs")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        assert!(
            !hide_targets(&plan).contains(&PathBuf::from("/workspace/.agent-jobs")),
            "a whole-ro hide dir must not be hidden: {plan:?}"
        );
    }

    #[test]
    fn test_plan_missing_hide_dir_still_hidden_not_skipped() {
        // A hide dir that does not exist on the original tree must still be
        // hidden (the executor creates it then mounts an empty tmpfs), never
        // silently skipped. The plan therefore contains a Hide for it.
        let policy = SandboxPolicy {
            hide: vec![PathBuf::from("/no/such/dir/anywhere")],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        assert!(
            hide_targets(&plan).contains(&PathBuf::from("/no/such/dir/anywhere")),
            "a missing hide dir must still be hidden, not skipped: {plan:?}"
        );
    }

    #[test]
    fn test_plan_file_hide_target_produces_hide_op() {
        // The operator token file (KUBEADP_API_TOKEN_FILE) is a regular FILE
        // on the hide list. `plan_mounts` is pure and must not assume the hide
        // target is a directory: a file target still yields a Hide op, and no
        // path under it can be preserved (a file has no children), so the
        // op carries an empty `preserved` list. Without this, apply_mount_op
        // fails with EEXIST (create_dir_all on a file) and every agent-run
        // job dies.
        let token = PathBuf::from("/var/run/kubeadp/api-token");
        let policy = SandboxPolicy {
            hide: vec![token.clone()],
            ..Default::default()
        };
        let (plan, _) = plan_mounts(&spec(policy));
        let hides = hide_targets(&plan);
        assert!(
            hides.contains(&token),
            "a file hide target must still produce a Hide op (never skipped): {plan:?}"
        );
        let op = plan
            .iter()
            .find_map(|op| match op {
                MountOp::Hide { target, preserved } if target == &token => Some(preserved),
                _ => None,
            })
            .expect("Hide op for the token file");
        assert!(
            op.is_empty(),
            "a file hide target cannot have preserved sub-paths: {op:?}"
        );
    }

    #[test]
    fn test_hide_is_file_classifier() {
        // The apply path branches on `hide_is_file`: true for a regular file
        // (the /dev/null bind), false for a directory and for a missing target
        // (the empty-tmpfs path). Hermetic, no mount involved.
        let dir = tempfile::tempdir().expect("tempdir");
        let f = dir.path().join("token");
        fs::write(&f, b"secret").expect("write token file");
        assert!(
            hide_is_file(&f),
            "a regular file must be classified as a file target"
        );
        assert!(
            !hide_is_file(dir.path()),
            "a directory must not be classified as a file target"
        );
        let missing = dir.path().join("does-not-exist");
        assert!(
            !hide_is_file(&missing),
            "a missing target must take the directory (tmpfs) path"
        );
    }

    #[test]
    fn test_plan_is_deterministic_and_ordered() {
        // Root private comes first; the fresh /proc must follow the
        // default-deny, which could not reach the /proc it covers.
        let (plan, _) = plan_mounts(&spec(SandboxPolicy::default()));
        assert!(matches!(plan[0], MountOp::RootPrivate));
        let ro = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .expect("default-deny in plan");
        assert!(matches!(plan[ro + 1], MountOp::Proc));
        // Determinism: the same policy yields the same plan.
        let again = plan_mounts(&spec(SandboxPolicy::default())).0;
        assert_eq!(plan, again, "plan must be deterministic");
        // No hide target may be hidden more than once (dedup).
        let hides = hide_targets(&plan);
        assert_eq!(
            hides.len(),
            hides
                .iter()
                .map(|h| h.to_path_buf())
                .collect::<std::collections::HashSet<_>>()
                .len(),
            "duplicate hide targets in plan: {hides:?}"
        );
    }

    #[test]
    fn test_mount_plan_fails_closed_on_mount_failure() {
        use super::apply_mount_plan;
        // Force a deterministic setup failure that needs no privileges and is
        // independent of the kernel's mount policy: target a mountpoint under a
        // regular file, so the mountpoint cannot be created (the target's path
        // component is a file, not a directory). apply_mount_plan must return
        // Err (never Ok, never panic) so the launch aborts with exit 125.
        let dir = tempfile::tempdir().expect("tempdir");
        let blocker = dir.path().join("blocker");
        fs::write(&blocker, b"x").expect("write blocker file");
        let bad_target = blocker.join("sub"); // under a regular file

        let plan = vec![MountOp::Tmpfs {
            target: bad_target.clone(),
            size: Some("size=1m".to_string()),
        }];
        let err = apply_mount_plan(&plan).expect_err("mount failure must fail closed");
        assert!(
            err.contains("prepare tmpfs target")
                || err.contains(bad_target.to_string_lossy().as_ref()),
            "error must name the failing mount: {err}"
        );
    }

    #[test]
    fn test_plan_custom_tmp_and_no_auto_double_mount() {
        let p1 = SandboxPolicy {
            tmp: "/custom/scratch".to_string(),
            ..Default::default()
        };
        let (plan1, ptmp1) = plan_mounts(&spec(p1));
        assert_eq!(ptmp1, Some(PathBuf::from("/custom/scratch")));
        assert!(
            tmpfs_targets(&plan1).contains(&PathBuf::from("/custom/scratch")),
            "custom tmp not mounted: {plan1:?}"
        );

        let p2 = SandboxPolicy {
            tmp: String::new(),
            ..Default::default()
        };
        let (plan2, ptmp2) = plan_mounts(&spec(p2));
        assert!(ptmp2.is_none(), "empty tmp must disable private tmp");
        assert!(
            !tmpfs_targets(&plan2)
                .iter()
                .any(|t| t == Path::new("/tmp/agent-sandbox-agent")),
            "no agent tmp should be mounted when tmp is empty: {plan2:?}"
        );
        // /dev/shm is still private even without a private tmp, and the
        // shared /tmp is overmounted with a fresh tmpfs even without a
        assert!(tmpfs_targets(&plan2).contains(&PathBuf::from("/dev/shm")));
        assert!(tmpfs_targets(&plan2).contains(&PathBuf::from("/tmp")));
    }

    #[test]
    fn test_relay_mount_plan_binds_outer_socket_into_sandbox() {
        // The relay mode binds the outer proxy's unix socket onto the
        // in-sandbox target (under the agent's private tmpfs) with a single
        // recursive bind. Asserted on the built plan, no real namespaces.
        let plan = relay_mount_plan(
            Path::new("/tmp/kubeadp-relay-agent/proxy.sock"),
            Path::new("/tmp/agent-sandbox-job1/.relay.sock"),
        );
        assert_eq!(
            plan,
            vec![MountOp::BindRec {
                src: PathBuf::from("/tmp/kubeadp-relay-agent/proxy.sock"),
                target: PathBuf::from("/tmp/agent-sandbox-job1/.relay.sock"),
            }]
        );
        // The host mount plan is unchanged by the relay mode: the relay bind
        // is an extra plan applied after the main one.
        let (plan, _) = plan_mounts(&spec(SandboxPolicy::default()));
        assert!(
            !plan
                .iter()
                .any(|op| matches!(op, MountOp::BindRec { src, .. }
                if src.as_os_str().to_string_lossy().contains("kubeadp-relay"))),
            "the host plan must carry no relay mount: {plan:?}"
        );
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

    #[test]
    fn mountinfo_keeps_only_the_topmost_mount_of_a_path() {
        let info = "\
22 1 0:21 / /proc rw,nosuid,nodev,noexec,relatime shared:5 - proc proc rw
30 22 0:28 / /proc/sys/fs/binfmt_misc rw,relatime shared:9 - autofs systemd-1 rw
41 30 0:35 / /proc/sys/fs/binfmt_misc rw,nosuid,nodev,noexec,relatime shared:9 - binfmt_misc binfmt_misc rw
";
        let mounts = super::parse_mountinfo(info).unwrap();
        assert_eq!(mounts.len(), 2);
        assert_eq!(mounts[1].mount_point, Path::new("/proc/sys/fs/binfmt_misc"));
        assert_eq!(
            mounts[1].kept_flags(),
            libc::MS_NOSUID | libc::MS_NODEV | libc::MS_NOEXEC
        );
    }

    // Applies the plan for real, not just inspects the list: a forked child
    // in its own user + mount namespace (mirroring the production unshare
    #[test]
    fn test_apply_mount_plan_enforces_default_deny_for_real() {
        use super::apply_mount_plan;
        use std::ffi::CString;
        use std::os::fd::AsRawFd;
        use std::os::fd::FromRawFd;
        use std::os::unix::ffi::OsStrExt;
        use std::sync::OnceLock;

        // The test root must not live under /tmp (the plan's fresh /tmp tmpfs
        // would hide it) or under /var/tmp (the staging tmpfs covers it while
        let home = env::var("HOME")
            .map(PathBuf::from)
            .unwrap_or_else(|_| env::current_dir().expect("current dir for the apply test root"));
        let root = home.join(format!(".kubeadp-sbx-apply-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        let token = root.join("secrets/api-token");
        fs::create_dir_all(token.parent().unwrap()).expect("create the secrets dir");
        fs::write(&token, b"secret-token").expect("write the hidden token");

        let ws = root.join("ws");
        let jobs = ws.join(".agent-jobs");
        let job1 = jobs.join("job1");
        let p1 = ws.join("projects/p1");
        let state = root.join("state");
        let jd1 = state.join("job-data/job1");
        let mnspec = MountSpec {
            policy: SandboxPolicy {
                rw: vec![job1.clone(), jd1.clone()],
                hide: vec![root.join("secrets")],
                ..Default::default()
            },
            state_root: state.clone(),
            jobs_root: jobs.clone(),
            repos_root: ws.join(".agent-repos"),
        };
        let (plan, _) = plan_mounts(&mnspec);
        static PLAN: OnceLock<Vec<MountOp>> = OnceLock::new();
        PLAN.set(plan).expect("one apply test per process");

        let mut fds = [0i32; 2];
        assert_eq!(
            unsafe { libc::pipe(fds.as_mut_ptr()) },
            0,
            "pipe for the apply test"
        );
        let child = unsafe { libc::fork() };
        assert!(child >= 0, "fork for the apply test");

        if child == 0 {
            // ===== child: single-threaded after the fork =====
            // Every failure path writes a marker and _exits; the parent
            unsafe {
                let fd = fds[1]; // the pipe's WRITE end (the child only writes)
                libc::setsid(); // already a session leader: ignore EPERM
                if libc::unshare(libc::CLONE_NEWUSER) != 0 {
                    let msg = format!("UNSHARE:newuser:{}\n", std::io::Error::last_os_error());
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                let _ = fs::write("/proc/self/setgroups", "deny\n");
                let uid = libc::getuid();
                let gid = libc::getgid();
                let _ = fs::write("/proc/self/uid_map", format!("{uid} {uid} 1\n"));
                let _ = fs::write("/proc/self/gid_map", format!("{gid} {gid} 1\n"));
                let ns = libc::CLONE_NEWNS
                    | libc::CLONE_NEWPID
                    | libc::CLONE_NEWIPC
                    | libc::CLONE_NEWUTS;
                if libc::unshare(ns) != 0 {
                    let msg = format!("UNSHARE:namespaces:{}\n", std::io::Error::last_os_error());
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Keep the private mount namespace private before any mount
                // of ours (the plan's RootPrivate op repeats this, idempotent).
                if libc::mount(
                    std::ptr::null(),
                    c"/".as_ptr(),
                    std::ptr::null(),
                    libc::MS_REC | libc::MS_PRIVATE,
                    std::ptr::null(),
                ) != 0
                {
                    let msg = format!(
                        "SETUP:make root private:{}\n",
                        std::io::Error::last_os_error()
                    );
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Several NESTED volume mounts: A on $root/ws, B nested in A
                // on $root/ws/.agent-jobs, C on $root/state.
                let mount_tmpfs = |target: &Path| -> Result<(), String> {
                    let t =
                        CString::new(target.as_os_str().as_bytes()).map_err(|e| e.to_string())?;
                    if libc::mount(
                        c"tmpfs".as_ptr(),
                        t.as_ptr(),
                        c"tmpfs".as_ptr(),
                        0,
                        c"size=64m,mode=0755".as_ptr() as *const libc::c_void,
                    ) != 0
                    {
                        Err(format!(
                            "mount tmpfs {target:?}: {}",
                            std::io::Error::last_os_error()
                        ))
                    } else {
                        Ok(())
                    }
                };
                if fs::create_dir_all(&jobs).is_err()
                    || fs::create_dir_all(ws.join(".agent-repos")).is_err()
                    || fs::create_dir_all(&p1).is_err()
                    || fs::write(p1.join("p1.txt"), b"p1").is_err()
                    || fs::create_dir_all(&state).is_err()
                {
                    let msg = "SETUP:pre-mount dirs failed\n".to_string();
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                if let Err(e) = mount_tmpfs(&ws) {
                    let msg = format!("SETUP:{e}\n");
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Volume A hides the pre-mount dirs: recreate them on A.
                if fs::create_dir_all(&jobs).is_err()
                    || fs::create_dir_all(ws.join(".agent-repos")).is_err()
                    || fs::create_dir_all(&p1).is_err()
                    || fs::write(p1.join("p1.txt"), b"p1").is_err()
                {
                    let msg = "SETUP:volume A dirs failed\n".to_string();
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                if let Err(e) = mount_tmpfs(&jobs) {
                    let msg = format!("SETUP:{e}\n");
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Volume B (nested in A): the own worktree + a foreign one.
                if fs::create_dir_all(&job1).is_err()
                    || fs::write(job1.join("wt.txt"), b"wt").is_err()
                    || fs::create_dir_all(jobs.join("job2")).is_err()
                    || fs::write(jobs.join("job2/j2.txt"), b"j2").is_err()
                {
                    let msg = "SETUP:volume B dirs failed\n".to_string();
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                if let Err(e) = mount_tmpfs(&state) {
                    let msg = format!("SETUP:{e}\n");
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Volume C: the state database + the per-job data dirs.
                if fs::write(state.join("state.sqlite"), b"secret-state").is_err()
                    || fs::create_dir_all(&jd1).is_err()
                    || fs::create_dir_all(state.join("job-data/job2")).is_err()
                {
                    let msg = "SETUP:volume C dirs failed\n".to_string();
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                let plan = PLAN.get().expect("the parent sets the plan before forking");
                if let Err(e) = apply_mount_plan(plan) {
                    let msg = format!("PLAN:{e}\n");
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                    libc::_exit(1);
                }
                // Probes from inside: writes the policy must refuse, writes
                // it must allow, and the hidden token (unreadable = absent or
                let probe = |name: &str, p: &Path| {
                    let ok = fs::OpenOptions::new()
                        .create_new(true)
                        .write(true)
                        .open(p)
                        .is_ok();
                    let msg = format!("{name}:{}\n", if ok { "ok" } else { "deny" });
                    libc::write(fd, msg.as_ptr() as *const _, msg.len());
                };
                probe("WRITEJOB2", &jobs.join("job2/.probe"));
                probe("WRITEPROJ", &p1.join(".probe"));
                probe("WRITESTATE", &state.join(".probe"));
                probe("WRITEJOBS", &jobs.join(".probe"));
                probe("WRITEOWN", &job1.join(".probe"));
                probe("WRITEJOBDATA", &jd1.join(".probe"));
                probe("WRITETMP", Path::new("/tmp/.kubeadp-sbx-probe"));
                let read = match fs::metadata(&token) {
                    Err(_) => "deny",
                    Ok(m) if m.is_file() && m.len() == 0 => "deny",
                    _ => "leak",
                };
                let msg = format!("READTOKEN:{read}\n");
                libc::write(fd, msg.as_ptr() as *const _, msg.len());
                libc::_exit(0);
            }
        } else {
            // ===== parent =====
            unsafe { libc::close(fds[1]) }; // write end; the child's copy keeps the pipe open until it exits (the read loop then ends at EOF)
            let mut out = Vec::new();
            {
                let f = unsafe { fs::File::from_raw_fd(fds[0]) }; // the READ end
                let mut buf = [0u8; 512];
                loop {
                    let n =
                        unsafe { libc::read(f.as_raw_fd(), buf.as_mut_ptr().cast(), buf.len()) };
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
            if let Some(i) = text.find("UNSHARE:") {
                // An image build and the merge gates forbid user namespaces.
                // T196 of tests/cli/run-tests.sh applies the plan too and has
                // no way to skip it.
                eprintln!(
                    "NOT TESTED, user namespaces are forbidden here: {}",
                    &text[i..]
                );
                return;
            }
            if let Some(i) = text.find("SETUP:") {
                panic!(
                    "the apply-test environment could not be prepared: {}",
                    &text[i..]
                );
            }
            if let Some(i) = text.find("PLAN:") {
                panic!(
                    "the mount plan refused to apply (fail closed, as designed): {}",
                    &text[i..]
                );
            }
            let exit = if libc::WIFEXITED(status) {
                libc::WEXITSTATUS(status)
            } else {
                -1
            };
            assert_eq!(
                exit, 0,
                "the apply-test child must finish all its probes: {text}"
            );
            let got: BTreeMap<&str, &str> =
                text.lines().filter_map(|l| l.split_once(':')).collect();
            for (k, v) in [
                ("WRITEJOB2", "deny"),
                ("WRITEPROJ", "deny"),
                ("WRITESTATE", "deny"),
                ("WRITEJOBS", "deny"),
                ("WRITEOWN", "ok"),
                ("WRITEJOBDATA", "ok"),
                ("WRITETMP", "ok"),
                ("READTOKEN", "deny"),
            ] {
                assert_eq!(
                    got.get(k).copied(),
                    Some(v),
                    "probe {k} (expected {v}): {text}"
                );
            }
            let _ = fs::remove_dir_all(&root);
        }
    }

    #[test]
    fn plan_mounts_emits_ro_binds_before_tree_readonly() {
        let mut policy = SandboxPolicy::default();
        let src = PathBuf::from("/run/kubeadp-agent/jobs/j1/creds/files/api");
        let dest = PathBuf::from("/etc/kubeadp-run/api-token");
        policy.ro_binds.push(crate::sandbox::policy::RoBind {
            source: src.clone(),
            dest: dest.clone(),
        });
        let (plan, _) = plan_mounts(&MountSpec::from_policy(policy));
        let bind_idx = plan
            .iter()
            .position(|op| matches!(op, MountOp::BindRec { src: s, target: t } if s == &src && t == &dest))
            .expect("missing BindRec for ro_bind");
        let ro_idx = plan
            .iter()
            .position(|op| matches!(op, MountOp::RemountRo { target } if target == &dest))
            .expect("missing RemountRo for ro_bind");
        let tree_ro_idx = plan
            .iter()
            .position(|op| matches!(op, MountOp::TreeReadOnly { .. }))
            .expect("missing TreeReadOnly");
        assert!(bind_idx < ro_idx);
        assert!(ro_idx < tree_ro_idx);
    }
}
