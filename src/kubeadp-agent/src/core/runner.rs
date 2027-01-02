use anyhow::{bail, Context, Result};
use std::fs::OpenOptions;
use std::os::unix::process::{CommandExt, ExitStatusExt};
use std::path::Path;
use std::process::Command;
use std::sync::{
    atomic::{AtomicBool, AtomicU8, Ordering},
    Arc,
};
use std::thread;
use std::time::{Duration, Instant, SystemTime};

use crate::core::antigravity_conversations;
use crate::core::config::Config;
use crate::core::hindsight::{
    append_to_log_file, build_retain_context, build_retain_finding, should_retain,
};
use crate::core::hindsight_queue::{
    deterministic_turn_document_id, redact_secrets, strip_all_recalled_blocks,
    HindsightRetainQueue, HttpRetainExecutor,
};
use crate::core::hindsight_session::HindsightSessionState;
use crate::core::job::{
    compute_status, extract_conversation_id_from_log, get_process_start_time,
    restore_conversation_id, save_final_status_unless_killed, JobMetadata,
};
pub use crate::engine::{LaunchPlan, StdinMode, TurnInput};

/// Resolves a prompt argument.
///
/// If `prompt` starts with `@`, it indicates a file path (mirroring `antigravity`'s
/// `-p "@file"` convention). The file is read and its contents returned as
/// literal text. The `agent-run` CLI shim resolves `@file` prompts itself
/// (against the caller's cwd) before sending the request, so this path is
/// primarily a safety net for server-side callers.
pub fn resolve_prompt(raw_prompt: &str, caller_cwd: &Path) -> Result<String> {
    if let Some(rel_path) = raw_prompt.strip_prefix('@') {
        let path = Path::new(rel_path);
        let abs_path = if path.is_absolute() {
            path.to_path_buf()
        } else {
            caller_cwd.join(path)
        };

        if !abs_path.exists() {
            return Err(crate::core::error::AgentRunError::invalid(
                "prompt_file_not_found",
                format!("Prompt file does not exist: {}", abs_path.display()),
            )
            .into());
        }
        if abs_path.is_dir() {
            return Err(crate::core::error::AgentRunError::invalid(
                "prompt_path_is_directory",
                format!(
                    "Prompt path is a directory, not a file: {}",
                    abs_path.display()
                ),
            )
            .into());
        }

        let content = std::fs::read_to_string(&abs_path)
            .with_context(|| format!("Failed to read prompt file at {}", abs_path.display()))?;
        Ok(content)
    } else {
        Ok(raw_prompt.to_string())
    }
}

/// Mode of invocation for antigravity.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum InvocationMode {
    Start {
        resolved_prompt: String,
    },
    Retry {
        conversation_id: Option<String>,
        prompt: Option<String>,
    },
}

/// Builds the underlying command path and argument list according to
/// configuration and job metadata.
///
/// The engine has no privilege separation: antigravity always runs as the process
/// user of the agent-run-api server, inheriting its environment (which is
/// how the pod's `GH_TOKEN`, the declarative git identity, and antigravity's
/// credential files in the home volume reach the job).
///
/// `<antigravity_path> --dangerously-skip-permissions --mode <m> --output-format stream-json ...`
///
/// `live` (a live-mode job, see [`crate::core::a2a_live`]) changes the
/// invocation: the prompt is no longer handed on `-p` but as the FIRST stdin
/// line (`--input-format stream-json`); antigravity still requires a prompt argument,
/// so `--print ""` is passed in its place. Every other element is unchanged,
/// and the caller writes the (normalized) prompt over the piped stdin.
pub fn build_command_and_args(
    config: &Config,
    meta: &JobMetadata,
    mode: &InvocationMode,
    live: bool,
) -> (std::path::PathBuf, Vec<String>) {
    let registry = crate::engine::EngineRegistry::with_builtin(config);
    if let Ok(eng) = registry.for_job(meta) {
        let turn = match mode {
            InvocationMode::Start { resolved_prompt } => TurnInput::Start {
                prompt: resolved_prompt,
                live,
            },
            InvocationMode::Retry {
                conversation_id,
                prompt,
            } => TurnInput::Resume {
                prompt: prompt.as_deref().unwrap_or_default(),
                conversation: conversation_id.as_deref(),
                live,
                synthetic: false,
            },
        };
        if let Ok(plan) = eng.job_command(meta, turn) {
            return (plan.program, plan.args);
        }
    }

    // Build antigravity arguments:
    // ALWAYS pass --dangerously-skip-permissions, --mode, and --output-format stream-json
    // unconditionally. Stream-JSON emits NDJSON step events as they happen, so
    // the job log shows live progress while the final `event: result` object
    // keeps the structured status/result contract.
    let mut antigravity_args: Vec<String> = vec![
        "--dangerously-skip-permissions".to_string(),
        "--mode".to_string(),
        meta.mode.clone(),
        "--output-format".to_string(),
        "stream-json".to_string(),
    ];

    // Turn continuation. The prompt itself NEVER appears on the command line:
    // antigravity takes an empty `--print ""` placeholder and the prompt is written to
    // its stdin as the first NDJSON user envelope by the spawn path (see
    // [`Engine::job_command`]). This legacy argv builder therefore carries no
    // prompt element at all.
    let prompt = match mode {
        InvocationMode::Start { resolved_prompt } => Some(resolved_prompt.clone()),
        InvocationMode::Retry { prompt, .. } => prompt.clone(),
    };
    if let InvocationMode::Retry {
        conversation_id, ..
    } = mode
    {
        if let Some(conv_id) = conversation_id {
            antigravity_args.push("--conversation".to_string());
            antigravity_args.push(conv_id.clone());
        } else {
            // Bare `agy --continue` opens an interactive resume picker when run without -p,
            // which requires a TTY and cannot proceed in background execution.
            // `commands::retry::run` refuses retries without a conversation ID before
            // reaching here; kept so this function remains a total mapping over InvocationMode.
            antigravity_args.push("--continue".to_string());
        }
    }
    if prompt.as_deref().map(str::is_empty) != Some(true) {
        antigravity_args.push("--print".to_string());
        antigravity_args.push("".to_string());
        antigravity_args.push("--input-format".to_string());
        antigravity_args.push("stream-json".to_string());
    }

    // Model
    if let Some(m) = &meta.model {
        antigravity_args.push("--model".to_string());
        antigravity_args.push(m.clone());
    }

    // Effort
    if let Some(e) = &meta.effort {
        antigravity_args.push("--effort".to_string());
        antigravity_args.push(e.clone());
    }

    // Sandbox
    if meta.sandbox {
        antigravity_args.push("--sandbox".to_string());
    }

    // Add dirs: the worktree path must ALWAYS be passed first unconditionally
    antigravity_args.push("--add-dir".to_string());
    antigravity_args.push(meta.worktree_path.to_string_lossy().to_string());

    for dir in &meta.add_dirs {
        antigravity_args.push("--add-dir".to_string());
        antigravity_args.push(dir.to_string_lossy().to_string());
    }

    // Print timeout
    if let Some(timeout) = &meta.print_timeout {
        antigravity_args.push("--print-timeout".to_string());
        antigravity_args.push(timeout.clone());
    }

    (config.antigravity_path.clone(), antigravity_args)
}

/// The policy grants for a job's own project bare repo: everything git needs
/// to write (the object store, the refs, the reflogs, the packed-refs file
/// when it exists, and the job's own worktree entry) writable, and the repo
/// config, hooks, info and, when it exists, the shallow file read-only. The
/// read-only set matters: that is where a planted filter, hook or gpg.program
/// would live, and the worker-side repo git (fetch, worktree, gc) must never
/// read them from a job-writable place. The shallow file is the boundary of a
/// shallow history the job must read to walk it.
/// A filter the job plants in its own per-worktree config can then only ever
/// run inside the job sandbox, where it has no credentials.
pub(crate) fn project_repo_grants(
    repo: &std::path::Path,
    entry: &std::path::Path,
) -> (Vec<std::path::PathBuf>, Vec<std::path::PathBuf>) {
    let mut rw = vec![
        repo.join("objects"),
        repo.join("refs"),
        repo.join("logs"),
        entry.to_path_buf(),
    ];
    if repo.join("packed-refs").is_file() {
        rw.push(repo.join("packed-refs"));
    }
    let mut ro = vec![repo.join("config"), repo.join("hooks"), repo.join("info")];
    // The shallow file is the boundary of a shallow history: without it a job
    // cannot walk the history (git log fails with "Could not read <parent>").
    // It is owned by the worker and read-only for the job; the worker replaces
    // it by rename, so a running job keeps reading the inode it bound.
    if repo.join("shallow").is_file() {
        ro.push(repo.join("shallow"));
    }
    (rw, ro)
}

/// Wraps a [`crate::engine::LaunchPlan`] with `sandbox-exec` in exactly one function,
/// for every engine and role.
pub fn sandboxed(
    plan: crate::engine::LaunchPlan,
    config: &Config,
    meta: &JobMetadata,
) -> Result<(Command, std::path::PathBuf, Option<String>)> {
    sandboxed_with_policy_tag(plan, config, meta, None)
}

/// Wraps a [`crate::engine::LaunchPlan`] with `sandbox-exec`, using an explicit
/// policy-file suffix instead of the job's own `<job_id>.policy.json`.
///
/// The job's sandbox policy file is owned by the JOB: git in a job worktree runs
/// only inside the job sandbox and reads that file. A short-lived helper process
/// (a compaction child) must write its OWN policy file (deleted when it ends) so
/// that ending it never removes the job's policy file; otherwise a job that was
/// compacted would have no diff, no commit and no export until its next start.
pub fn sandboxed_with_policy_tag(
    mut plan: crate::engine::LaunchPlan,
    config: &Config,
    meta: &JobMetadata,
    policy_tag: Option<&str>,
) -> Result<(Command, std::path::PathBuf, Option<String>)> {
    let mut base_policy = crate::sandbox::SandboxPolicy::for_job(
        &meta.job_id,
        &meta.worktree_path,
        None,
        Some(&plan.program),
        None,
    )
    .with_workspace_root(&config.workspace_root, Some(&config.jobs_dir_name))
    .with_extra_ro_paths(&config.sandbox_ro_paths);
    // A job worktree is a linked worktree of the project's private bare repo,
    // which the sandbox hides with every other repo under `repos_root`: without
    // these grants git inside the job fails ("not a git repository"). Only the
    // job's OWN project repo is re-exposed (never another project's), and only
    // its writable parts: the repo config, hooks and info stay read-only, so a
    // filter, hook or gpg.program the job plants can only ever run inside the
    // job sandbox (without credentials), and the worker-side repo git never
    // reads them from a job-writable place.
    if let Some((repo, entry)) = crate::core::git::own_worktree_entry(
        &crate::core::repos::private_repo_path(config, &meta.project),
        &meta.worktree_path,
    ) {
        let (rw, ro) = project_repo_grants(&repo, &entry);
        base_policy.rw.extend(rw);
        base_policy.ro.extend(ro);
        base_policy
            .ro
            .extend(crate::core::source::borrowed_objects(config, &meta.project));
    }
    if meta.read_only {
        // A review runs in the worktree of the job it reviews. The instruction
        // not to change a file does not hold an agent back; the sandbox does.
        let worktree_and_repo = std::mem::take(&mut base_policy.rw);
        base_policy.ro.extend(worktree_and_repo);
    }

    let use_per_job_data =
        crate::core::job_data::should_use_per_job_data_dir(&config.state_root, meta);
    let xdg_dirs = if use_per_job_data {
        let dirs = crate::core::job_data::prepare_job_data_dirs(
            &config.state_root,
            &meta.job_id,
            &config.sandbox_home,
            meta.engine.as_deref(),
        )?;
        base_policy.rw.push(dirs.root.clone());
        Some(dirs)
    } else {
        tracing::info!(
            component = "runner",
            job = %meta.job_id,
            "job has no per-job data dir (legacy retry); using shared HOME data dir"
        );
        None
    };
    // The job works in a home of its own; see `run_home` for what it shares.
    let run_home = crate::core::run_home::prepare(
        &config.sandbox_home,
        &crate::core::run_home::job_home(&config.state_root, &meta.job_id),
        !use_per_job_data,
    )?;
    if !use_per_job_data {
        base_policy.rw.push(run_home.home.clone());
    }
    base_policy.ro.extend(run_home.linked);
    base_policy = base_policy.with_shared_rw(run_home.shared);
    let run_home = run_home.home;

    #[cfg(feature = "a2a")]
    {
        // The per-run delivery-socket directory sits in the state root at the
        // same path inside and outside the sandbox; grant it read-only so the
        // agent can reach its own socket (never write a sibling).
        base_policy
            .ro
            .push(crate::core::a2a::delivery_sock::delivery_dir_path(
                &config.state_root,
                &meta.job_id,
            ));
    }

    // Per-run credentials: the operator writes the files into a private
    // per-run directory (the marker lives in the state root). Mount the
    // DIRECTORY read-only -- a token renewed by rename inside it becomes
    // visible to the run -- and point KUBEADP_TOKEN_FILE at the server token
    // inside (every run), and KUBECONFIG at the kubeconfig (a run whose
    // `spec.access` was granted), whose `tokenFile` makes every client
    // re-read the renewed token by itself. The grant and the variables follow
    // the ENTITLEMENT recorded in the marker, not the token files: after a
    // pod restart the directory is empty and the operator re-delivers the
    // token a few seconds later, so the run's environment is complete from
    // the first start.
    let access = crate::core::access_token::prepare_job_access(&config.state_root, &meta.job_id);
    if let Some(ref access) = access {
        base_policy.ro.push(access.dir.clone());
        base_policy.run_access_dir = Some(access.dir.clone());
        if !base_policy
            .env_allow
            .contains(&crate::core::access_token::SERVER_TOKEN_ENV.to_string())
        {
            base_policy
                .env_allow
                .push(crate::core::access_token::SERVER_TOKEN_ENV.to_string());
        }
        if access.k8s_entitled {
            base_policy
                .env_allow
                .push(crate::core::access_token::KUBECONFIG_ENV.to_string());
        }
    }
    // The operator control plane, for the job's own CLI: the daemon exports
    // the server URL and the namespace it runs in (both injected by the
    // controller), so `kubeadp-cli` inside the job needs neither --server nor
    // --namespace. The job authenticates with its own access token, never
    // with a credential of the Agent.
    let operator_server = std::env::var(crate::core::access_token::OPERATOR_URL_ENV)
        .ok()
        .filter(|s| !s.trim().is_empty());
    let run_namespace = std::env::var(crate::core::access_token::NAMESPACE_ENV)
        .ok()
        .filter(|s| !s.trim().is_empty());
    for name in [
        crate::core::access_token::SERVER_ENV,
        crate::core::access_token::NAMESPACE_ENV,
    ] {
        if !base_policy.env_allow.contains(&name.to_string()) {
            base_policy.env_allow.push(name.to_string());
        }
    }
    let creds_dir = crate::core::run_creds::job_creds_dir(&meta.job_id);
    if let Some(ref dir) = creds_dir {
        if !base_policy.ro.contains(dir) {
            base_policy.ro.push(dir.clone());
        }
    }
    for (source, dest) in crate::core::run_creds::job_ro_binds(&meta.job_id) {
        let expanded = crate::core::run_creds::expand_cred_mount_dest(&dest, &run_home);
        base_policy.ro_binds.push(crate::sandbox::policy::RoBind {
            source,
            dest: expanded,
        });
    }
    let run_cred_env = crate::core::run_creds::load_job_env(&meta.job_id);
    for (k, _) in &run_cred_env {
        if !base_policy.env_allow.contains(k) {
            base_policy.env_allow.push(k.clone());
        }
    }
    // Materialize per-run settings (skills, mcpServers, instructions) into the
    // in-memory per-run `creds_dir/settings/` directory so expanded secret values
    // never touch the persistent volume or worktree.
    let mut run_settings_env: Vec<(String, String)> = Vec::new();
    if let Some(settings) = crate::core::run_creds::load_job_settings(&meta.job_id) {
        let engine_name = meta
            .engine
            .as_deref()
            .or(config.default_engine.as_deref())
            .unwrap_or("opencode");
        let existing_oc = plan
            .env
            .iter()
            .find(|(k, _)| k == "OPENCODE_CONFIG_CONTENT")
            .map(|(_, v)| v.clone())
            .or_else(|| std::env::var("OPENCODE_CONFIG_CONTENT").ok());
        if let Some(ref cdir) = creds_dir {
            let materialized = crate::core::run_settings::materialize_run_settings(
                engine_name,
                cdir,
                &run_home,
                &settings,
                &run_cred_env,
                existing_oc.as_deref(),
            )?;
            if engine_name == "antigravity" {
                crate::core::antigravity_home::link_mounted_paths(
                    &run_home,
                    &materialized.settings_dir,
                    base_policy.ro_binds.iter().map(|b| b.dest.as_path()),
                )?;
            }
            for p in materialized.rw_dirs {
                if !base_policy.rw.contains(&p) {
                    base_policy.rw.push(p);
                }
            }
            if materialized.ro_paths.is_empty() {
                if !base_policy.ro.contains(&materialized.settings_dir) {
                    base_policy.ro.push(materialized.settings_dir);
                }
            } else {
                for p in materialized.ro_paths {
                    if !base_policy.ro.contains(&p) {
                        base_policy.ro.push(p);
                    }
                }
            }
            if !materialized.args.is_empty() {
                crate::core::run_settings::merge_claude_cli_args(
                    &mut plan.args,
                    &materialized.args,
                );
            }
            for (k, v) in materialized.env {
                if !base_policy.env_allow.contains(&k) {
                    base_policy.env_allow.push(k.clone());
                }
                run_settings_env.push((k, v));
            }
        }
        if let Some(ref g) = settings.grants {
            let mut sg = crate::orchestrate::config::SessionGrants::from_payload(g);
            for warn in sg.sanitize(&meta.job_id) {
                tracing::warn!(
                    component = "runner",
                    job = %meta.job_id,
                    error = %warn,
                    action = "ignored",
                    "an access setting of the job is not used"
                );
            }
            for p in sg.ro_paths {
                if !base_policy.ro.contains(&p) {
                    base_policy.ro.push(p);
                }
            }
            for p in sg.rw_paths {
                if !base_policy.rw.contains(&p) {
                    base_policy.rw.push(p);
                }
            }
            for e in sg.env {
                if !base_policy.env_allow.contains(&e) {
                    base_policy.env_allow.push(e);
                }
            }
        }
    }

    // The git hardening variables the worker sets for every git call in a job
    // worktree (`git_hardening_env`) only reach the in-sandbox git when the
    // policy allows them: GIT_CONFIG_GLOBAL/SYSTEM pin git's config to
    // /dev/null (a planted global/system config or hook path is ignored),
    // GIT_TERMINAL_PROMPT forbids interactive credential prompts, and
    // GIT_INDEX_FILE is how the worker's own checkpoint/revert git calls name
    // their temporary index (always under the worktree's gitdir, never a
    // credential).
    for v in [
        "GIT_CONFIG_GLOBAL",
        "GIT_CONFIG_SYSTEM",
        "GIT_TERMINAL_PROMPT",
        "GIT_INDEX_FILE",
        "GIT_OPTIONAL_LOCKS",
    ] {
        if !base_policy.env_allow.iter().any(|e| e == v) {
            base_policy.env_allow.push(v.to_string());
        }
    }

    // Only the server that compacts a job is started with `serve`; a job runs `run`.
    base_policy.serve_password =
        policy_tag == Some("compact") && plan.args.first().is_some_and(|a| a == "serve");

    let mut policy = base_policy
        // Every pod credential (operator token, jobset root key, the mesh
        // token directory) is hidden; runs authenticate with their own
        // per-run credentials only.
        .hide_agent_credentials()
        // Every run hides the access directories of all runs; its own one,
        // granted read-only above, stays visible.
        .with_hidden_path(Some(&crate::core::access_token::access_root()))
        .with_hidden_path(Some(
            crate::core::job_data::job_data_root(&config.state_root).as_path(),
        ))
        .with_hidden_path(Some(&crate::core::run_home::session_data_root(
            &config.state_root,
        )))
        .with_extra_env_allow(&config.sandbox_env_allow);
    if xdg_dirs.is_some() {
        policy = policy.allow_xdg_env();
    }
    let policy = if plan.program.file_name().is_some_and(|f| f == "claude") {
        policy.allow_claude_oauth_env()
    } else {
        policy
    };
    let policy_path = JobMetadata::log_dir(&config.state_root).join(match policy_tag {
        Some(tag) if !tag.is_empty() => format!("{}.{}.policy.json", meta.job_id, tag),
        _ => format!("{}.policy.json", meta.job_id),
    });
    if let Err(e) = std::fs::create_dir_all(JobMetadata::log_dir(&config.state_root)) {
        bail!(
            "failed to create job log directory for sandbox policy '{}': {e}",
            JobMetadata::log_dir(&config.state_root).display()
        );
    }
    crate::sandbox::SandboxPolicy::write_policy_file(&policy, &policy_path)
        .map_err(|e| anyhow::anyhow!("job '{}' cannot be launched sandboxed: {e}", meta.job_id))?;

    let passthrough = {
        #[cfg(feature = "test-hooks")]
        {
            crate::sandbox::testhook::sandbox_passthrough()
        }
        #[cfg(not(feature = "test-hooks"))]
        {
            false
        }
    };
    let argv = launch_argv(&plan.program, &plan.args, &policy_path, passthrough);
    let mut cmd = Command::new(argv[0].clone());
    cmd.args(&argv[1..]);
    cmd.env("HOME", &run_home);
    if let Some(ref dirs) = xdg_dirs {
        cmd.env("XDG_DATA_HOME", &dirs.data);
        cmd.env("XDG_STATE_HOME", &dirs.state);
        cmd.env("XDG_CACHE_HOME", &dirs.cache);
    }

    for (k, v) in plan.env {
        cmd.env(k, v);
    }

    if let Some(ref access) = access {
        cmd.env(
            crate::core::access_token::SERVER_TOKEN_ENV,
            access
                .dir
                .join(crate::core::access_token::SERVER_TOKEN_FILE),
        );
        if access.k8s_entitled {
            cmd.env(
                crate::core::access_token::KUBECONFIG_ENV,
                access.dir.join(crate::core::access_token::KUBECONFIG_FILE),
            );
        }
    }
    for (k, v) in run_cred_env {
        cmd.env(k, v);
    }
    for (k, v) in run_settings_env {
        cmd.env(k, v);
    }
    // Last, so user-provided environment cannot point the run's CLI at
    // another server or namespace: the run's token is only valid on its own
    // operator.
    if let Some(ref url) = operator_server {
        cmd.env(crate::core::access_token::SERVER_ENV, url);
    }
    if let Some(ref ns) = run_namespace {
        cmd.env(crate::core::access_token::NAMESPACE_ENV, ns);
    }

    apply_a2a_self_name(&mut cmd, &meta.job_id);

    // A compaction has no inbox: the job's delivery socket does not exist while
    // the job does not run, and a hook that fails on it makes the engine drop
    // the compaction.
    #[cfg(feature = "a2a")]
    if policy_tag.is_none() {
        let a2a_inbox_dir =
            crate::core::a2a::inbox::inbox_dir_for(&config.state_root, &meta.job_id);
        cmd.env(crate::core::a2a::inbox::INBOX_ENV, &a2a_inbox_dir);
        // The delivery socket path, exported at the same value inside and
        // outside the sandbox (§6.9); the run's receive side prefers it over
        // the pod-local HTTP API when set.
        cmd.env(
            crate::core::a2a::delivery_sock::SOCKET_ENV,
            crate::core::a2a::delivery_sock::delivery_socket_path(&config.state_root, &meta.job_id),
        );
        // USER-VISIBLE A2A ECHO (3.7): hand the resolved host config
        // down as `KUBEADP_A2A_ECHO` so the in-run harness (`a2a-hook`,
        // `mcp-a2a`) echoes every message to the transcript. `KUBEADP_*`
        // passes the default sandbox env filter. The child reads it verbatim
        // ("0"/"false" turns the echo off).
        cmd.env(
            crate::core::a2a::inject::A2A_ECHO_ENV,
            if config.a2a_echo { "1" } else { "0" },
        );
        if let Some(started_at) = meta.started_at {
            let secs = u64::try_from(started_at.timestamp()).unwrap_or(0);
            if let Some(token) = crate::core::a2a::http::token_for_run(&a2a_inbox_dir, secs) {
                cmd.env(crate::core::a2a::receive::INBOX_TOKEN_ENV, token);
            }
        }
        let listen =
            std::env::var("AGENT_RUN_API_LISTEN").unwrap_or_else(|_| "0.0.0.0:8002".to_string());
        if let Some(url) = crate::core::a2a::receive::inbox_url_for_listen(&listen) {
            cmd.env(crate::core::a2a::receive::INBOX_URL_ENV, url);
        }
    }

    crate::core::proxy::apply_proxy(&mut cmd, Some(config), meta.proxy.as_deref());
    Ok((cmd, policy_path, None))
}

