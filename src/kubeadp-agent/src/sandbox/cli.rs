//! CLI handling for sandbox commands: `sandbox-exec` and `sandbox-probe`.

use super::backend_gvisor::execute_gvisor;
use super::backend_kata::execute_kata;
use super::backend_runc::execute_runc;
use super::detect::{detect_runtime, probe_environment, SandboxRuntime};
use super::policy::SandboxPolicy;
use std::env;
use std::process::exit;

/// Dispatches `sandbox-probe` subcommand.
pub fn run_sandbox_probe(args: &[String]) {
    let json_mode = args.iter().any(|a| a == "--json");
    let probe = probe_environment(None);

    if json_mode {
        match serde_json::to_string_pretty(&probe) {
            Ok(s) => println!("{s}"),
            Err(e) => {
                eprintln!("failed to serialize probe to JSON: {e}");
                exit(1);
            }
        }
    } else {
        println!("Runtime: {}", probe.runtime);
        println!("Kernel: {}", probe.kernel);
        println!(
            "User Namespace: {} ({})",
            if probe.user_namespace.ok {
                "ok"
            } else {
                "failed"
            },
            probe.user_namespace.reason
        );
        println!(
            "PID Namespace: {} ({})",
            if probe.pid_namespace.ok {
                "ok"
            } else {
                "failed"
            },
            probe.pid_namespace.reason
        );
        println!(
            "Fresh Procfs Mount: {} ({})",
            if probe.fresh_procfs_mount.ok {
                "ok"
            } else {
                "failed"
            },
            probe.fresh_procfs_mount.reason
        );
        println!(
            "Tmpfs Mount: {} ({})",
            if probe.tmpfs_mount.ok { "ok" } else { "failed" },
            probe.tmpfs_mount.reason
        );
        println!(
            "Bind Mount: {} ({})",
            if probe.bind_mount.ok { "ok" } else { "failed" },
            probe.bind_mount.reason
        );
        println!(
            "Landlock ABI: {} (scopes: {:?})",
            probe.landlock_abi, probe.landlock_scopes
        );
        println!(
            "Subreaper: {} ({})",
            if probe.subreaper.ok { "ok" } else { "failed" },
            probe.subreaper.reason
        );
        println!("Chosen Backend: {}", probe.chosen_backend);
    }
}

/// Dispatches `relay-inner` (the in-sandbox loopback relay, started by the
/// init shim for `net: relay` policies).
pub fn run_relay_inner(args: &[String]) {
    let code = super::relay::relay_inner_main(args);
    exit(code);
}

/// Dispatches `relay-connect` (the ssh ProxyCommand helper for `net: relay`).
pub fn run_relay_connect(args: &[String]) {
    let code = super::relay::relay_connect_main(args);
    exit(code);
}

/// Dispatches `sandbox-stage` (the in-sandbox second stage of the
/// bubblewrap-backed gVisor backend). Runs as PID 1; never returns.
pub fn run_sandbox_stage(args: &[String]) {
    super::stage::sandbox_stage_main(args);
}

