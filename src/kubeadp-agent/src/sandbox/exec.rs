//! Shared exec path resolution for the sandbox backends.
//!
//! After building the agent's filtered environment, every backend execs the
//! target with `execve`. Command resolution (PATH search) MUST use the
//! filtered environment, not the calling process's `environ`: the gVisor shim
//! clears its environment before forking the agent, so a plain `execvpe` there
//! would find no PATH and report even an on-policy binary as ENOENT (exit
//! 127). `resolve_exec_path` searches the PATH carried by the filtered envp,
//! and `exec_target` runs the resolved path with `execve`, mapping exec
//! errors to the contract exit codes (127 not found, 126 not executable, else
//! 125).

use std::ffi::CString;
use std::fs::File;
use std::io::Read;
use std::path::{Path, PathBuf};

use super::policy::SandboxPolicy;

/// Post-condition check run immediately before execve:
/// Verifies that every path in `policy.hide` (both lexical and canonicalized if it existed)
/// cannot be read (> 0 bytes). If any hidden file is successfully opened and read returns > 0 bytes,
/// aborts immediately with exit code 125.
pub fn verify_hidden_paths(policy: &SandboxPolicy) {
    for p in &policy.hide {
        check_path_unreadable(p);
        if let Ok(canon) = std::fs::canonicalize(p) {
            if &canon != p {
                check_path_unreadable(&canon);
            }
        }
    }
}

fn check_path_unreadable(p: &Path) {
    if let Ok(mut f) = File::open(p) {
        let mut buf = [0u8; 1];
        if let Ok(n) = f.read(&mut buf) {
            if n > 0 {
                eprintln!(
                    "hidden file still readable: {}; refusing to start",
                    p.display()
                );
                unsafe { libc::_exit(125) };
            }
        }
    }
}

/// Default PATH used when the filtered environment carries no PATH (mirrors
/// execvp's POSIX fallback).
pub fn default_path() -> &'static str {
    "/usr/local/bin:/usr/bin:/bin"
}

/// Returns `true` when `path` names a file the current user can execute
/// (`access(path, X_OK)`).
fn is_executable(path: &Path) -> bool {
    let Ok(c) = CString::new(path.to_str().unwrap_or_default()) else {
        return false;
    };
    unsafe { libc::access(c.as_ptr(), libc::X_OK) == 0 }
}

/// Resolves the executable path for `cmd` using execvp() semantics against the
/// environment `env` (the envp the process will exec with): bare command names
/// are searched in PATH (an empty PATH element means the current directory); a
/// command containing a slash is used verbatim. Returns `None` when no PATH
/// entry yields an executable file; the caller then embarks on the raw name,
/// letting the kernel return ENOENT (127), exactly like execvp.
pub fn resolve_exec_path(cmd: &str, env: &[(String, String)]) -> Option<PathBuf> {
    if cmd.contains('/') {
        return Some(PathBuf::from(cmd));
    }
    let mut path: &str = default_path();
    for (k, v) in env {
        if k == "PATH" {
            path = v.as_str();
            break;
        }
    }
    for element in path.split(':') {
        let dir = if element.is_empty() { "." } else { element };
        let cand = Path::new(dir).join(cmd);
        if is_executable(&cand) {
            return Some(cand);
        }
    }
    None
}

/// Maps an exec(2) errno to the sandbox contract exit code:
/// ENOENT -> 127, EACCES -> 126, anything else -> 125.
pub fn exec_errno_code(errno: i32) -> i32 {
    match errno {
        libc::ENOENT => 127,
        libc::EACCES => 126,
        _ => 125,
    }
}

/// The nice level applied to every sandboxed job process right before `execve`.
///
/// Job processes are lowered to this CPU priority so that a busy job cannot
/// starve the agent program itself (the healthz/readiness endpoints, the
/// worker's monitoring, and the scheduler). The supervisor and the agent
/// program run at their natural priority; only the `exec`'d job payload is
/// lowered. This is a per-process (not per-thread) setting — it is applied by
/// the sandbox wrapper just before it replaces itself with the job command, so
/// the daemonised child inherits it from the moment it starts.
pub const JOB_NICE: i32 = 10;

/// Best-effort lowering of the job's CPU priority. Fails are logged, never
/// fatal: under an unprivileged sandbox or a gVisor sentry that does not
/// permit `setpriority` for non-roots, a missing niceness must not abort the
/// job. Returns the outcome for tests.
fn lower_job_priority() -> Result<(), String> {
    let rc = unsafe { libc::setpriority(libc::PRIO_PROCESS, 0, JOB_NICE) };
    if rc == 0 {
        Ok(())
    } else {
        Err(std::io::Error::last_os_error().to_string())
    }
}