pub fn build_command(
    config: &Config,
    meta: &JobMetadata,
    mode: &InvocationMode,
    live: bool,
) -> Result<(Command, std::path::PathBuf, Option<String>), anyhow::Error> {
    let (prog, args) = build_command_and_args(config, meta, mode, live);
    let plan = crate::engine::LaunchPlan {
        program: prog,
        args,
        env: Vec::new(),
        stdin: crate::engine::StdinMode::Null,
        pty: false,
    };
    sandboxed(plan, config, meta)
}

/// Sets a launched job's `A2A_SELF_NAME` to `<prefix>/<job_id>` so every job
/// presents a unique, addressable A2A sender identity.
///
/// `<prefix>` is the discoverable agent prefix of THIS host: the `A2A_SELF_PREFIX`
/// env var (the Service name peers resolve, e.g. `kubeadp-agent-worker-service`,
/// set in the worker manifest); else the inherited `A2A_SELF_NAME`'s first
/// `/`-segment; else the pod's kernel comm name; else `kubeadp-agent`. The
/// `<job_id>` suffix lets a peer address this job as `<prefix>/<job_id>`: the
/// reply tool splits the single trailing `/`-segment into the A2A `task_id`
/// while the host's A2A surface (which serves tasks by job id) stays the
/// resolution target.
///
/// `A2A_SELF_NAME` is covered by the default `A2A_*` sandbox allow pattern, so
/// the value passes through into the sandboxed job.
pub fn apply_a2a_self_name(cmd: &mut Command, id: &str) {
    let prefix = std::env::var("A2A_SELF_PREFIX")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .or_else(|| {
            // Inherited `A2A_SELF_NAME`: take its first `/`-segment (whether
            // the incoming value is `prefix/job` or, when it has no slash, the
            // prefix is the whole bare name itself).
            std::env::var("A2A_SELF_NAME")
                .ok()
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
                .map(|s| match s.split_once('/') {
                    Some((p, _)) => p.to_string(),
                    None => s,
                })
                .filter(|p| !p.is_empty())
        })
        .or_else(|| {
            std::fs::read_to_string("/proc/self/comm")
                .ok()
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty())
        })
        .unwrap_or_else(|| "kubeadp-agent".to_string());
    cmd.env("A2A_SELF_NAME", format!("{prefix}/{id}"));
}

/// Assembles the process `argv` for a launch. Pure (no process spawn) so the
/// always-on `sandbox-exec` wrapping can be asserted directly.
///
/// `passthrough == false` (production, always; or a test that opted back in):
/// the antigravity command is wrapped in `kubeadp-agent sandbox-exec --policy <file>
/// -- <antigravity> ...`. `passthrough == true` (only reachable under the `test-hooks`
/// feature, default on there): the plain antigravity argv, so fake-antigravity unit tests run
/// without a working sandbox runtime.
fn launch_argv(
    prog: &std::path::Path,
    args: &[String],
    policy_path: &std::path::Path,
    passthrough: bool,
) -> Vec<String> {
    if passthrough {
        let mut v = vec![prog.to_string_lossy().to_string()];
        v.extend_from_slice(args);
        v
    } else {
        let mut v = vec![crate::sandbox::find_launcher_exe()
            .to_string_lossy()
            .to_string()];
        v.push("sandbox-exec".to_string());
        v.push("--policy".to_string());
        v.push(policy_path.to_string_lossy().to_string());
        v.push("--".to_string());
        v.push(prog.to_string_lossy().to_string());
        v.extend_from_slice(args);
        v
    }
}

/// Upper bound for prompt text passed as a single argv element.
///
/// Unix `execve` rejects a single argument string longer than 32 pages
/// (128 KiB), so an oversized prompt surfaces as a cryptic
/// "Failed to spawn executable" (E2BIG) error. Checking before spawn turns
/// that into a clear error naming the limit. 100_000 bytes keeps the bound
/// below the OS limit with headroom for the rest of the argument vector.
pub(crate) const PROMPT_ARGV_MAX_BYTES: usize = 100_000;

/// Non-blocking drain of already-exited orphaned children (see the call site in
/// [`run_internal_runner`]).
///
/// Goes through the guarded [`crate::core::reaper::reap_round`] instead of a raw
/// `waitpid(-1, WNOHANG)`: other in-server commands (`quota`, `info`,
/// `projects`, `models`, ...) spawn children whose exit
/// they collect themselves while a job monitor may finish concurrently. A raw
/// drain would reap such a child first and the owner would see `ECHILD` with
/// no recoverable status; `reap_round` skips the round while any tracked child
/// is a zombie and stashes the exit in the narrow residual window.
fn drain_orphans() {
    let _ = crate::core::reaper::reap_round();
}

/// Maps a child `ExitStatus` to the exit code recorded in the job row.
///
/// A normal exit passes the code through unchanged; a death by signal is
/// recorded as `128 + signal` (e.g. 137 for SIGKILL, 143 for SIGTERM),
/// matching the crate's existing 137/143 taxonomy and its status
/// classification (`determine_status_from_signals`). An `ExitStatus` with
/// neither a code nor a signal (only possible for exotic wait statuses)
/// falls back to -1, the previous "unknown exit" sentinel.
pub fn exit_code_from_status(status: std::process::ExitStatus) -> i32 {
    if let Some(code) = status.code() {
        code
    } else {
        match ExitStatusExt::signal(&status) {
            Some(sig) => 128 + sig,
            None => -1,
        }
    }
}

/// Validates that configured binary paths exist and are executable when they
/// are absolute paths.
///
/// The existence check catches a missing binary. The executability check
/// catches one that exists but cannot be run: every job is launched through
/// the `sandbox-exec` wrapper (see [`build_command`]), which always spawns
/// successfully, so an unrunnable antigravity no longer surfaces as a `spawn()` EACCES
/// in the monitor (it would only show up later as the wrapper's exit code
/// 126, with the wrapper's PID already confirmed as a "successful" launch).
/// Failing fast here keeps an unrunnable antigravity from ever being reported as a
/// started job, so the caller can bail and tear down the worktree/branch it
/// just created. `access(X_OK)` mirrors exactly what the sandbox's `execvpe`
/// will enforce for the (same-uid) agent.
pub fn validate_executable_paths(config: &Config) -> Result<()> {
    validate_engine_executable_path(config, None)
}

/// Validates the configured engine executable path for `engine`.
/// Resolves the engine via [`crate::engine::EngineRegistry`] and validates
/// the program path reported by [`crate::engine::Engine::configured_program`].
pub fn validate_engine_executable_path(config: &Config, engine: Option<&str>) -> Result<()> {
    let registry = crate::engine::EngineRegistry::with_builtin(config);
    let resolved = registry.resolve(crate::engine::RunKind::Job, engine, None)?;
    let label = resolved.display_name();
    let path = resolved.configured_program(config);
    if path.is_absolute() {
        if !path.exists() {
            bail!(
                "Configured {label} binary does not exist at '{}'",
                path.display()
            );
        }
        let Ok(c_path) = std::ffi::CString::new(path.as_os_str().as_encoded_bytes()) else {
            bail!(
                "Configured {label} binary path '{}' contains an interior NUL byte",
                path.display()
            );
        };
        if unsafe { libc::access(c_path.as_ptr(), libc::X_OK) } != 0 {
            bail!(
                "Configured {label} binary is not executable at '{}'",
                path.display()
            );
        }
    }
    Ok(())
}

/// Puts a spawned child into its own new session and process group by
/// calling `setsid()` between fork and exec (async-signal-safe).
///
/// Applied to the antigravity job process and the auth child: the process is then
/// unreachable from any terminal session (SIGHUP does not kill it), and
/// kills can target the whole tree by the process group of its PID (a
/// group leader with `pgid == pid`).
pub(crate) fn detached_session(cmd: &mut Command) {
    // SAFETY: the pre_exec closure runs in the forked child before exec and
    // only calls `libc::setsid()` (async-signal-safe) plus errno inspection;
    // no allocation, locking, or non-reentrant calls in the child.
    unsafe {
        cmd.pre_exec(move || {
            if libc::setsid() == -1 {
                // EPERM: already a session/process-group leader -- nothing to do.
                let err = std::io::Error::last_os_error();
                if err.raw_os_error() == Some(libc::EPERM) {
                    return Ok(());
                }
                return Err(err);
            }
            Ok(())
        });
    }
}

/// Nice value for job child processes: they run at a lower CPU scheduling
/// priority than the daemon itself, so the daemon's HTTP routes and the
/// liveness heartbeat keep their time slice even when the container's CPU
/// quota is saturated by job work.
const JOB_NICE_PRIORITY: libc::c_int = 10;

/// Sets the job spawn's `pre_exec` to start a new session / process group
/// (`setsid`, exactly [`detached_session`]) and to lower the CPU priority
/// of the job process ([`JOB_NICE_PRIORITY`]).
fn attach_session(cmd: &mut Command) {
    // SAFETY: the closure runs in the forked child between fork and exec and
    // only makes async-signal-safe syscalls (`setsid`, `setpriority`) plus
    // errno inspection; no allocation in the child.
    unsafe {
        cmd.pre_exec(move || {
            if libc::setsid() == -1 {
                let err = std::io::Error::last_os_error();
                if err.raw_os_error() == Some(libc::EPERM) {
                    // EPERM: already a session/process-group leader.
                } else {
                    return Err(err);
                }
            }
            // Best effort: raising the nice value is always allowed for the
            // process itself, and a failure here must not kill the job.
            let _ = libc::setpriority(libc::PRIO_PROCESS, 0, JOB_NICE_PRIORITY);
            Ok(())
        });
    }
}

/// Marks this process as a child subreaper (`prctl(PR_SET_CHILD_SUBREAPER, 1)`).
///
/// `setsid()` only moves a process into its own session for
/// terminal/process-group signalling; it does NOT make the process a reaping
/// ancestor for its own (grand)children. As a subreaper, any descendant that
/// gets orphaned while this process is still alive is reparented here instead
/// of skipping past it to PID 1. That is exactly what happens when antigravity runs
/// `some-long-command &` and then exits its own turn: the background command's
/// process is orphaned the moment antigravity exits, and without a subreaper it would
/// land on PID 1, which in the api pod is the server process itself (single
/// container, no reaping init).
///
/// The flag is process-wide (the kernel keeps it in the shared signal
/// struct), so calling it once at server startup covers every runner thread.
/// Best effort: if `prctl` fails the job proceeds with the previous
/// (unsubreapered) behavior, and a warning is written to stderr.
pub fn mark_child_subreaper() {
    // SAFETY: `PR_SET_CHILD_SUBREAPER` passes only integer arguments -- the
    // kernel dereferences no pointer; no allocation, locking, or
    // non-reentrant calls.
    if unsafe { libc::prctl(libc::PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) } == -1 {
        tracing::warn!(
            component = "runner",
            error = %std::io::Error::last_os_error(),
            action = "degraded",
            "prctl(PR_SET_CHILD_SUBREAPER, 1) failed; orphaned descendants will reparent to PID 1"
        );
    }
}

// =========================================================================
// Launch Handshake Protocol
// =========================================================================
// The launcher thread (`launch_background_job_with_timeout`) and the monitor
// thread (`run_internal_runner`) coordinate via an `Arc<AtomicU8>` state machine:
//
// 1. Initial state is LAUNCH_STATE_PENDING (0).
// 2. Monitor checks state before spawn; if CANCELLED (2), it exits without spawning antigravity.
// 3. Monitor spawns antigravity, then attempts CAS: compare_exchange(PENDING, RUNNING).
// 4. Launcher polls disk row for PID until timeout; on timeout, attempts CAS: compare_exchange(PENDING, CANCELLED).
// 5. If launcher wins CAS (PENDING -> CANCELLED): monitor's CAS fails, monitor immediately kills the
//    process group of the spawned child, reaps it, records no state, and launcher fails cleanly.
// 6. If monitor wins CAS (PENDING -> RUNNING): launcher's CAS fails, monitor proceeds to save PID row,
//    and launcher waits a bounded grace period (up to 5s) for the row to land on disk and returns Ok(pid).
//
// Exactly one side wins: a failed launch never leaves a running antigravity process or resurrected row.

pub const LAUNCH_STATE_PENDING: u8 = 0;
pub const LAUNCH_STATE_RUNNING: u8 = 1;
pub const LAUNCH_STATE_CANCELLED: u8 = 2;

#[cfg(test)]
type TestHook = Arc<dyn Fn() + Send + Sync>;

#[cfg(test)]
#[derive(Default, Clone)]
struct JobHooks {
    pre_spawn: Option<TestHook>,
    post_spawn: Option<TestHook>,
}

#[cfg(test)]
static TEST_HOOKS: std::sync::Mutex<Option<std::collections::HashMap<String, JobHooks>>> =
    std::sync::Mutex::new(None);

#[cfg(test)]
pub(crate) fn register_test_pre_spawn_hook<F>(job_id: &str, hook: F)
where
    F: Fn() + Send + Sync + 'static,
{
    let mut lock = TEST_HOOKS.lock().unwrap();
    let map = lock.get_or_insert_with(std::collections::HashMap::new);
    map.entry(job_id.to_string()).or_default().pre_spawn = Some(Arc::new(hook));
}

#[cfg(test)]
pub(crate) fn register_test_post_spawn_hook<F>(job_id: &str, hook: F)
where
    F: Fn() + Send + Sync + 'static,
{
    let mut lock = TEST_HOOKS.lock().unwrap();
    let map = lock.get_or_insert_with(std::collections::HashMap::new);
    map.entry(job_id.to_string()).or_default().post_spawn = Some(Arc::new(hook));
}

#[cfg(test)]
pub(crate) fn clear_test_hooks(job_id: &str) {
    let mut lock = TEST_HOOKS.lock().unwrap();
    if let Some(map) = lock.as_mut() {
        map.remove(job_id);
    }
}

#[cfg(test)]
fn execute_test_pre_spawn_hook(job_id: &str) {
    let hook = {
        let mut lock = TEST_HOOKS.lock().unwrap();
        lock.as_mut()
            .and_then(|map| map.get(job_id).and_then(|h| h.pre_spawn.clone()))
    };
    if let Some(hook) = hook {
        hook();
    }
}

#[cfg(test)]
fn execute_test_post_spawn_hook(job_id: &str) {
    let hook = {
        let mut lock = TEST_HOOKS.lock().unwrap();
        lock.as_mut()
            .and_then(|map| map.get(job_id).and_then(|h| h.post_spawn.clone()))
    };
    if let Some(hook) = hook {
        hook();
    }
}

#[cfg(not(test))]
#[inline(always)]
fn execute_test_pre_spawn_hook(_job_id: &str) {}

#[cfg(not(test))]
#[inline(always)]
fn execute_test_post_spawn_hook(_job_id: &str) {}

/// Launches a background job by running the job monitor ([`run_internal_runner`])
/// on an in-process OS thread.
///
/// The agent-run-api server is the only execution engine and a long-lived
/// process, so the monitor lives in-process: the thread holds the `Child`
/// handle and `wait()`s, so the antigravity process is always reaped (no zombies, no
/// detached helper binary needed). The thread moves its own clone of the
/// `Config` (no env-var serialization of the config, no secrets in argv).
///
/// Returns the actual antigravity process PID after the monitor has recorded it (or
/// bails if the PID was not confirmed within `config.launch_timeout_secs`,
/// the confirmation window set by `AGENT_RUN_LAUNCH_TIMEOUT_SECS`, default
/// 20 s). A launch that times out is cancelled: the poll loop arbitrates with
/// the monitor via an atomic compare-exchange state machine (see
/// [`launch_background_job_with_timeout`]) so it never leaves a running antigravity
/// behind.
pub fn launch_background_job(config: &Config, meta: &mut JobMetadata) -> Result<u32> {
    launch_background_job_with_timeout(
        config,
        meta,
        Duration::from_secs(config.launch_timeout_secs),
        Duration::from_millis(50),
    )
}

/// Launches the in-process runner with configurable timeout and polling
/// interval (for testing).
pub fn launch_background_job_with_timeout(
    config: &Config,
    meta: &mut JobMetadata,
    timeout: Duration,
    poll_interval: Duration,
) -> Result<u32> {
    // 0. Validate executable paths upfront before creating state files
    validate_engine_executable_path(config, meta.engine.as_deref())?;

    // 0a. The turn prompt is size-capped: antigravity and claude receive it as the
    // first stdin line and opencode as a single argv element (a too-long
    // argv element would make execve fail with E2BIG, surfacing as a
    // misleading spawn error). The spawned prompt follows `mode` selection in
    // `run_internal_runner` (resolved prompt for start attempts, retry prompt
    // for retries), each normalized with the per-turn reference line, so check
    // that same (tokenized) value and return a clear error to the caller
    // before any job row or state file exists.
    let prompt_len = if meta.retry_count > 0 {
        meta.retry_prompt.as_deref().map_or(0, |s| {
            antigravity_conversations::normalize_ref_prompt(s, &meta.job_id, meta.retry_count).len()
        })
    } else {
        antigravity_conversations::normalize_ref_prompt(&meta.resolved_prompt, &meta.job_id, 0)
            .len()
    };
    if prompt_len > PROMPT_ARGV_MAX_BYTES {
        bail!(
            "prompt is {} bytes, longer than the {} byte limit for a single turn prompt; provide the prompt via a file (@path) or shorten it",
            prompt_len,
            PROMPT_ARGV_MAX_BYTES
        );
    }

    // 1. Ensure log directory and job state directory exist
    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);
    if let Some(parent) = log_path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("Failed to create log directory at {}", parent.display()))?;
    }

    // 2. Save initial metadata
    meta.save(&config.state_root)?;

    // 3. Spawn the job monitor on an in-process thread. The handshake is
    // the atomic state machine coordinating launcher and monitor:
    // PENDING -> RUNNING (monitor wins) or PENDING -> CANCELLED (launcher wins).
    let handshake = Arc::new(AtomicU8::new(LAUNCH_STATE_PENDING));
    let thread_config = config.clone();
    let thread_job_id = meta.job_id.clone();
    let thread_handshake = Arc::clone(&handshake);
    let (failed, failure) = std::sync::mpsc::channel();
    thread::Builder::new()
        .name(format!("agent-run-job-{}", meta.job_id))
        .spawn(move || {
            if let Err(e) =
                run_internal_runner(&thread_config, &thread_job_id, Some(thread_handshake))
            {
                // run_internal_runner already appended a diagnostic to the job
                // log for the common case (antigravity spawn failure); this covers the
                // rest (state store I/O, ...) on the server's own stderr.
                tracing::error!(
                    component = "runner",
                    job = %thread_job_id,
                    error = %crate::logging::error_value(&format!("{e:#}")),
                    action = "gave-up",
                    "job monitor exited with error"
                );
                let _ = failed.send(e);
            }
        })
        .context("Failed to spawn job monitor thread")?;

    // 4. Poll for the PID recorded by the monitor
    let start = std::time::Instant::now();
    while start.elapsed() < timeout {
        if let Ok(updated) = JobMetadata::load(&config.state_root, &meta.job_id) {
            if let Some(pid) = updated.pid {
                meta.pid = Some(pid);
                meta.pid_start_time = updated.pid_start_time;
                tracing::info!(
                    component = "worker",
                    job = %meta.job_id,
                    engine = %meta.engine.as_deref().unwrap_or("antigravity"),
                    pid = pid,
                    "job started"
                );
                return Ok(pid);
            }
        }
        match failure.recv_timeout(poll_interval) {
            // The monitor gave up before it started the engine.
            Ok(e) if handshake.load(Ordering::SeqCst) == LAUNCH_STATE_PENDING => {
                handshake.store(LAUNCH_STATE_CANCELLED, Ordering::SeqCst);
                return Err(e);
            }
            Err(std::sync::mpsc::RecvTimeoutError::Timeout) => {}
            // The monitor is done, so its last row is on disk.
            _ => thread::sleep(poll_interval),
        }
    }

    // 5. The confirmation window elapsed without a confirmed PID.
    // Attempt to transition PENDING -> CANCELLED via compare_exchange.
    match handshake.compare_exchange(
        LAUNCH_STATE_PENDING,
        LAUNCH_STATE_CANCELLED,
        Ordering::SeqCst,
        Ordering::SeqCst,
    ) {
        Ok(_) => {
            // Launcher won the CAS: state is CANCELLED.
            // Monitor is guaranteed to either not spawn antigravity or, if already spawned,
            // kill its process group, reap it, and record nothing.
            bail!(
                "job launch did not confirm a PID within {}ms -- the job monitor thread likely failed to spawn antigravity; check the job log and server output (job id: {})",
                timeout.as_millis(),
                meta.job_id
            );
        }
        Err(_) => {
            // Monitor won the CAS: state is RUNNING.
            // Monitor has spawned antigravity and is writing the PID row to disk.
            // Wait boundedly (up to 5s) for the row to become visible.
            let grace_deadline = std::time::Instant::now() + Duration::from_secs(5);
            while std::time::Instant::now() < grace_deadline {
                if let Ok(updated) = JobMetadata::load(&config.state_root, &meta.job_id) {
                    if let Some(pid) = updated.pid {
                        meta.pid = Some(pid);
                        meta.pid_start_time = updated.pid_start_time;
                        return Ok(pid);
                    }
                }
                thread::sleep(poll_interval);
            }
            bail!(
                "job launch monitor confirmed RUNNING state but PID was not readable within grace period (job id: {})",
                meta.job_id
            );
        }
    }
}