/// Dispatches `sandbox-exec` subcommand.
///
/// Syntax:
/// kubeadp-agent sandbox-exec --policy <file|-> [--helper] -- <cmd> [args...]
///
/// `--helper` marks a command that is not the run itself (git in a worktree, an
/// engine program the agent asks something): see [`helper_policy`].
pub fn run_sandbox_exec(args: &[String]) {
    let mut policy_path: Option<String> = None;
    let mut helper = false;
    let mut cmd_and_args: Vec<String> = Vec::new();

    let mut i = 0;
    while i < args.len() {
        let arg = &args[i];
        if arg == "--" {
            cmd_and_args.extend_from_slice(&args[i + 1..]);
            break;
        } else if arg == "--policy" {
            if i + 1 >= args.len() {
                eprintln!("kubeadp-agent sandbox-exec: missing argument for --policy");
                exit(125);
            }
            policy_path = Some(args[i + 1].clone());
            i += 2;
        } else if arg == HELPER_FLAG {
            helper = true;
            i += 1;
        } else if let Some(val) = arg.strip_prefix("--policy=") {
            policy_path = Some(val.to_string());
            i += 1;
        } else {
            eprintln!("kubeadp-agent sandbox-exec: unrecognized option '{arg}'");
            exit(125);
        }
    }

    if cmd_and_args.is_empty() {
        eprintln!("kubeadp-agent sandbox-exec: no command specified after '--'");
        exit(125);
    }

    let policy_arg = match policy_path {
        Some(p) => p,
        None => {
            eprintln!("kubeadp-agent sandbox-exec: --policy <file|-> is required");
            exit(125);
        }
    };

    let target_cmd = &cmd_and_args[0];
    let target_args = &cmd_and_args[1..];
    let current_env: Vec<(String, String)> = env::vars().collect();

    // Load policy
    let policy = match SandboxPolicy::load_from_file_or_stdin(&policy_arg) {
        Ok(p) => p,
        Err(e) => {
            eprintln!("kubeadp-agent sandbox-exec: failed to load policy: {e}");
            exit(125);
        }
    };
    if helper {
        super::QUIET.store(true, std::sync::atomic::Ordering::Relaxed);
    }
    let policy = finish_policy(policy);
    let policy = if helper {
        remove_dirs_of_dead_helpers(std::path::Path::new("/tmp"));
        helper_policy(policy, std::process::id())
    } else {
        policy
    };

    // Runtime is ALWAYS auto-detected inside the pod (Contract v1.3)
    let effective_runtime = detect_runtime();

    // Validate that the backend mechanisms actually work; if probe fails, exit 125.
    // The probe is asked to auto-detect (no runtime override passed).
    let probe = probe_environment(None);
    if let Err(probe_err) = validate_backend_probe(effective_runtime, &probe) {
        eprintln!(
            "kubeadp-agent sandbox-exec: backend '{effective_runtime}' probe failed: {probe_err}"
        );
        exit(125);
    }

    // Isolation is ALWAYS applied (Contract v1.3): the only runtimes
    // `detect_runtime()` can return are gvisor/kata/runc, and every other value
    // (e.g. the never-detected `Auto`) fails closed -- there is no native /
    // no-isolation fallback. The refusal is decided by a pure helper so the
    // "no sandbox, no run" invariant is unit-tested in isolation.
    if let Some(reason) = refusal_for_runtime(effective_runtime) {
        eprintln!(
            "kubeadp-agent sandbox-exec: no isolating backend for runtime '{effective_runtime}' ({reason})"
        );
        exit(125);
    }
    let res = match effective_runtime {
        SandboxRuntime::Gvisor => execute_gvisor(&policy, target_cmd, target_args, &current_env),
        SandboxRuntime::Kata => execute_kata(&policy, target_cmd, target_args, &current_env),
        SandboxRuntime::Runc => execute_runc(&policy, target_cmd, target_args, &current_env),
        // Refusal_for_runtime already exited for these; keep a fail-closed
        // fallback so the target never runs unsandboxed even if detection
        // changes to yield them.
        SandboxRuntime::Native | SandboxRuntime::Auto => {
            eprintln!(
                "kubeadp-agent sandbox-exec: no isolating backend for runtime '{effective_runtime}' ({})",
                refusal_for_runtime(effective_runtime).unwrap()
            );
            exit(125);
        }
    };

    match res {
        Ok(code) => exit(code),
        Err(err) => {
            eprintln!("kubeadp-agent sandbox-exec: {err}");
            exit(125);
        }
    }
}

/// The option of `sandbox-exec` for a command that is not the run itself.
pub const HELPER_FLAG: &str = "--helper";

/// Separates the id of the run from the process id of a helper.
pub(super) const HELPER_MARK: &str = "-helper-";

/// Gives a helper directories of its own in `/tmp`. The private temporary
/// directory and the relay directory are named after `agent_id` and are removed
/// by the launcher that ends; a helper with the policy of a live run would
/// remove those of the run.
///
/// It also leaves out of the policy everything the helper does not need from
/// the run it was spawned for: the run's message socket folder
/// (`<state_root>/a2a-sock/<run>`) and the run's credentials folder. A job may
/// end while its helper runs, and those folders would then be gone by the time
/// they are mounted (a bind of a vanished directory fails) -- `finish_policy`
/// only skips folders that are already gone when it runs, which is a race. The
/// helper needs neither, so they are dropped before anything is mounted; the
/// worktree, the repository and the hardened environment the helper DOES need
/// are untouched.
fn helper_policy(mut policy: SandboxPolicy, pid: u32) -> SandboxPolicy {
    let owner = policy.agent_id.as_deref().unwrap_or("agent").to_string();
    strip_run_only_dirs(&mut policy, &owner);
    policy.agent_id = Some(format!("{owner}{HELPER_MARK}{pid}"));
    policy
}

