//! Starts of the engine programs by the agent itself: model lists, sign-in,
//! quota, readiness, plugin installation.
//!
//! An engine loads plugins, settings and hooks from the home of the agent,
//! and jobs and sessions can write there. Started plainly, the program would
//! run what a job left behind with the environment (tokens) and the file
//! access of the agent. [`engine_program`] is therefore the only way the agent
//! starts an engine program outside of a run: in the sandbox, with the home as
//! the only place that can be written.

use std::io::{Error, Result};
use std::path::{Path, PathBuf};
use std::process::Command;

use crate::core::config::Config;
use crate::sandbox::SandboxPolicy;

/// The proxy variables, which [`crate::core::proxy::apply_proxy`] sets on the
/// command after it was built.
const PROXY_ENV: [&str; 8] = [
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "NO_PROXY",
    "http_proxy",
    "https_proxy",
    "all_proxy",
    "no_proxy",
];

/// The home of the agent process.
pub fn process_home() -> PathBuf {
    std::env::var_os("HOME")
        .filter(|h| !h.is_empty())
        .map_or_else(|| PathBuf::from("/"), PathBuf::from)
}

/// The command for `program` (an engine program, or a tool found on `PATH`)
/// with `home` as its home, in the sandbox. `readable` names further paths the
/// program needs. The caller adds the arguments. The working directory must
/// lie in `home`, which is the default: nothing of the workspace is visible.
///
/// Fails when the sandbox policy cannot be written; there is no start without
/// the sandbox.
pub fn engine_program(program: &Path, home: &Path, readable: &[PathBuf]) -> Result<Command> {
    engine_program_with_env(program, home, readable, &std::collections::HashMap::new())
}

/// [`engine_program`] with the environment of a session: the variables are set
/// and pass the sandbox. The names that are always refused stay refused.
pub fn engine_program_with_env(
    program: &Path,
    home: &Path,
    readable: &[PathBuf],
    env: &std::collections::HashMap<String, String>,
) -> Result<Command> {
    #[cfg(feature = "test-hooks")]
    if crate::sandbox::testhook::sandbox_passthrough() {
        let mut cmd = Command::new(program);
        cmd.envs(env);
        return Ok(cmd);
    }
    let config = crate::core::git::worker_config().map_err(Error::other)?;
    sandboxed_program(config, program, home, readable, env)
}

fn sandboxed_program(
    config: &Config,
    program: &Path,
    home: &Path,
    readable: &[PathBuf],
    env: &std::collections::HashMap<String, String>,
) -> Result<Command> {
    let mut names: Vec<String> = env.keys().cloned().collect();
    names.sort();
    let mut policy = program_policy(config, program, home, readable).with_extra_env_allow(&names);
    // A server that does not get its password makes one up and refuses every
    // request of the agent.
    policy.serve_password = env.contains_key("OPENCODE_SERVER_PASSWORD");
    let policy_path = store_policy(&config.state_root, &policy)?;
    let mut cmd = Command::new(crate::sandbox::find_launcher_exe());
    cmd.arg("sandbox-exec")
        .arg("--policy")
        .arg(policy_path)
        .arg(crate::sandbox::cli::HELPER_FLAG)
        .arg("--")
        .arg(program)
        .env("HOME", home)
        .envs(env)
        .current_dir(home);
    Ok(cmd)
}

fn program_policy(
    config: &Config,
    program: &Path,
    home: &Path,
    readable: &[PathBuf],
) -> SandboxPolicy {
    let mut writable = vec![home.to_path_buf()];
    if config.sandbox_home != home {
        writable.push(config.sandbox_home.clone());
    }
    let policy = SandboxPolicy::default()
        .with_shared_rw(writable)
        .with_workspace_root(&config.workspace_root, Some(&config.jobs_dir_name))
        .with_program_ro_paths(program)
        .with_extra_ro_paths(&config.sandbox_ro_paths)
        .with_extra_ro_paths(readable)
        .hide_agent_credentials()
        .with_hidden_path(Some(&crate::core::access_token::access_root()))
        .with_hidden_path(Some(&crate::core::job_data::job_data_root(
            &config.state_root,
        )))
        .with_extra_env_allow(&config.sandbox_env_allow)
        .with_extra_env_allow(&PROXY_ENV.map(str::to_string));
    if program.file_name().is_some_and(|f| f == "claude") {
        policy.allow_claude_oauth_env()
    } else {
        policy
    }
}