/// Aborts a launch whose monitor has already spawned antigravity but whose launcher
/// has just declared the launch failed: signals the antigravity process group (antigravity
/// is a session/process-group leader via [`detached_session`], so the group
/// signal also reaches anything antigravity forked), reaps the child, and leaves a
/// cancellation note in the job log WITHOUT recording any job state -- so the
/// row the launcher is about to discard is never resurrected and no antigravity
/// process is left running (the orphan bug this whole handshake exists to
/// prevent).
fn abort_cancelled_launch(
    pid: u32,
    job_id: &str,
    log_path: &Path,
    child: &mut std::process::Child,
) {
    if let Err(e) = crate::core::commands::kill::send_signal(pid, "KILL") {
        tracing::warn!(
            component = "runner",
            job = %job_id,
            pid = pid,
            error = %e,
            "could not signal cancelled antigravity process"
        );
    }
    // Reap the child here: this monitor is the only reaper of the antigravity
    // process, and a killed-but-unreaped child would linger as a zombie.
    // ECHILD arm: the in-server zombie reaper took it first (TOCTOU
    // residue) -- its exit status is irrelevant on this cancellation path.
    if let Err(e) = child.wait() {
        if e.raw_os_error() == Some(libc::ECHILD) {
            let _ = crate::core::reaper::wait_stashed_exit(pid, Duration::from_secs(5));
        }
    }
    crate::core::reaper::untrack_child(pid);
    append_to_log_file(
        log_path,
        "[agent-run] launch cancelled: antigravity's process group was terminated, no job state recorded.",
    );
}

/// The job monitor: spawns the `antigravity` process for a job, records the PID,
/// waits for completion, records the exit code in the job record, extracts
/// the conversation ID, computes and persists the final status, and runs the
/// hindsight auto-retain hook.
///
/// Runs on the in-process monitor thread spawned by
/// [`launch_background_job_with_timeout`]. It is the only code that reaps
/// the antigravity child (it always `wait()`s), so the antigravity process is never left
/// orphaned or un-reaped.
///
/// `handshake` is the atomic state machine with the launcher:
/// - Before spawn: if CANCELLED, antigravity is not spawned.
/// - After spawn: CAS `PENDING -> RUNNING`. If failed (state is CANCELLED),
///   the spawned child's process group is killed, child reaped, and nothing recorded.
/// - `None` means direct invocation without a launcher (e.g. direct test runs).
pub fn run_internal_runner(
    config: &Config,
    job_id: &str,
    handshake: Option<Arc<AtomicU8>>,
) -> Result<()> {
    // Become the reparenting target for orphans this job's antigravity leaves
    // behind (e.g. antigravity's own `cmd &` background children) so they are
    // reaped here instead of leaking to a non-reaping PID 1.
    mark_child_subreaper();

    #[cfg(feature = "a2a")]
    let _delivery_socket = {
        let sender = format!("job/{job_id}");
        let sink: Option<Box<dyn crate::core::a2a::local_api::LocalSink>> =
            match crate::core::a2a::outbound::OutboundSender::from_env(
                crate::core::a2a::outbound::SenderKind::Job,
                job_id,
            ) {
                Some(s) => Some(Box::new(s)),
                None => {
                    tracing::info!(
                        component = "runner",
                        job = %job_id,
                        "no outbound sender configured; delivery socket serves receive only"
                    );
                    None
                }
            };
        crate::core::a2a::delivery_sock::DeliverySocket::bind(
            &config.state_root,
            job_id,
            sink,
            sender,
            None,
        )
    }
    .map_err(|e| anyhow::anyhow!("job '{job_id}' cannot bind its delivery socket: {e}"))?;

    execute_test_pre_spawn_hook(job_id);

    let mut meta = JobMetadata::load(&config.state_root, job_id)?;

    // Resolve engine
    let registry = crate::engine::EngineRegistry::with_builtin(config);
    let engine = registry
        .for_job(&meta)
        .map_err(|e| anyhow::anyhow!("failed to resolve engine for job '{}': {e}", meta.job_id))?;

    // Live mode (an A2A mesh job): the process reads newline-delimited
    // JSON from its stdin (`--print "" --input-format stream-json`) instead of
    // taking the prompt on `-p`, and A2A messages are delivered to the running
    // process over that pipe rather than by killing and resuming it.
    let live = engine.supports_live_stdin()
        && config.a2a_live_stdin
        && crate::core::a2a_live::live_member(&config.state_root, job_id);

    // Construct TurnInput for the engine
    let prompt_text = if meta.retry_count > 0 {
        engine.normalize_prompt(
            meta.retry_prompt.as_deref().unwrap_or_default(),
            &meta.job_id,
            meta.retry_count,
        )
    } else {
        engine.normalize_prompt(&meta.resolved_prompt, &meta.job_id, 0)
    };

    // A retry normally RESUMES the job's conversation. A fork's first retry is
    // the one exception: it has no conversation id yet (its worktree is a fresh
    // copy, not a git worktree of the source), so it must START a fresh
    // conversation whose first prompt already carries the source's compact
    // summary. Once that first fork turn captures a conversation id, later
    // retries resume it like any other job. The same holds for a job that
    // ended before its engine started a conversation.
    let turn_input = if meta.retry_count > 0 && meta.conversation_id.is_some() {
        // Consume the synthetic-resume marker (set by the A2A resume path in
        // `run/job_a2a.rs`): when it is present for this attempt, the resume's
        // first line is an A2A message and must reach the engine as a synthetic
        // (non-user) line, never as a user prompt. A plain operator retry does
        // not set the marker, so its resume stays an ordinary user turn.
        let synthetic =
            crate::core::a2a_live::take_synthetic_resume(&meta.job_id, meta.retry_count);
        TurnInput::Resume {
            prompt: &prompt_text,
            conversation: meta.conversation_id.as_deref(),
            live,
            synthetic,
        }
    } else {
        TurnInput::Start {
            prompt: &prompt_text,
            live,
        }
    };

    // A resume whose prompt is an A2A message (the synthetic marker was set)
    // delivers its first line as a synthetic (non-user) line on every channel,
    // including the live stdin channel below.
    let synthetic_turn = matches!(
        turn_input,
        TurnInput::Resume {
            synthetic: true,
            ..
        }
    );

    // Print-mode jobs need no folder trust entry, so pass an empty workdir to
    // avoid mutating trustedWorkspaces / projects in the shared agent home.
    match engine.prepare_home(
        &config.home,
        std::path::Path::new(""),
        true,
        config.engine_terms.as_ref(),
    ) {
        Ok(crate::engine::setup::EngineSetupOutcome::Ready) => {
            crate::engine::setup::record_engine_setup_for(
                crate::engine::setup::JOBS_KEY,
                crate::engine::setup::EngineSetupState::Ready,
                None,
            );
        }
        Ok(crate::engine::setup::EngineSetupOutcome::Required(reason)) => {
            crate::engine::setup::record_engine_setup_for(
                crate::engine::setup::JOBS_KEY,
                crate::engine::setup::EngineSetupState::Required,
                Some(reason.clone()),
            );
            return Err(crate::core::error::AgentRunError::conflict(
                "engine_setup_required",
                reason,
            )
            .into());
        }
        Err(e) => {
            tracing::warn!(
                component = "runner",
                job = %meta.job_id,
                error = %e,
                action = "continue",
                "engine home preparation returned an error"
            );
        }
    }

    let log_path = JobMetadata::log_path(&config.state_root, &meta.job_id);

    // The instructions go to the agent home and the worktree before the job's
    // own home is prepared, which copies them. Jobs have no per-job
    // configuration; the per-project analog is `<sessions-dir>/<project>.md`.
    // Errors are log lines, never a start failure.
    crate::core::instructions::job_materialize(config, &meta, &log_path);

    let plan = engine
        .job_command(&meta, turn_input)
        .map_err(|e| anyhow::anyhow!("engine failed to build job command: {e}"))?;

    let stdin_mode = plan.stdin.clone();
    let (cmd, policy_path, _) = sandboxed(plan, config, &meta).with_context(|| {
        format!(
            "Failed to build sandboxed command for job '{}'",
            meta.job_id
        )
    })?;

    // Record sandbox info
    let sandbox = crate::sandbox::SandboxInfo::detected(&policy_path);
    if let Err(e) = crate::core::job::set_job_sandbox(&config.state_root, &meta.job_id, &sandbox) {
        tracing::warn!(
            component = "runner",
            job = %meta.job_id,
            error = %e,
            "failed to record sandbox info"
        );
    }
    meta.sandbox_info = Some(sandbox);

    let log_file = OpenOptions::new()
        .create(true)
        .append(true)
        .open(&log_path)
        .with_context(|| format!("Failed to open log file {}", log_path.display()))?;

    let err_file = log_file
        .try_clone()
        .context("Failed to clone log file descriptor")?;

    let mut spawn_cmd = cmd;
    spawn_cmd.current_dir(&meta.worktree_path);
    attach_session(&mut spawn_cmd);

    let needs_piped_stdin = live || matches!(stdin_mode, StdinMode::Pipe { .. });
    if needs_piped_stdin {
        spawn_cmd.stdin(std::process::Stdio::piped());
    }

    // Cancellation check
    if let Some(ref state) = handshake {
        if state.load(Ordering::SeqCst) == LAUNCH_STATE_CANCELLED {
            append_to_log_file(
                &log_path,
                "[agent-run:ctl] launch cancelled: the launch was not confirmed in time, antigravity was not spawned.",
            );
            return Ok(());
        }
    }

    spawn_cmd.stdout(log_file);
    spawn_cmd.stderr(err_file);
    let mut child = match crate::core::spawn::spawn_command_tracked(&mut spawn_cmd, &engine.id()) {
        Ok(c) => c,
        Err(e) => {
            append_to_log_file(
                &log_path,
                &format!(
                    "[agent-run:ctl] Failed to spawn {}: {} (configured path: {})",
                    engine.display_name(),
                    e,
                    engine.configured_program(config).display()
                ),
            );
            bail!(
                "Failed to spawn executable (check that the binary exists and is executable, or check configured path): {}",
                e
            );
        }
    };

    let pid = child.id();

    // Register the pid with the in-server zombie reaper so its background
    // thread never reaps THIS child out from under our `Child::wait` below
    // (it skips rounds while a tracked child is a zombie, and hands back --
    // instead of losing -- an exit it captures in the tiny scan-then-drain
    // TOCTOU window). Untracked orphans (antigravity's `cmd &` children) are reaped.
    crate::core::reaper::track_child(pid);

    execute_test_post_spawn_hook(job_id);

    // Atomic CAS transition: PENDING -> RUNNING.
    // If this CAS fails, the launcher timed out and set state to CANCELLED.
    // The launcher won: kill antigravity's process group, reap it, and record nothing.
    if let Some(ref state) = handshake {
        if state
            .compare_exchange(
                LAUNCH_STATE_PENDING,
                LAUNCH_STATE_RUNNING,
                Ordering::SeqCst,
                Ordering::SeqCst,
            )
            .is_err()
        {
            abort_cancelled_launch(pid, job_id, &log_path, &mut child);
            return Ok(());
        }
    }

    // Record PID and launch start time immediately so status/tail/kill commands find it with race-free identity
    meta.pid = Some(pid);
    meta.pid_start_time = get_process_start_time(pid);
    let _ = meta.save(&config.state_root);

    // Live mode: hand the pipe write end to the live-channel registry (keyed by
    // the job id, with the process identity) so `JobMessageSink::deliver` can
    // write A2A messages into the RUNNING process, then deliver the initial
    // prompt as the first NDJSON line -- the exact same normalized text antigravity
    // would have received on `-p`, so conversation-id recovery still matches.
    // The RAII guard below closes the channel (EOF to
    // antigravity) on EVERY exit path of this monitor.
    let _live_drop = crate::core::a2a_live::LiveChannelGuard::new(job_id);
    if live {
        // The channel's line format is the engine's stream-json protocol: a
        // Claude Code job marks A2A text as a synthetic (non-user) line,
        // Antigravity keeps its ordinary user event line (the A2A message is
        // claimed by the run's pre-invocation hook).
        let frame = if meta.engine.as_deref() == Some("claude-code") {
            crate::core::a2a_live::LiveFrame::Claude
        } else {
            crate::core::a2a_live::LiveFrame::Antigravity
        };
        if let Some(stdin) = child.stdin.take() {
            crate::core::a2a_live::register(
                job_id,
                pid,
                meta.pid_start_time,
                stdin,
                log_path.clone(),
                frame,
            );
            // The initial prompt is the same normalized turn prompt computed
            // for `mode`: the start prompt (turn 0) or this attempt's retry
            // prompt. Writing it over stdin is best-effort -- a failure means
            // the pipe broke, which the fallback deliverer turns into an
            // interrupt-and-resume path.
            let initial = prompt_text.clone();
            if !initial.is_empty() {
                // The initial prompt is the first message on the live channel:
                // an ordinary user line for a start / plain retry, but a
                // synthetic (non-user) line when this resume's prompt is an A2A
                // message (see `synthetic_turn`).
                if let Some(ch) = crate::core::a2a_live::lookup(job_id) {
                    let _ = ch.deliver_line(&initial, synthetic_turn);
                    ch.touch();
                }
            }
            // Idle watchdog: after `a2a_live_idle_secs` of no delivery and no
            // log output, close stdin (EOF) so antigravity finishes the turn and the
            // job classifies Done instead of hanging.
            crate::core::a2a_live::spawn_idle_watchdog(job_id, config.a2a_live_idle_secs);
        }
    }

    // Deliver initial line if specified by StdinMode::Pipe { first_line }.
    // Write in a background thread so a large prompt (> pipe buffer) cannot
    // deadlock if the child has not started reading yet, then explicitly drop
    // stdin to close the write end (EOF).
    if let StdinMode::Pipe {
        first_line: Some(line),
    } = &stdin_mode
    {
        if let Some(mut stdin) = child.stdin.take() {
            let payload = line.clone();
            std::thread::spawn(move || {
                use std::io::Write;
                let _ = stdin.write_all(payload.as_bytes());
                let _ = stdin.flush();
                drop(stdin);
            });
        }
    }

    // While the child runs, the final JSON line (and with it the
    // conversation ID) is still in the future; if antigravity never writes it,
    // recovery would only work AFTER the fact (from `retry`). Recover it
    // up front instead: the prompt sent to antigravity is the same text that lands
    // in its conversation db, so a background poller can match it while
    // the run is live. The poller is best-effort (never blocks the wait,
    // never fails the job) and is stopped the moment the child exits.
    //
    // The lookup parameters (conversation dir, recovery marker bytes,
    // spawn-time not_before floor) are computed once and reused by BOTH the
    // live poller and the single synchronous post-exit attempt below: the
    // post-exit one must use the spawn-time floor, because a floor
    // recomputed after the child exits would exclude the conversation file
    // on long runs.
    //
    // The marker is the per-turn reference token of the job's stored start
    // prompt (its conversation-creating turn), or -- for rows stored before
    // per-turn tokens existed -- the legacy 80-byte prefix of the stored
    // prompt: [`antigravity_conversations::recovery_marker_for`] picks between them,
    // so a tokenized job can never be matched through another job's prefix.
    let conv_lookup: Option<(std::path::PathBuf, Vec<u8>, SystemTime)> =
        if meta.conversation_id.is_none() {
            match (
                antigravity_conversations::recovery_marker_for(&meta.resolved_prompt, &meta.job_id),
                SystemTime::now().checked_sub(Duration::from_secs(5)),
            ) {
                (Some(marker), Some(not_before)) => {
                    antigravity_conversations::effective_conversations_dir(
                        config.antigravity_home.as_deref(),
                    )
                    .map(|conv_dir| (conv_dir, marker, not_before))
                }
                _ => None,
            }
        } else {
            None
        };
    let conversation_poller: Option<(Arc<AtomicBool>, thread::JoinHandle<()>)> =
        match conv_lookup.as_ref() {
            Some((conv_dir, marker, not_before)) => {
                let stop = Arc::new(AtomicBool::new(false));
                let stop_flag = Arc::clone(&stop);
                let state_root = config.state_root.clone();
                let job_id = meta.job_id.clone();
                let conv_dir = conv_dir.clone();
                let marker = marker.clone();
                let not_before = *not_before;
                thread::Builder::new()
                    .name(format!("agent-run-conv-poll-{}", job_id))
                    .spawn(move || {
                        poll_conversation_id(
                            conv_dir, marker, not_before, state_root, job_id, &stop_flag,
                        )
                    })
                    .ok()
                    .map(|handle| (stop, handle))
            }
            None => None,
        };

    // Wait for the process to exit. Normally this reaps it; if the in-server
    // zombie reaper won the race for a tracked pid (its tiny scan-then-drain
    // TOCTOU window), `wait` returns ECHILD and we take the exit status back
    // from the reaper's stash instead.
    let exit_status = match child.wait() {
        Ok(s) => s,
        Err(e) if e.raw_os_error() == Some(libc::ECHILD) => {
            match crate::core::reaper::wait_stashed_exit(pid, Duration::from_secs(10)) {
                Some(reaped) => reaped.into_exit_status(),
                None => {
                    crate::core::reaper::untrack_child(pid);
                    return Err(anyhow::anyhow!(
                        "child {pid} was reaped by the concurrent zombie reaper before its exit status was recorded"
                    ));
                }
            }
        }
        Err(e) => {
            return Err(anyhow::anyhow!("Failed to wait on child process: {e}"));
        }
    };
    // Never keep polling after the child is gone: the run no longer writes
    // to its conversation db, and a late match could belong to a newer
    // attempt on the same row. The flag also bounds the thread's lifetime
    // if the join itself is skipped; the poller is panic-free.
    if let Some((stop, handle)) = conversation_poller {
        stop.store(true, std::sync::atomic::Ordering::SeqCst);
        let _ = handle.join();
    }
    // A signal death (TERM=143, KILL=137, ...) is recorded as 128+signal so
    // the job row matches the crate's 137/143 taxonomy and status
    // classification; a plain -1 would land in "no exit code" status logic.
    let exit_code = exit_code_from_status(exit_status);
    if let Err(e) = crate::core::run_home::sync_sign_in(
        &config.sandbox_home,
        &config.state_root,
        &crate::core::run_home::job_home(&config.state_root, &meta.job_id),
        crate::core::run_home::SIGN_IN,
    ) {
        tracing::warn!(
            component = "runner",
            job = %meta.job_id,
            error = %format!("{e:#}"),
            action = "ignored",
            "the renewed sign-in of the job is not used by the agent"
        );
    }
    // Best-effort reap of any OTHER processes reparented to us during the
    // run: as a child subreaper (see `mark_child_subreaper`), orphans left
    // behind by antigravity (its own background children) reparent here instead of
    // to PID 1. Non-blocking drain of everything that has already exited
    // by now; anything still running is left behind and reparents to the
    // next reaping ancestor when this monitor exits.
    drain_orphans();

    // Update metadata with final results
    meta.exit_code = Some(exit_code);

    // Try extracting conversation ID from the log
    if let Some(conv_id) = extract_conversation_id_from_log(&log_path) {
        meta.conversation_id = Some(conv_id);
    }

    // The poller was stopped the moment the child exited: for a fast (or
    // killed) antigravity its first check may never have run, and no other code
    // recovers the id when the final JSON line is never written. Make ONE
    // synchronous recovery attempt before the final status row is written,
    // using the same marker/not_before the poller used. Bounded work,
    // best-effort: it can never panic or block the shutdown, and errors are
    // ignored -- an ambiguous or absent match leaves the id as None, which
    // is the same conservative outcome the poller produces.
    if meta.conversation_id.is_none() {
        if let Some(recovered) = conv_lookup.as_ref().and_then(|lookup| {
            attempt_conversation_id_recovery(
                &config.state_root,
                &meta.job_id,
                &log_path,
                &lookup.0,
                &lookup.1,
                lookup.2,
            )
        }) {
            meta.conversation_id = Some(recovered);
        }
    }

    // Compute the final status from the runner's own view of the job, then
    // persist it with a conditional update that is a no-op if `kubeadp-cli job stop`
    // already wrote `killed` to the same row. The single-row conditional
    // UPDATE closes the TOCTOU race of a re-read-then-unconditional-save
    // atomically in the database.
    let computed_status = compute_status(&meta, &config.state_root);
    // A lost write would leave a finished job without its exit code, which reads
    // as `self-terminated`: a busy or full volume gets time to recover.
    const FINAL_STATUS_TRIES: u32 = 30;
    let mut tries = 0;
    let applied = loop {
        tries += 1;
        match save_final_status_unless_killed(
            &config.state_root,
            &meta.job_id,
            computed_status,
            Some(exit_code),
            meta.conversation_id.as_deref(),
            // This monitor belongs to attempt `meta.retry_count`; if `agent-run
            // retry` has since started a newer attempt on the same row, this
            // (late) write must not clobber it.
            Some(meta.retry_count),
        ) {
            Ok(applied) => break applied,
            Err(e) => {
                let last = tries == FINAL_STATUS_TRIES;
                if tries == 1 || last {
                    tracing::error!(
                        component = "runner",
                        job = %meta.job_id,
                        status = computed_status.as_str(),
                        exit_code,
                        error = %format!("{e:#}"),
                        action = if last { "status_lost" } else { "retrying" },
                        "the final status of the job is not saved"
                    );
                }
                if last {
                    break false;
                }
                thread::sleep(Duration::from_secs(1));
            }
        }
    };
    // Keep the child tracked until `save_final_status_unless_killed` has
    // persisted `exit_code` so readers never observe an untracked child with
    // `exit_code == None`.
    crate::core::reaper::untrack_child(pid);
    // Record WHY a non-done job ended: the engine's error text, or
    // `exit code N: last line` for a plain process failure. The recorded
    // cause travels to the Job CR's terminal condition message (the worker
    // reports it as the job's `reason`) and is printed by
    // `kubeadp-cli job result`. A skipped save means the row already carries
    // `killed` (its reason records the kill) or a newer attempt owns it: in
    // both cases there is nothing to record.
    if applied && computed_status != crate::core::job::JobStatus::Done {
        if let Some(cause) = crate::core::job::extract_failure_cause(
            meta.engine.as_deref(),
            &crate::core::job::read_log_tail_pub(&log_path),
            Some(exit_code),
        ) {
            meta.reason = Some(cause.clone());
            if let Err(e) = crate::core::job::record_job_reason(
                &config.state_root,
                &meta.job_id,
                meta.retry_count,
                &cause,
            ) {
                tracing::warn!(
                    component = "runner",
                    job = %meta.job_id,
                    error = %format!("{e:#}"),
                    "the recorded cause of the failed job was not saved"
                );
            }
        }
    }
    // If the update was skipped, the row already carries `killed` (or a newer
    // retry attempt owns it) -- keep the in-memory status consistent with
    // what is on disk for the code below (retain gating, log messages). A
    // superseded attempt must never retain findings, which `Killed` ensures.
    let final_status = if applied {
        computed_status
    } else {
        crate::core::job::JobStatus::Killed
    };
    tracing::info!(
        component = "worker",
        job = %meta.job_id,
        status = %final_status.as_str(),
        exit_code = exit_code,
        "job turn ended"
    );
    meta.status = Some(final_status);

    // Quota ledger: record this attempt's engine usage exactly once when the
    // job reaches a terminal state. The engine extracts usage from the log
    // (antigravity/claude/opencode); a retried attempt (bumped retry_count) records
    // its own row via the (job_id, retry_count) dedup. Best-effort.
    if final_status.is_terminal() {
        if let Ok(bytes) = std::fs::read(&log_path) {
            let log = String::from_utf8_lossy(&bytes).into_owned();
            if let Some(usage) = engine.extract_usage(&log) {
                crate::core::quota::ledger::record_usage_for_job(
                    &config.state_root,
                    &meta.job_id,
                    meta.engine.as_deref().unwrap_or("unknown"),
                    meta.model.as_deref().unwrap_or(""),
                    meta.retry_count,
                    &usage,
                );
            }
        }
    }

    // Auto-retain hook: only if hindsight enabled, auto-retain on, and job reached Done
    let hindsight_enabled = meta.hindsight.unwrap_or(config.hindsight_enabled);
    let auto_retain = meta.auto_retain.unwrap_or(config.hindsight_auto_retain);
    if should_retain(hindsight_enabled, auto_retain, &final_status) {
        let bank_opt = meta.hindsight_bank.as_deref();
        if let Some(bank) = bank_opt {
            let log_content = match std::fs::read(&log_path) {
                Ok(bytes) => String::from_utf8_lossy(&bytes).into_owned(),
                Err(_) => String::new(),
            };
            retain_job_memory(
                config,
                &meta,
                &final_status,
                bank,
                &log_content,
                &log_path,
                meta.proxy.as_deref(),
            );
        }
    }

    Ok(())
}

