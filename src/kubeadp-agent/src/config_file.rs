//! TOML configuration file support for the kubeadp-agent roles.
//!
//! Both long-lived roles of the `kubeadp-agent` binary (orchestrator and
//! worker) -- and the thin `agent-orchestrate` / `agent-run-api` wrappers --
//! can be configured from a single TOML file that maps 1:1 onto the
//! environment variables the code already reads. The pattern mirrors
//! `info-hub-mcp`'s `src/config.rs` (`config_file_map`, `parse_config_toml`,
//! `var_for_section_key`).
//!
//! ## File resolution
//!
//! - `KUBEADP_CONFIG_FILE` (env) selects the file; an empty value is an
//!   error.
//! - When unset, `/etc/kubeadp-agent/config.toml` is used only if it exists.
//! - An absent file means environment-only configuration (no error).
//!
//! ## Sections and keys
//!
//! The file has several sections -- `[common]`, `[orchestrator]`, `[worker]`,
//! `[quota]` and `[compaction]`.
//! Every key maps 1:1 to an environment variable the code ALREADY reads.
//! Keys are lower-case; a key in the wrong section, an unknown key, a
//! duplicate key or a non-scalar value is a hard error naming `section.key`.
//! Booleans are rendered `true`/`false`, numbers as decimal strings.
//!
//! Full key table (section `key` -> environment variable):
//!
//! ```text
//! [common]
//!   no_proxy                -> AGENT_RUN_NO_PROXY
//!   http_proxy              -> AGENT_RUN_HTTP_PROXY
//!   https_proxy             -> AGENT_RUN_HTTPS_PROXY
//!   api_token_file          -> KUBEADP_API_TOKEN_FILE
//!   api_allow_unauthenticated -> KUBEADP_API_ALLOW_UNAUTHENTICATED
//!   instructions_file       -> KUBEADP_INSTRUCTIONS_FILE
//!
//! [orchestrator]
//!   listen                  -> AGENT_ORCHESTRATE_LISTEN
//!   token_file              -> AGENT_ORCHESTRATE_TOKEN_FILE
//!   session_log_ring_bytes  -> AGENT_ORCHESTRATE_SESSION_LOG_RING_BYTES
//!   config                  -> AGENT_ORCHESTRATE_CONFIG
//!   workspaces              -> CLAUDE_WORKSPACES
//!   workspace_root          -> CLAUDE_WORKSPACE_ROOT
//!   remote_prefix           -> CLAUDE_REMOTE_PREFIX
//!   default_session         -> CLAUDE_DEFAULT_SESSION
//!   default_session_id      -> CLAUDE_DEFAULT_SESSION_ID
//!   session_args            -> CLAUDE_SESSION_ARGS
//!   claude_max_crashes      -> CLAUDE_MAX_CRASHES
//!
//! [worker]
//!   workspace_root          -> AGENT_RUN_WORKSPACE_ROOT
//!   jobs_dir_name           -> AGENT_RUN_JOBS_DIR_NAME
//!   antigravity_path                -> AGENT_RUN_ANTIGRAVITY_PATH
//!   claude_code_path             -> AGENT_RUN_CLAUDE_CODE_PATH
//!   opencode_path           -> AGENT_RUN_OPENCODE_PATH
//!   default_model           -> AGENT_RUN_DEFAULT_MODEL
//!   default_effort          -> AGENT_RUN_DEFAULT_EFFORT
//!   default_base_branch     -> AGENT_RUN_DEFAULT_BASE_BRANCH
//!   state_root              -> AGENT_RUN_STATE_ROOT
//!   repos_root              -> AGENT_RUN_REPOS_ROOT
//!   gc_max_age_days         -> AGENT_RUN_GC_MAX_AGE_DAYS
//!   max_parallel            -> AGENT_RUN_MAX_PARALLEL
//!   shutdown_grace_secs     -> AGENT_RUN_SHUTDOWN_GRACE
//!   launch_timeout_secs     -> AGENT_RUN_LAUNCH_TIMEOUT_SECS
//!   stall_minutes           -> AGENT_RUN_STALL_MINUTES
//!   max_runtime             -> AGENT_RUN_MAX_RUNTIME
//!   hindsight_enabled       -> AGENT_RUN_HINDSIGHT_ENABLED
//!   hindsight_tag           -> AGENT_RUN_HINDSIGHT_TAG
//!   hindsight_path          -> AGENT_RUN_HINDSIGHT_PATH
//!   hindsight_auto_recall   -> AGENT_RUN_HINDSIGHT_AUTO_RECALL
//!   hindsight_auto_retain   -> AGENT_RUN_HINDSIGHT_AUTO_RETAIN
//!   hindsight_url           -> AGENT_RUN_HINDSIGHT_URL
//!   hindsight_profile       -> AGENT_RUN_HINDSIGHT_PROFILE
//!   remote_control          -> AGENT_RUN_REMOTE_CONTROL
//!   remote_control_autostart -> AGENT_RUN_REMOTE_CONTROL_AUTOSTART
//!   remote_control_check_secs -> AGENT_RUN_REMOTE_CONTROL_CHECK_SECS
//!   default_engine          -> AGENT_RUN_DEFAULT_ENGINE
//!   api_listen              -> AGENT_RUN_API_LISTEN
//!   antigravity_mcp_source          -> AGENT_RUN_ANTIGRAVITY_MCP_SOURCE
//!   a2a_interrupt_min_secs  -> AGENT_RUN_A2A_INTERRUPT_MIN_SECS
//!   a2a_live_stdin          -> AGENT_RUN_A2A_LIVE_STDIN
//!   a2a_live_idle_secs      -> AGENT_RUN_A2A_LIVE_IDLE_SECS
//!   a2a_mcp_enabled         -> AGENT_RUN_A2A_MCP_ENABLED
//!   a2a_echo                -> AGENT_RUN_A2A_ECHO
//!   hindsight_api_key       -> (rejected: secret, set AGENT_RUN_HINDSIGHT_API_KEY from a Secret)
//!
//! [quota]
//!   mode                    -> KUBEADP_QUOTA_MODE
//!   five_hour_min_remaining_percent -> KUBEADP_QUOTA_FIVE_HOUR_MIN_REMAINING_PERCENT
//!   weekly_min_remaining_percent -> KUBEADP_QUOTA_WEEKLY_MIN_REMAINING_PERCENT
//!   weekly_pacing           -> KUBEADP_QUOTA_WEEKLY_PACING
//!   five_hour_reserve_percent -> KUBEADP_QUOTA_FIVE_HOUR_RESERVE_PERCENT
//!   weekly_reserve_percent  -> KUBEADP_QUOTA_WEEKLY_RESERVE_PERCENT
//!   five_hour_tokens        -> KUBEADP_QUOTA_FIVE_HOUR_TOKENS
//!   five_hour_cost_usd      -> KUBEADP_QUOTA_FIVE_HOUR_COST_USD
//!   weekly_tokens           -> KUBEADP_QUOTA_WEEKLY_TOKENS
//!   weekly_cost_usd         -> KUBEADP_QUOTA_WEEKLY_COST_USD
//!   account_key             -> KUBEADP_QUOTA_ACCOUNT_KEY
//!   min_refresh_interval_secs -> KUBEADP_QUOTA_MIN_REFRESH_INTERVAL_SECS
//!   stale_after_secs        -> KUBEADP_QUOTA_STALE_AFTER_SECS
//!   opencode_tap            -> KUBEADP_QUOTA_OPENCODE_TAP
//!   probe_opencode          -> KUBEADP_QUOTA_PROBE_OPENCODE
//!
//! [compaction]
//!   auto                    -> KUBEADP_COMPACTION_AUTO
//!   threshold_tokens        -> KUBEADP_COMPACTION_THRESHOLD_TOKENS
//!   keep_tokens             -> KUBEADP_COMPACTION_KEEP_TOKENS
//!   model                   -> KUBEADP_COMPACTION_MODEL
//!   instructions            -> KUBEADP_COMPACTION_INSTRUCTIONS
//!   before_retry            -> KUBEADP_COMPACTION_BEFORE_RETRY
//! ```
//!
//! ## Engine selection defaults (E1)
//!
//! The engine registry default is configured with `[worker] default_engine`
//! (jobs). `[orchestrator] default_session_engine` is the Agent's engine: the
//! operator always passes it (`AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE`) and
//! the daemon runs every session on it — there is no per-session override and
//! no silent fallback to another engine. Like every other key these are
//! lower-case scalars mapping 1:1 to environment variables.
//!
//! ## Secrets
//!
//! Secrets are never placed inline. The orchestrator bearer token accepts only
//! the `_FILE` form:
//!
//! - `[orchestrator] token_file` -> `AGENT_ORCHESTRATE_TOKEN_FILE`
//!   (the inline `AGENT_ORCHESTRATE_TOKEN` variable has no TOML key).
//! - The worker's Hindsight API key has no TOML key at all: the worker reads
//!   it from the environment variable `AGENT_RUN_HINDSIGHT_API_KEY`, which must
//!   come from a Secret, never from the ConfigMap.
//! - The shared operator API token (`[common] api_token_file` ->
//!   `KUBEADP_API_TOKEN_FILE`) likewise accepts only the `_FILE` form; an
//!   inline `[common] token` is rejected.
//!
//! A key that would put one of these secrets inline is rejected with a message
//! saying how to supply it.
//!
//! ## Precedence and application
//!
//! The environment always wins. [`apply_to_env_for_role`] sets each variable ONLY if
//! it is not already set in the process environment; call it before the role
//! starts. The role applies `[common]` plus its own section; the other
//! role's section is parsed and validated but its values are not applied, so
//! one ConfigMap can serve both roles.
//!
//! Environment-only variables (loader directives, role selection) and the
//! test-only `*_TEST_*` hooks have no TOML key. `KUBEADP_ROLE` chooses the
//! role and is never read from the file.