/// Writes `policy` to `<state_root>/logs/program-<hash>.policy.json`. The name
/// comes from the content, so parallel starts share a file, and a complete one
/// is renamed into place.
fn store_policy(state_root: &Path, policy: &SandboxPolicy) -> Result<PathBuf> {
    let json = serde_json::to_string_pretty(policy)?;
    let hash: String = crate::core::crypto::sha256(json.as_bytes())[..8]
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    let dir = crate::core::job::JobMetadata::log_dir(state_root);
    let path = dir.join(format!("program-{hash}.policy.json"));
    if std::fs::read_to_string(&path).is_ok_and(|have| have == json) {
        return Ok(path);
    }
    std::fs::create_dir_all(&dir)?;
    SandboxPolicy::write_policy_file(policy, &path).map_err(Error::other)?;
    Ok(path)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn config(root: &Path) -> Config {
        Config {
            state_root: root.join("state"),
            workspace_root: root.join("workspace"),
            jobs_dir_name: ".agent-jobs".to_string(),
            sandbox_home: root.join("home"),
            ..Default::default()
        }
    }

    #[test]
    fn a_program_starts_through_the_sandbox_with_only_its_home_writable() {
        let dir = tempfile::tempdir().unwrap();
        let config = config(dir.path());
        let home = dir.path().join("home");
        let cmd = sandboxed_program(
            &config,
            Path::new("/opt/engine/opencode"),
            &home,
            &[dir.path().join("plugin")],
            &Default::default(),
        )
        .unwrap();
        let args: Vec<_> = cmd
            .get_args()
            .map(|a| a.to_string_lossy().into_owned())
            .collect();
        assert_eq!(args[0], "sandbox-exec");
        assert_eq!(args[1], "--policy");
        assert_eq!(args[3..], ["--helper", "--", "/opt/engine/opencode"]);
        assert_eq!(cmd.get_current_dir(), Some(home.as_path()));

        let policy =
            SandboxPolicy::parse_json(&std::fs::read_to_string(&args[2]).unwrap()).unwrap();
        assert!(policy.rw.is_empty());
        assert_eq!(policy.shared_rw, [home]);
        assert!(policy.ro.contains(&PathBuf::from("/opt/engine")));
        assert!(policy.ro.contains(&dir.path().join("plugin")));
        assert!(policy
            .hide
            .contains(&config.workspace_root.join(".agent-jobs")));
    }

    #[test]
    fn only_a_program_started_with_a_server_password_gets_it() {
        let dir = tempfile::tempdir().unwrap();
        let config = config(dir.path());
        let home = dir.path().join("home");
        let name = "OPENCODE_SERVER_PASSWORD";
        for (env, allowed) in [
            (vec![(name.to_string(), "pw".to_string())], true),
            (vec![], false),
        ] {
            let cmd = sandboxed_program(
                &config,
                Path::new("/usr/bin/opencode"),
                &home,
                &[],
                &env.into_iter().collect(),
            )
            .unwrap();
            let policy = std::fs::read_to_string(cmd.get_args().nth(2).unwrap()).unwrap();
            let policy = SandboxPolicy::parse_json(&policy).unwrap();
            assert_eq!(policy.is_env_allowed(name, "value"), allowed);
        }
    }

    #[test]
    fn a_program_gets_the_proxy_but_no_token_of_the_agent() {
        let dir = tempfile::tempdir().unwrap();
        let config = config(dir.path());
        let home = dir.path().join("home");
        let opencode = program_policy(&config, Path::new("/usr/bin/opencode"), &home, &[]);
        for name in PROXY_ENV.iter().chain(&["PATH", "HOME"]) {
            assert!(opencode.is_env_allowed(name, "value"), "{name}");
        }
        for name in [
            "GH_TOKEN",
            "KUBEADP_API_TOKEN",
            "KUBEADP_GIT_TOKEN_0",
            "KUBEADP_REPO_SYNC_TOKEN",
            crate::sandbox::policy::CLAUDE_OAUTH_TOKEN_ENV,
        ] {
            assert!(!opencode.is_env_allowed(name, "value"), "{name}");
        }
        let claude = program_policy(&config, Path::new("/usr/bin/claude"), &home, &[]);
        assert!(claude.is_env_allowed(crate::sandbox::policy::CLAUDE_OAUTH_TOKEN_ENV, "value"));
    }

    #[test]
    fn the_environment_of_a_session_reaches_the_program() {
        let dir = tempfile::tempdir().unwrap();
        let config = config(dir.path());
        let env = std::collections::HashMap::from([
            ("CLAUDE_CONFIG_DIR".to_string(), "/data/claude".to_string()),
            ("KUBEADP_API_TOKEN".to_string(), "secret".to_string()),
        ]);
        let cmd = sandboxed_program(
            &config,
            Path::new("/usr/bin/claude"),
            &dir.path().join("home"),
            &[],
            &env,
        )
        .unwrap();
        let file = cmd.get_args().nth(2).unwrap();
        let policy = SandboxPolicy::parse_json(&std::fs::read_to_string(file).unwrap()).unwrap();
        assert!(policy.is_env_allowed("CLAUDE_CONFIG_DIR", "value"));
        assert!(!policy.is_env_allowed("KUBEADP_API_TOKEN", "value"));
        assert!(cmd
            .get_envs()
            .any(|(k, v)| k == "CLAUDE_CONFIG_DIR" && v == Some("/data/claude".as_ref())));
    }

    #[test]
    fn the_same_policy_is_stored_once() {
        let dir = tempfile::tempdir().unwrap();
        let config = config(dir.path());
        let policy = |program: &str| {
            program_policy(&config, Path::new(program), &dir.path().join("home"), &[])
        };
        let first = store_policy(&config.state_root, &policy("/a/opencode")).unwrap();
        let again = store_policy(&config.state_root, &policy("/a/opencode")).unwrap();
        let other = store_policy(&config.state_root, &policy("/b/claude")).unwrap();
        assert_eq!(first, again);
        assert_ne!(first, other);
        assert_eq!(
            std::fs::read_dir(first.parent().unwrap()).unwrap().count(),
            2
        );
    }

    /// Every other start of an engine program goes through a run
    /// (`LaunchPlan`), which has its own policy.
    #[test]
    fn no_engine_program_is_started_directly() {
        let src = Path::new(env!("CARGO_MANIFEST_DIR")).join("src");
        let direct = [
            "Command::new(&config.antigravity_path",
            "Command::new(config.antigravity_path",
            "Command::new(&config.claude_code_path",
            "Command::new(&config.opencode_path",
            "Command::new(opencode_path",
            "Command::new(antigravity_path",
            "Command::new(antigravity_binary",
            "Command::new(&resolved_binary",
        ];
        let mut found = Vec::new();
        let mut dirs = vec![src];
        while let Some(dir) = dirs.pop() {
            for entry in std::fs::read_dir(dir).unwrap().flatten() {
                let path = entry.path();
                if path.is_dir() {
                    dirs.push(path);
                } else if path.extension().is_some_and(|e| e == "rs")
                    && !path.ends_with("core/program.rs")
                {
                    let text = std::fs::read_to_string(&path).unwrap();
                    found.extend(
                        direct
                            .iter()
                            .filter(|d| text.contains(**d))
                            .map(|d| format!("{}: {d}", path.display())),
                    );
                }
            }
        }
        assert!(found.is_empty(), "use core::program: {found:#?}");
    }
}