/// Retains only the new portion of a job's transcript since `retained_log_offset`,
/// using the persisted `HindsightSessionState` turn cursor and canonical document IDs
/// (`<job_id>:turn:<turn>`). Both queued per-turn sync and direct auto-retain use this
/// path so a retry or follow-up turn never duplicates previously retained turns.
#[allow(clippy::too_many_arguments)]
pub fn retain_new_job_transcript(
    config: &Config,
    job_id: &str,
    project: &str,
    bank: &str,
    log_content: &str,
    log_path: &Path,
    job_proxy: Option<&str>,
    per_turn_sync: bool,
) {
    let mut sess = match HindsightSessionState::load(&config.state_root, job_id, bank) {
        Ok(s) => s,
        Err(e) => {
            append_to_log_file(
                log_path,
                &format!("[hindsight warning] Retain state load failed: {}", e),
            );
            return;
        }
    };

    let offset = sess.retained_log_offset.min(log_content.len());
    let Some(new_slice) = sess.new_transcript_slice(&config.state_root, log_content) else {
        return;
    };

    let clean_slice = redact_secrets(&strip_all_recalled_blocks(new_slice));
    let finding = build_retain_finding(job_id, project, &clean_slice);
    let context = build_retain_context(job_id, project, &clean_slice);
    let doc_id = deterministic_turn_document_id(job_id, offset, &clean_slice);
    let next_turn = sess.current_turn + 1;
    let _ = per_turn_sync;

    match HindsightRetainQueue::load(&config.state_root) {
        Ok(mut queue) => {
            // Enqueue durably BEFORE advancing the cursor so a crash in between
            // re-enqueues the same turn with the same deterministic document ID.
            if let Err(e) = queue.enqueue_turn_with_doc_id(
                job_id,
                next_turn,
                &doc_id,
                bank,
                config.hindsight_tag.as_deref(),
                &finding,
                &context,
            ) {
                append_to_log_file(
                    log_path,
                    &format!("[hindsight warning] Retain enqueue failed: {}", e),
                );
                return;
            }
            sess.current_turn = next_turn;
            sess.retained_log_offset = log_content.len();
            if let Err(e) = sess.save(&config.state_root) {
                append_to_log_file(
                    log_path,
                    &format!("[hindsight warning] Retain state save failed: {}", e),
                );
            }
            let exec = HttpRetainExecutor {
                url: config.hindsight_url.as_deref(),
                api_key: config.hindsight_api_key.as_deref(),
                config: Some(config),
                job_proxy,
            };
            match queue.drain_with_limit(&exec, chrono::Utc::now()) {
                Ok(report) => append_to_log_file(
                    log_path,
                    &format!(
                        "[hindsight] Queued retain for bank '{}' (sent={}, remaining={}).",
                        bank, report.sent, report.remaining
                    ),
                ),
                Err(e) => append_to_log_file(
                    log_path,
                    &format!("[hindsight warning] Retain queue drain failed: {}", e),
                ),
            }
        }
        Err(e) => append_to_log_file(
            log_path,
            &format!("[hindsight warning] Retain queue init failed: {}", e),
        ),
    }
}

/// Retains one Hindsight document per job, with the document id set to the job
/// id so a retry replaces the previous document instead of adding a second one.
/// The saved memory carries the real task text (recalled blocks and binding
/// clutter stripped, capped at 2000 characters), the final response (up to
/// 8000 characters), the result status, the branch and the changed files. The
/// context records project, repository, agent and engine; the tags are the
/// project, the agent and "job", plus "failed" for a failed job (which also
/// records the reason). Killed and other non-terminal jobs are gated out by
/// `should_retain` before this is reached.
fn retain_job_memory(
    config: &Config,
    meta: &JobMetadata,
    status: &crate::core::job::JobStatus,
    bank: &str,
    log_content: &str,
    log_path: &Path,
    job_proxy: Option<&str>,
) {
    let final_response =
        crate::engine::EngineRegistry::job_response(config, meta, log_content).unwrap_or_default();
    let repository = crate::core::git::own_worktree_entry(
        &crate::core::repos::private_repo_path(config, &meta.project),
        &meta.worktree_path,
    )
    .map(|_| format!("{}.git", meta.project))
    .unwrap_or_default();
    let agent = std::env::var("KUBEADP_AGENT_NAME").unwrap_or_default();
    let engine = meta.engine.clone().unwrap_or_default();
    // `git status` runs the clean filter of the worktree, which the job may
    // have planted: it runs in the job's sandbox, or in the one-command
    // sandbox after its policy file is gone.
    let policy = crate::core::git::existing_job_policy(&config.state_root, &meta.job_id);
    let changed =
        crate::core::git::worktree_status(&meta.worktree_path, &[], &[], policy.as_deref())
            .map(|v| v.into_iter().map(|f| f.path).collect::<Vec<_>>())
            .unwrap_or_default();
    let (content, context, tags) = crate::core::hindsight::build_job_retain_document(
        &meta.job_id,
        &meta.project,
        &meta.prompt,
        crate::core::hindsight::job_follow_up(meta).as_deref(),
        &final_response,
        status,
        &meta.branch,
        &changed,
        &repository,
        &agent,
        &engine,
    );
    let content = redact_secrets(&strip_all_recalled_blocks(&content));
    match HindsightRetainQueue::load(&config.state_root) {
        Ok(mut queue) => {
            if let Err(e) =
                queue.enqueue_document_with_tags(&meta.job_id, bank, tags, &content, &context)
            {
                append_to_log_file(
                    log_path,
                    &format!("[hindsight warning] Retain enqueue failed: {}", e),
                );
                return;
            }
            let exec = HttpRetainExecutor {
                url: config.hindsight_url.as_deref(),
                api_key: config.hindsight_api_key.as_deref(),
                config: Some(config),
                job_proxy,
            };
            crate::core::hindsight_queue::record_memory_bank(&config.state_root, bank);
            match queue.drain_with_limit(&exec, chrono::Utc::now()) {
                Ok(report) => append_to_log_file(
                    log_path,
                    &format!(
                        "[hindsight] Queued retain for bank '{}' (sent={}, remaining={}).",
                        bank, report.sent, report.remaining
                    ),
                ),
                Err(e) => append_to_log_file(
                    log_path,
                    &format!("[hindsight warning] Retain queue drain failed: {}", e),
                ),
            }
        }
        Err(e) => append_to_log_file(
            log_path,
            &format!("[hindsight warning] Retain queue init failed: {}", e),
        ),
    }
}

/// Performs ONE conversation-ID recovery attempt, exactly the lookup +
/// persist pass the poller ([`poll_conversation_id`]) runs on every tick,
/// factored out so the logic exists in one place. Intended for the single
/// synchronous post-exit fallback in [`run_internal_runner`]: it must be
/// safe to run inline on the monitor thread -- no threads, no sleeps, no
/// retries, and a fixed cost of at most one state read plus one read-only
/// scan of the conversation directory.
///
/// Returns `Some(id)` only when the job's row still has no conversation id
/// AND the scan found exactly one unambiguous conversation; in that case the
/// id is persisted with the same targeted UPDATE the poller uses
/// (`conversation_id IS NULL` guard). `None` -- zero matches, several
/// ambiguous matches, a row that already has an id, an unresolvable marker /
/// directory / spawn window, or any I/O or database error -- means "skip";
/// the caller leaves the row's id untouched and continues the normal final
/// save.
///
/// `marker` is the precomputed recovery bytes for the job's stored start
/// prompt (the per-turn reference token, or the legacy 80-byte prefix for
/// rows from before the token existed -- see
/// [`antigravity_conversations::recovery_marker_for`]).
fn attempt_conversation_id_recovery(
    state_root: &std::path::Path,
    job_id: &str,
    log_path: &std::path::Path,
    conv_dir: &std::path::Path,
    marker: &[u8],
    not_before: SystemTime,
) -> Option<String> {
    if marker.is_empty() {
        return None;
    }
    let Ok(cur) = JobMetadata::load(state_root, job_id) else {
        return None;
    };
    if cur.conversation_id.is_some() {
        return None;
    }
    let claimed = antigravity_conversations::claimed_conversation_ids(state_root);
    let conv_id =
        antigravity_conversations::find_conversation_id(conv_dir, marker, not_before, &claimed)?;
    let stored = match restore_conversation_id(state_root, job_id, &conv_id) {
        Ok(stored) => stored,
        Err(e) => {
            // Visible on the server's stderr, mirroring how the monitor
            // reports its own DB failures.
            tracing::warn!(
                component = "runner",
                job = %job_id,
                conversation_id = %conv_id,
                error = %e,
                "failed to persist recovered conversation ID"
            );
            false
        }
    };
    if stored {
        append_to_log_file(
            log_path,
            &format!(
                "[antigravity] Recovered conversation ID '{}' from antigravity's conversation files.",
                conv_id
            ),
        );
    }
    stored.then_some(conv_id)
}