use std::collections::HashMap;
use std::path::Path;

/// Environment variable selecting the configuration file.
pub const CONFIG_FILE_ENV: &str = "KUBEADP_CONFIG_FILE";

/// Fallback path when `KUBEADP_CONFIG_FILE` is unset: used only if it
/// exists; an absent file means environment-only configuration.
pub const DEFAULT_CONFIG_FILE: &str = "/etc/kubeadp-agent/config.toml";

/// Resolve the file map from the process environment, following the same
/// semantics as `config_file_map` in info-hub-mcp: an explicit path must
/// exist and be read (errors are fatal), an absent file yields the empty map.
pub fn config_file_map() -> Result<HashMap<String, String>, String> {
    let path = match std::env::var(CONFIG_FILE_ENV) {
        Ok(p) if !p.trim().is_empty() => p.trim().to_string(),
        Ok(_) => return Err(format!("{CONFIG_FILE_ENV} must not be empty")),
        Err(_) => {
            if !Path::new(DEFAULT_CONFIG_FILE).exists() {
                return Ok(HashMap::new());
            }
            DEFAULT_CONFIG_FILE.to_string()
        }
    };
    if !Path::new(&path).exists() {
        // An absent configuration file is environment-only configuration.
        return Ok(HashMap::new());
    }
    let content = std::fs::read_to_string(&path)
        .map_err(|e| format!("Failed to read configuration file '{path}': {e}"))?;
    parse_config_toml(&path, &content)
}

/// Parses the TOML configuration file content into the variable map that
/// [`apply_to_env_for_role`] consumes. `path` is used only for error messages.
pub fn parse_config_toml(path: &str, content: &str) -> Result<HashMap<String, String>, String> {
    let parsed: toml::Value = toml::from_str(content).map_err(|e| {
        format!(
            "Invalid TOML in configuration file '{path}' at {}:{}: {}",
            e.span().map(|s| s.start).unwrap_or(0),
            e.span().map(|s| s.end).unwrap_or(0),
            e.message(),
        )
    })?;

    let mut vars: HashMap<String, String> = HashMap::new();
    let root = parsed.as_table().ok_or_else(|| {
        format!("Invalid configuration file '{path}': the document root must be a table")
    })?;
    for (section, value) in root {
        let table = value.as_table().ok_or_else(|| {
            format!("Invalid configuration file '{path}': section '{section}' must be a table")
        })?;
        // The `repo-sync` subcommand has its own dedicated configuration file
        // (KUBEADP_REPO_SYNC_CONFIG, see `core::reposync`); there are no env
        // variables here for this file to set, so a `[repo_sync]` section
        // must ERROR like any unknown key instead of being silently dropped.
        let section = if section == "repo_sync" {
            return Err(format!(
                "Invalid configuration file '{path}': section '[repo_sync]' is not supported here; configure the repo-sync subcommand in its own file (KUBEADP_REPO_SYNC_CONFIG)"
            ));
        } else {
            section
        };
        for (key, value) in table {
            if key.to_ascii_lowercase() != key.as_str() {
                return Err(format!(
                    "Invalid configuration file '{path}': key '{section}.{key}' must be lower-case"
                ));
            }
            if let Some(secret_var) = secret_inline_for_section_key(section, key) {
                return Err(format!(
                    "Invalid configuration file '{path}': secret '{section}.{key}' must not be set inline; supply '{secret_var}' through the environment from a Secret{}",
                    if section == "orchestrator" {
                        " or use '[orchestrator] token_file'"
                    } else {
                        ""
                    }
                ));
            }
            let resolved = match var_for_section_key(section, key) {
                Some(r) => r,
                // The removed key `quota.on_stale` is ignored with one log
                // line so existing configuration files keep working.
                None if section == "quota" && key == "on_stale" => {
                    tracing::warn!(
                        component = "config",
                        path,
                        error = "removed key quota.on_stale",
                        action = "ignored",
                        "ignoring removed key 'quota.on_stale': a stale or unreadable provider quota no longer admits starts"
                    );
                    continue;
                }
                None => {
                    return Err(format!(
                        "Invalid configuration file '{path}': unknown key '{section}.{key}'"
                    ))
                }
            };
            if vars.contains_key(&resolved) {
                return Err(format!(
                    "Invalid configuration file '{path}': duplicate key '{section}.{key}'"
                ));
            }
            let value = if section == "common" && key == "sandbox_ro_paths" {
                // sandbox_ro_paths can be a TOML Array of strings or a scalar string (colon-separated)
                parse_and_validate_sandbox_ro_paths_toml(path, section, key, value)?
            } else if section == "common" && key == "sandbox_env_allow" {
                // sandbox_env_allow can be a TOML Array of strings or a scalar string (comma-separated)
                parse_and_validate_sandbox_env_allow_toml(path, section, key, value)?
            } else {
                scalar_to_string(value).ok_or_else(|| {
                    format!(
                        "Invalid configuration file '{path}': key '{section}.{key}' must be a scalar value"
                    )
                })?
            };
            vars.insert(resolved, value);
        }
    }
    Ok(vars)
}