/// Removes the run-only directories from a helper policy: the run's message
/// socket folder (`<state_root>/a2a-sock/<run>`) and the run's credentials
/// folder (`run_access_dir`). Modelled on the paths the job runner places in
/// the policy; sessions (one-command helpers) carry neither, so the strip is a
/// no-op there.
fn strip_run_only_dirs(policy: &mut SandboxPolicy, owner: &str) {
    // The message socket folder: `<state_root>/a2a-sock/<owner>`. Matched on its
    // final two path components so it works for any state root.
    policy.ro.retain(|p| {
        let mut tail = p.components().rev();
        let last = tail.next();
        let second = tail.next();
        !(last.as_ref().is_some_and(|c| c.as_os_str() == owner)
            && second.as_ref().is_some_and(|c| c.as_os_str() == "a2a-sock"))
    });
    // The run's credentials folder, the per-run access directory the runner
    // records on the policy (and adds to `ro`).
    if let Some(dir) = policy.run_access_dir.clone() {
        policy.ro.retain(|p| p != &dir);
    }
    policy.run_access_dir = None;
}

/// Removes what helpers left in `tmp` that were killed before their cleanup.
fn remove_dirs_of_dead_helpers(tmp: &std::path::Path) {
    let Ok(entries) = std::fs::read_dir(tmp) else {
        return;
    };
    for entry in entries.flatten() {
        let name = entry.file_name();
        let Some(name) = name.to_str() else { continue };
        if !["agent-sandbox-", "kubeadp-relay-", "kubeadp-ssh-"]
            .iter()
            .any(|prefix| name.starts_with(prefix))
        {
            continue;
        }
        let Some((_, pid)) = name.rsplit_once(HELPER_MARK) else {
            continue;
        };
        let dead = pid
            .parse::<u32>()
            .is_ok_and(|pid| !std::path::Path::new(&format!("/proc/{pid}")).exists());
        if dead {
            // Another launcher may do the same at this moment.
            let _ = std::fs::remove_dir_all(entry.path());
        }
    }
}

/// Returns a refusal reason when a runtime has no isolating backend, so
/// `sandbox-exec` fails closed instead of running the target unsandboxed.
/// `gvisor`/`kata`/`runc` have a backend (None); `native` and `auto` do not
/// (Some) -- there is deliberately no no-isolation fallback.
fn refusal_for_runtime(runtime: SandboxRuntime) -> Option<&'static str> {
    match runtime {
        SandboxRuntime::Gvisor | SandboxRuntime::Kata | SandboxRuntime::Runc => None,
        SandboxRuntime::Native | SandboxRuntime::Auto => {
            Some("isolation is always applied; refusing to run without a sandbox")
        }
    }
}

/// Finalizes a hand-run `sandbox-exec` policy the same way the in-process
/// launchers (the job runner and the orchestrator session supervisor) do: it
/// hides every pod credential the policy knows about (operator token file,
/// jobset root key file, the mesh token directory) so a hand-run sandbox
/// cannot read any of them. Each part is a no-op when the corresponding env
/// path (`KUBEADP_API_TOKEN_FILE`, `KUBEADP_JOBSET_ROOT_KEY_FILE`,
/// `KUBEADP_A2A_SA_TOKEN_FILE`, `KUBEADP_TOKEN_FILE`) is not configured, so
/// nothing else changes. Finally, non-existent `ro` paths are skipped with a
/// warning on stderr so that missing `ro` entries do not cause setup failure.
fn finish_policy(policy: SandboxPolicy) -> SandboxPolicy {
    let mut policy = policy.hide_agent_credentials();
    if let Ok(raw) = std::env::var("KUBEADP_SANDBOX_ENV_ALLOW") {
        if let Ok(extra) = super::policy::parse_sandbox_env_allow(&raw) {
            policy = policy.with_extra_env_allow(&extra);
        }
    }
    policy.filter_missing_ro_paths();
    policy
}