/// The conversation-ID recovery poller for a live antigravity child (spawned by
/// [`run_internal_runner`]).
///
/// Each tick runs the shared [`attempt_conversation_id_recovery`] pass
/// (a `None` return is a silent skip, as in the post-exit fallback). The
/// first check runs immediately (before the first sleep); it then
/// re-checks every 3 s for the first 2 minutes and every 15 s afterwards.
/// Every step is best-effort: a failed state read, an unopenable database,
/// or a failed update is skipped and the loop continues. The thread never
/// panics and exits as soon as `stop` is set (after at most one remaining
/// sleep), so it can never wedge or outlive the monitor's wait loop.
fn poll_conversation_id(
    conv_dir: std::path::PathBuf,
    marker: Vec<u8>,
    not_before: SystemTime,
    state_root: std::path::PathBuf,
    job_id: String,
    stop: &AtomicBool,
) {
    if marker.is_empty() {
        return;
    }
    let start = Instant::now();
    loop {
        if stop.load(std::sync::atomic::Ordering::Relaxed) {
            return;
        }
        let log_path = JobMetadata::log_path(&state_root, &job_id);
        attempt_conversation_id_recovery(
            &state_root,
            &job_id,
            &log_path,
            &conv_dir,
            &marker,
            not_before,
        );
        if stop.load(std::sync::atomic::Ordering::Relaxed) {
            return;
        }
        let interval = if start.elapsed() < Duration::from_secs(120) {
            Duration::from_secs(3)
        } else {
            Duration::from_secs(15)
        };
        thread::sleep(interval);
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn project_repo_grants_are_the_writable_parts_only() {
        let tmp = tempfile::tempdir().unwrap();
        let repo = tmp.path().join("proj.git");
        let entry = repo.join("worktrees").join("j1");
        std::fs::create_dir_all(&entry).unwrap();
        let (rw, ro) = project_repo_grants(&repo, &entry);
        // Writable: the object store, the refs, the reflogs and the job's
        // own worktree entry -- and nothing else.
        for want in [
            repo.join("objects"),
            repo.join("refs"),
            repo.join("logs"),
            entry.clone(),
        ] {
            assert!(rw.contains(&want), "missing rw grant {want:?}: {rw:?}");
        }
        assert_eq!(
            rw.len(),
            4,
            "no packed-refs grant while the file is missing: {rw:?}"
        );
        for denied in ["config", "hooks", "info"] {
            assert!(
                !rw.iter()
                    .any(|p| p.file_name().map(|s| s == denied).unwrap_or(false)),
                "the repo {denied} must never be job-writable: {rw:?}"
            );
        }
        // Read-only: the config, the hooks and the info (where a planted
        // filter, hook or gpg.program would live).
        assert_eq!(
            ro,
            vec![repo.join("config"), repo.join("hooks"), repo.join("info")]
        );
        // A packed-refs file that exists is granted writable (as a file).
        std::fs::write(repo.join("packed-refs"), "ref\n").unwrap();
        let (rw2, _) = project_repo_grants(&repo, &entry);
        assert!(
            rw2.contains(&repo.join("packed-refs")),
            "an existing packed-refs file must be granted: {rw2:?}"
        );
        assert_eq!(rw2.len(), 5);
    }

    #[test]
    fn project_repo_grants_read_only_include_the_shallow_boundary_when_it_exists() {
        let tmp = tempfile::tempdir().unwrap();
        let repo = tmp.path().join("proj.git");
        let entry = repo.join("worktrees").join("j1");
        std::fs::create_dir_all(&entry).unwrap();
        let (_, ro) = project_repo_grants(&repo, &entry);
        assert!(
            !ro.contains(&repo.join("shallow")),
            "no shallow grant while the file is absent: {ro:?}"
        );
        std::fs::write(repo.join("shallow"), "aaaaaaaa\n").unwrap();
        let (_, ro) = project_repo_grants(&repo, &entry);
        assert!(
            ro.contains(&repo.join("shallow")),
            "the existing shallow boundary must be readable: {ro:?}"
        );
        let shallow_count = ro
            .iter()
            .filter(|p| p.file_name().map(|s| s == "shallow").unwrap_or(false))
            .count();
        assert_eq!(shallow_count, 1, "the shallow file is granted once: {ro:?}");
    }

    use super::*;
    use crate::engine::{EngineRegistry, StdinMode, TurnInput};
    use chrono::Utc;
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;
    use std::process::Stdio;
    use tempfile::tempdir;

    pub(super) fn test_meta_overrides() -> JobMetadata {
        JobMetadata {
            job_id: "test1234".to_string(),
            project: "project-a".to_string(),
            prompt: "Test prompt".to_string(),
            resolved_prompt: "Test prompt".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/workspace/project-a/.agent-jobs/test1234"),
            branch: "job/test1234".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            pid_start_time: None,
            exit_code: None,
            status: None,
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        }
    }

    #[test]
    fn test_resolve_prompt_literal() {
        let tmp = tempdir().unwrap();
        assert_eq!(
            resolve_prompt("hello world", tmp.path()).unwrap(),
            "hello world"
        );
    }

    #[test]
    fn test_resolve_prompt_relative_file() {
        let tmp = tempdir().unwrap();
        let p = tmp.path().join("prompt.txt");
        fs::write(&p, "file prompt body").unwrap();
        assert_eq!(
            resolve_prompt("@prompt.txt", tmp.path()).unwrap(),
            "file prompt body"
        );
    }

    #[test]
    fn test_resolve_prompt_file_content_verbatim() {
        let tmp = tempdir().unwrap();
        let p = tmp.path().join("p.md");
        fs::write(&p, "# Heading\nline two\n").unwrap();
        assert_eq!(
            resolve_prompt("@p.md", tmp.path()).unwrap(),
            "# Heading\nline two\n"
        );
    }

    #[test]
    fn test_build_command_bare_antigravity_args() {
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        meta.model = Some("gemini-pro".to_string());
        meta.effort = Some("high".to_string());
        meta.sandbox = true;
        meta.add_dirs = vec![PathBuf::from("/extra/dir")];
        meta.print_timeout = Some("30s".to_string());

        // `run_internal_runner` hands antigravity the prompt normalized with the
        // job's turn-0 reference line; the prompt travels over stdin (the
        // framed first line), so the command line carries NO prompt element --
        // only the empty `--print ""` placeholder + `--input-format stream-json`.
        let start_prompt =
            antigravity_conversations::normalize_ref_prompt("Test prompt", &meta.job_id, 0);
        let mode = InvocationMode::Start {
            resolved_prompt: start_prompt.clone(),
        };

        let (prog, args) = build_command_and_args(&config, &meta, &mode, false);

        assert_eq!(prog, PathBuf::from("/usr/local/bin/antigravity"));
        assert!(args.contains(&"--dangerously-skip-permissions".to_string()));
        assert!(args.contains(&"--mode".to_string()));
        assert!(args.contains(&"accept-edits".to_string()));
        assert!(args.contains(&"--output-format".to_string()));
        assert!(args.contains(&"stream-json".to_string()));
        // The prompt must NOT appear anywhere on the command line (no -p, and
        // no element equal to the prompt or its stamped form).
        assert!(!args.contains(&"-p".to_string()));
        assert!(!args.contains(&start_prompt));
        assert!(!args.contains(&format!("Test prompt\n\n[agent-run ref {}#0]", meta.job_id)));
        assert!(!args.iter().any(|a| a.contains("Test prompt")));
        // antigravity takes the empty --print placeholder + stream-json input transport.
        assert!(args.contains(&"--print".to_string()));
        assert!(args.contains(&"--input-format".to_string()));
        assert!(args.contains(&"--model".to_string()));
        assert!(args.contains(&"gemini-pro".to_string()));
        assert!(args.contains(&"--effort".to_string()));
        assert!(args.contains(&"high".to_string()));
        assert!(args.contains(&"--sandbox".to_string()));
        assert!(args.contains(&"--add-dir".to_string()));
        assert!(args.contains(&"/workspace/project-a/.agent-jobs/test1234".to_string()));
        assert!(args.contains(&"/extra/dir".to_string()));
        assert!(args.contains(&"--print-timeout".to_string()));
        assert!(args.contains(&"30s".to_string()));
        // No privilege-separation remnants may leak into the command.
        assert!(!args.iter().any(|a| a.contains("env") || a == "gosu"));
    }

    #[test]
    fn test_build_command_live_antigravity_args() {
        // A live (meshed) job must invoke `agy --print "" --input-format
        // stream-json ...` (prompt travels over stdin, not `-p`), with every
        // other element identical to the non-live invocation.
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        meta.model = Some("gemini-pro".to_string());
        meta.sandbox = true;
        let mode = InvocationMode::Start {
            resolved_prompt: "Test prompt".to_string(),
        };

        let (prog, args) = build_command_and_args(&config, &meta, &mode, true);

        assert_eq!(prog, PathBuf::from("/usr/local/bin/antigravity"));
        assert!(args.contains(&"--print".to_string()));
        // The empty-string prompt placeholder antigravity requires in live mode.
        assert!(args.contains(&"".to_string()));
        assert!(args.contains(&"--input-format".to_string()));
        assert!(args.contains(&"stream-json".to_string()));
        // The prompt itself must NOT travel as a -p argv element in live mode.
        assert!(!args.contains(&"Test prompt".to_string()));
        assert!(!args.contains(&"-p".to_string()));
        assert!(args.contains(&"--dangerously-skip-permissions".to_string()));
        assert!(args.contains(&"--mode".to_string()));
        assert!(args.contains(&"accept-edits".to_string()));
        assert!(args.contains(&"--output-format".to_string()));
        assert!(args.contains(&"stream-json".to_string()));
        assert!(args.contains(&"--model".to_string()));
        assert!(args.contains(&"gemini-pro".to_string()));
        assert!(args.contains(&"--sandbox".to_string()));
        assert!(args.contains(&"--add-dir".to_string()));
        assert!(args.contains(&"/workspace/project-a/.agent-jobs/test1234".to_string()));
    }

    /// The claude job argv (E5) must use the REAL `claude` CLI flags
    /// only. The live finding (claude 2.1.322 in the worker pod): the antigravity
    /// `--mode` flag made every claude job fail immediately with
    /// `error: unknown option '--mode'`. Plan mode maps to
    /// `--permission-mode plan`, normal mode passes no `--permission-mode`,
    /// and `--verbose` is required for `-p --output-format stream-json`.
    #[test]
    fn test_build_command_claude_args() {
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        meta.engine = Some("claude-code".to_string());

        // A retry resumes the harness conversation via --resume.
        meta.conversation_id = Some("conv-uuid-999".to_string());
        meta.retry_count = 1;
        let mode = InvocationMode::Retry {
            conversation_id: Some("conv-uuid-999".to_string()),
            prompt: Some("retry prompt".to_string()),
        };

        // Normal mode (the job mode string is not `plan`).
        let (_, args) = build_command_and_args(&config, &meta, &mode, false);
        assert!(args.contains(&"--dangerously-skip-permissions".to_string()));
        assert!(args.contains(&"-p".to_string()));
        assert!(args.contains(&"--input-format".to_string()));
        assert!(args.contains(&"stream-json".to_string()));
        assert!(args.contains(&"--output-format".to_string()));
        assert!(args.contains(&"--verbose".to_string()));
        assert!(args.contains(&"--resume".to_string()));
        assert!(args.contains(&"conv-uuid-999".to_string()));
        // The prompt travels as a stdin NDJSON line, never as an argv element.
        assert!(!args.contains(&"retry prompt".to_string()));
        // Normal mode: auto-approved by --dangerously-skip-permissions, so NO
        // --permission-mode flag at all.
        assert!(!args.contains(&"--permission-mode".to_string()));
        // No model configured -> no --model flag (test meta has model: None).
        assert!(!args.contains(&"--model".to_string()));
        // With a model set, the claude argv passes it through as
        // `--model <name>`, exactly like the antigravity builder.
        meta.model = Some("sonnet".to_string());
        let (_, args_model) = build_command_and_args(&config, &meta, &mode, false);
        let m_idx = args_model.iter().position(|a| a == "--model").unwrap();
        assert_eq!(args_model[m_idx + 1], "sonnet");

        // Plan mode: --permission-mode plan.
        let mut plan_meta = test_meta_overrides();
        plan_meta.engine = Some("claude-code".to_string());
        plan_meta.mode = "plan".to_string();
        let start_mode = InvocationMode::Start {
            resolved_prompt: "plan prompt".to_string(),
        };
        let (prog, plan_args) = build_command_and_args(&config, &plan_meta, &start_mode, false);
        assert_eq!(prog, PathBuf::from("/usr/local/bin/claude"));
        assert!(plan_args.contains(&"--permission-mode".to_string()));
        let idx = plan_args
            .iter()
            .position(|a| a == "--permission-mode")
            .unwrap();
        assert_eq!(plan_args[idx + 1], "plan");
        // A start attempt has no --resume yet.
        assert!(!plan_args.contains(&"--resume".to_string()));
    }

    /// Regression guard for the live `unknown option '--mode'` failure: no
    /// claude job argv element may ever start with `--mode` (that flag is
    /// antigravity-specific; the claude CLI's mode knob is `--permission-mode`).
    #[test]
    fn test_claude_args_never_carry_mode_flag() {
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        let mut meta = test_meta_overrides();
        meta.engine = Some("claude-code".to_string());
        meta.conversation_id = Some("conv-1".to_string());
        meta.retry_count = 1;

        for job_mode in ["normal", "plan", "accept-edits"] {
            meta.mode = job_mode.to_string();
            for invocation in [
                InvocationMode::Start {
                    resolved_prompt: "p".to_string(),
                },
                InvocationMode::Retry {
                    conversation_id: Some("conv-1".to_string()),
                    prompt: Some("p".to_string()),
                },
            ] {
                for live in [false, true] {
                    let (_, args) = build_command_and_args(&config, &meta, &invocation, live);
                    assert!(
                        !args.iter().any(|a| a.starts_with("--mode")),
                        "claude job argv must not carry the antigravity-only --mode flag (mode={job_mode}, live={live}): {args:?}"
                    );
                }
            }
        }
    }

    #[test]
    fn apply_a2a_self_name_sets_per_job_identity() {
        // Serialize env mutation.
        let _g = crate::test_env_lock();
        // Save/restore the env vars this test touches.
        let saved = ["A2A_SELF_PREFIX", "A2A_SELF_NAME", "HOME"]
            .iter()
            .map(|k| (*k, std::env::var(k).ok()))
            .collect::<Vec<_>>();

        let self_name_of = |c: &Command| -> Option<String> {
            c.get_envs()
                .find(|(k, _)| *k == std::ffi::OsStr::new("A2A_SELF_NAME"))
                .and_then(|(_, v)| v.map(|v| v.to_string_lossy().into_owned()))
        };

        // Explicit prefix wins.
        std::env::set_var("A2A_SELF_PREFIX", "kubeadp-agent-worker-service");
        std::env::remove_var("A2A_SELF_NAME");
        let mut c = Command::new("true");
        apply_a2a_self_name(&mut c, "job-abc");
        assert_eq!(
            self_name_of(&c).as_deref(),
            Some("kubeadp-agent-worker-service/job-abc")
        );
        std::env::set_var("A2A_SELF_NAME", "kubeadp-agent-worker-service");
        let mut c = Command::new("true");
        apply_a2a_self_name(&mut c, "job-abc");
        assert_eq!(
            self_name_of(&c).as_deref(),
            Some("kubeadp-agent-worker-service/job-abc")
        );

        // No prefix: the inherited A2A_SELF_NAME's first segment is used.
        std::env::remove_var("A2A_SELF_PREFIX");
        std::env::set_var("A2A_SELF_NAME", "kubeadp-agent-worker-service");
        let mut c = Command::new("true");
        apply_a2a_self_name(&mut c, "job-abc");
        assert_eq!(
            self_name_of(&c).as_deref(),
            Some("kubeadp-agent-worker-service/job-abc")
        );

        for (k, v) in saved {
            match v {
                Some(v) => std::env::set_var(k, v),
                None => std::env::remove_var(k),
            }
        }
    }

    #[test]
    fn test_retry_mode_args() {
        let config = Config::default();
        let mut meta = test_meta_overrides();
        meta.conversation_id = Some("conv-uuid-999".to_string());
        meta.retry_count = 1;

        // Retry with conversation ID
        let mode1 = InvocationMode::Retry {
            conversation_id: Some("conv-uuid-999".to_string()),
            prompt: None,
        };
        let (_, args1) = build_command_and_args(&config, &meta, &mode1, false);
        assert!(args1.contains(&"--conversation".to_string()));
        assert!(args1.contains(&"conv-uuid-999".to_string()));
        assert!(args1.contains(&"--output-format".to_string()));
        assert!(args1.contains(&"stream-json".to_string()));
        assert!(!args1.contains(&"-p".to_string()));

        // Retry without conversation ID -> --continue
        let mode2 = InvocationMode::Retry {
            conversation_id: None,
            prompt: None,
        };
        let (_, args2) = build_command_and_args(&config, &meta, &mode2, false);
        assert!(args2.contains(&"--continue".to_string()));
        assert!(!args2.contains(&"--conversation".to_string()));
        assert!(!args2.contains(&"-p".to_string()));

        // Retry with recalled prompt -> passes -p, normalized with this
        // attempt's reference line (meta.retry_count is the turn number).
        let recalled = "<recalled-context>\nxyz\n</recalled-context>\n\nOld prompt";
        let mode3 = InvocationMode::Retry {
            conversation_id: Some("conv-uuid-999".to_string()),
            prompt: Some(antigravity_conversations::normalize_ref_prompt(
                recalled,
                &meta.job_id,
                meta.retry_count,
            )),
        };
        let (_, args3) = build_command_and_args(&config, &meta, &mode3, false);
        assert!(args3.contains(&"--conversation".to_string()));
        // A prompt-bearing retry travels over stdin (empty --print
        // placeholder + stream-json input), never as an argv element.
        assert!(!args3.contains(&"-p".to_string()));
        assert!(args3.contains(&"--print".to_string()));
        assert!(args3.contains(&"--input-format".to_string()));
        assert!(!args3.contains(&format!(
            "{recalled}\n\n[agent-run ref {}#{}]",
            meta.job_id, meta.retry_count
        )));
        assert!(!args3.iter().any(|a| a.contains("Old prompt")));
    }

    #[test]
    fn test_worktree_path_passed_as_first_add_dir() {
        let config = Config::default();

        // 1. When meta.add_dirs is empty: worktree_path is passed as --add-dir
        let mut meta = test_meta_overrides();
        meta.job_id = "test_add_dir".to_string();
        meta.worktree_path = PathBuf::from("/workspace/project-a/.agent-jobs/test_add_dir");

        let mode = InvocationMode::Start {
            resolved_prompt: "Test".to_string(),
        };

        let (_, args_empty) = build_command_and_args(&config, &meta, &mode, false);
        let add_dir_indices: Vec<usize> = args_empty
            .iter()
            .enumerate()
            .filter(|(_, a)| *a == "--add-dir")
            .map(|(i, _)| i)
            .collect();
        assert_eq!(add_dir_indices.len(), 1);
        assert_eq!(
            args_empty[add_dir_indices[0] + 1],
            "/workspace/project-a/.agent-jobs/test_add_dir"
        );

        // 2. When meta.add_dirs has items: worktree_path is passed FIRST unconditionally
        meta.add_dirs = vec![
            PathBuf::from("/workspace/extra1"),
            PathBuf::from("/workspace/extra2"),
        ];

        let (_, args_multi) = build_command_and_args(&config, &meta, &mode, false);
        let add_dir_indices_multi: Vec<usize> = args_multi
            .iter()
            .enumerate()
            .filter(|(_, a)| *a == "--add-dir")
            .map(|(i, _)| i)
            .collect();
        assert_eq!(add_dir_indices_multi.len(), 3);
        assert_eq!(
            args_multi[add_dir_indices_multi[0] + 1],
            "/workspace/project-a/.agent-jobs/test_add_dir"
        );
        assert_eq!(
            args_multi[add_dir_indices_multi[1] + 1],
            "/workspace/extra1"
        );
        assert_eq!(
            args_multi[add_dir_indices_multi[2] + 1],
            "/workspace/extra2"
        );
    }

    #[test]
    fn test_validate_executable_paths_missing_antigravity() {
        let config = Config {
            antigravity_path: PathBuf::from("/nonexistent/antigravity-binary"),
            claude_code_path: std::path::PathBuf::from("claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        assert!(validate_executable_paths(&config).is_err());

        // A relative antigravity path is resolved at spawn time and is not validated.
        let rel_config = Config {
            antigravity_path: PathBuf::from("antigravity"),
            claude_code_path: std::path::PathBuf::from("claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        assert!(validate_executable_paths(&rel_config).is_ok());

        // An absolute path that exists passes validation.
        let ok_config = Config {
            antigravity_path: PathBuf::from("/bin/sh"),
            claude_code_path: std::path::PathBuf::from("claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        assert!(validate_executable_paths(&ok_config).is_ok());

        // A claude job checks claude_code_path, not antigravity_path.
        let claude_only_config = Config {
            antigravity_path: PathBuf::from("/nonexistent/antigravity-binary"),
            claude_code_path: PathBuf::from("/bin/sh"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        assert!(validate_engine_executable_path(&claude_only_config, Some("claude-code")).is_ok());
        assert!(validate_engine_executable_path(&config, Some("claude-code")).is_ok());
        let bad_claude_config = Config {
            antigravity_path: PathBuf::from("/bin/sh"),
            claude_code_path: PathBuf::from("/nonexistent/claude-binary"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        assert!(validate_engine_executable_path(&bad_claude_config, Some("claude-code")).is_err());
    }

    #[test]
    fn test_launch_background_job_in_process_thread() {
        // Spawns a real child (fake antigravity); take the process-child test lock so
        // it never races the zombie reaper tests (a tracked-zombie window
        // could otherwise make `reap_round` skip).
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        // Fake antigravity: prints a structured SUCCESS line and exits 0.
        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            "#!/bin/sh\necho '{\"status\":\"SUCCESS\",\"response\":\"in-process-ok\",\"conversation_id\":\"conv-ipc-1\"}'\nexit 0\n",
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("ipc{}", std::process::id());
        meta.job_id = job_id.clone();
        // worktree_path just needs to exist as the child's cwd
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        let pid = launch_background_job(&config, &mut meta).expect("launch should confirm a PID");
        assert!(pid > 1, "expected a real child PID");
        assert_eq!(meta.pid, Some(pid));

        // Wait for the monitor thread to finish the job (fake antigravity exits fast).
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        loop {
            let updated = JobMetadata::load(&state_root, &job_id).unwrap();
            if updated.exit_code.is_some() {
                assert_eq!(updated.exit_code, Some(0));
                assert_eq!(updated.status, Some(crate::core::job::JobStatus::Done));
                assert_eq!(updated.conversation_id.as_deref(), Some("conv-ipc-1"));
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "job did not finish in time"
            );
            thread::sleep(Duration::from_millis(50));
        }

        // The fake antigravity's output must be in the job log.
        let log_path = JobMetadata::log_path(&state_root, &job_id);
        let log = fs::read_to_string(&log_path).unwrap();
        assert!(
            log.contains("in-process-ok"),
            "log should contain antigravity output: {log}"
        );
    }

    #[test]
    fn test_runner_recovers_conversation_id_while_child_runs() {
        // Spawns a real child (fake antigravity); take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // The log never carries a conversation id (antigravity prints a plain
        // SUCCESS line without one); the monitor's background poller must
        // recover the ID from antigravity's conversation files while the child
        // runs, and persist it to the row.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let home = tmp.path().join("antigravity-home");

        // Fake antigravity: SUCCESS but NO conversation_id in the JSON, so the only
        // way the row can get one is the poller.
        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            "#!/bin/sh\necho '{\"status\":\"SUCCESS\",\"response\":\"no-conv-id-line\"}'\nexit 0\n",
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            antigravity_home: Some(home.clone()),
            ..Default::default()
        };

        let recovered = "c0ffee00-1234-5678-9abc-def012345678";
        let job_id = format!("ipcrc{}", std::process::id());
        let prompt = "runner conv recovery marker-xyz-742 prompt";
        let conv_dir = home
            .join(".gemini")
            .join("antigravity-cli")
            .join("conversations");
        fs::create_dir_all(&conv_dir).unwrap();
        // The stored (tokenized) prompt is what antigravity ran with: its bytes,
        // including the job's reference line, land in the step payload.
        let stored = antigravity_conversations::normalize_ref_prompt(prompt, &job_id, 0);
        let db = rusqlite::Connection::open(conv_dir.join(format!("{recovered}.db"))).unwrap();
        db.execute_batch("CREATE TABLE steps (idx INTEGER, step_payload BLOB);")
            .unwrap();
        db.execute(
            "INSERT INTO steps (idx, step_payload) VALUES (1, ?1)",
            rusqlite::params![format!("protobuf framing around {stored}")],
        )
        .unwrap();

        let mut meta = test_meta_overrides();
        meta.resolved_prompt = stored;
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        crate::core::job::ensure_state_store(&state_root).unwrap();
        meta.save(&state_root).unwrap();

        let pid = launch_background_job(&config, &mut meta).expect("launch should confirm a PID");
        assert!(pid > 1);

        // Wait for the monitor to finalize the job; the poller's first check
        // happens before its first sleep, so the ID should already be on the
        // row by the time the fast fake antigravity exits.
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        loop {
            let updated = JobMetadata::load(&state_root, &job_id).unwrap();
            if updated.exit_code.is_some() {
                assert_eq!(updated.exit_code, Some(0));
                assert_eq!(
                    updated.conversation_id.as_deref(),
                    Some(recovered),
                    "the poller must have persisted the recovered conversation id"
                );
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "job did not finish in time"
            );
            thread::sleep(Duration::from_millis(50));
        }
        // The recovery is also surfaced in the job log for `kubeadp-cli job logs`.
        let log = fs::read_to_string(JobMetadata::log_path(&state_root, &job_id)).unwrap();
        assert!(
            log.contains("Recovered conversation ID"),
            "recovery note should be in the log, got: {log}"
        );
    }

    #[test]
    fn test_runner_recovers_nothing_when_marker_is_ambiguous() {
        // Spawns a real child (fake antigravity); take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // Same setup as `test_runner_recovers_conversation_id_while_child_runs`
        // (fast fake antigravity, no conversation id in the log) EXCEPT that the
        // prompt marker matches TWO conversation databases. Recovery must
        // be conservative: neither the poller nor the post-exit fallback may
        // guess, so the row must end with conversation_id None.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let home = tmp.path().join("antigravity-home");

        // Fake antigravity: SUCCESS but NO conversation_id in the JSON (same as the
        // single-match test).
        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            "#!/bin/sh\necho '{\"status\":\"SUCCESS\",\"response\":\"no-conv-id-line\"}'\nexit 0\n",
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            antigravity_home: Some(home.clone()),
            ..Default::default()
        };

        let prompt = "runner ambiguous recovery marker-xyz-743 prompt";
        let job_id = format!("ipcamb{}", std::process::id());
        let conv_dir = home
            .join(".gemini")
            .join("antigravity-cli")
            .join("conversations");
        fs::create_dir_all(&conv_dir).unwrap();
        // The job's prompt is stored tokenized, so its recovery marker is the
        // job's own reference line. Two UUID-named conversation databases,
        // both created "now" and both embedding the same token text (as if
        // two antigravity runs were handed the identical prompt) -> the token
        // match is ambiguous and must be refused.
        let stored = antigravity_conversations::normalize_ref_prompt(prompt, &job_id, 0);
        for stem in [
            "a0000000-1111-5678-9aaa-def012345678",
            "b0000000-2222-5678-9bbb-def012345678",
        ] {
            let db = rusqlite::Connection::open(conv_dir.join(format!("{stem}.db"))).unwrap();
            db.execute_batch("CREATE TABLE steps (idx INTEGER, step_payload BLOB);")
                .unwrap();
            db.execute(
                "INSERT INTO steps (idx, step_payload) VALUES (1, ?1)",
                rusqlite::params![format!("protobuf framing around {stored}")],
            )
            .unwrap();
        }

        let mut meta = test_meta_overrides();
        meta.resolved_prompt = stored;
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        crate::core::job::ensure_state_store(&state_root).unwrap();
        meta.save(&state_root).unwrap();

        let pid = launch_background_job(&config, &mut meta).expect("launch should confirm a PID");
        assert!(pid > 1);

        // Wait for the monitor to finalize the job: the row must END with no
        // conversation id, even though the marker exists in two DBs.
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        loop {
            let updated = JobMetadata::load(&state_root, &job_id).unwrap();
            if updated.exit_code.is_some() {
                assert_eq!(updated.exit_code, Some(0));
                assert_eq!(
                    updated.conversation_id, None,
                    "an ambiguous match (two candidate DBs) must not be adopted"
                );
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "job did not finish in time"
            );
            thread::sleep(Duration::from_millis(50));
        }
        // No recovery note may have been written: recovery never guessed.
        let log = fs::read_to_string(JobMetadata::log_path(&state_root, &job_id)).unwrap();
        assert!(
            !log.contains("Recovered conversation ID"),
            "no recovery note may be written for an ambiguous match, got: {log}"
        );
    }

    #[test]
    fn test_launch_background_job_bails_when_antigravity_unspawnable() {
        // Attempts a real spawn; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        // antigravity path exists but is not executable -> the launcher refuses it.
        // Every job now goes through the `sandbox-exec` wrapper, which always
        // spawns successfully, so an unrunnable antigravity would otherwise surface
        // only as the wrapper's exit code (126) with the wrapper's PID already
        // confirmed as a "successful" launch. The launcher therefore rejects
        // the binary up front, before any job row, worktree or process exists.
        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o644)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("bad{}", std::process::id());
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        let err = launch_background_job_with_timeout(
            &config,
            &mut meta,
            Duration::from_millis(1500),
            Duration::from_millis(25),
        )
        .expect_err("unspawnable antigravity must make the launch bail");
        assert!(
            err.to_string().contains("not executable"),
            "the unrunnable antigravity must be refused by the launcher: {err}"
        );

        // The bail is pre-launch: no job row, no confirmed PID and no process
        // may have been left behind.
        assert!(
            JobMetadata::load(&state_root, &job_id).is_err(),
            "no job record may be written when the antigravity binary is not executable"
        );
        assert!(
            meta.pid.is_none(),
            "no PID may be confirmed for an unrunnable antigravity"
        );
    }

    #[test]
    fn test_detached_spawn_becomes_own_process_group_leader() {
        // Spawns and kills a real child; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // The antigravity child is spawned with setsid in the child. Verify the
        // mechanism the `kubeadp-cli job stop` process-group signalling relies on:
        // the child must be the leader of its own new session/process group.
        let mut cmd = Command::new("sleep");
        cmd.arg("30")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null());
        detached_session(&mut cmd);
        let mut child = cmd.spawn().expect("spawn sleep");
        let pid = child.id() as i32;

        let pgid = unsafe { libc::getpgid(pid) };
        assert_eq!(
            pgid, pid,
            "detached child must lead its own process group (pgid == pid) so kill(-pid) reaches it and its descendants; got pgid={pgid} for pid={pid}"
        );
        // The session id must also be its own pid (new session via setsid).
        let sid = unsafe { libc::getsid(pid) };
        assert_eq!(
            sid, pid,
            "detached child must be a session leader (sid == pid); got sid={sid} for pid={pid}"
        );

        // And the process-group signal must actually reach it.
        assert_eq!(unsafe { libc::kill(-pid, libc::SIGTERM) }, 0);
        let status = child.wait().expect("wait for child");
        assert!(
            !status.success(),
            "child should be terminated by SIGTERM to its process group: {status}"
        );
    }

    #[test]
    fn test_mark_child_subreaper_sets_subreaper_flag() {
        mark_child_subreaper();
        // PR_GET_CHILD_SUBREAPER must now report the flag as set.
        let mut val: libc::c_ulong = 0;
        // SAFETY: `val` is a valid, in-bounds c_ulong for prctl to write.
        let rc = unsafe {
            libc::prctl(
                libc::PR_GET_CHILD_SUBREAPER,
                &mut val as *mut libc::c_ulong as libc::c_ulong,
                0,
                0,
                0,
            )
        };
        assert_eq!(rc, 0, "prctl(PR_GET_CHILD_SUBREAPER) failed");
        assert_eq!(val, 1, "process must be marked as a child subreaper");
    }

    #[test]
    fn test_reparented_orphan_is_reaped_by_subreaper() {
        // Spawns real children; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // End-to-end: mark THIS test process a subreaper, spawn a child
        // that backgrounds a grandchild and exits, then confirm the
        // orphaned grandchild reparents here (not to PID 1) and is
        // reaped by the same non-blocking waitpid(pid, WNOHANG) drain the
        // monitor uses after its primary child.wait(). The drain is scoped
        // to the grandchild's pid so it cannot reap other tests' children.
        mark_child_subreaper();
        let child = Command::new("sh")
            .arg("-c")
            .arg("sleep 0.3 & echo $!")
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn sh");
        let out = child.wait_with_output().expect("wait for sh");
        let grandchild: i32 = String::from_utf8_lossy(&out.stdout)
            .trim()
            .parse()
            .expect("sh must print the background grandchild pid");

        let mut reaped = 0;
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        loop {
            // SAFETY: WNOHANG with a null status pointer; no dereference.
            let pid = unsafe { libc::waitpid(grandchild, std::ptr::null_mut(), libc::WNOHANG) };
            if pid > 0 {
                reaped += 1;
                break;
            }
            if std::time::Instant::now() >= deadline {
                break;
            }
            thread::sleep(Duration::from_millis(50));
        }
        assert!(
            reaped >= 1,
            "the orphaned background grandchild should have been reparented to this (subreaper) process and reaped; reaped={reaped}"
        );
    }

    #[test]
    fn test_drain_orphans_leaves_a_tracked_zombie_for_its_owner() {
        // Spawns a tracked child; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // Regression: the post-job drain used a raw `waitpid(-1, WNOHANG)`, which
        // reaped the exit status of a child that another in-server command
        // (quota, info, ...) was about to collect itself, so the
        // owner saw ECHILD and failed. The drain must go through the guarded
        // reaper and leave a TRACKED zombie alone.
        mark_child_subreaper();
        let mut child = Command::new("sh")
            .arg("-c")
            .arg("exit 7")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn sh");
        let pid = child.id();
        let tracked = crate::core::reaper::TrackedChild::new(pid);
        // Scope the post-job drain to this test's own child so it can never
        // touch the exited children of other tests running in this process.
        let _reap_only = crate::core::reaper::set_test_reap_only(pid);

        // Wait until the child is a zombie (exited, not yet waited on).
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        loop {
            let state = std::fs::read_to_string(format!("/proc/{pid}/stat"))
                .ok()
                .and_then(|c| {
                    let rest = c.get(c.rfind(')')? + 1..)?.trim_start().to_string();
                    rest.chars().next()
                });
            if state == Some('Z') {
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "child never became a zombie (state {state:?})"
            );
            thread::sleep(Duration::from_millis(10));
        }

        drain_orphans();

        let status = match child.try_wait() {
            Ok(Some(status)) => status,
            Ok(None) => panic!("child must have exited"),
            Err(e) => tracked
                .recover_echild(&e)
                .unwrap_or_else(|| panic!("owner lost the exit status: {e}")),
        };
        assert_eq!(status.code(), Some(7));
    }

    #[test]
    fn test_exit_code_from_status_signal_and_plain_exit() {
        // Spawns real children; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // Plain exit: the code passes through unchanged.
        let status = Command::new("sh")
            .arg("-c")
            .arg("exit 3")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn exit 3")
            .wait()
            .expect("wait for exit 3");
        assert_eq!(exit_code_from_status(status), 3);

        // Signal death (SIGTERM): recorded as 128 + signal = 143, matching the
        // crate's 137/143 taxonomy instead of the old -1 sentinel.
        let status = Command::new("sh")
            .arg("-c")
            .arg("kill -TERM $$")
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn kill -TERM")
            .wait()
            .expect("wait for TERM child");
        assert!(
            status.signal().is_some(),
            "child should have exited via SIGTERM, got {status}"
        );
        assert_eq!(exit_code_from_status(status), 143);
    }

    #[test]
    fn test_oversized_prompt_fails_before_any_job_state() {
        // Attempts a real spawn; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: PathBuf::from("/bin/sh"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("big{}", std::process::id());
        meta.job_id = job_id.clone();
        meta.resolved_prompt = "x".repeat(PROMPT_ARGV_MAX_BYTES + 1);
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        let err = launch_background_job(&config, &mut meta)
            .expect_err("an over-limit prompt must be refused before spawn");
        assert!(
            err.to_string()
                .contains("longer than the 100000 byte limit"),
            "error must name the byte limit: {err}"
        );

        // The refusal happens before `meta.save`: no job row and no log file
        // may exist for this job.
        assert!(
            JobMetadata::load(&state_root, &job_id).is_err(),
            "no job row must be created for a refused oversized-prompt launch"
        );
        assert!(
            !JobMetadata::log_path(&state_root, &job_id).exists(),
            "no job log file may be created for a refused oversized-prompt launch"
        );
    }

    /// Counts the processes whose /proc/<pid>/cmdline contains `needle`.
    /// On non-Linux hosts /proc is absent and 0 is returned (which still
    /// satisfies the "no leftovers" assertions in these tests).
    fn count_processes_with_cmdline(needle: &str) -> usize {
        let Ok(entries) = std::fs::read_dir("/proc") else {
            return 0;
        };
        let mut count = 0;
        for entry in entries.flatten() {
            let name = entry.file_name().to_string_lossy().to_string();
            if !name.chars().all(|c| c.is_ascii_digit()) {
                continue;
            }
            let Ok(cmdline) = std::fs::read(format!("/proc/{}/cmdline", name)) else {
                continue;
            };
            if String::from_utf8_lossy(&cmdline).contains(needle) {
                count += 1;
            }
        }
        count
    }

    fn wait_until(deadline: std::time::Instant, mut check: impl FnMut() -> bool) -> bool {
        loop {
            if check() {
                return true;
            }
            if std::time::Instant::now() >= deadline {
                return false;
            }
            thread::sleep(Duration::from_millis(25));
        }
    }

    #[test]
    fn test_cancelled_launch_fails_and_leaves_no_antigravity() {
        // Attempts a real spawn; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // (b) monitor delayed past the window, then cancelled: it never spawns.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        let pidfile = tmp.path().join("fake-antigravity.pid");
        fs::write(
            &antigravity,
            format!("#!/bin/sh\necho $$ > {}\nsleep 30\n", pidfile.display()),
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("ipcnx{}", std::process::id());
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        // Pre-spawn test hook: delay monitor well past the 200ms confirmation window.
        register_test_pre_spawn_hook(&job_id, || {
            thread::sleep(Duration::from_millis(600));
        });

        let err = launch_background_job_with_timeout(
            &config,
            &mut meta,
            Duration::from_millis(200),
            Duration::from_millis(25),
        )
        .expect_err("launch must not confirm a PID in time");
        assert!(
            err.to_string().contains("did not confirm a PID"),
            "unexpected error: {err}"
        );
        assert!(
            meta.pid.is_none(),
            "no PID may be recorded on a failed launch"
        );

        // Wait for the monitor to wake up and report cancellation in log
        assert!(
            wait_until(std::time::Instant::now() + Duration::from_secs(8), || {
                fs::read_to_string(JobMetadata::log_path(&state_root, &job_id))
                    .map(|l| l.contains("launch cancelled"))
                    .unwrap_or(false)
            }),
            "the monitor should have reported the cancellation in the job log"
        );
        let log = fs::read_to_string(JobMetadata::log_path(&state_root, &job_id)).unwrap();
        assert!(
            log.contains("antigravity was not spawned"),
            "the cancellation note must state that antigravity was not spawned: {log}"
        );

        // No PID recorded on row
        assert!(
            JobMetadata::load(&state_root, &job_id)
                .unwrap_or_else(|_| meta.clone())
                .pid
                .is_none(),
            "the cancelled monitor must not record a PID"
        );

        // The fake antigravity must never have run
        assert!(
            !pidfile.exists(),
            "the fake antigravity must never have been spawned"
        );
        assert_eq!(
            count_processes_with_cmdline(&antigravity.to_string_lossy()),
            0,
            "no antigravity process may remain after a cancelled launch"
        );

        clear_test_hooks(&job_id);
    }

    #[test]
    fn test_cancel_after_spawn_kills_antigravity_and_records_nothing() {
        // Spawns and kills a real antigravity; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // (a) launch times out and NO antigravity process remains (fake antigravity writes its
        // pid to a file; assert the pid is gone/killed within a short time).
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        let pidfile = tmp.path().join("fake-antigravity-cancelspawn.pid");
        fs::write(
            &antigravity,
            format!("#!/bin/sh\necho $$ > {}\nsleep 30\n", pidfile.display()),
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let job_id = format!("ipcnxps{}", std::process::id());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let mut meta = test_meta_overrides();
        meta.job_id = job_id.clone();
        meta.worktree_path = wt;

        // Post-spawn hook: antigravity is spawned and running (writes pidfile), but the
        // monitor PARKS on a barrier before attempting CAS(PENDING, RUNNING).
        // The test releases it only after the antigravity has confirmed itself, so the
        // whole thing is deterministic instead of racing a fixed sleep: the
        // monitor is parked across the launcher's whole confirmation window,
        // the launcher therefore always times out (PENDING -> CANCELLED) while
        // the monitor writes no PID, and only then is the monitor released to
        // observe CANCELLED, kill the antigravity process group and record nothing.
        let gate = Arc::new(std::sync::Barrier::new(2));
        let gate_hook = Arc::clone(&gate);
        register_test_post_spawn_hook(&job_id, move || {
            let _ = gate_hook.wait();
        });

        let job_config = config.clone();
        let launcher = std::thread::spawn(move || {
            let res = launch_background_job_with_timeout(
                &job_config,
                &mut meta,
                // Long enough that a loaded machine spawns the child first.
                Duration::from_secs(5),
                Duration::from_millis(20),
            );
            (res, meta)
        });

        // The monitor is parked at the barrier while the antigravity runs: wait until
        // the antigravity has started and recorded its PID (the "spawned and confirmed"
        // precondition), with a generous deadline for a loaded runner.
        assert!(
            wait_until(std::time::Instant::now() + Duration::from_secs(20), || {
                pidfile.exists()
            }),
            "fake antigravity should have started and recorded its PID"
        );

        // The launcher's confirmation window has now elapsed while the monitor
        // was parked, so the launch must have failed (PID never confirmed).
        let (res, meta) = launcher.join().unwrap();
        let err = res.expect_err("launch must fail when PID is not confirmed within timeout");
        assert!(
            err.to_string().contains("did not confirm a PID"),
            "unexpected error: {err}"
        );
        assert!(
            meta.pid.is_none(),
            "a cancelled launch must not record a PID on meta"
        );

        // Release the parked monitor: its CAS now fails (state is CANCELLED),
        // so it kills the antigravity process group and reaps the child.
        let _ = gate.wait();

        let antigravity_pid: u32 = fs::read_to_string(&pidfile)
            .unwrap_or_default()
            .trim()
            .parse()
            .expect("fake antigravity PID file must contain a number");
        assert!(
            antigravity_pid > 1,
            "fake antigravity must have recorded a real PID, got {antigravity_pid}"
        );

        // The monitor's post-spawn CAS failed (launcher set CANCELLED), so it
        // must have killed the wrapper's process group with SIGKILL and reaped
        // the child. The kill lands on the group the `sandbox-exec` wrapper led
        // (it is a setsid session/process-group leader), so the whole tree --
        // wrapper, its init-shim and the antigravity it forked/exec'd -- goes down
        // together. We therefore assert the invariant directly: NO process
        // still carrying the antigravity path in its cmdline remains. The monitor
        // parks in the post-spawn hook above before it reaches the kill, so
        // the teardown is not instantaneous; poll for it instead of assuming
        // it already happened. (The recorded `antigravity_pid` is the antigravity's
        // inner-PID-namespace PID, which has no `/proc/<pid>` entry in the
        // outer namespace, so a raw `is_pid_alive(antigravity_pid)` check is a no-op
        // under the wrapper and cannot serve as the "already killed" barrier.)
        assert!(
            wait_until(std::time::Instant::now() + Duration::from_secs(10), || {
                count_processes_with_cmdline(&antigravity.to_string_lossy()) == 0
            }),
            "no antigravity process may remain after the post-spawn cancellation"
        );

        // Nothing recorded on the row: no PID, no exit code, no final status
        let updated = JobMetadata::load(&state_root, &job_id).unwrap_or_else(|_| meta.clone());
        assert!(
            updated.pid.is_none(),
            "no PID may be recorded for a cancelled launch"
        );
        assert!(
            updated.exit_code.is_none(),
            "no exit code may be recorded for a cancelled launch"
        );
        assert!(
            updated.status.is_none(),
            "no final status may be recorded for a cancelled launch"
        );

        clear_test_hooks(&job_id);
    }

    #[test]
    fn test_boundary_race_never_leaves_orphaned_antigravity() {
        // Spawns real children; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // (c) the boundary race, made deterministic. The original version raced
        // a launch against a cancellation 200 times (tiny sleeps in the pre-spawn
        // hook) and ASSERTED both outcomes occurred at least once -- a
        // probabilistic requirement on timing: on a slow or loaded runner one
        // outcome is absent although the code is correct. Here each outcome is
        // instead driven explicitly via the test hooks and a bare Barrier (no
        // sleeps as the mechanism), and each scenario runs a fixed small number
        // of times. The INVARIANT is checked on every iteration:
        //
        //   Ok : launcher returns Ok(pid)   => antigravity alive, row holds the pid.
        //   Err: launcher returns Err       => no antigravity ever stays alive (no
        //                                      orphan), row holds no pid.
        //
        // Err arm: a pre-spawn hook parks the monitor (via a Barrier) before it
        // can spawn anything. The launcher's confirmation window always expires
        // PENDING->CANCELLED -- the monitor is parked and writes no PID, so
        // whatever the thread interleaving, the launcher wins the CAS and the
        // monitor, once released, observes CANCELLED and never spawns antigravity.
        // Ok arm: a post-spawn hook parks the monitor right after antigravity is spawned,
        // before the CAS. The test waits until antigravity has confirmed itself (its
        // pidfile appears, i.e. the PID is real), THEN releases the monitor so it
        // wins the CAS and records the row; with a wide launcher window the PID is
        // always confirmed before the cancellation could land.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            "#!/bin/sh\necho $$ > antigravity.pid\nsleep 30\n",
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        // ------------------------------------------------------------------
        // Err arm: cancellation always wins; antigravity is never spawned.
        // ------------------------------------------------------------------
        const ERR_ITERATIONS: usize = 20;
        for i in 0..ERR_ITERATIONS {
            let job_id = format!("raceerr{}_{}", std::process::id(), i);
            let wt = tmp.path().join(format!("wterr_{}", i));
            fs::create_dir_all(&wt).unwrap();
            let mut meta = test_meta_overrides();
            meta.job_id = job_id.clone();
            meta.worktree_path = wt.clone();

            // Park the monitor before it can spawn antigravity; the test releases it
            // only after the launcher has already returned Err.
            let gate = Arc::new(std::sync::Barrier::new(2));
            let gate_hook = Arc::clone(&gate);
            register_test_pre_spawn_hook(&job_id, move || {
                let _ = gate_hook.wait();
            });

            let job_config = config.clone();
            let launcher = std::thread::spawn(move || {
                let res = launch_background_job_with_timeout(
                    &job_config,
                    &mut meta,
                    Duration::from_millis(200),
                    Duration::from_millis(20),
                );
                (res, meta)
            });

            // The confirmation window elapses while the monitor is parked: the
            // launcher wins PENDING->CANCELLED, so the launch is Err.
            let (res, meta) = launcher.join().unwrap();
            let err = res.expect_err("a launch with the monitor parked past the window must fail");
            assert!(
                err.to_string().contains("did not confirm a PID"),
                "unexpected error message: {err}"
            );
            assert!(meta.pid.is_none(), "failed launch must not set meta.pid");

            // Release the monitor: it must observe CANCELLED and skip the spawn.
            let _ = gate.wait();
            assert!(
                wait_until(std::time::Instant::now() + Duration::from_secs(8), || {
                    fs::read_to_string(JobMetadata::log_path(&state_root, &job_id))
                        .map(|l| l.contains("antigravity was not spawned"))
                        .unwrap_or(false)
                }),
                "the cancelled monitor must report in the job log that antigravity was not spawned"
            );

            // Invariants: no antigravity process may remain (never spawned) and the row
            // must not carry a PID.
            assert_eq!(
                count_processes_with_cmdline(&antigravity.to_string_lossy()),
                0,
                "no antigravity process may remain after a cancelled launch"
            );
            let row = JobMetadata::load(&state_root, &job_id).unwrap_or_else(|_| meta.clone());
            assert!(
                row.pid.is_none(),
                "a cancelled launch must not record a PID in the row"
            );

            clear_test_hooks(&job_id);
        }

        // ------------------------------------------------------------------
        // Ok arm: the PID is always confirmed before the cancellation lands.
        // ------------------------------------------------------------------
        const OK_ITERATIONS: usize = 20;
        for i in 0..OK_ITERATIONS {
            let job_id = format!("raceok{}_{}", std::process::id(), i);
            let wt = tmp.path().join(format!("wtok_{}", i));
            fs::create_dir_all(&wt).unwrap();
            let mut meta = test_meta_overrides();
            meta.job_id = job_id.clone();
            meta.worktree_path = wt.clone();

            // Park the monitor right after antigravity is spawned, before the CAS: the
            // test confirms the PID first, then releases it to record the row.
            let gate = Arc::new(std::sync::Barrier::new(2));
            let gate_hook = Arc::clone(&gate);
            register_test_post_spawn_hook(&job_id, move || {
                let _ = gate_hook.wait();
            });

            let job_config = config.clone();
            let launcher = std::thread::spawn(move || {
                let res = launch_background_job_with_timeout(
                    &job_config,
                    &mut meta,
                    Duration::from_secs(10),
                    Duration::from_millis(20),
                );
                (res, meta)
            });

            // Wait until antigravity has actually started (its pidfile appears), then
            // release the monitor to win the CAS and record the PID.
            let pidfile = wt.join("antigravity.pid");
            assert!(
                wait_until(std::time::Instant::now() + Duration::from_secs(8), || {
                    pidfile.exists()
                }),
                "fake antigravity should have started and recorded its pidfile"
            );
            let _ = gate.wait();

            let (res, meta) = launcher.join().unwrap();
            let pid = res.expect("a PID confirmed before the window must make the launch succeed");
            assert!(pid > 1);
            assert_eq!(meta.pid, Some(pid), "Ok launch must record the PID on meta");

            // Invariants: antigravity MUST be alive and the row MUST hold the PID.
            assert!(
                crate::core::job::is_pid_alive(pid),
                "successful launch (Ok) must have a live antigravity process"
            );
            let row = JobMetadata::load(&state_root, &job_id).unwrap();
            assert_eq!(
                row.pid,
                Some(pid),
                "Ok launch must record the PID in the row"
            );

            // Clean up the live process.
            let _ = crate::core::commands::kill::send_signal(pid, "KILL");
            let _ = wait_until(std::time::Instant::now() + Duration::from_secs(1), || {
                !crate::core::job::is_pid_alive(pid)
            });

            clear_test_hooks(&job_id);
        }
    }

    #[test]
    fn test_pid_confirmed_right_at_the_timeout_boundary_succeeds() {
        // Spawns a real child; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // A slow (but healthy) launch: the monitor reaches antigravity only late in
        // the confirmation window, so the PID is confirmed right at the
        // boundary. The launch must succeed with the confirmed PID and the
        // job must then run to completion.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            "#!/bin/sh\necho '{\"status\":\"SUCCESS\",\"response\":\"boundary-ok\",\"conversation_id\":\"conv-boundary\"}'\nexit 0\n",
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("ipcbc{}", std::process::id());
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        register_test_pre_spawn_hook(&job_id, || {
            thread::sleep(Duration::from_millis(2000));
        });

        let pid = launch_background_job_with_timeout(
            &config,
            &mut meta,
            Duration::from_millis(5000),
            Duration::from_millis(25),
        )
        .expect("a PID confirmed late in the timeout window must make the launch succeed");
        assert!(pid > 1);
        assert_eq!(meta.pid, Some(pid));

        // And the job must then run to completion as an ordinary successful job.
        let deadline = std::time::Instant::now() + Duration::from_secs(10);
        loop {
            let updated = JobMetadata::load(&state_root, &job_id).unwrap();
            if updated.exit_code.is_some() {
                assert_eq!(updated.exit_code, Some(0));
                assert_eq!(updated.status, Some(crate::core::job::JobStatus::Done));
                break;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "job did not finish in time"
            );
            thread::sleep(Duration::from_millis(50));
        }

        clear_test_hooks(&job_id);
    }

    #[test]
    fn test_launch_timeout_comes_from_config() {
        // Attempts a real spawn; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // `launch_background_job` must honor `config.launch_timeout_secs`
        // (the value fed by `AGENT_RUN_LAUNCH_TIMEOUT_SECS`, default 20 s)
        // instead of a hard-coded window: with a 1 s config value the
        // launch of a starved monitor must fail in ~1 s, not 20 s.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(&antigravity, "#!/bin/sh\necho hi\nexit 0\n").unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            launch_timeout_secs: 1,
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        let job_id = format!("ipctc{}", std::process::id());
        meta.job_id = job_id.clone();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        meta.worktree_path = wt;

        register_test_pre_spawn_hook(&job_id, || {
            thread::sleep(Duration::from_millis(3000));
        });

        let started = std::time::Instant::now();
        let err = launch_background_job(&config, &mut meta)
            .expect_err("a starved monitor must time out at the configured 1 s");
        let elapsed = started.elapsed();
        assert!(
            err.to_string().contains("did not confirm a PID"),
            "unexpected error: {err}"
        );
        // ~1 s, clearly not the monitor's 3 s starvation (antigravity was never
        // spawned), the old hardcoded 2 s window, or the 20 s default: the
        // configured value must govern the wait.
        assert!(
            elapsed < Duration::from_millis(1800),
            "the configured 1 s launch_timeout_secs must govern the wait, not the old hardcoded 2 s or the 20 s default (waited {:?})",
            elapsed
        );

        clear_test_hooks(&job_id);
    }

    /// Pure-function check of the always-on `sandbox-exec` wrapping (no
    /// process spawn): with passthrough OFF, `build_command`'s argv must be
    /// exactly `[<kubeadp-agent exe>, sandbox-exec, --policy, <file>, --,
    /// <antigravity>, <antigravity args...>]`. This covers the wrapping invariant in every
    /// feature set, including production builds where isolation is always on.
    #[test]
    fn test_launch_argv_passthrough_off_is_sandboxed_wrapping() {
        let prog = PathBuf::from("/usr/local/bin/antigravity");
        let args = vec![
            "--dangerously-skip-permissions".to_string(),
            "--mode".to_string(),
            "accept-edits".to_string(),
            "--output-format".to_string(),
            "stream-json".to_string(),
            "-p".to_string(),
            "hello".to_string(),
            "--add-dir".to_string(),
            "/workspace/project-a/.agent-jobs/test1234".to_string(),
        ];
        let policy_path = PathBuf::from("/tmp/state/jobs/test1234.policy.json");

        let argv = launch_argv(&prog, &args, &policy_path, false);

        let launcher = crate::sandbox::find_launcher_exe();
        assert_eq!(argv[0], launcher.to_string_lossy().to_string());
        assert_eq!(argv[1], "sandbox-exec");
        assert_eq!(argv[2], "--policy");
        assert_eq!(argv[3], policy_path.to_string_lossy().to_string());
        assert_eq!(argv[4], "--");
        assert_eq!(argv[5], prog.to_string_lossy().to_string());
        assert_eq!(&argv[6..], &args);
        assert_eq!(argv.len(), 6 + args.len());
    }

    /// End-to-end: a fake `antigravity` runs to completion through the REAL launcher.
    /// `build_command` (the production launch path) is exercised with the
    /// test-hooks seam OFF, so it returns the real
    /// `kubeadp-agent sandbox-exec --policy <file> -- <antigravity> ...` command, which
    /// is spawned and waited on here -- exercising the actual sandbox backend.
    ///
    /// It probes first with the exact `sandbox-probe` library code
    /// `sandbox-exec` uses to pick a backend; when this platform cannot isolate
    /// (a plain Docker build container: no user namespaces / Landlock) it
    /// reports a clear skip and returns, so it runs on gVisor/Kata pods and is
    /// skipped in Docker CI. The seam default stays ON, so the other
    /// fake-antigravity launcher tests are never affected.
    #[cfg(feature = "test-hooks")]
    #[test]
    fn test_fake_antigravity_runs_through_real_sandbox_wrapper() {
        // Spawns real children; take the process-child test lock.
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        // Probe with the same code `sandbox-exec` uses to decide a backend; if
        // no mechanism is available here, isolation cannot run and the test is
        // meaningless (and the wrapper would fail closed with exit 125).
        let runtime = crate::sandbox::detect_runtime();
        let probe = crate::sandbox::probe_environment(None);
        if let Err(reason) = crate::sandbox::cli::validate_backend_probe(runtime, &probe) {
            eprintln!(
                "skipped: sandbox isolation unavailable on this platform ({reason}); \
                 the test-hooks passthrough seam keeps the launcher unit tests runnable here"
            );
            return;
        }

        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();

        // Fake antigravity records its argv in the (sandbox-writable) worktree and
        // emits a structured SUCCESS line on stdout.
        let antigravity = tmp.path().join("fake-antigravity");
        fs::write(
            &antigravity,
            format!(
                "#!/bin/sh\n{{ printf '%s\\n' \"$@\" > {argv}; echo '{{\"status\":\"SUCCESS\",\"response\":\"real-sbx-ok\",\"conversation_id\":\"conv-real-sbx\"}}'\n}}\n",
                argv = wt.join("argv.txt").display(),
            ),
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let config = Config {
            workspace_root,
            state_root,
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            // Point the policy's writable shared path (the agent's home) at a
            // temp dir the sandbox backend can actually create; the production
            // default `/home/agent` is not creatable on this (or a CI) host.
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        meta.job_id = format!("sbxe2e{}", std::process::id());
        meta.worktree_path = wt.clone();
        let mode = InvocationMode::Start {
            resolved_prompt: "e2e sandbox probe".to_string(),
        };

        // Build the REAL wrapped command via the production `build_command`,
        // with the seam turned off just for this call. The flag is restored to
        // its default (on) immediately after, so the window during which any
        // other launcher test could observe the wrapped form is only this
        // synchronous build (and on an isolating platform such a concurrent
        // wrap is a working sandbox, not a failure).
        let (mut cmd, policy_path, _jobset_secret) = {
            crate::sandbox::testhook::set_sandbox_passthrough(false);
            let built = build_command(&config, &meta, &mode, false);
            crate::sandbox::testhook::set_sandbox_passthrough(true);
            built.expect("build_command must succeed with the seam off")
        };
        // Sanity: the production wrapper form is what we are about to run.
        let argv = launch_argv(
            &config.antigravity_path,
            &build_command_and_args(&config, &meta, &mode, false).1,
            &policy_path,
            false,
        );
        assert_eq!(argv[1], "sandbox-exec");
        assert_eq!(argv[3], policy_path.to_string_lossy().to_string());

        // Run the wrapper (the real `kubeadp-agent sandbox-exec ... -- antigravity`),
        // with the child's cwd at the worktree, capturing antigravity's stdout.
        let out_path = tmp.path().join("sbx-out.txt");
        let err_path = tmp.path().join("sbx-err.txt");
        let out_file = fs::File::create(&out_path).unwrap();
        let err_file = fs::File::create(&err_path).unwrap();
        let status = cmd
            .current_dir(&wt)
            .stdout(out_file)
            .stderr(err_file)
            .spawn()
            .expect("the sandbox wrapper must spawn")
            .wait()
            .expect("waiting on the sandbox wrapper must succeed");
        assert!(
            status.success(),
            "the sandboxed fake antigravity must exit 0; wrapper exit: {status}; stderr: {}",
            fs::read_to_string(&err_path).unwrap_or_default()
        );

        // The fake antigravity really ran inside the sandbox: its structured line is on
        // stdout and its argv was recorded in the sandbox-writable worktree.
        let out = fs::read_to_string(&out_path).unwrap();
        assert!(
            out.contains("conv-real-sbx") && out.contains("real-sbx-ok"),
            "the sandboxed antigravity's final line must reach stdout: {out}"
        );
        let argv_text = fs::read_to_string(wt.join("argv.txt")).unwrap();
        assert!(
            argv_text.contains("--output-format"),
            "the sandboxed antigravity must have executed its body: {argv_text}"
        );
    }

    #[test]
    fn test_claude_job_policy_allows_oauth_env_antigravity_does_not() {
        // : only a claude-engine job's policy lists the OAuth token env
        // NAME in `env_allow` (the pod's value then passes the sandbox-exec
        // env filter); antigravity jobs keep the default allowlist. The policy file
        // carries the NAME only -- never a token VALUE.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let config = Config {
            workspace_root,
            state_root,
            antigravity_path: std::path::PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };
        let mode = InvocationMode::Start {
            resolved_prompt: "policy probe".to_string(),
        };

        // claude job: the written policy lists the env NAME.
        let mut meta = test_meta_overrides();
        meta.engine = Some("claude-code".to_string());
        meta.job_id = "clj71claude".to_string();
        build_command(&config, &meta, &mode, false).expect("claude job builds");
        let claude_policy_path =
            JobMetadata::log_dir(&config.state_root).join(format!("{}.policy.json", meta.job_id));
        let claude_json = fs::read_to_string(&claude_policy_path).unwrap();
        assert!(
            claude_json.contains(crate::sandbox::CLAUDE_OAUTH_TOKEN_ENV),
            "the claude job policy must allow CLAUDE_CODE_OAUTH_TOKEN: {claude_json}"
        );
        assert!(
            !claude_json.contains("oat01-fake-token-value"),
            "the policy file must never carry a token value: {claude_json}"
        );

        // antigravity job (no engine): the default allowlist is kept.
        let mut meta = test_meta_overrides();
        meta.job_id = "clj71antigravity".to_string();
        build_command(&config, &meta, &mode, false).expect("antigravity job builds");
        let antigravity_policy_path =
            JobMetadata::log_dir(&config.state_root).join(format!("{}.policy.json", meta.job_id));
        let antigravity_json = fs::read_to_string(&antigravity_policy_path).unwrap();
        assert!(
            !antigravity_json.contains(crate::sandbox::CLAUDE_OAUTH_TOKEN_ENV),
            "the antigravity job policy must NOT allow CLAUDE_CODE_OAUTH_TOKEN: {antigravity_json}"
        );
    }

    #[test]
    fn test_sandboxed_sets_home_to_the_home_of_the_job() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let sbx_home = tmp.path().join("sbx-home");
        let config = Config {
            workspace_root,
            state_root,
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: sbx_home.clone(),
            ..Default::default()
        };
        let mut meta = test_meta_overrides();
        meta.engine = Some("opencode".to_string());
        meta.job_id = "sbxhome01".to_string();
        let mode = InvocationMode::Start {
            resolved_prompt: "home probe".to_string(),
        };
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("opencode job builds");
        let home_env = cmd
            .get_envs()
            .find(|(k, _)| *k == "HOME")
            .and_then(|(_, v)| v);
        let own = crate::core::run_home::job_home(&config.state_root, "sbxhome01");
        assert_eq!(home_env, Some(own.as_os_str()));
        assert!(own.is_dir());
    }

    #[test]
    #[cfg(feature = "a2a")]
    fn test_sandboxed_grants_and_exports_the_per_run_delivery_socket() {
        // The delivery socket is bound for a run id in a temp state root; the
        // sandbox policy must grant its directory read-only (same path inside
        // and outside the sandbox), the command must export the socket path,
        // and the directory must be gone once the run's socket goes away.
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };

        let mut meta = test_meta_overrides();
        meta.engine = Some("opencode".to_string());
        meta.job_id = "delsock01".to_string();
        let mode = InvocationMode::Start {
            resolved_prompt: "delivery socket probe".to_string(),
        };

        let sock = crate::core::a2a::delivery_sock::DeliverySocket::bind(
            &state_root,
            &meta.job_id,
            None,
            String::new(),
            None,
        )
        .expect("bind the per-run delivery socket");
        let sock_dir =
            crate::core::a2a::delivery_sock::delivery_dir_path(&state_root, &meta.job_id);
        assert!(sock_dir.is_dir(), "the bound socket directory exists");
        let sock_path =
            crate::core::a2a::delivery_sock::delivery_socket_path(&state_root, &meta.job_id);
        assert!(sock_path.exists(), "the bound socket file exists");

        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("opencode job builds");
        // The sandbox policy file lists the socket directory read-only.
        let policy_path =
            JobMetadata::log_dir(&state_root).join(format!("{}.policy.json", meta.job_id));
        let policy_json = fs::read_to_string(&policy_path).unwrap();
        assert!(
            policy_json.contains(&sock_dir.to_string_lossy().to_string()),
            "the policy must grant the delivery-socket directory read-only: {policy_json}"
        );
        // The command exports the same socket path as KUBEADP_A2A_LOCAL_SOCKET.
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::a2a::delivery_sock::SOCKET_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(sock_path.as_os_str()),
            "KUBEADP_A2A_LOCAL_SOCKET is the per-run socket path"
        );

        drop(sock);
        assert!(
            !sock_dir.exists(),
            "the per-run socket directory is removed after the run"
        );
    }

    #[test]
    fn test_sandboxed_grants_and_exports_the_per_run_access_directory() {
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = tempdir().unwrap();
        std::env::set_var("KUBEADP_ACCESS_ROOT", tmp.path().join("runtime"));
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };
        let mut meta = test_meta_overrides();
        meta.engine = Some("opencode".to_string());
        meta.job_id = "accdir01".to_string();
        let mode = InvocationMode::Start {
            resolved_prompt: "access directory probe".to_string(),
        };

        // Without a marker (no credentials delivered to the run) there is
        // neither a grant nor a token env var.
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("opencode job builds");
        assert!(
            cmd.get_envs()
                .find(|(k, _)| *k == crate::core::access_token::KUBECONFIG_ENV)
                .is_none(),
            "a run without access gets no KUBECONFIG"
        );
        assert!(
            cmd.get_envs()
                .find(|(k, _)| *k == crate::core::access_token::SERVER_TOKEN_ENV)
                .is_none(),
            "a run without credentials gets no KUBEADP_TOKEN_FILE"
        );

        // With the marker the policy grants the DIRECTORY read-only and the
        // command exports KUBECONFIG pointing at the kubeconfig inside it.
        crate::core::access_token::install_job(
            &state_root,
            &meta.job_id,
            &crate::core::access_token::AccessTokenPayload {
                token: "eyJhbGciOiJSUzI1NiJ9.run-token.sig".to_string(),
                server_token: "eyJhbGciOiJSUzI1NiJ9.run-server-token.sig".to_string(),
                expires_at: "2026-12-24T12:00:00Z".to_string(),
                server: "https://kubernetes.default.svc.cluster.local".to_string(),
                ca: String::new(),
                namespace: "team-a".to_string(),
            },
        )
        .unwrap();
        let access_dir = crate::core::access_token::job_access_dir(&meta.job_id).unwrap();
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("opencode job builds");
        let policy_path =
            JobMetadata::log_dir(&state_root).join(format!("{}.policy.json", meta.job_id));
        let policy_json = fs::read_to_string(&policy_path).unwrap();
        assert!(
            policy_json.contains(&access_dir.to_string_lossy().to_string()),
            "the policy must grant the access directory read-only: {policy_json}"
        );
        assert!(
            policy_json.contains(crate::core::access_token::KUBECONFIG_ENV),
            "the policy env allow list carries KUBECONFIG: {policy_json}"
        );
        assert!(
            policy_json.contains(crate::core::access_token::SERVER_TOKEN_ENV),
            "the policy env allow list carries KUBEADP_TOKEN_FILE: {policy_json}"
        );
        assert!(
            !policy_json.contains("run-token"),
            "the token never appears in the policy file: {policy_json}"
        );
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::KUBECONFIG_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::KUBECONFIG_FILE)
                    .as_os_str()
            ),
            "KUBECONFIG is the kubeconfig inside the access directory"
        );
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::SERVER_TOKEN_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::SERVER_TOKEN_FILE)
                    .as_os_str()
            ),
            "KUBEADP_TOKEN_FILE is the server token inside the access directory"
        );
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }

    #[test]
    fn test_sandboxed_server_token_only_run_gets_no_kubeconfig() {
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = tempdir().unwrap();
        std::env::set_var("KUBEADP_ACCESS_ROOT", tmp.path().join("runtime"));
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };
        let mut meta = test_meta_overrides();
        meta.engine = Some("opencode".to_string());
        meta.job_id = "srconly1".to_string();
        let mode = InvocationMode::Start {
            resolved_prompt: "server token probe".to_string(),
        };
        // A run whose spec.access is not granted gets the server token only:
        // KUBEADP_TOKEN_FILE is exported, KUBECONFIG is not.
        crate::core::access_token::install_job(
            &state_root,
            &meta.job_id,
            &crate::core::access_token::AccessTokenPayload {
                token: String::new(),
                server_token: "eyJhbGciOiJSUzI1NiJ9.srconly.sig".to_string(),
                expires_at: "2026-12-24T12:00:00Z".to_string(),
                server: "https://kubernetes.default.svc.cluster.local".to_string(),
                ca: String::new(),
                namespace: "team-a".to_string(),
            },
        )
        .unwrap();
        let access_dir = crate::core::access_token::job_access_dir(&meta.job_id).unwrap();
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("opencode job builds");
        assert!(
            cmd.get_envs()
                .find(|(k, _)| *k == crate::core::access_token::KUBECONFIG_ENV)
                .is_none(),
            "a server-token-only run gets no KUBECONFIG"
        );
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::SERVER_TOKEN_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::SERVER_TOKEN_FILE)
                    .as_os_str()
            ),
            "KUBEADP_TOKEN_FILE is the server token inside the access directory"
        );
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }

    #[test]
    fn test_sandboxed_access_entitlement_survives_an_empty_directory() {
        // A pod restart wipes the access directory on the tmpfs while the
        // marker (state root) survives and the operator re-delivers the
        // token a few seconds later. The run's environment must be complete
        // from the first start: it follows the entitlement, not the files.
        let _guard = crate::core::access_token::lock_access_root_env();
        let tmp = tempdir().unwrap();
        std::env::set_var("KUBEADP_ACCESS_ROOT", tmp.path().join("runtime"));
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();
        let config = Config {
            workspace_root,
            state_root: state_root.clone(),
            opencode_path: std::path::PathBuf::from("opencode"),
            sandbox_home: tmp.path().join("sbx-home"),
            ..Default::default()
        };
        let mut meta = test_meta_overrides();
        meta.engine = Some("opencode".to_string());
        meta.job_id = "restart1".to_string();
        let mode = InvocationMode::Start {
            resolved_prompt: "restart probe".to_string(),
        };
        let payload = crate::core::access_token::AccessTokenPayload {
            token: "eyJhbGciOiJSUzI1NiJ9.run-token.sig".to_string(),
            server_token: "eyJhbGciOiJSUzI1NiJ9.run-server-token.sig".to_string(),
            expires_at: "2026-12-24T12:00:00Z".to_string(),
            server: "https://kubernetes.default.svc.cluster.local".to_string(),
            ca: String::new(),
            namespace: "team-a".to_string(),
        };
        crate::core::access_token::install_job(&state_root, &meta.job_id, &payload).unwrap();
        // The pod rolls: the tmpfs directory is gone, the marker remains.
        fs::remove_dir_all(crate::core::access_token::job_access_dir(&meta.job_id).unwrap())
            .unwrap();
        let access = crate::core::access_token::prepare_job_access(&state_root, &meta.job_id)
            .expect("the marker survives the restart");
        assert!(access.k8s_entitled);
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("job builds");
        let access_dir = access.dir;
        let policy_path =
            JobMetadata::log_dir(&state_root).join(format!("{}.policy.json", meta.job_id));
        let policy_json = fs::read_to_string(&policy_path).unwrap();
        assert!(
            policy_json.contains(crate::core::access_token::KUBECONFIG_ENV),
            "the entitlement allows KUBECONFIG before the file exists: {policy_json}"
        );
        assert!(
            policy_json.contains(crate::core::access_token::SERVER_TOKEN_ENV),
            "the entitlement allows KUBEADP_TOKEN_FILE before the file exists: {policy_json}"
        );
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::SERVER_TOKEN_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::SERVER_TOKEN_FILE)
                    .as_os_str()
            ),
            "KUBEADP_TOKEN_FILE is exported although the file has not arrived"
        );
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::KUBECONFIG_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::KUBECONFIG_FILE)
                    .as_os_str()
            ),
            "KUBECONFIG is exported although the file has not arrived"
        );
        // The operator re-delivers: the run keeps the same environment.
        crate::core::access_token::install_job(&state_root, &meta.job_id, &payload).unwrap();
        let (cmd, _, _) = build_command(&config, &meta, &mode, false).expect("job builds again");
        let env = cmd
            .get_envs()
            .find(|(k, _)| *k == crate::core::access_token::SERVER_TOKEN_ENV)
            .and_then(|(_, v)| v);
        assert_eq!(
            env,
            Some(
                access_dir
                    .join(crate::core::access_token::SERVER_TOKEN_FILE)
                    .as_os_str()
            ),
            "the re-delivered token does not change the run's environment"
        );
        std::env::remove_var("KUBEADP_ACCESS_ROOT");
    }

    #[test]
    fn test_exact_launch_plan_antigravity_start_and_resume() {
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        let registry = EngineRegistry::with_builtin(&config);
        let mut meta = test_meta_overrides();
        meta.job_id = "test-job-antigravity".to_string();
        meta.mode = "accept-edits".to_string();
        meta.engine = Some("antigravity".to_string());

        let engine = registry.for_job(&meta).expect("engine for antigravity");

        // Start turn: the prompt travels as the framed first stdin line, never
        // on the command line (antigravity takes an empty --print placeholder +
        // --input-format stream-json).
        let start_turn = TurnInput::Start {
            prompt: "Test prompt [agent-run ref test-job-antigravity#0]",
            live: false,
        };
        let plan = engine.job_command(&meta, start_turn).expect("start plan");
        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/antigravity"));
        assert!(!plan.pty);
        assert!(plan
            .args
            .contains(&"--dangerously-skip-permissions".to_string()));
        assert!(plan.args.contains(&"--mode".to_string()));
        assert!(plan.args.contains(&"accept-edits".to_string()));
        assert!(plan.args.contains(&"--output-format".to_string()));
        assert!(plan.args.contains(&"stream-json".to_string()));
        assert!(plan.args.contains(&"--print".to_string()));
        assert!(plan.args.contains(&"--input-format".to_string()));
        // No prompt on argv: no -p and no element carrying the prompt text.
        assert!(!plan.args.contains(&"-p".to_string()));
        assert!(!plan.args.iter().any(|a| a.contains("Test prompt")));
        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("first line present");
                assert!(line.contains("Test prompt [agent-run ref test-job-antigravity#0]"));
                assert!(
                    line.ends_with('\n'),
                    "antigravity prompt line must end with newline"
                );
            }
            _ => panic!("antigravity must use StdinMode::Pipe for the start turn"),
        }

        // Resume turn: same stdin delivery, plus the conversation id on argv.
        let resume_turn = TurnInput::Resume {
            prompt: "Next turn [agent-run ref test-job-antigravity#1]",
            conversation: Some("conv-1234"),
            live: false,
            synthetic: false,
        };
        let plan_resume = engine.job_command(&meta, resume_turn).expect("resume plan");
        assert_eq!(
            plan_resume.program,
            PathBuf::from("/usr/local/bin/antigravity")
        );
        assert!(plan_resume.args.contains(&"--conversation".to_string()));
        assert!(plan_resume.args.contains(&"conv-1234".to_string()));
        assert!(plan_resume.args.contains(&"--print".to_string()));
        assert!(plan_resume.args.contains(&"--input-format".to_string()));
        assert!(!plan_resume.args.contains(&"-p".to_string()));
        assert!(!plan_resume.args.iter().any(|a| a.contains("Next turn")));
        match &plan_resume.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("first line present");
                assert!(line.contains("Next turn [agent-run ref test-job-antigravity#1]"));
                assert!(line.ends_with('\n'));
            }
            _ => panic!("antigravity must use StdinMode::Pipe for the resume turn"),
        }
    }

    #[test]
    fn test_exact_launch_plan_claude_start_and_resume() {
        let config = Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        let registry = EngineRegistry::with_builtin(&config);
        let mut meta = test_meta_overrides();
        meta.job_id = "test-job-claude".to_string();
        meta.mode = "normal".to_string();
        meta.engine = Some("claude-code".to_string());

        let engine = registry.for_job(&meta).expect("engine for claude");

        // Start turn
        let start_turn = TurnInput::Start {
            prompt: "Hello claude",
            live: false,
        };
        let plan = engine.job_command(&meta, start_turn).expect("start plan");
        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/claude"));
        assert!(plan.args.contains(&"--input-format".to_string()));
        assert!(plan.args.contains(&"stream-json".to_string()));
        assert!(plan.args.contains(&"--output-format".to_string()));
        assert!(plan.args.contains(&"stream-json".to_string()));
        assert!(plan.args.contains(&"--verbose".to_string()));

        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("first line present");
                assert!(line.contains("Hello claude"));
                assert!(
                    line.ends_with('\n'),
                    "claude prompt line must end with newline"
                );
            }
            _ => panic!("claude must use StdinMode::Pipe"),
        }

        // Resume turn
        let resume_turn = TurnInput::Resume {
            prompt: "Continue work",
            conversation: Some("sess-9876"),
            live: false,
            synthetic: false,
        };
        let plan_resume = engine.job_command(&meta, resume_turn).expect("resume plan");
        assert_eq!(plan_resume.program, PathBuf::from("/usr/local/bin/claude"));
        assert!(plan_resume.args.contains(&"--resume".to_string()));
        assert!(plan_resume.args.contains(&"sess-9876".to_string()));
        match &plan_resume.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("first line present");
                assert!(line.contains("Continue work"));
                assert!(
                    line.ends_with('\n'),
                    "claude resume prompt line must end with newline"
                );
            }
            _ => panic!("claude resume must use StdinMode::Pipe"),
        }
    }

    #[test]
    fn test_claude_job_command_preserves_prompt_with_fake_markers_and_cwd() {
        let config = Config {
            claude_code_path: PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        let registry = EngineRegistry::with_builtin(&config);
        let mut meta = test_meta_overrides();
        meta.job_id = "test-job-markers".to_string();
        meta.engine = Some("claude-code".to_string());
        meta.worktree_path = PathBuf::from("/workspace/test-wt");

        let engine = registry.for_job(&meta).expect("engine for claude");

        let turn = TurnInput::Start {
            prompt: "FAKE_FAIL FAKE_WRITE=result.txt claude prompt",
            live: false,
        };
        let plan = engine.job_command(&meta, turn).expect("plan");

        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("first line");
                assert!(line.contains("FAKE_FAIL"));
                assert!(line.contains("FAKE_WRITE=result.txt"));
                assert!(line.ends_with('\n'));
            }
            _ => panic!("expected StdinMode::Pipe"),
        }

        // Verify sandboxed execution plan wraps with worktree path preserved
        let (cmd, policy_path, _) = sandboxed(plan, &config, &meta).expect("sandboxed command");
        assert_eq!(cmd.get_current_dir(), None); // Command current_dir is applied on spawn_cmd in run_internal_runner
        assert!(policy_path.to_string_lossy().contains("test-job-markers"));
    }
}