/// The secret environment variable a TOML `section.key` would set inline (for
/// the keys that are deliberately NOT in [`var_for_section_key`]). Returns
/// `Some(var)` for the inline spelling of a secret so the loader can reject
/// it with a `_FILE`-pointing message instead of "unknown key".
fn secret_inline_for_section_key(section: &str, key: &str) -> Option<&'static str> {
    match (section, key) {
        ("orchestrator", "token") => Some("AGENT_ORCHESTRATE_TOKEN"),
        // The operator token has no inline-TMPL key in either section: the
        // only spellings are the shared `[common] api_token_file`
        // (KUBEADP_API_TOKEN_FILE) and, for the orchestrator's legacy
        // `[orchestrator] token_file`. An inline `token` under either role
        // is rejected.
        ("common", "token") => Some("KUBEADP_API_TOKEN_FILE"),
        ("worker", "hindsight_api_key") => Some("AGENT_RUN_HINDSIGHT_API_KEY"),
        _ => None,
    }
}

/// Resolves a TOML `section.key` pair to the environment variable it stands
/// for, or `None` when the key is not a valid setting. This is the exact 1:1
/// mapping described in the module documentation; every variable the code
/// reads is listed explicitly (no prefix magic).
fn var_for_section_key(section: &str, key: &str) -> Option<String> {
    match (section, key) {
        // --- [common]: variables read by both roles (proxy settings) ---
        ("common", "no_proxy") => Some("AGENT_RUN_NO_PROXY".to_string()),
        ("common", "http_proxy") => Some("AGENT_RUN_HTTP_PROXY".to_string()),
        ("common", "https_proxy") => Some("AGENT_RUN_HTTPS_PROXY".to_string()),
        // The operator bearer token protecting the whole `/api/v1` and A2A
        // surface. It is a secret, supplied through a file (see
        // secret_inline_for_section_key); both roles read the same variable.
        ("common", "api_token_file") => Some("KUBEADP_API_TOKEN_FILE".to_string()),
        ("common", "api_allow_unauthenticated") => {
            Some("KUBEADP_API_ALLOW_UNAUTHENTICATED".to_string())
        }
        // The global instructions file (design 6.2): read by both the
        // orchestrator (sessions) and the worker (jobs) at run start.
        ("common", "instructions_file") => Some("KUBEADP_INSTRUCTIONS_FILE".to_string()),
        ("common", "sandbox_ro_paths") => Some("KUBEADP_SANDBOX_RO_PATHS".to_string()),
        ("common", "sandbox_env_allow") => Some("KUBEADP_SANDBOX_ENV_ALLOW".to_string()),

        // --- [orchestrator]: the agent-orchestrate session supervisor ---
        ("orchestrator", "listen") => Some("AGENT_ORCHESTRATE_LISTEN".to_string()),
        ("orchestrator", "token_file") => Some("AGENT_ORCHESTRATE_TOKEN_FILE".to_string()),
        ("orchestrator", "session_log_ring_bytes") => {
            Some("AGENT_ORCHESTRATE_SESSION_LOG_RING_BYTES".to_string())
        }
        ("orchestrator", "config") => Some("AGENT_ORCHESTRATE_CONFIG".to_string()),
        ("orchestrator", "workspaces") => Some("CLAUDE_WORKSPACES".to_string()),
        ("orchestrator", "workspace_root") => Some("CLAUDE_WORKSPACE_ROOT".to_string()),
        ("orchestrator", "remote_prefix") => Some("CLAUDE_REMOTE_PREFIX".to_string()),
        // The legacy session prefix: a workspace that stored transcripts or
        // state under it before the switch to the current derivation keeps
        // its old session id and remote prefix.
        ("orchestrator", "default_session") => Some("CLAUDE_DEFAULT_SESSION".to_string()),
        ("orchestrator", "default_session_id") => Some("CLAUDE_DEFAULT_SESSION_ID".to_string()),
        ("orchestrator", "session_args") => Some("CLAUDE_SESSION_ARGS".to_string()),
        ("orchestrator", "claude_max_crashes") => Some("CLAUDE_MAX_CRASHES".to_string()),
        ("orchestrator", "default_session_engine") => {
            Some("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE".to_string())
        }

        // --- [worker]: the kubeadp-agent API daemon ---
        ("worker", "workspace_root") => Some("AGENT_RUN_WORKSPACE_ROOT".to_string()),
        ("worker", "jobs_dir_name") => Some("AGENT_RUN_JOBS_DIR_NAME".to_string()),
        ("worker", "antigravity_path") => Some("AGENT_RUN_ANTIGRAVITY_PATH".to_string()),
        ("worker", "claude_code_path") => Some("AGENT_RUN_CLAUDE_CODE_PATH".to_string()),
        ("worker", "opencode_path") => Some("AGENT_RUN_OPENCODE_PATH".to_string()),
        ("worker", "default_model") => Some("AGENT_RUN_DEFAULT_MODEL".to_string()),
        ("worker", "default_effort") => Some("AGENT_RUN_DEFAULT_EFFORT".to_string()),
        ("worker", "default_base_branch") => Some("AGENT_RUN_DEFAULT_BASE_BRANCH".to_string()),
        ("worker", "state_root") => Some("AGENT_RUN_STATE_ROOT".to_string()),
        ("worker", "repos_root") => Some("AGENT_RUN_REPOS_ROOT".to_string()),
        ("worker", "gc_max_age_days") => Some("AGENT_RUN_GC_MAX_AGE_DAYS".to_string()),
        ("worker", "max_parallel") => Some("AGENT_RUN_MAX_PARALLEL".to_string()),
        ("worker", "shutdown_grace_secs") => Some("AGENT_RUN_SHUTDOWN_GRACE".to_string()),
        ("worker", "launch_timeout_secs") => Some("AGENT_RUN_LAUNCH_TIMEOUT_SECS".to_string()),
        ("worker", "stall_minutes") => Some("AGENT_RUN_STALL_MINUTES".to_string()),
        ("worker", "max_runtime") => Some("AGENT_RUN_MAX_RUNTIME".to_string()),
        ("worker", "hindsight_enabled") => Some("AGENT_RUN_HINDSIGHT_ENABLED".to_string()),
        ("worker", "hindsight_tag") => Some("AGENT_RUN_HINDSIGHT_TAG".to_string()),
        ("worker", "hindsight_path") => Some("AGENT_RUN_HINDSIGHT_PATH".to_string()),
        ("worker", "hindsight_auto_recall") => Some("AGENT_RUN_HINDSIGHT_AUTO_RECALL".to_string()),
        ("worker", "hindsight_auto_retain") => Some("AGENT_RUN_HINDSIGHT_AUTO_RETAIN".to_string()),
        ("worker", "hindsight_turn_sync") => Some("AGENT_RUN_HINDSIGHT_TURN_SYNC".to_string()),
        ("worker", "hindsight_url") => Some("AGENT_RUN_HINDSIGHT_URL".to_string()),
        ("worker", "hindsight_profile") => Some("AGENT_RUN_HINDSIGHT_PROFILE".to_string()),
        ("worker", "remote_control") => Some("AGENT_RUN_REMOTE_CONTROL".to_string()),
        ("worker", "remote_control_autostart") => {
            Some("AGENT_RUN_REMOTE_CONTROL_AUTOSTART".to_string())
        }
        ("worker", "remote_control_check_secs") => {
            Some("AGENT_RUN_REMOTE_CONTROL_CHECK_SECS".to_string())
        }
        ("worker", "default_engine") => Some("AGENT_RUN_DEFAULT_ENGINE".to_string()),
        ("worker", "api_listen") => Some("AGENT_RUN_API_LISTEN".to_string()),
        ("worker", "antigravity_mcp_source") => {
            Some("AGENT_RUN_ANTIGRAVITY_MCP_SOURCE".to_string())
        }
        ("worker", "a2a_interrupt_min_secs") => {
            Some("AGENT_RUN_A2A_INTERRUPT_MIN_SECS".to_string())
        }
        ("worker", "a2a_ack_secs") => Some("AGENT_RUN_A2A_ACK_SECS".to_string()),
        ("worker", "a2a_force_secs") => Some("AGENT_RUN_A2A_FORCE_SECS".to_string()),
        ("worker", "a2a_inbox_ttl_secs") => Some("AGENT_RUN_A2A_INBOX_TTL_SECS".to_string()),
        ("worker", "a2a_live_stdin") => Some("AGENT_RUN_A2A_LIVE_STDIN".to_string()),
        ("worker", "a2a_live_idle_secs") => Some("AGENT_RUN_A2A_LIVE_IDLE_SECS".to_string()),
        ("worker", "a2a_mcp_enabled") => Some("AGENT_RUN_A2A_MCP_ENABLED".to_string()),
        ("worker", "a2a_echo") => Some("AGENT_RUN_A2A_ECHO".to_string()),

        // --- [quota]: provider quota policy and enforcement (both roles) ---
        ("quota", "mode") => Some("KUBEADP_QUOTA_MODE".to_string()),
        ("quota", "five_hour_min_remaining_percent") => {
            Some("KUBEADP_QUOTA_FIVE_HOUR_MIN_REMAINING_PERCENT".to_string())
        }
        ("quota", "weekly_min_remaining_percent") => {
            Some("KUBEADP_QUOTA_WEEKLY_MIN_REMAINING_PERCENT".to_string())
        }
        ("quota", "weekly_pacing") => Some("KUBEADP_QUOTA_WEEKLY_PACING".to_string()),
        ("quota", "five_hour_reserve_percent") => {
            Some("KUBEADP_QUOTA_FIVE_HOUR_RESERVE_PERCENT".to_string())
        }
        ("quota", "weekly_reserve_percent") => {
            Some("KUBEADP_QUOTA_WEEKLY_RESERVE_PERCENT".to_string())
        }
        ("quota", "five_hour_tokens") => Some("KUBEADP_QUOTA_FIVE_HOUR_TOKENS".to_string()),
        ("quota", "five_hour_cost_usd") => Some("KUBEADP_QUOTA_FIVE_HOUR_COST_USD".to_string()),
        ("quota", "weekly_tokens") => Some("KUBEADP_QUOTA_WEEKLY_TOKENS".to_string()),
        ("quota", "weekly_cost_usd") => Some("KUBEADP_QUOTA_WEEKLY_COST_USD".to_string()),
        ("quota", "account_key") => Some("KUBEADP_QUOTA_ACCOUNT_KEY".to_string()),
        ("quota", "min_refresh_interval_secs") => {
            Some("KUBEADP_QUOTA_MIN_REFRESH_INTERVAL_SECS".to_string())
        }
        ("quota", "stale_after_secs") => Some("KUBEADP_QUOTA_STALE_AFTER_SECS".to_string()),
        ("quota", "opencode_tap") => Some("KUBEADP_QUOTA_OPENCODE_TAP".to_string()),
        ("quota", "probe_opencode") => Some("KUBEADP_QUOTA_PROBE_OPENCODE".to_string()),

        // --- [compaction]: conversation compaction policy (both roles) ---
        ("compaction", "auto") => Some("KUBEADP_COMPACTION_AUTO".to_string()),
        ("compaction", "threshold_tokens") => {
            Some("KUBEADP_COMPACTION_THRESHOLD_TOKENS".to_string())
        }
        ("compaction", "keep_tokens") => Some("KUBEADP_COMPACTION_KEEP_TOKENS".to_string()),
        ("compaction", "model") => Some("KUBEADP_COMPACTION_MODEL".to_string()),
        ("compaction", "instructions") => Some("KUBEADP_COMPACTION_INSTRUCTIONS".to_string()),
        ("compaction", "before_retry") => Some("KUBEADP_COMPACTION_BEFORE_RETRY".to_string()),

        _ => None,
    }
}