/// Validates whether the chosen backend's required mechanisms passed probe.
pub fn validate_backend_probe(
    runtime: SandboxRuntime,
    probe: &super::detect::EnvironmentProbe,
) -> Result<(), String> {
    match runtime {
        SandboxRuntime::Gvisor => {
            if !probe.user_namespace.ok {
                return Err(format!(
                    "user namespace unsupported ({})",
                    probe.user_namespace.reason
                ));
            }
            if !probe.pid_namespace.ok {
                return Err(format!(
                    "pid namespace unsupported ({})",
                    probe.pid_namespace.reason
                ));
            }
            if !probe.fresh_procfs_mount.ok {
                return Err(format!(
                    "fresh procfs mount unsupported ({})",
                    probe.fresh_procfs_mount.reason
                ));
            }
            Ok(())
        }
        SandboxRuntime::Kata => {
            if probe.landlock_abi == 0 {
                return Err("landlock is unsupported (ABI 0)".to_string());
            }
            if !probe.subreaper.ok {
                return Err(format!(
                    "subreaper unsupported ({})",
                    probe.subreaper.reason
                ));
            }
            Ok(())
        }
        SandboxRuntime::Runc => {
            let has_landlock = probe.landlock_abi > 0;
            let has_namespaces = probe.user_namespace.ok && probe.fresh_procfs_mount.ok;
            if !has_landlock && !has_namespaces {
                return Err(format!(
                    "neither namespaces nor landlock available (userns: {}, landlock ABI: {})",
                    probe.user_namespace.reason, probe.landlock_abi
                ));
            }
            Ok(())
        }
        SandboxRuntime::Native => Ok(()),
        SandboxRuntime::Auto => Ok(()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::sandbox::detect::MechanismStatus;

    #[test]
    fn a_helper_never_shares_a_directory_with_its_run() {
        for id in [Some("job1".to_string()), None] {
            let run = SandboxPolicy {
                agent_id: id,
                ..Default::default()
            };
            let one = helper_policy(run.clone(), 11);
            let two = helper_policy(run.clone(), 12);
            let tmp = [&run, &one, &two].map(|p| p.private_tmp_path().unwrap());
            assert!(tmp[0] != tmp[1] && tmp[0] != tmp[2] && tmp[1] != tmp[2]);
            let relay = [&run, &one, &two]
                .map(|p| crate::sandbox::relay::relay_dir_path(p.agent_id.as_deref()));
            assert!(relay[0] != relay[1] && relay[0] != relay[2] && relay[1] != relay[2]);
        }
    }

    #[test]
    fn test_helper_policy_drops_run_only_dirs() {
        // A helper is spawned with the policy of the run it serves. It needs
        // neither the run's message socket folder nor its credentials folder --
        // and the job may end while the helper runs, so those folders can be
        // gone before they are mounted (a bind then fails). They must be left
        // out of the helper policy before anything is mounted, while everything
        // the helper DOES need (the worktree, the repository) is kept.
        let worktree = std::path::PathBuf::from("/w/.agent-jobs/job1");
        let socket_dir = std::path::PathBuf::from("/data/sessions/a2a-sock/job1");
        let access_dir = std::path::PathBuf::from("/access/jobs/job1");
        let repo = std::path::PathBuf::from("/repos/work");
        let run = SandboxPolicy {
            agent_id: Some("job1".to_string()),
            ro: vec![
                worktree.clone(),
                socket_dir.clone(),
                access_dir.clone(),
                repo.clone(),
            ],
            rw: vec![worktree.clone()],
            run_access_dir: Some(access_dir.clone()),
            ..Default::default()
        };
        let helper = helper_policy(run.clone(), 123);
        // The helper needs neither the message socket folder nor the
        // credentials folder, so both are gone from `ro` and the field.
        assert!(
            !helper.ro.contains(&socket_dir),
            "socket dir must be dropped: {:?}",
            helper.ro
        );
        assert!(
            !helper.ro.contains(&access_dir),
            "access dir must be dropped: {:?}",
            helper.ro
        );
        assert!(
            helper.run_access_dir.is_none(),
            "run_access_dir must be cleared"
        );
        // The helper keeps its own agent_id and everything it needs.
        assert!(
            helper.agent_id.as_deref().unwrap().ends_with("-helper-123"),
            "agent_id: {:?}",
            helper.agent_id
        );
        assert!(helper.ro.contains(&worktree), "worktree ro must be kept");
        assert!(helper.ro.contains(&repo), "repository ro must be kept");
        assert_eq!(helper.rw, run.rw, "rw must be untouched");
        // A one-command (session) helper carries neither folder: no-op.
        let plain = SandboxPolicy {
            agent_id: Some("one-command".to_string()),
            ..Default::default()
        };
        let h = helper_policy(plain.clone(), 7);
        assert_eq!(h.ro, plain.ro);
        assert!(h.run_access_dir.is_none());
    }

    #[test]
    fn only_directories_of_dead_helpers_are_removed() {
        let tmp = tempfile::tempdir().unwrap();
        let me = std::process::id();
        // No process gets an id above the kernel limit of 2^22.
        let dead = 4_194_305;
        let gone = [
            format!("agent-sandbox-job1-helper-{dead}"),
            format!("kubeadp-relay-one-command-helper-{dead}"),
            format!("kubeadp-ssh-job1-helper-{dead}"),
        ];
        let kept = [
            format!("agent-sandbox-job1-helper-{me}"),
            format!("kubeadp-ssh-job1-helper-{me}"),
            "agent-sandbox-job1".to_string(),
            "agent-sandbox-my-helper-tool".to_string(),
            format!("other-helper-{dead}"),
        ];
        for name in gone.iter().chain(&kept) {
            std::fs::create_dir(tmp.path().join(name)).unwrap();
        }
        remove_dirs_of_dead_helpers(tmp.path());
        for name in &gone {
            assert!(!tmp.path().join(name).exists(), "{name}");
        }
        for name in &kept {
            assert!(tmp.path().join(name).exists(), "{name}");
        }
    }

    #[test]
    fn test_validate_backend_probe_fails_on_unsupported() {
        let fake_probe = super::super::detect::EnvironmentProbe {
            runtime: SandboxRuntime::Gvisor,
            kernel: "Linux 4.19".to_string(),
            user_namespace: MechanismStatus::failed("blocked by seccomp"),
            pid_namespace: MechanismStatus::ok(),
            fresh_procfs_mount: MechanismStatus::ok(),
            tmpfs_mount: MechanismStatus::ok(),
            bind_mount: MechanismStatus::ok(),
            landlock_abi: 0,
            landlock_scopes: Vec::new(),
            subreaper: MechanismStatus::ok(),
            chosen_backend: "gvisor".to_string(),
        };

        // Gvisor must fail if user_namespace failed
        let err = validate_backend_probe(SandboxRuntime::Gvisor, &fake_probe).unwrap_err();
        assert!(err.contains("user namespace unsupported"), "err: {err}");

        // Kata must fail if landlock ABI is 0
        let err_kata = validate_backend_probe(SandboxRuntime::Kata, &fake_probe).unwrap_err();
        assert!(
            err_kata.contains("landlock is unsupported"),
            "err: {err_kata}"
        );

        // Runc must fail if neither landlock nor namespaces are available
        let err_runc = validate_backend_probe(SandboxRuntime::Runc, &fake_probe).unwrap_err();
        assert!(
            err_runc.contains("neither namespaces nor landlock"),
            "err: {err_runc}"
        );
    }

    #[test]
    fn test_no_isolating_backend_refuses_native_and_auto() {
        // There is no native / no-isolation fallback: `native` and `auto`
        // carry no isolating backend, so the launcher must refuse to run
        // (fail closed) rather than exec the target unsandboxed. The three
        // real backends must NOT be refused.
        assert!(
            refusal_for_runtime(SandboxRuntime::Native).is_some(),
            "native must be refused (no isolating backend)"
        );
        assert!(
            refusal_for_runtime(SandboxRuntime::Auto).is_some(),
            "auto must be refused (no isolating backend)"
        );
        for rt in [
            SandboxRuntime::Gvisor,
            SandboxRuntime::Kata,
            SandboxRuntime::Runc,
        ] {
            assert!(
                refusal_for_runtime(rt).is_none(),
                "{rt:?} has a backend and must not be refused"
            );
        }
    }

    #[test]
    fn test_finish_policy_hides_all_credentials_when_configured() {
        // `finish_policy` is the policy-finishing step `sandbox-exec` applies to
        // a hand-run policy: it hides every pod credential the policy knows
        // about (`hide_agent_credentials`, the same builder the in-process
        // launchers call) - the operator token file and the jobset root key
        // file as files, the mesh and server tokens as their containing
        // directory - so a hand-run sandbox cannot read any of them.
        //
        // We READ the env-resolved paths and never mutate the process env, so
        // this cannot race the CLI token tests or the jobset tests that set
        // these same vars (they use their own, per-module locks). For whatever
        // the host has configured, the finished policy must hide each of the
        // credential paths when present, preserve the existing hide list, and
        // change nothing else. (The deterministic "adds them all" mechanic,
        // independent of the host env, is proven by the
        // `hide_agent_credentials` tests in `policy.rs`.)
        use crate::sandbox::policy::{
            expand_hidden_path, jobset_root_key_file_path, mesh_token_file_path,
            operator_token_file_path, server_token_file_path,
        };

        let base = SandboxPolicy::for_job(
            "job-cli",
            std::path::Path::new("/w/.agent-jobs/job-cli"),
            None,
            None,
            None,
        );
        let finished = finish_policy(base.clone());

        // The finished policy must contain the configured credential paths
        // (operator token and jobset root key as files; the mesh and server
        // tokens as their containing directory), non-existent ro paths
        // skipped, and nothing else changed.
        let mut expected = base.hide.clone();
        for p in [
            operator_token_file_path(),
            jobset_root_key_file_path(),
            mesh_token_file_path()
                .as_deref()
                .and_then(std::path::Path::parent)
                .filter(|d| !d.as_os_str().is_empty())
                .map(std::path::PathBuf::from),
            server_token_file_path()
                .as_deref()
                .and_then(std::path::Path::parent)
                .filter(|d| !d.as_os_str().is_empty())
                .map(std::path::PathBuf::from),
        ]
        .into_iter()
        .flatten()
        {
            for ep in expand_hidden_path(&p) {
                if !expected.contains(&ep) {
                    expected.push(ep);
                }
            }
        }
        assert_eq!(
            finished.hide, expected,
            "finish_policy must add each configured credential path exactly once"
        );

        let mut expected_ro = base.ro.clone();
        expected_ro.retain(|p| p.exists());

        // No other field may change.
        assert_eq!(finished.role, base.role);
        assert_eq!(finished.agent_id, base.agent_id);
        assert_eq!(finished.rw, base.rw);
        assert_eq!(finished.ro, expected_ro);
        assert_eq!(finished.shared_rw, base.shared_rw);
        assert_eq!(finished.tmp, base.tmp);
        assert_eq!(finished.secret, base.secret);
        assert_eq!(finished.env_allow, base.env_allow);
        assert_eq!(finished.net, base.net);
    }

    #[test]
    fn test_finish_policy_hides_mechanics() {
        // Deterministic proof of the "hides all credentials" mechanic without
        // touching the (globally shared, race-prone) env. `finish_policy` calls
        // `hide_agent_credentials`, which calls the pure `with_hidden_path` on
        // each configured path; `with_hidden_path` adds each distinct path
        // exactly once. With two distinct files and one shared token directory
        // all three appear and the count grows by three; a repeat pass (what
        // happens when the mesh and server tokens share one directory) is
        // idempotent.
        use std::path::Path;

        let base = SandboxPolicy::for_job(
            "job-cli2",
            Path::new("/w/.agent-jobs/job-cli2"),
            None,
            None,
            None,
        );
        let token_file = Path::new("/run/secrets/api-token");
        let key_file = Path::new("/run/secrets/jobset-root-key");
        let mesh_dir = Path::new("/run/secrets/mesh");

        // The exact composition `finish_policy` performs, with the paths a
        // configured host would resolve to (two files and one shared
        // directory).
        let finished = base
            .clone()
            .with_hidden_path(Some(token_file))
            .with_hidden_path(Some(key_file))
            .with_hidden_path(Some(mesh_dir));
        let hide: Vec<&Path> = finished.hide.iter().map(|h| h.as_path()).collect();
        assert!(hide.contains(&token_file), "token file must be hidden");
        assert!(hide.contains(&key_file), "root key file must be hidden");
        assert!(hide.contains(&mesh_dir), "mesh directory must be hidden");
        assert_eq!(
            finished.hide.len(),
            base.hide.len() + 3,
            "all configured paths added once each"
        );

        // Idempotent: re-applying all of them does not duplicate them.
        let again = finished
            .clone()
            .with_hidden_path(Some(token_file))
            .with_hidden_path(Some(key_file))
            .with_hidden_path(Some(mesh_dir));
        assert_eq!(
            again.hide.len(),
            base.hide.len() + 3,
            "repeat must not duplicate"
        );
    }
}