#[cfg(test)]
mod hindsight_dedup_tests {
    use super::*;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use tempfile::TempDir;

    #[test]
    fn test_run_then_retry_retains_only_new_turns_for_both_settings() {
        for (idx, per_turn_sync) in [true, false].iter().enumerate() {
            let dir = TempDir::new().unwrap();
            let state_root = dir.path().join("state");

            let (mock, url) = HindsightMock::start();
            mock.add_rule(
                "POST",
                "/v1/default/banks/bank-a/memories",
                MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
            );

            let config = Config {
                state_root: state_root.clone(),
                hindsight_url: Some(url),
                ..Default::default()
            };

            let job_id = format!("job-dedup-{}", idx);
            let job_log = dir.path().join("job.log");

            let turn1 = "TURN_1_OUTPUT\n";
            retain_new_job_transcript(
                &config,
                &job_id,
                "proj",
                "bank-a",
                turn1,
                &job_log,
                None,
                *per_turn_sync,
            );

            let turn1_and_2 = "TURN_1_OUTPUT\nTURN_2_OUTPUT\n";
            retain_new_job_transcript(
                &config,
                &job_id,
                "proj",
                "bank-a",
                turn1_and_2,
                &job_log,
                None,
                *per_turn_sync,
            );

            let reqs = mock.recorded();
            assert_eq!(reqs.len(), 2);
            let b0: serde_json::Value = serde_json::from_str(&reqs[0].body).unwrap();
            let b1: serde_json::Value = serde_json::from_str(&reqs[1].body).unwrap();
            let doc0 = b0["items"][0]["document_id"].as_str().unwrap();
            let doc1 = b1["items"][0]["document_id"].as_str().unwrap();
            let content0 = b0["items"][0]["content"].as_str().unwrap();
            let content1 = b1["items"][0]["content"].as_str().unwrap();
            assert!(doc0.contains(&format!("{}:turn:0:", job_id)));
            assert!(content0.contains("TURN_1_OUTPUT"));
            assert!(doc1.contains(&format!("{}:turn:{}:", job_id, turn1.len())));
            assert!(content1.contains("TURN_2_OUTPUT"));
            assert!(!content1.contains("TURN_1_OUTPUT"));
        }
    }
}