/// Applies the parsed TOML configuration map for the given role.
///
/// - `orchestrator`: `[common]`, `[orchestrator]`, `[quota]`, `[compaction]`,
///   plus only the `hindsight_*` keys of `[worker]`.
/// - `worker`: `[common]`, `[worker]`, `[quota]`, `[compaction]`.
/// - any other role: `[common]`.
///
/// The environment always wins.
pub fn apply_to_env_for_role(map: &HashMap<String, String>, role: &str) -> usize {
    let mut applied = 0usize;
    let mut pairs: Vec<(String, String)> = map
        .iter()
        .filter(|(var, _)| {
            let Some((section, key)) = section_and_key_for_var(var) else {
                return false;
            };
            match role {
                "orchestrator" => {
                    matches!(section, "common" | "orchestrator" | "quota" | "compaction")
                        || (section == "worker" && key.starts_with("hindsight_"))
                }
                "worker" => matches!(section, "common" | "worker" | "quota" | "compaction"),
                _ => section == "common",
            }
        })
        .map(|(k, v)| (k.clone(), v.clone()))
        .collect();
    pairs.sort();
    for (var, value) in pairs {
        if std::env::var_os(&var).is_none() {
            // SAFETY: apply_to_env_for_role runs once, before any other thread
            // of the process may exist (it is called from the binary entry
            // points before the role starts).
            unsafe {
                std::env::set_var(var, value);
            }
            applied += 1;
        }
    }
    applied
}

/// The canonical TOML `section` for a mapped variable (the inverse of
/// [`var_for_section_key`]). Returns `None` for variables without a TOML key.
fn section_and_key_for_var(var: &str) -> Option<(&'static str, String)> {
    const SECTIONS: &[&str] = &["common", "orchestrator", "worker", "quota", "compaction"];
    for &section in SECTIONS {
        for key in section_keys(section) {
            if var_for_section_key(section, key) == Some(var.to_string()) {
                return Some((section, key.to_string()));
            }
        }
    }
    None
}