/// Execs `cmd` with `args` and `env` via `execve`, resolving the executable
/// against the filtered `env` PATH (never the caller's process environment).
/// Never returns: on exec failure it maps the errno to the contract exit code
/// and exits with it.
pub fn exec_target(cmd: &str, args: &[String], env: &[(String, String)]) -> ! {
    // Lower the job's CPU priority before it starts. Best effort: under a
    // sandbox that forbids the syscall the job must still run, just not
    // preempted down.
    if let Err(e) = lower_job_priority() {
        eprintln!("kubeadp-agent: could not lower job priority (nice {JOB_NICE}): {e}");
    }

    let prog = resolve_exec_path(cmd, env).unwrap_or_else(|| PathBuf::from(cmd));

    let make_cstring = |label: &str, value: &str| -> CString {
        match CString::new(value) {
            Ok(c) => c,
            Err(e) => {
                eprintln!("kubeadp-agent invalid {label} (contains NUL byte): {e}");
                unsafe { libc::_exit(125) };
            }
        }
    };

    let mut c_args: Vec<CString> = Vec::new();
    c_args.push(make_cstring("command", cmd));
    for a in args {
        c_args.push(make_cstring("argument", a.as_str()));
    }
    let mut c_arg_ptrs: Vec<*const libc::c_char> = c_args.iter().map(|c| c.as_ptr()).collect();
    c_arg_ptrs.push(std::ptr::null());

    let mut c_envs: Vec<CString> = Vec::new();
    for (k, v) in env {
        c_envs.push(make_cstring("environment variable", &format!("{k}={v}")));
    }
    let mut c_env_ptrs: Vec<*const libc::c_char> = c_envs.iter().map(|c| c.as_ptr()).collect();
    c_env_ptrs.push(std::ptr::null());

    let prog_str = match prog.to_str() {
        Some(s) => s,
        None => {
            eprintln!("kubeadp-agent invalid executable path (non-UTF-8)");
            unsafe { libc::_exit(125) };
        }
    };
    let prog_c = make_cstring("executable path", prog_str);
    if let Err(e) = super::seccomp::restrict_process() {
        eprintln!("kubeadp-agent: could not restrict the process: {e}");
        unsafe { libc::_exit(125) };
    }
    unsafe {
        libc::execve(prog_c.as_ptr(), c_arg_ptrs.as_ptr(), c_env_ptrs.as_ptr());
    }

    let err = std::io::Error::last_os_error();
    let code = exec_errno_code(err.raw_os_error().unwrap_or(0));
    eprintln!("kubeadp-agent failed to exec '{cmd}': {err}");
    unsafe { libc::_exit(code) };
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    fn make_executable(path: &std::path::Path) {
        std::fs::write(path, b"#!/bin/sh\n").unwrap();
        std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o755)).unwrap();
    }

    #[test]
    fn test_resolve_finds_on_path() {
        let dir = tempfile::tempdir().unwrap();
        let bin = dir.path().join("tool");
        make_executable(&bin);
        let env = vec![("PATH".to_string(), dir.path().to_string_lossy().to_string())];
        assert_eq!(resolve_exec_path("tool", &env), Some(bin));
        // a slash command is used verbatim, never searched on PATH
        assert_eq!(
            resolve_exec_path("/usr/bin/tool", &env),
            Some(PathBuf::from("/usr/bin/tool"))
        );
    }

    #[test]
    fn test_resolve_honours_search_order() {
        let d1 = tempfile::tempdir().unwrap();
        let d2 = tempfile::tempdir().unwrap();
        let f1 = d1.path().join("prog");
        let f2 = d2.path().join("prog");
        make_executable(&f1);
        make_executable(&f2);
        let env = vec![(
            "PATH".to_string(),
            format!("{}:{}", d1.path().display(), d2.path().display()),
        )];
        assert_eq!(
            resolve_exec_path("prog", &env),
            Some(f1),
            "first PATH hit wins"
        );
    }

    #[test]
    fn test_resolve_not_found_returns_none() {
        let dir = tempfile::tempdir().unwrap();
        let env = vec![("PATH".to_string(), dir.path().to_string_lossy().to_string())];
        assert_eq!(resolve_exec_path("missing-tool", &env), None);
        // No PATH in the env at all -> default PATH, still not found.
        assert_eq!(resolve_exec_path("missing-tool", &[]), None);
    }

    #[test]
    fn test_resolve_non_executable_not_selected() {
        let dir = tempfile::tempdir().unwrap();
        let bin = dir.path().join("noexec");
        std::fs::write(&bin, b"x").unwrap();
        std::fs::set_permissions(&bin, std::fs::Permissions::from_mode(0o644)).unwrap();
        let env = vec![("PATH".to_string(), dir.path().to_string_lossy().to_string())];
        assert_eq!(resolve_exec_path("noexec", &env), None);
    }

    #[test]
    fn test_exec_errno_mapping() {
        assert_eq!(exec_errno_code(libc::ENOENT), 127);
        assert_eq!(exec_errno_code(libc::EACCES), 126);
        assert_eq!(exec_errno_code(libc::EIO), 125);
        assert_eq!(exec_errno_code(0), 125);
    }

    #[test]
    fn test_lower_job_priority_sets_niceness() {
        // Our own proxy for the job process: lowering should succeed or return
        // an Err (sandbox forbids it) — never panic. When it succeeds, the
        // current process's niceness rises to JOB_NICE.
        match lower_job_priority() {
            Ok(()) => {
                let nice = unsafe { libc::getpriority(libc::PRIO_PROCESS, 0) };
                assert!(nice >= JOB_NICE, "expected nice >= {JOB_NICE}, got {nice}");
            }
            Err(_) => {
                // Denied by the sandbox/kernel: acceptable, must not panic.
            }
        }
    }

    #[test]
    fn test_verify_hidden_paths_passes_when_hidden_file_unreadable_or_empty() {
        let dir = tempfile::tempdir().unwrap();
        let unreadable_or_missing = dir.path().join("missing-secret");
        let empty_file = dir.path().join("empty-secret");
        std::fs::write(&empty_file, b"").unwrap();

        let policy = SandboxPolicy {
            hide: vec![unreadable_or_missing, empty_file],
            ..Default::default()
        };
        // Should not exit or fail
        verify_hidden_paths(&policy);
    }
}