#[cfg(test)]
mod wiped_state_and_shutdown_tests {
    use super::*;
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use crate::core::hindsight_queue::flush_retain_queue_bounded;
    use crate::core::runner::tests::test_meta_overrides;
    use std::time::Duration as StdDuration;
    use tempfile::TempDir;

    #[test]
    fn test_wiped_state_then_retry_produces_same_document_ids() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        let config = Config {
            state_root: state_root.clone(),
            hindsight_url: Some(url),
            ..Default::default()
        };
        let job_log = dir.path().join("job.log");

        retain_new_job_transcript(
            &config,
            "job-wipe",
            "proj",
            "bank-a",
            "SAME_TURN_CONTENT\n",
            &job_log,
            None,
            true,
        );

        // Wipe state directory (simulating non-persistent Agent pod restart)
        std::fs::remove_dir_all(&state_root).unwrap();

        retain_new_job_transcript(
            &config,
            "job-wipe",
            "proj",
            "bank-a",
            "SAME_TURN_CONTENT\n",
            &job_log,
            None,
            true,
        );

        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 2);
        let b0: serde_json::Value = serde_json::from_str(&reqs[0].body).unwrap();
        let b1: serde_json::Value = serde_json::from_str(&reqs[1].body).unwrap();
        assert_eq!(b0["items"][0]["document_id"], b1["items"][0]["document_id"]);
    }

    #[test]
    fn test_retain_job_memory_saves_one_document_per_job() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        let config = Config {
            state_root: state_root.clone(),
            hindsight_url: Some(url),
            ..Default::default()
        };
        let worktree = dir.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let log_path = dir.path().join("job.log");
        let log = concat!(
            "[hindsight] start\n",
            r#"{"type":"text","part":{"type":"text","text":"the final answer"}}"#,
            "\n",
            r#"{"type":"step_finish","part":{"type":"step-finish","reason":"stop"}}"#,
            "\n",
        );

        let mut meta = test_meta_overrides();
        meta.job_id = "job-retain".to_string();
        meta.project = "proj".to_string();
        meta.prompt = "task text here".to_string();
        meta.engine = Some("opencode".to_string());
        meta.branch = "main".to_string();
        meta.worktree_path = worktree;
        meta.hindsight_bank = Some("bank-a".to_string());

        let prior_agent = std::env::var("KUBEADP_AGENT_NAME").ok();
        std::env::set_var("KUBEADP_AGENT_NAME", "agent-x");
        retain_job_memory(
            &config,
            &meta,
            &crate::core::job::JobStatus::Done,
            "bank-a",
            log,
            &log_path,
            None,
        );
        match prior_agent {
            Some(v) => std::env::set_var("KUBEADP_AGENT_NAME", v),
            None => std::env::remove_var("KUBEADP_AGENT_NAME"),
        }

        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 1);
        let b: serde_json::Value = serde_json::from_str(&reqs[0].body).unwrap();
        assert_eq!(b["items"][0]["document_id"], "job-retain");
        assert_eq!(
            b["items"][0]["tags"],
            serde_json::json!(["proj", "agent-x", "job"])
        );
        let content = b["items"][0]["content"].as_str().unwrap();
        assert!(content.contains("Task:"));
        assert!(content.contains("Result:\nthe final answer"), "{content}");
        assert!(content.contains("Status:"));
        let context = b["items"][0]["context"].as_str().unwrap();
        assert!(context.contains("project: proj"));
        assert!(context.contains("engine: opencode"));
    }

    #[test]
    fn test_retry_replaces_job_document() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        let config = Config {
            state_root: state_root.clone(),
            hindsight_url: Some(url),
            ..Default::default()
        };
        let worktree = dir.path().join("wt");
        std::fs::create_dir_all(&worktree).unwrap();
        let log_path = dir.path().join("job.log");

        let mut meta = test_meta_overrides();
        meta.job_id = "job-retry".to_string();
        meta.project = "proj".to_string();
        meta.prompt = "task".to_string();
        meta.resolved_prompt = "task".to_string();
        meta.branch = "main".to_string();
        meta.worktree_path = worktree;

        retain_job_memory(
            &config,
            &meta,
            &crate::core::job::JobStatus::Done,
            "bank-a",
            "task\nassistant: answer v1",
            &log_path,
            None,
        );
        meta.retry_prompt = Some("and now the tests".to_string());
        retain_job_memory(
            &config,
            &meta,
            &crate::core::job::JobStatus::Done,
            "bank-a",
            "task\nassistant: answer v2",
            &log_path,
            None,
        );

        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 2, "each finalize sends its own document save");
        let b0: serde_json::Value = serde_json::from_str(&reqs[0].body).unwrap();
        let b1: serde_json::Value = serde_json::from_str(&reqs[1].body).unwrap();
        assert_eq!(b0["items"][0]["document_id"], b1["items"][0]["document_id"]);
        assert_eq!(b0["items"][0]["document_id"], "job-retry");
        let first = b0["items"][0]["content"].as_str().unwrap();
        assert!(!first.contains("Follow-up:"), "{first}");
        let second = b1["items"][0]["content"].as_str().unwrap();
        assert!(
            second.contains("Task:\ntask\n\nFollow-up:\nand now the tests"),
            "{second}"
        );
    }

    #[test]
    fn test_shutdown_flush_drains_queue_within_bound() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );

        let mut q = HindsightRetainQueue::load(&state_root).unwrap();
        q.enqueue_turn("s-shut", 1, "bank-a", None, "f1", "c1")
            .unwrap();

        let exec = HttpRetainExecutor {
            url: Some(&url),
            api_key: None,
            config: None,
            job_proxy: None,
        };
        let report =
            flush_retain_queue_bounded(&state_root, &exec, StdDuration::from_secs(2)).unwrap();
        assert_eq!(report.sent, 1);
        assert_eq!(report.remaining, 0);
    }

    #[test]
    fn test_sandboxed_isolates_per_job_xdg_data_dir_and_sets_env() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let sandbox_home = dir.path().join("sandbox-home");
        std::fs::create_dir_all(&sandbox_home).unwrap();
        let wt_a = dir.path().join("wt-a");
        let wt_b = dir.path().join("wt-b");
        std::fs::create_dir_all(&wt_a).unwrap();
        std::fs::create_dir_all(&wt_b).unwrap();

        let config = Config {
            state_root: state_root.clone(),
            sandbox_home: sandbox_home.clone(),
            ..Default::default()
        };

        let make_meta = |job_id: &str, wt: &std::path::Path| {
            let mut m = super::tests::test_meta_overrides();
            m.job_id = job_id.to_string();
            m.worktree_path = wt.to_path_buf();
            m.engine = Some("opencode".to_string());
            m
        };
        let make_plan = || crate::engine::LaunchPlan {
            program: std::path::PathBuf::from("opencode"),
            args: vec!["run".to_string()],
            env: vec![],
            stdin: crate::engine::StdinMode::Null,
            pty: false,
        };

        let meta_a = make_meta("job-a", &wt_a);
        let meta_b = make_meta("job-b", &wt_b);
        let (cmd_a, policy_path_a, _) = sandboxed(make_plan(), &config, &meta_a).unwrap();
        let (_cmd_b, policy_path_b, _) = sandboxed(make_plan(), &config, &meta_b).unwrap();

        let policy_a: crate::sandbox::SandboxPolicy =
            serde_json::from_str(&std::fs::read_to_string(&policy_path_a).unwrap()).unwrap();
        let policy_b: crate::sandbox::SandboxPolicy =
            serde_json::from_str(&std::fs::read_to_string(&policy_path_b).unwrap()).unwrap();

        let data_root = crate::core::job_data::job_data_root(&state_root);
        let xdg_a = crate::core::job_data::PerJobXdgDirs::for_job(&state_root, "job-a");
        let xdg_b = crate::core::job_data::PerJobXdgDirs::for_job(&state_root, "job-b");

        assert!(policy_a.hide.contains(&data_root));
        assert!(policy_a.rw.contains(&xdg_a.root));
        assert!(!policy_a.rw.contains(&xdg_b.root));
        assert!(!policy_a.ro.contains(&xdg_b.root));
        assert!(!policy_a.ro.contains(&data_root));
        assert!(!policy_a.shared_rw.contains(&xdg_b.root));
        assert!(!policy_a.shared_rw.contains(&data_root));
        assert!(policy_b.rw.contains(&xdg_b.root));
        assert!(!policy_b.rw.contains(&xdg_a.root));

        let envs: std::collections::HashMap<_, _> = cmd_a
            .get_envs()
            .filter_map(|(k, v)| Some((k.to_str()?.to_string(), v?.to_str()?.to_string())))
            .collect();
        assert_eq!(
            envs.get("HOME").map(String::as_str),
            crate::core::run_home::job_home(&state_root, "job-a").to_str()
        );
        assert!(!policy_a.shared_rw.contains(&sandbox_home));
        assert!(!policy_a.rw.contains(&sandbox_home));
        assert_eq!(
            envs.get("XDG_DATA_HOME").map(String::as_str),
            Some(xdg_a.data.to_str().unwrap())
        );
        assert_eq!(
            envs.get("XDG_STATE_HOME").map(String::as_str),
            Some(xdg_a.state.to_str().unwrap())
        );
        assert_eq!(
            envs.get("XDG_CACHE_HOME").map(String::as_str),
            Some(xdg_a.cache.to_str().unwrap())
        );
    }

    #[test]
    fn test_sandboxed_policy_tag_writes_a_separate_policy_file() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");
        let sandbox_home = dir.path().join("sandbox-home");
        std::fs::create_dir_all(&sandbox_home).unwrap();
        let wt = dir.path().join("wt");
        std::fs::create_dir_all(&wt).unwrap();
        let config = Config {
            state_root: state_root.clone(),
            sandbox_home: sandbox_home.clone(),
            ..Default::default()
        };
        let meta = {
            let mut m = super::tests::test_meta_overrides();
            m.job_id = "job-compact".to_string();
            m.worktree_path = wt.clone();
            m.engine = Some("opencode".to_string());
            m
        };
        let make_plan = || crate::engine::LaunchPlan {
            program: std::path::PathBuf::from("opencode"),
            args: vec![],
            env: vec![],
            stdin: crate::engine::StdinMode::Null,
            pty: false,
        };

        // The job's own launch writes <id>.policy.json.
        let (job_cmd, job_policy, _) = sandboxed(make_plan(), &config, &meta).unwrap();
        let job_policy_name = job_policy
            .file_name()
            .unwrap()
            .to_string_lossy()
            .into_owned();
        assert_eq!(job_policy_name, "job-compact.policy.json");
        let job_policy_bytes = std::fs::read(&job_policy).unwrap();

        // A compaction child must NOT reuse (and thereby later delete) the job's
        // policy file: it writes its own <id>.<tag>.policy.json.
        let (compact_cmd, compact_policy, _) =
            sandboxed_with_policy_tag(make_plan(), &config, &meta, Some("compact")).unwrap();
        let compact_policy_name = compact_policy
            .file_name()
            .unwrap()
            .to_string_lossy()
            .into_owned();
        assert_eq!(compact_policy_name, "job-compact.compact.policy.json");
        assert_ne!(compact_policy, job_policy);

        // Only the job itself receives messages.
        #[cfg(feature = "a2a")]
        for (cmd, receives) in [(&job_cmd, true), (&compact_cmd, false)] {
            for name in [
                crate::core::a2a::inbox::INBOX_ENV,
                crate::core::a2a::delivery_sock::SOCKET_ENV,
            ] {
                let set = cmd.get_envs().any(|(k, v)| k == name && v.is_some());
                assert_eq!(set, receives, "{name}");
            }
        }
        #[cfg(not(feature = "a2a"))]
        let _ = (&job_cmd, &compact_cmd);

        // Deleting the compaction child's policy file leaves the job's intact.
        let _ = std::fs::remove_file(&compact_policy);
        assert!(std::fs::read(&job_policy).unwrap() == job_policy_bytes);
    }

    #[test]
    fn a_read_only_run_cannot_write_its_worktree() {
        let dir = tempfile::tempdir().unwrap();
        let wt = dir.path().join("wt");
        let config = Config {
            state_root: dir.path().join("state"),
            sandbox_home: dir.path().join("sandbox-home"),
            ..Default::default()
        };
        for path in [&wt, &config.state_root, &config.sandbox_home] {
            std::fs::create_dir_all(path).unwrap();
        }
        for read_only in [false, true] {
            let mut meta = super::tests::test_meta_overrides();
            meta.job_id = format!("job-read-only-{read_only}");
            meta.worktree_path = wt.clone();
            meta.engine = Some("opencode".to_string());
            meta.read_only = read_only;
            let plan = crate::engine::LaunchPlan {
                program: std::path::PathBuf::from("opencode"),
                args: vec![],
                env: vec![],
                stdin: crate::engine::StdinMode::Null,
                pty: false,
            };
            let (_, policy, _) = sandboxed(plan, &config, &meta).unwrap();
            let policy: crate::sandbox::SandboxPolicy =
                serde_json::from_slice(&std::fs::read(&policy).unwrap()).unwrap();
            assert_eq!(policy.rw.contains(&wt), !read_only, "rw: {:?}", policy.rw);
            assert_eq!(policy.ro.contains(&wt), read_only, "ro: {:?}", policy.ro);
            // Its own data directory stays writable, the engine needs it.
            assert!(!policy.rw.is_empty());
        }
    }
}