/// All valid TOML keys of one section (used by the inverse mapping).
fn section_keys(section: &str) -> Vec<&'static str> {
    match section {
        "common" => vec![
            "no_proxy",
            "http_proxy",
            "https_proxy",
            "api_token_file",
            "api_allow_unauthenticated",
            "instructions_file",
            "sandbox_ro_paths",
            "sandbox_env_allow",
        ],
        "orchestrator" => vec![
            "listen",
            "token_file",
            "session_log_ring_bytes",
            "config",
            "workspaces",
            "workspace_root",
            "remote_prefix",
            "default_session",
            "default_session_id",
            "session_args",
            "claude_max_crashes",
            "default_session_engine",
        ],
        "worker" => vec![
            "workspace_root",
            "jobs_dir_name",
            "antigravity_path",
            "claude_code_path",
            "opencode_path",
            "default_model",
            "default_effort",
            "default_base_branch",
            "state_root",
            "repos_root",
            "gc_max_age_days",
            "max_parallel",
            "shutdown_grace_secs",
            "launch_timeout_secs",
            "stall_minutes",
            "max_runtime",
            "hindsight_enabled",
            "hindsight_tag",
            "hindsight_path",
            "hindsight_auto_recall",
            "hindsight_auto_retain",
            "hindsight_turn_sync",
            "hindsight_url",
            "hindsight_profile",
            "remote_control",
            "remote_control_autostart",
            "remote_control_check_secs",
            "api_listen",
            "antigravity_mcp_source",
            "default_engine",
            "a2a_interrupt_min_secs",
            "a2a_ack_secs",
            "a2a_force_secs",
            "a2a_inbox_ttl_secs",
            "a2a_live_stdin",
            "a2a_live_idle_secs",
            "a2a_mcp_enabled",
            "a2a_echo",
        ],
        "quota" => vec![
            "mode",
            "five_hour_min_remaining_percent",
            "weekly_min_remaining_percent",
            "weekly_pacing",
            "five_hour_reserve_percent",
            "weekly_reserve_percent",
            "five_hour_tokens",
            "five_hour_cost_usd",
            "weekly_tokens",
            "weekly_cost_usd",
            "account_key",
            "min_refresh_interval_secs",
            "stale_after_secs",
            "opencode_tap",
            "probe_opencode",
        ],
        "compaction" => vec![
            "auto",
            "threshold_tokens",
            "keep_tokens",
            "model",
            "instructions",
            "before_retry",
        ],
        _ => Vec::new(),
    }
}

/// Parses and validates `sandbox_ro_paths` from TOML: accepts a list of strings
/// or a single string (colon-separated). Validates that every entry is absolute,
/// non-empty, and contains no '..'. Serializes into colon-separated string for env.
fn parse_and_validate_sandbox_ro_paths_toml(
    path: &str,
    section: &str,
    key: &str,
    value: &toml::Value,
) -> Result<String, String> {
    let mut paths: Vec<String> = Vec::new();
    match value {
        toml::Value::Array(arr) => {
            for (idx, item) in arr.iter().enumerate() {
                let s = item.as_str().ok_or_else(|| {
                    format!(
                        "Invalid configuration file '{path}': key '{section}.{key}[{idx}]' must be a string path"
                    )
                })?;
                let trimmed = s.trim();
                crate::sandbox::validate_sandbox_ro_path(std::path::Path::new(trimmed))
                    .map_err(|e| format!("Invalid configuration file '{path}': {e}"))?;
                if !paths.iter().any(|p| p == trimmed) {
                    paths.push(trimmed.to_string());
                }
            }
        }
        toml::Value::String(s) => {
            let parsed = crate::sandbox::parse_sandbox_ro_paths(s)
                .map_err(|e| format!("Invalid configuration file '{path}': {e}"))?;
            for p in parsed {
                let ps = p.to_string_lossy().to_string();
                if !paths.iter().any(|existing| existing == &ps) {
                    paths.push(ps);
                }
            }
        }
        _ => {
            return Err(format!(
                "Invalid configuration file '{path}': key '{section}.{key}' must be an array of string paths or a string"
            ));
        }
    }
    Ok(paths.join(":"))
}

/// Parses and validates `sandbox_env_allow` from TOML: accepts a list of strings
/// or a single string (comma-separated). Validates that every pattern matches `[A-Za-z0-9_*]`.
/// Serializes into comma-separated string for env.
fn parse_and_validate_sandbox_env_allow_toml(
    path: &str,
    section: &str,
    key: &str,
    value: &toml::Value,
) -> Result<String, String> {
    let mut patterns: Vec<String> = Vec::new();
    match value {
        toml::Value::Array(arr) => {
            for (idx, item) in arr.iter().enumerate() {
                let s = item.as_str().ok_or_else(|| {
                    format!(
                        "Invalid configuration file '{path}': key '{section}.{key}[{idx}]' must be a string pattern"
                    )
                })?;
                let trimmed = s.trim();
                crate::sandbox::validate_sandbox_env_allow_pattern(trimmed)
                    .map_err(|e| format!("Invalid configuration file '{path}': {e}"))?;
                if !patterns.iter().any(|p| p == trimmed) {
                    patterns.push(trimmed.to_string());
                }
            }
        }
        toml::Value::String(s) => {
            let parsed = crate::sandbox::parse_sandbox_env_allow(s)
                .map_err(|e| format!("Invalid configuration file '{path}': {e}"))?;
            for p in parsed {
                if !patterns.iter().any(|existing| existing == &p) {
                    patterns.push(p);
                }
            }
        }
        _ => {
            return Err(format!(
                "Invalid configuration file '{path}': key '{section}.{key}' must be an array of string patterns or a string"
            ));
        }
    }
    Ok(patterns.join(","))
}

/// Converts a TOML scalar to the string the env-based readers parse:
/// strings, integers, floats and booleans. Arrays and tables are not
/// configuration scalars here.
fn scalar_to_string(value: &toml::Value) -> Option<String> {
    match value {
        toml::Value::String(s) => Some(s.clone()),
        toml::Value::Integer(i) => Some(i.to_string()),
        toml::Value::Float(f) => Some(f.to_string()),
        toml::Value::Boolean(b) => Some(b.to_string()),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn base_file() -> &'static str {
        r#"
[common]
http_proxy = "http://proxy.example:3128"

[worker]
max_parallel = 4
hindsight_url = "https://hindsight.example"

[orchestrator]
listen = "0.0.0.0:8002"
claude_max_crashes = 7
"#
    }

    fn parse(s: &str) -> HashMap<String, String> {
        parse_config_toml("test.toml", s).expect("valid file")
    }

    #[test]
    fn test_valid_file_maps_all_three_sections() {
        let vars = parse(base_file());
        assert_eq!(
            vars.get("AGENT_RUN_HTTP_PROXY").map(|s| s.as_str()),
            Some("http://proxy.example:3128")
        );
        assert_eq!(
            vars.get("AGENT_RUN_MAX_PARALLEL").map(|s| s.as_str()),
            Some("4")
        );
        assert_eq!(
            vars.get("AGENT_RUN_HINDSIGHT_URL").map(|s| s.as_str()),
            Some("https://hindsight.example")
        );
        assert_eq!(
            vars.get("AGENT_ORCHESTRATE_LISTEN").map(|s| s.as_str()),
            Some("0.0.0.0:8002")
        );
        assert_eq!(
            vars.get("CLAUDE_MAX_CRASHES").map(|s| s.as_str()),
            Some("7")
        );
    }

    #[test]
    fn test_scalar_rendering_bool_and_number() {
        let toml = r#"
[worker]
max_parallel = 3
hindsight_enabled = true
remote_control = false
gc_max_age_days = 14
"#;
        let vars = parse(toml);
        assert_eq!(
            vars.get("AGENT_RUN_MAX_PARALLEL").map(|s| s.as_str()),
            Some("3")
        );
        assert_eq!(
            vars.get("AGENT_RUN_HINDSIGHT_ENABLED").map(|s| s.as_str()),
            Some("true")
        );
        assert_eq!(
            vars.get("AGENT_RUN_REMOTE_CONTROL").map(|s| s.as_str()),
            Some("false")
        );
        assert_eq!(
            vars.get("AGENT_RUN_GC_MAX_AGE_DAYS").map(|s| s.as_str()),
            Some("14")
        );
    }

    #[test]
    fn test_a2a_mcp_enabled_maps_to_env() {
        let toml = r#"
[worker]
a2a_mcp_enabled = true
"#;
        let vars = parse(toml);
        assert_eq!(
            vars.get("AGENT_RUN_A2A_MCP_ENABLED").map(|s| s.as_str()),
            Some("true")
        );
        // Inverse mapping recovers it too (sound and complete over the table).
        let (section, key) = section_and_key_for_var("AGENT_RUN_A2A_MCP_ENABLED").unwrap();
        assert_eq!(section, "worker");
        assert_eq!(key, "a2a_mcp_enabled");
        assert_eq!(
            var_for_section_key("worker", "a2a_mcp_enabled").as_deref(),
            Some("AGENT_RUN_A2A_MCP_ENABLED")
        );
    }

    #[test]
    fn test_a2a_live_keys_map_to_env() {
        let toml = r#"
[worker]
a2a_live_stdin = false
a2a_live_idle_secs = 300
"#;
        let vars = parse(toml);
        assert_eq!(
            vars.get("AGENT_RUN_A2A_LIVE_STDIN").map(|s| s.as_str()),
            Some("false")
        );
        assert_eq!(
            vars.get("AGENT_RUN_A2A_LIVE_IDLE_SECS").map(|s| s.as_str()),
            Some("300")
        );
        // Inverse mapping recovers both keys over the table.
        let (section, key) = section_and_key_for_var("AGENT_RUN_A2A_LIVE_STDIN").unwrap();
        assert_eq!(section, "worker");
        assert_eq!(key, "a2a_live_stdin");
        let (section, key) = section_and_key_for_var("AGENT_RUN_A2A_LIVE_IDLE_SECS").unwrap();
        assert_eq!(section, "worker");
        assert_eq!(key, "a2a_live_idle_secs");
        assert_eq!(
            var_for_section_key("worker", "a2a_live_stdin").as_deref(),
            Some("AGENT_RUN_A2A_LIVE_STDIN")
        );
        assert_eq!(
            var_for_section_key("worker", "a2a_live_idle_secs").as_deref(),
            Some("AGENT_RUN_A2A_LIVE_IDLE_SECS")
        );
    }

    #[test]
    fn test_a2a_echo_maps_to_env() {
        let toml = r#"
[worker]
a2a_echo = false
"#;
        let vars = parse(toml);
        assert_eq!(
            vars.get("AGENT_RUN_A2A_ECHO").map(|s| s.as_str()),
            Some("false")
        );
        // Inverse mapping recovers the key over the table.
        let (section, key) = section_and_key_for_var("AGENT_RUN_A2A_ECHO").unwrap();
        assert_eq!(section, "worker");
        assert_eq!(key, "a2a_echo");
        assert_eq!(
            var_for_section_key("worker", "a2a_echo").as_deref(),
            Some("AGENT_RUN_A2A_ECHO")
        );
    }

    #[test]
    fn test_unknown_key_is_error() {
        let err = parse_config_toml("test.toml", "[worker]\nbogus_key = 1\n").unwrap_err();
        assert!(err.contains("unknown key 'worker.bogus_key'"), "{err}");
        let err2 = parse_config_toml("test.toml", "[common]\nnope = 1\n").unwrap_err();
        assert!(err2.contains("unknown key 'common.nope'"), "{err2}");
    }

    #[test]
    fn test_removed_on_stale_key_is_ignored() {
        // The removed key `quota.on_stale` is ignored (with one log line),
        // not an error, and no variable is produced for it.
        let vars = parse_config_toml(
            "test.toml",
            "[quota]\non_stale = \"deny\"\nstale_after_secs = 3600\n",
        )
        .unwrap();
        assert!(!vars.contains_key("KUBEADP_QUOTA_ON_STALE"));
        assert_eq!(
            vars.get("KUBEADP_QUOTA_STALE_AFTER_SECS")
                .map(String::as_str),
            Some("3600")
        );
    }

    #[test]
    fn test_wrong_section_is_error() {
        // max_parallel belongs to [worker], not [orchestrator].
        let err = parse_config_toml("test.toml", "[orchestrator]\nmax_parallel = 2\n").unwrap_err();
        assert!(
            err.contains("unknown key 'orchestrator.max_parallel'"),
            "{err}"
        );
        // listen belongs to [orchestrator], not [worker].
        let err2 = parse_config_toml("test.toml", "[worker]\nlisten = \"x\"\n").unwrap_err();
        assert!(err2.contains("unknown key 'worker.listen'"), "{err2}");
    }

    #[test]
    fn test_unknown_section_is_error() {
        let err = parse_config_toml("test.toml", "[bogus]\nx = 1\n").unwrap_err();
        assert!(err.contains("unknown key 'bogus.x'"), "{err}");
    }

    #[test]
    fn test_repo_sync_section_is_not_supported_here() {
        // The `repo-sync` subcommand configures through its own file
        // (KUBEADP_REPO_SYNC_CONFIG); a `[repo_sync]` section in this config
        // file must be a hard error, not silently dropped.
        let err = parse_config_toml("test.toml", "[repo_sync]\nrepos = []\n").unwrap_err();
        assert!(err.contains("repo_sync"), "{err}");
        assert!(err.contains("KUBEADP_REPO_SYNC_CONFIG"), "{err}");
    }

    #[test]
    fn test_upper_case_key_is_error() {
        let err = parse_config_toml("test.toml", "[worker]\nMax_parallel = 2\n").unwrap_err();
        assert!(err.contains("must be lower-case"), "{err}");
    }

    #[test]
    fn test_duplicate_key_is_error() {
        // toml 0.8 rejects duplicate keys in one table at parse time.
        let toml = "[worker]\nmax_parallel = 1\nmax_parallel = 2\n";
        let err = parse_config_toml("test.toml", toml).unwrap_err();
        assert!(err.contains("duplicate key"), "{err}");
    }

    #[test]
    fn test_cross_section_duplicate_is_error() {
        // http_proxy is only valid in [common]; stating it twice cannot happen
        // within one section, but two sections must not both define it either.
        let toml = "[common]\nhttp_proxy = \"a\"\n";
        let vars = parse(toml);
        assert_eq!(vars.len(), 1);
        // A duplicate of an existing resolved variable is caught by the map.
        let err = parse_config_toml(
            "test.toml",
            "[common]\nhttp_proxy = \"a\"\n[worker]\nhttp_proxy = \"b\"\n",
        )
        .unwrap_err();
        assert!(err.contains("unknown key 'worker.http_proxy'"), "{err}");
    }

    #[test]
    fn test_inline_secret_token_rejected() {
        let err = parse_config_toml("test.toml", "[orchestrator]\ntoken = \"abc\"\n").unwrap_err();
        assert!(err.contains("must not be set inline"), "{err}");
        assert!(err.contains("token_file"), "{err}");
    }

    #[test]
    fn test_inline_hindsight_api_key_rejected() {
        let err =
            parse_config_toml("test.toml", "[worker]\nhindsight_api_key = \"k\"\n").unwrap_err();
        assert!(err.contains("must not be set inline"), "{err}");
        assert!(err.contains("AGENT_RUN_HINDSIGHT_API_KEY"), "{err}");
    }

    #[test]
    fn test_token_file_form_accepted() {
        let vars = parse("[orchestrator]\ntoken_file = \"/run/secrets/token\"\n");
        assert_eq!(
            vars.get("AGENT_ORCHESTRATE_TOKEN_FILE").map(|s| s.as_str()),
            Some("/run/secrets/token")
        );
    }

    #[test]
    fn test_common_api_token_keys_accepted_and_inlined_rejected() {
        // api_token_file + api_allow_unauthenticated are [common] keys mapped
        // to their KUBEADP_* variables (applied for both roles).
        let vars = parse(
            "[common]\napi_token_file = \"/run/secrets/api-token\"\n\
             api_allow_unauthenticated = \"true\"\n",
        );
        assert_eq!(
            vars.get("KUBEADP_API_TOKEN_FILE").map(|s| s.as_str()),
            Some("/run/secrets/api-token")
        );
        assert_eq!(
            vars.get("KUBEADP_API_ALLOW_UNAUTHENTICATED")
                .map(|s| s.as_str()),
            Some("true")
        );
        // An inline token value is rejected like every other secret.
        let err = parse_config_toml("test.toml", "[common]\ntoken = \"abc\"\n").unwrap_err();
        assert!(err.contains("must not be set inline"), "{err}");
        assert!(err.contains("KUBEADP_API_TOKEN_FILE"), "{err}");
        // api_token_file is a scalar (a path); a non-scalar is rejected.
        let err =
            parse_config_toml("test.toml", "[common]\napi_token_file = [\"/a\"]\n").unwrap_err();
        assert!(err.contains("must be a scalar"), "{err}");
    }

    #[test]
    fn test_non_scalar_value_is_error() {
        let err = parse_config_toml("test.toml", "[worker]\nmax_parallel = [1, 2]\n").unwrap_err();
        assert!(err.contains("must be a scalar"), "{err}");
        let err2 =
            parse_config_toml("test.toml", "[worker]\nantigravity_path = { a = 1 }\n").unwrap_err();
        assert!(err2.contains("must be a scalar"), "{err2}");
    }

    #[test]
    fn test_antigravity_config_keys_accepted() {
        for key in ["antigravity_path", "antigravity_mcp_source"] {
            parse_config_toml("test.toml", &format!("[worker]\n{key} = \"x\"\n"))
                .unwrap_or_else(|e| panic!("{key}: {e}"));
        }
        let err = parse_config_toml("test.toml", "[worker]\nunknown_key = \"x\"\n").unwrap_err();
        assert!(err.contains("unknown"), "{err}");
    }

    #[test]
    fn test_absent_file_means_empty_map() {
        let _guard = crate::test_env_lock();
        let dir = std::env::temp_dir().join(format!(
            "kubeadp-cfg-absent-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|d| d.as_nanos())
                .unwrap_or(0)
        ));
        let file = dir.join("config.toml");
        // No file anywhere: env-only configuration.
        std::env::set_var("KUBEADP_CONFIG_FILE", file.to_string_lossy().to_string());
        let map = config_file_map().expect("absent file is not an error");
        assert!(map.is_empty());
        std::env::remove_var("KUBEADP_CONFIG_FILE");
    }

    #[test]
    fn test_empty_path_value_is_error() {
        let _guard = crate::test_env_lock();
        std::env::set_var("KUBEADP_CONFIG_FILE", "   ");
        let err = config_file_map().unwrap_err();
        assert!(err.contains("must not be empty"), "{err}");
        std::env::remove_var("KUBEADP_CONFIG_FILE");
    }

    #[test]
    fn test_apply_to_env_for_role_env_wins_and_only_allowed_sections() {
        let _guard = crate::test_env_lock();
        // Scratch map: an unset variable is applied, a set one keeps its value.
        let vars = parse(base_file());
        std::env::remove_var("AGENT_RUN_MAX_PARALLEL");
        std::env::remove_var("AGENT_RUN_HTTP_PROXY");
        std::env::remove_var("AGENT_ORCHESTRATE_LISTEN");
        std::env::remove_var("CLAUDE_MAX_CRASHES");
        std::env::set_var("AGENT_RUN_HINDSIGHT_URL", "http://env.example/");

        let applied = apply_to_env_for_role(&vars, "worker");

        // [worker] max_parallel was unset -> applied.
        assert_eq!(std::env::var("AGENT_RUN_MAX_PARALLEL").unwrap(), "4");
        // [common] http_proxy was unset -> applied.
        assert_eq!(
            std::env::var("AGENT_RUN_HTTP_PROXY").unwrap(),
            "http://proxy.example:3128"
        );
        // env already set -> not overridden.
        assert_eq!(
            std::env::var("AGENT_RUN_HINDSIGHT_URL").unwrap(),
            "http://env.example/"
        );
        // [orchestrator] values are NOT applied for worker role.
        assert!(std::env::var_os("AGENT_ORCHESTRATE_LISTEN").is_none());
        assert!(std::env::var_os("CLAUDE_MAX_CRASHES").is_none());

        // Three variables for common+worker existed in the file:
        // http_proxy, max_parallel, hindsight_url. env set => 2 applied.
        assert_eq!(applied, 2);

        // Now apply the orchestrator role: listen, claude_max_crashes apply;
        // http_proxy and hindsight_url are already set so env wins.
        let applied2 = apply_to_env_for_role(&vars, "orchestrator");
        assert_eq!(
            std::env::var("AGENT_ORCHESTRATE_LISTEN").unwrap(),
            "0.0.0.0:8002"
        );
        assert_eq!(std::env::var("CLAUDE_MAX_CRASHES").unwrap(), "7");
        assert_eq!(applied2, 2);

        std::env::remove_var("AGENT_RUN_MAX_PARALLEL");
        std::env::remove_var("AGENT_RUN_HTTP_PROXY");
        std::env::remove_var("AGENT_RUN_HINDSIGHT_URL");
        std::env::remove_var("AGENT_ORCHESTRATE_LISTEN");
        std::env::remove_var("CLAUDE_MAX_CRASHES");
    }

    #[test]
    fn test_mapping_table_is_sound_and_complete() {
        // Every key that var_for_section_key accepts must be recoverable by
        // the inverse mapping (no key silently dropped).
        let mut keys = 0;
        for &section in &["common", "orchestrator", "worker"] {
            for key in section_keys(section) {
                let var = var_for_section_key(section, key).unwrap();
                let (s2, k2) = section_and_key_for_var(&var).unwrap();
                assert_eq!(s2, section, "section mismatch for {var}");
                assert_eq!(k2, key, "key mismatch for {var}");
                keys += 1;
            }
        }
        assert!(keys >= 30, "key table unexpectedly small: {keys}");
    }

    #[test]
    fn test_no_env_only_or_test_vars_in_table() {
        // Loader directives and the test hooks must never be TOML keys.
        for &section in &["common", "orchestrator", "worker"] {
            for key in section_keys(section) {
                let var = var_for_section_key(section, key).unwrap();
                assert_ne!(var, "KUBEADP_CONFIG_FILE");
                assert_ne!(var, "KUBEADP_ROLE");
                assert!(!var.contains("TEST"), "{var} should not be a test var");
            }
        }
    }

    #[test]
    fn test_removed_sandbox_keys_rejected() {
        // [common] sandbox and sandbox_runtime were removed in contract v1.2/v1.3
        let toml = "[common]\nsandbox = \"auto\"\n";
        let err = parse_config_toml("test.toml", toml).unwrap_err();
        assert!(err.contains("unknown key 'common.sandbox'"), "{err}");

        let toml2 = "[common]\nsandbox_runtime = \"auto\"\n";
        let err2 = parse_config_toml("test.toml", toml2).unwrap_err();
        assert!(
            err2.contains("unknown key 'common.sandbox_runtime'"),
            "{err2}"
        );
    }

    #[test]
    fn test_engine_default_keys_map_to_env() {
        // E1: per-role engine selection defaults (precedence level 3).
        let vars = parse(
            "[worker]\ndefault_engine = \"claude-code\"\n\
             [orchestrator]\ndefault_session_engine = \"antigravity\"\n",
        );
        assert_eq!(
            vars.get("AGENT_RUN_DEFAULT_ENGINE").map(|s| s.as_str()),
            Some("claude-code")
        );
        assert_eq!(
            vars.get("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE")
                .map(|s| s.as_str()),
            Some("antigravity")
        );
    }

    #[test]
    fn test_compaction_keys_map_to_env_for_both_roles() {
        let toml = "[compaction]\n\
            auto = true\n\
            threshold_tokens = 8000\n\
            keep_tokens = 2000\n\
            model = \"claude-sonnet\"\n\
            instructions = \"keep decisions\"\n\
            before_retry = true\n";
        let vars = parse(toml);
        assert_eq!(
            vars.get("KUBEADP_COMPACTION_AUTO").map(|s| s.as_str()),
            Some("true")
        );
        assert_eq!(
            vars.get("KUBEADP_COMPACTION_THRESHOLD_TOKENS")
                .map(|s| s.as_str()),
            Some("8000")
        );
        assert_eq!(
            vars.get("KUBEADP_COMPACTION_KEEP_TOKENS")
                .map(|s| s.as_str()),
            Some("2000")
        );
        assert_eq!(
            vars.get("KUBEADP_COMPACTION_MODEL").map(|s| s.as_str()),
            Some("claude-sonnet")
        );
        assert_eq!(
            vars.get("KUBEADP_COMPACTION_BEFORE_RETRY")
                .map(|s| s.as_str()),
            Some("true")
        );

        // The [compaction] section is recognised by both roles (not rejected as
        // an unknown key), and its keys are part of the canonical section list.
        assert!(section_keys("compaction").contains(&"before_retry"));
        assert_eq!(
            section_and_key_for_var("KUBEADP_COMPACTION_AUTO"),
            Some(("compaction", "auto".to_string()))
        );
    }

    #[test]
    fn test_claude_code_path_key_maps_to_env() {
        // E5: the worker's claude job engine binary path.
        let vars = parse("[worker]\nclaude_code_path = \"/opt/claude/bin/claude\"\n");
        assert_eq!(
            vars.get("AGENT_RUN_CLAUDE_CODE_PATH").map(|s| s.as_str()),
            Some("/opt/claude/bin/claude")
        );
    }

    #[test]
    fn test_opencode_path_key_maps_to_env() {
        // the worker's opencode job engine binary path.
        let vars = parse("[worker]\nopencode_path = \"/opt/opencode/bin/opencode\"\n");
        assert_eq!(
            vars.get("AGENT_RUN_OPENCODE_PATH").map(|s| s.as_str()),
            Some("/opt/opencode/bin/opencode")
        );
    }

    #[test]
    fn test_instructions_file_key_maps_to_env() {
        // Stream 6: `[common] instructions_file` -> KUBEADP_INSTRUCTIONS_FILE.
        let vars =
            parse("[common]\ninstructions_file = \"/etc/kubeadp-agent/instructions/global.md\"\n");
        assert_eq!(
            vars.get("KUBEADP_INSTRUCTIONS_FILE").map(|s| s.as_str()),
            Some("/etc/kubeadp-agent/instructions/global.md")
        );
        let (section, key) = section_and_key_for_var("KUBEADP_INSTRUCTIONS_FILE").unwrap();
        assert_eq!(section, "common");
        assert_eq!(key, "instructions_file");
    }

    #[test]
    fn test_sandbox_ro_paths_mapping_and_validation() {
        let vars = parse("[common]\nsandbox_ro_paths = [\"/opt/tools\", \"/data/readonly\"]\n");
        assert_eq!(
            vars.get("KUBEADP_SANDBOX_RO_PATHS").map(|s| s.as_str()),
            Some("/opt/tools:/data/readonly")
        );

        // Also test string format
        let vars2 = parse("[common]\nsandbox_ro_paths = \"/opt/tools:/data/readonly\"\n");
        assert_eq!(
            vars2.get("KUBEADP_SANDBOX_RO_PATHS").map(|s| s.as_str()),
            Some("/opt/tools:/data/readonly")
        );

        // Validation rejects relative path
        assert!(parse_config_toml(
            "test.toml",
            "[common]\nsandbox_ro_paths = [\"relative/path\"]\n"
        )
        .unwrap_err()
        .contains("must be absolute"));

        // Validation rejects empty entry
        assert!(
            parse_config_toml("test.toml", "[common]\nsandbox_ro_paths = [\"\"]\n")
                .unwrap_err()
                .contains("must not be empty")
        );

        // Validation rejects traversal '..'
        assert!(parse_config_toml(
            "test.toml",
            "[common]\nsandbox_ro_paths = [\"/usr/../etc\"]\n"
        )
        .unwrap_err()
        .contains("must not contain '..'"));
    }

    #[test]
    fn test_apply_to_env_for_role_orchestrator_takes_only_worker_hindsight_keys() {
        let _guard = crate::test_env_lock();
        let vars = parse(
            "[worker]\nhindsight_url = \"http://hindsight.local:8888\"\nhindsight_enabled = true\nmax_parallel = 9\ndefault_model = \"should-not-apply\"\n",
        );
        std::env::remove_var("AGENT_RUN_HINDSIGHT_URL");
        std::env::remove_var("AGENT_RUN_HINDSIGHT_ENABLED");
        std::env::remove_var("AGENT_RUN_MAX_PARALLEL");
        std::env::remove_var("AGENT_RUN_DEFAULT_MODEL");

        let applied = apply_to_env_for_role(&vars, "orchestrator");
        assert_eq!(applied, 2);
        assert_eq!(
            std::env::var("AGENT_RUN_HINDSIGHT_URL").unwrap(),
            "http://hindsight.local:8888"
        );
        assert_eq!(
            std::env::var("AGENT_RUN_HINDSIGHT_ENABLED").unwrap(),
            "true"
        );
        assert!(std::env::var_os("AGENT_RUN_MAX_PARALLEL").is_none());
        assert!(std::env::var_os("AGENT_RUN_DEFAULT_MODEL").is_none());

        // Existing environment still wins for orchestrator.
        std::env::set_var("AGENT_RUN_HINDSIGHT_URL", "http://env-override.local:9999");
        let _ = apply_to_env_for_role(&vars, "orchestrator");
        assert_eq!(
            std::env::var("AGENT_RUN_HINDSIGHT_URL").unwrap(),
            "http://env-override.local:9999"
        );

        std::env::remove_var("AGENT_RUN_HINDSIGHT_URL");
        std::env::remove_var("AGENT_RUN_HINDSIGHT_ENABLED");
    }
}
