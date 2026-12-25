use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};

/// Set by the first [`Config::load_with_env`] call in this process so the
/// job-status startup scan runs once (at daemon/CLI entry), never on the
/// per-request config reloads.
static STARTUP_SCAN_DONE: AtomicBool = AtomicBool::new(false);

pub const DEFAULT_WORKSPACE_ROOT: &str = "/workspace";
pub const DEFAULT_JOBS_DIR_NAME: &str = ".agent-jobs";
/// Directory (below the workspace root) where session workdirs live: the
/// operator renders every session workdir as `<workspace_dir>/sessions/<session>`,
/// so the sessions root is a reserved, run-writable place like the jobs root.
pub const SESSIONS_DIR_NAME: &str = "sessions";
/// Default root of the per-project private bare repositories that host job
/// worktrees: next to the job directories, under the workspace root. The
/// literal `{workspace_root}` is expanded against the resolved workspace
/// root when the config is loaded.
pub const DEFAULT_REPOS_ROOT_TEMPLATE: &str = "{workspace_root}/.agent-repos";
pub const DEFAULT_ANTIGRAVITY_PATH: &str = "/usr/local/libexec/agy";
pub const DEFAULT_CLAUDE_PATH: &str = "/usr/local/bin/claude";
/// Default opencode binary path (resolved from `$PATH` at spawn when the
/// configured value is a bare name).
pub const DEFAULT_OPENCODE_PATH: &str = "opencode";
pub const DEFAULT_BASE_BRANCH: &str = "main";
pub const DEFAULT_STATE_ROOT: &str = "~/.agent-run";
pub const DEFAULT_GC_MAX_AGE_DAYS: u64 = 14;
pub const DEFAULT_MAX_PARALLEL: u32 = 3;
pub const DEFAULT_SHUTDOWN_GRACE_SECS: u64 = 25;
pub const DEFAULT_LAUNCH_TIMEOUT_SECS: u64 = 20;
pub const DEFAULT_SANDBOX_HOME: &str = "/home/agent";
pub const DEFAULT_STALL_MINUTES: u64 = 20;
/// Minimum interval (seconds) between two A2A `SendMessage` interrupts of the
/// SAME job: an incoming message that would interrupt a job whose previous
/// interrupt is younger than this is rejected as rate-limited (in addition to
/// the per-jobset hop-token budget). `0` disables the interval.
pub const DEFAULT_A2A_INTERRUPT_MIN_SECS: u64 = 20;
/// How long (seconds) an inbound A2A message may stay queued in the run's
/// inbox before the escalation ladder escalates to the `idle_turn` step
/// (design §7.14, phase 2) -- and only when the run is idle at a turn
/// boundary. Below that the hook channel delivers at the next boundary.
pub const DEFAULT_A2A_ACK_SECS: u64 = 45;
/// How long (seconds) an inbound A2A message may stay queued before the
/// escalation ladder escalates to the explicit `interrupt` step (the
/// kill-and-resume of §7.11). `0` (default) = never kill.
pub const DEFAULT_A2A_FORCE_SECS: u64 = 0;
/// TTL (seconds) for uninjected inbound A2A messages in a run's inbox: past
/// it the message stops being served and the sender's task fails with a
/// clear reason.
pub const DEFAULT_A2A_INBOX_TTL_SECS: u64 = 3600;
/// Floor for a non-zero [`config::a2a_inbox_ttl_secs`]: a TTL below this
/// would expire every message almost instantly (dropping all delivery), so
/// values below the floor are clamped up.
pub const MIN_A2A_INBOX_TTL_SECS: u64 = 10;
/// Whether a meshed job is launched in live mode: its `antigravity` process gets a
/// pipe as stdin (`--print "" --input-format stream-json`) and A2A messages
/// are delivered to the RUNNING job as NDJSON lines over that pipe instead of
/// killing and resuming it. See [`config::a2a_live_stdin`] for the full
/// contract; `false` forces the interrupt-and-resume path for every job.
pub const DEFAULT_A2A_LIVE_STDIN: bool = true;
/// How long (seconds) a live job's stdin stays open after its last delivered
/// message / log write before the watchdog closes it (EOF), letting antigravity finish
/// the turn and the job go `Done` through the normal classifier.
/// `0` means never close (the channel lives until the job ends on its own).
/// Non-zero values below [`MIN_A2A_LIVE_IDLE_SECS`] are clamped up.
pub const DEFAULT_A2A_LIVE_IDLE_SECS: u64 = 120;
/// Floor for a non-zero [`config::a2a_live_idle_secs`]: a live channel must
/// not be closed after a sub-second idle (antigravity needs time to flush its
/// response), so values below this are clamped up. `0` (never close) is
/// unaffected.
pub const MIN_A2A_LIVE_IDLE_SECS: u64 = 10;
/// Whether the user-visible A2A echo is ON by default (3.7): the
/// Claude Code hooks additionally answer a top-level `systemMessage` per
/// incoming message and the outgoing `send_message`/`reply` tools echo
/// themselves, so the user sees every message in the transcript. `false` turns
/// the echo off everywhere (the full framed text stays in the model channel
/// either way).
pub const DEFAULT_A2A_ECHO: bool = true;
pub const DEFAULT_HINDSIGHT_PATH: &str = "hindsight";
pub const DEFAULT_REMOTE_CONTROL_CHECK_SECS: u64 = 60;
pub const MIN_REMOTE_CONTROL_CHECK_SECS: u64 = 10;

/// Serialized representation of `agent-run` configuration file (e.g. `config.toml`).
///
/// Lives on the agent-run-api server (default `<state_root>/config.toml`, overridable via
/// `AGENT_RUN_CONFIG`). Managed via `kubeadp-cli worker init` / env vars on the deployment.
#[derive(Debug, Clone, Serialize, Deserialize, Default, PartialEq)]
pub struct ConfigFile {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub workspace_root: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub jobs_dir_name: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub antigravity_path: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub claude_code_path: Option<String>,
    /// `opencode_path` config key (the opencode engine binary).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub opencode_path: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub default_model: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub default_effort: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub default_base_branch: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub state_root: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub repos_root: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub gc_max_age_days: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_parallel: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub shutdown_grace_secs: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub launch_timeout_secs: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub stall_minutes: Option<u64>,
    /// Server-wide default max runtime for jobs (same duration syntax as
    /// `wait --timeout`). UNSET BY DEFAULT: jobs run unbounded unless a
    /// per-job `--max-runtime` or this setting provides a limit.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_runtime: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_enabled: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_tag: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_path: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_auto_recall: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_auto_retain: Option<bool>,
    #[serde(default)]
    pub hindsight_turn_sync: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_url: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_api_key: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub hindsight_profile: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub http_proxy: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub https_proxy: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub no_proxy: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_control: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_control_autostart: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_control_check_secs: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_control_name: Option<String>,
    /// Default engine id for jobs (read by the worker role).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub default_engine: Option<String>,
    /// Default engine id for sessions (read by the orchestrator role).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub default_session_engine: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_interrupt_min_secs: Option<u64>,
    /// Whether jobs that are members of an A2A mesh (jobset) are launched in
    /// live mode with a stdin pipe (see [`DEFAULT_A2A_LIVE_STDIN`]).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_live_stdin: Option<bool>,
    /// Idle (seconds) after which a live job's stdin pipe is closed
    /// (see [`DEFAULT_A2A_LIVE_IDLE_SECS`]); `0` = never close.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_live_idle_secs: Option<u64>,
    /// Escalation-ladder ack window (seconds) for inbound A2A messages
    /// (see [`DEFAULT_A2A_ACK_SECS`]). Serves the worker job path and the
    /// orchestrator session path alike (the same file/env).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_ack_secs: Option<u64>,
    /// Escalation-ladder force timeout (seconds, `0` = never kill) for
    /// inbound A2A messages (see [`DEFAULT_A2A_FORCE_SECS`]).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_force_secs: Option<u64>,
    /// Inbox TTL (seconds) for uninjected inbound A2A messages
    /// (see [`DEFAULT_A2A_INBOX_TTL_SECS`]).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_inbox_ttl_secs: Option<u64>,
    /// Whether the user-visible A2A echo is ON (see [`DEFAULT_A2A_ECHO`]):
    /// the Claude Code hooks additionally answer a top-level `systemMessage`
    /// per incoming message and the outgoing `send_message`/`reply` tools echo
    /// themselves, so the user sees every message in the transcript. `false`
    /// turns the echo off.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub a2a_echo: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub quota: Option<QuotaConfigFile>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub compaction: Option<CompactionConfigFile>,
}

/// `[quota]` section in `config.toml`.
#[derive(Debug, Clone, Serialize, Deserialize, Default, PartialEq)]
pub struct QuotaConfigFile {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mode: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub five_hour_min_remaining_percent: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub weekly_min_remaining_percent: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub weekly_pacing: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub five_hour_reserve_percent: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub weekly_reserve_percent: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub five_hour_tokens: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub five_hour_cost_usd: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub weekly_tokens: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub weekly_cost_usd: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub account_key: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub min_refresh_interval_secs: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub stale_after_secs: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub opencode_tap: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub probe_opencode: Option<bool>,
}

/// `[compaction]` section in `config.toml`. Every field is optional so an
/// unset field leaves the engine's built-in default in place.
#[derive(Debug, Clone, Serialize, Deserialize, Default, PartialEq)]
pub struct CompactionConfigFile {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub auto: Option<bool>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub threshold_tokens: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub keep_tokens: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub model: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub instructions: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub before_retry: Option<bool>,
}

/// Fully resolved conversation compaction settings (`[compaction]` /
/// `KUBEADP_COMPACTION_*`). A scoped absent optional means the engine uses
/// its own built-in default for that value.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct CompactionConfig {
    /// Compact the conversation automatically when the context approaches the
    /// threshold. Built-in default: `true`.
    pub auto: bool,
    /// Context size in tokens at which automatic compaction happens.
    pub threshold_tokens: Option<u64>,
    /// Size in tokens of the newest part of the conversation that stays word
    /// for word after a compaction.
    pub keep_tokens: Option<u64>,
    /// Model that writes the compaction summary.
    pub model: Option<String>,
    /// Free text describing what the compaction summary must keep.
    pub instructions: Option<String>,
    /// Whether a job is compacted before it is retried. Built-in default:
    /// `true`; a retry whose compaction fails does not start.
    pub before_retry: bool,
}

impl Default for CompactionConfig {
    fn default() -> Self {
        Self {
            auto: true,
            threshold_tokens: None,
            keep_tokens: None,
            model: None,
            instructions: None,
            before_retry: true,
        }
    }
}

/// Path where the operator mounts the hot-reloaded compaction configuration
/// (directory mount without SubPath, so kubelet updates it without restarting
/// the Pod). Compaction lives in its own ConfigMap -- never in the subPath
/// mounted `config.toml`, which a running Pod would not re-read.
pub const COMPACTION_CONFIG_PATH: &str = "/etc/kubeadp-agent/compaction/compaction.toml";

/// The compaction configuration file in use: `KUBEADP_COMPACTION_FILE` for a
/// worker that runs without the operator, else [`COMPACTION_CONFIG_PATH`].
pub fn compaction_config_path() -> PathBuf {
    std::env::var_os("KUBEADP_COMPACTION_FILE")
        .filter(|path| !path.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(COMPACTION_CONFIG_PATH))
}

/// The standalone compaction file on disk: a single `[compaction]` table (the
/// same section the worker config renders), so the values land under the
/// `compaction` key when parsed as TOML.
#[derive(Debug, Clone, serde::Deserialize)]
struct CompactionFile {
    compaction: Option<CompactionConfigFile>,
}

/// Live, hot-reloaded conversation compaction settings.
///
/// Reads [`compaction_config_path`] fresh on every call, so an operator update
/// takes effect without a Pod restart. A missing file means the operator
/// removed the settings, so the built-in defaults (plus any environment
/// override) apply again -- never the stale values of the removed file. A file
/// that exists but cannot be read or parsed keeps the last good values and is
/// reported as a rate-limited failure episode, closed on recovery.
pub struct LiveCompaction {
    last_good: std::sync::Mutex<CompactionConfig>,
    seeded: AtomicBool,
}

/// The one process-wide live-compaction reader: the worker and the
/// orchestrator share the process, and every decision that depends on the
/// live values must see the same state.
static LIVE_COMPACTION: std::sync::OnceLock<LiveCompaction> = std::sync::OnceLock::new();

/// Returns the process-wide live-compaction reader.
pub fn live_compaction() -> &'static LiveCompaction {
    LIVE_COMPACTION.get_or_init(LiveCompaction::unseeded)
}

impl LiveCompaction {
    /// Creates a reader whose state starts at `initial` and which is already
    /// seeded (used by tests; the process-wide instance starts unseeded).
    pub fn new(initial: CompactionConfig) -> Self {
        Self {
            last_good: std::sync::Mutex::new(initial),
            seeded: AtomicBool::new(true),
        }
    }

    /// The instance state before the configuration has loaded: the built-in
    /// defaults, until [`Self::seed_once`] registers the loaded values.
    fn unseeded() -> Self {
        Self {
            last_good: std::sync::Mutex::new(CompactionConfig::default()),
            seeded: AtomicBool::new(false),
        }
    }

    /// Registers the values resolved at configuration load (the compaction
    /// file plus environment at startup). The first registration wins; a
    /// later config reload does not reset the live state, which the
    /// hot-reloaded file governs.
    pub fn seed_once(&self, initial: &CompactionConfig) {
        if self
            .seeded
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_ok()
        {
            let mut slot = self.last_good.lock().unwrap_or_else(|e| e.into_inner());
            *slot = initial.clone();
        }
    }

    /// Returns the current compaction configuration, refreshing it from disk.
    /// A missing file is the normal "no settings" state: the built-in
    /// defaults (plus any environment override) apply. A file that exists but
    /// cannot be read or parsed keeps the last good values and is reported
    /// once per state change (the failure episode is rate-limited and closed
    /// on recovery).
    pub fn current(&self) -> CompactionConfig {
        const KEY: &str = "compaction:live-file";
        let path = compaction_config_path();
        let path_str = path.to_string_lossy().into_owned();
        let env = std::env::vars().collect::<HashMap<String, String>>();
        let raw = match std::fs::read_to_string(&path) {
            Ok(raw) => raw,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
                let resolved = resolve_compaction_policy(None, &env);
                crate::logging::succeeded(KEY);
                let mut slot = self.last_good.lock().unwrap_or_else(|e| e.into_inner());
                *slot = resolved.clone();
                return resolved;
            }
            Err(e) => {
                crate::logging::fail_event(
                    tracing::Level::WARN,
                    KEY,
                    &crate::logging::FailureContext {
                        component: "compaction",
                        msg: "the compaction file is unreadable; keeping the last good values",
                        object_kind: Some("file"),
                        object_name: Some(&path_str),
                        ..Default::default()
                    },
                    "kept last good values",
                    &e.to_string(),
                );
                return self
                    .last_good
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .clone();
            }
        };
        let parsed: CompactionFile = match toml::from_str(&raw) {
            Ok(parsed) => parsed,
            Err(e) => {
                crate::logging::fail_event(
                    tracing::Level::WARN,
                    KEY,
                    &crate::logging::FailureContext {
                        component: "compaction",
                        msg: "the compaction file is invalid; keeping the last good values",
                        object_kind: Some("file"),
                        object_name: Some(&path_str),
                        ..Default::default()
                    },
                    "kept last good values",
                    &e.to_string(),
                );
                return self
                    .last_good
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .clone();
            }
        };
        let resolved = resolve_compaction_policy(parsed.compaction.as_ref(), &env);
        crate::logging::succeeded(KEY);
        let mut slot = self.last_good.lock().unwrap_or_else(|e| e.into_inner());
        *slot = resolved.clone();
        resolved
    }
}

/// Fully resolved, layered runtime configuration for the agent-run engine.
///
/// Precedence: environment variables (`AGENT_RUN_*`) > TOML config file > built-in defaults.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct Config {
    pub config_path: Option<PathBuf>,
    pub workspace_root: PathBuf,
    pub jobs_dir_name: String,
    pub antigravity_path: PathBuf,
    /// The claude stream-json binary path, used to launch claude jobs (
    /// E5). The union image bakes claude at this path on every pod (worker and
    /// orchestrator). Overridable via `AGENT_RUN_CLAUDE_CODE_PATH` / the
    /// `claude_code_path` config key.
    pub claude_code_path: PathBuf,
    /// The opencode binary path, used to launch opencode jobs and sessions.
    /// The union image bakes opencode on `$PATH` on every pod; overridable via
    /// `AGENT_RUN_OPENCODE_PATH` / the `opencode_path` config key.
    pub opencode_path: PathBuf,
    pub default_model: Option<String>,
    pub default_effort: Option<String>,
    pub default_base_branch: String,
    pub state_root: PathBuf,
    /// Root of the per-project private bare repositories that own job
    /// worktrees (`<repos_root>/<project>.git`). Job worktrees are created
    /// from these repositories -- never from the git-sync-owned project
    /// checkout -- so a git-sync repo re-init cannot orphan them.
    /// Overridable via `AGENT_RUN_REPOS_ROOT`; defaults to
    /// `<workspace_root>/.agent-repos`.
    pub repos_root: PathBuf,
    /// Home directory for engine configuration, credentials, and caches.
    /// Read once from `HOME` when loading configuration (falling back to
    /// `dirs::home_dir()` and then `DEFAULT_SANDBOX_HOME`).
    pub home: PathBuf,
    /// Optional override of the home directory that holds antigravity's own state
    /// (`~/.gemini/antigravity-cli`). `None` (the production default) resolves
    /// the home directory at use time; set in tests to point conversation-id
    /// recovery at a temp dir without touching the process environment.
    pub antigravity_home: Option<PathBuf>,
    /// Optional neutral path to the operator-supplied Antigravity MCP config
    /// (`AGENT_RUN_ANTIGRAVITY_MCP_SOURCE`).
    pub antigravity_mcp_source: Option<PathBuf>,
    /// Path granted rw to the sandboxed agent (the policy's `shared_rw`
    /// entry, default `/home/agent`). The default is the production layout.
    /// Overridable so tests can point it at a creatable temp dir when the
    /// sandbox backend fail-closes on a writable path it cannot create.
    pub sandbox_home: PathBuf,
    /// Extra read-only paths appended to every sandbox policy built from this config.
    /// Configured via `sandbox_ro_paths` or `KUBEADP_SANDBOX_RO_PATHS`.
    pub sandbox_ro_paths: Vec<PathBuf>,
    /// Configured via `sandbox_env_allow` or `KUBEADP_SANDBOX_ENV_ALLOW`.
    pub sandbox_env_allow: Vec<String>,
    pub gc_max_age_days: u64,
    pub max_parallel: u32,
    pub shutdown_grace_secs: u64,
    /// How long `start`/`retry`/`review` wait for the job monitor to confirm
    /// the spawned antigravity's PID before declaring the launch failed (seconds).
    /// A launch declared failed cancels its monitor, which kills the
    /// just-spawned antigravity (or never spawns it), so a failed launch never leaves
    /// a running antigravity behind. Invalid or non-positive values of
    /// `AGENT_RUN_LAUNCH_TIMEOUT_SECS` fall back to the file/default value
    /// with a warning (unlike the fail-loud `AGENT_RUN_GC_MAX_AGE_DAYS` et al).
    pub launch_timeout_secs: u64,
    /// Minutes of silence (no newer file mtime and no live child process)
    /// before a running job is flagged `possibly_stalled` by
    /// `status`/`list`. Display-only: never changes job state. Invalid or
    /// non-positive values of `AGENT_RUN_STALL_MINUTES` fall back with a
    /// warning (same pattern as `launch_timeout_secs`).
    pub stall_minutes: u64,
    /// Server-wide DEFAULT max job runtime (same syntax as `wait --timeout`),
    /// from `AGENT_RUN_MAX_RUNTIME` or config.toml `max_runtime`. UNSET BY
    /// DEFAULT: `None` means no default limit -- jobs run unbounded unless
    /// a per-job `--max-runtime` (which always wins) or this default applies.
    pub max_runtime: Option<chrono::Duration>,
    pub hindsight_enabled: bool,
    pub hindsight_tag: Option<String>,
    pub hindsight_path: PathBuf,
    pub hindsight_auto_recall: bool,
    pub hindsight_auto_retain: bool,
    pub hindsight_turn_sync: bool,
    pub hindsight_url: Option<String>,
    pub hindsight_api_key: Option<String>,
    pub hindsight_profile: Option<String>,
    pub http_proxy: Option<String>,
    pub https_proxy: Option<String>,
    pub no_proxy: Option<String>,
    pub remote_control: bool,
    pub remote_control_autostart: bool,
    pub remote_control_check_secs: u64,
    pub remote_control_name: Option<String>,
    /// Default engine id for jobs (engine selection precedence level 3,
    /// per-role fallback; unused until E3 routes jobs behind the trait).
    pub default_engine: Option<String>,
    /// Default engine id for sessions (same precedence; unused until E2/E5).
    pub default_session_engine: Option<String>,
    /// Minimum seconds between two A2A `SendMessage` interrupts of the same
    /// job (see [`DEFAULT_A2A_INTERRUPT_MIN_SECS`]); `0` disables the interval.
    pub a2a_interrupt_min_secs: u64,
    /// Whether a job that belongs to an A2A mesh is launched in live mode: its
    /// `antigravity` process reads A2A messages from its stdin pipe (`--print ""
    /// --input-format stream-json`) and an inbound message is delivered to the
    /// RUNNING process as an NDJSON line instead of killing and resuming it.
    /// When this is on, a job is live-eligible only when the worker is itself
    /// a mesh member (its host is a jobset member) or the job was explicitly
    /// started into a jobset (`kubeadp-cli job start --jobset`). `false` forces the
    /// interrupt-and-resume path for every job.
    pub a2a_live_stdin: bool,
    /// How long (seconds) a live job's stdin stays open after its last
    /// delivered message / job-log write before the watchdog closes it (EOF),
    /// letting antigravity finish the turn and the job go `Done` through the normal
    /// classifier. `0` means never close. Non-zero values below
    /// [`MIN_A2A_LIVE_IDLE_SECS`] are clamped up.
    pub a2a_live_idle_secs: u64,
    /// Escalation-ladder ack window (seconds) for inbound A2A messages: how
    /// long a message may stay queued before the ladder escalates to
    /// `idle_turn` (only with the run idle at a turn boundary). Below it the
    /// hook channel delivers at the next boundary (design §7.14, phase 2).
    pub a2a_ack_secs: u64,
    /// Escalation-ladder force timeout (seconds, `0` = never): how long a
    /// message may stay queued before the ladder escalates to the explicit
    /// `interrupt` step (the kill-and-resume of §7.11).
    pub a2a_force_secs: u64,
    /// TTL (seconds) for uninjected inbound A2A messages in a run's inbox:
    /// past it the message stops being served and the sender's task fails
    /// with a clear reason.
    pub a2a_inbox_ttl_secs: u64,
    /// Whether the user-visible A2A echo is ON (3.7): the Claude Code
    /// hooks additionally answer a top-level `systemMessage` per incoming
    /// message and the outgoing `send_message`/`reply` tools echo themselves
    /// (see [`DEFAULT_A2A_ECHO`]). `false` turns the echo off
    /// everywhere; the full framed text stays in the model channel either way.
    pub a2a_echo: bool,
    /// Quota policy and enforcement settings (`[quota]` / `KUBEADP_QUOTA_*`).
    #[serde(default)]
    pub quota: crate::core::quota::QuotaPolicyConfig,
    /// Conversation compaction settings (`[compaction]` / `KUBEADP_COMPACTION_*`).
    #[serde(default)]
    pub compaction: CompactionConfig,
    /// Per-process boot UUID, stable within a process and distinct across restarts.
    #[serde(skip, default = "generate_boot_id")]
    pub boot_id: String,
}

fn generate_boot_id() -> String {
    uuid::Uuid::new_v4().to_string()
}

impl Default for Config {
    fn default() -> Self {
        let workspace_root = PathBuf::from(DEFAULT_WORKSPACE_ROOT);
        let state_root = expand_path(DEFAULT_STATE_ROOT, &workspace_root);
        Self {
            config_path: default_config_file_path(),
            workspace_root: workspace_root.clone(),
            jobs_dir_name: DEFAULT_JOBS_DIR_NAME.to_string(),
            antigravity_path: PathBuf::from(DEFAULT_ANTIGRAVITY_PATH),
            claude_code_path: PathBuf::from(DEFAULT_CLAUDE_PATH),
            opencode_path: PathBuf::from(DEFAULT_OPENCODE_PATH),
            default_model: None,
            default_effort: None,
            default_base_branch: DEFAULT_BASE_BRANCH.to_string(),
            state_root,
            repos_root: expand_path(DEFAULT_REPOS_ROOT_TEMPLATE, &workspace_root),
            home: PathBuf::from(DEFAULT_SANDBOX_HOME),
            antigravity_home: None,
            antigravity_mcp_source: None,
            sandbox_home: PathBuf::from(DEFAULT_SANDBOX_HOME),
            sandbox_ro_paths: Vec::new(),
            sandbox_env_allow: Vec::new(),
            gc_max_age_days: DEFAULT_GC_MAX_AGE_DAYS,
            max_parallel: DEFAULT_MAX_PARALLEL,
            shutdown_grace_secs: DEFAULT_SHUTDOWN_GRACE_SECS,
            launch_timeout_secs: DEFAULT_LAUNCH_TIMEOUT_SECS,
            stall_minutes: DEFAULT_STALL_MINUTES,
            max_runtime: None,
            hindsight_enabled: false,
            hindsight_tag: None,
            hindsight_path: PathBuf::from(DEFAULT_HINDSIGHT_PATH),
            hindsight_auto_recall: false,
            hindsight_auto_retain: false,
            hindsight_turn_sync: false,
            hindsight_url: None,
            hindsight_api_key: None,
            hindsight_profile: None,
            http_proxy: None,
            https_proxy: None,
            no_proxy: None,
            remote_control: false,
            remote_control_autostart: false,
            remote_control_check_secs: DEFAULT_REMOTE_CONTROL_CHECK_SECS,
            remote_control_name: None,
            default_engine: None,
            default_session_engine: None,
            a2a_interrupt_min_secs: DEFAULT_A2A_INTERRUPT_MIN_SECS,
            a2a_live_stdin: DEFAULT_A2A_LIVE_STDIN,
            a2a_live_idle_secs: DEFAULT_A2A_LIVE_IDLE_SECS,
            a2a_ack_secs: DEFAULT_A2A_ACK_SECS,
            a2a_force_secs: DEFAULT_A2A_FORCE_SECS,
            a2a_inbox_ttl_secs: DEFAULT_A2A_INBOX_TTL_SECS,
            a2a_echo: DEFAULT_A2A_ECHO,
            quota: crate::core::quota::QuotaPolicyConfig::default(),
            compaction: CompactionConfig::default(),
            boot_id: generate_boot_id(),
        }
    }
}

impl Config {
    /// Loads configuration respecting the precedence hierarchy:
    /// Environment variables (`AGENT_RUN_*`) > TOML config file > Built-in defaults.
    pub fn load() -> Result<Self> {
        Self::load_with_scan(true)
    }

    /// Loads configuration skipping the startup status scan.
    ///
    /// The worker daemon uses this so it can run the interrupted-job
    /// continuation scan itself (before any job's terminal status is persisted,
    /// otherwise the "interrupted by restart" signal is lost). Every other
    /// caller uses [`Config::load`] which performs the standard startup scan.
    pub fn load_skipping_startup_scan() -> Result<Self> {
        Self::load_with_scan(false)
    }

    fn load_with_scan(run_startup_scan: bool) -> Result<Self> {
        let env_vars: HashMap<String, String> = std::env::vars().collect();
        Self::load_with_env_inner(&env_vars, run_startup_scan)
    }

    /// Resolves the config file path respecting `AGENT_RUN_CONFIG` > default path.
    pub fn resolve_config_path(env_vars: &HashMap<String, String>) -> Option<PathBuf> {
        env_vars
            .get("AGENT_RUN_CONFIG")
            .map(|s| expand_path(s, Path::new(DEFAULT_WORKSPACE_ROOT)))
            .or_else(default_config_file_path)
    }

    /// Internal loader accepting explicit environment map (for testing and isolation).
    pub fn load_with_env(env_vars: &HashMap<String, String>) -> Result<Self> {
        Self::load_with_env_inner(env_vars, true)
    }

    fn load_with_env_inner(
        env_vars: &HashMap<String, String>,
        run_startup_scan: bool,
    ) -> Result<Self> {
        // 1. Determine config file path
        let config_path: Option<PathBuf> = Self::resolve_config_path(env_vars);

        // 2. Read config file if exists
        let file_cfg = if let Some(path) = &config_path {
            if path.exists() {
                let content = std::fs::read_to_string(path)
                    .with_context(|| format!("Failed to read config file at {}", path.display()))?;
                match parse_known::<ConfigFile, _>("config.toml", toml::Deserializer::new(&content))
                {
                    Ok(cfg) => cfg,
                    Err(e) => {
                        anyhow::bail!(
                            "Failed to parse TOML config file at {}: {}",
                            path.display(),
                            e
                        );
                    }
                }
            } else {
                ConfigFile::default()
            }
        } else {
            ConfigFile::default()
        };

        // 3. Resolve workspace_root first (since state_root template can reference it)
        let workspace_root_raw = env_vars
            .get("AGENT_RUN_WORKSPACE_ROOT")
            .cloned()
            .or_else(|| file_cfg.workspace_root.clone())
            .unwrap_or_else(|| DEFAULT_WORKSPACE_ROOT.to_string());
        let workspace_root = expand_path(&workspace_root_raw, Path::new(DEFAULT_WORKSPACE_ROOT));

        // 4. Resolve jobs_dir_name
        let jobs_dir_name_raw = env_vars
            .get("AGENT_RUN_JOBS_DIR_NAME")
            .cloned()
            .or_else(|| file_cfg.jobs_dir_name.clone());
        let jobs_dir_name = jobs_dir_name_raw
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| DEFAULT_JOBS_DIR_NAME.to_string());

        // 5. Resolve binary paths
        let antigravity_path_raw = env_vars
            .get("AGENT_RUN_ANTIGRAVITY_PATH")
            .cloned()
            .or_else(|| file_cfg.antigravity_path.clone())
            .unwrap_or_else(|| DEFAULT_ANTIGRAVITY_PATH.to_string());
        let antigravity_path = expand_path(&antigravity_path_raw, &workspace_root);

        let claude_code_path_raw = env_vars
            .get("AGENT_RUN_CLAUDE_CODE_PATH")
            .cloned()
            .or_else(|| file_cfg.claude_code_path.clone())
            .unwrap_or_else(|| DEFAULT_CLAUDE_PATH.to_string());
        let claude_code_path = expand_path(&claude_code_path_raw, &workspace_root);

        let opencode_path_raw = env_vars
            .get("AGENT_RUN_OPENCODE_PATH")
            .cloned()
            .or_else(|| file_cfg.opencode_path.clone())
            .unwrap_or_else(|| DEFAULT_OPENCODE_PATH.to_string());
        let opencode_path = expand_path(&opencode_path_raw, &workspace_root);

        // 6. Resolve model and effort
        let default_model_raw = env_vars
            .get("AGENT_RUN_DEFAULT_MODEL")
            .cloned()
            .or_else(|| file_cfg.default_model.clone());
        let default_model = default_model_raw.and_then(|m| {
            let trimmed = m.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let default_effort_raw = env_vars
            .get("AGENT_RUN_DEFAULT_EFFORT")
            .cloned()
            .or_else(|| file_cfg.default_effort.clone());
        let default_effort = default_effort_raw.and_then(|e| {
            let trimmed = e.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        // 7. Resolve default_base_branch
        let default_base_branch_raw = env_vars
            .get("AGENT_RUN_DEFAULT_BASE_BRANCH")
            .cloned()
            .or_else(|| file_cfg.default_base_branch.clone());
        let default_base_branch = default_base_branch_raw
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| DEFAULT_BASE_BRANCH.to_string());

        // 8. Resolve state_root (config file, state database, and logs all live under it)
        let state_root_raw = env_vars
            .get("AGENT_RUN_STATE_ROOT")
            .cloned()
            .or_else(|| file_cfg.state_root.clone())
            .unwrap_or_else(|| DEFAULT_STATE_ROOT.to_string());
        let state_root = expand_path(&state_root_raw, &workspace_root);

        // 8b. Resolve repos_root (root of the per-project private bare
        // repositories that own job worktrees). Like state_root it may use
        // the `{workspace_root}` placeholder.
        let repos_root_raw = env_vars
            .get("AGENT_RUN_REPOS_ROOT")
            .cloned()
            .or_else(|| file_cfg.repos_root.clone());
        let repos_root = match repos_root_raw {
            Some(raw) if !raw.trim().is_empty() => expand_path(raw.trim(), &workspace_root),
            _ => expand_path(DEFAULT_REPOS_ROOT_TEMPLATE, &workspace_root),
        };

        // 8b2. Resolve process home directory (HOME env var, read once here).
        let home = env_vars
            .get("HOME")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
            .map(PathBuf::from)
            .or_else(dirs::home_dir)
            .unwrap_or_else(|| PathBuf::from(DEFAULT_SANDBOX_HOME));

        // 8c. Resolve antigravity_home (KUBEADP_ANTIGRAVITY_HOME override)
        let antigravity_home_raw = env_vars.get("KUBEADP_ANTIGRAVITY_HOME").cloned();
        let antigravity_home = antigravity_home_raw
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .map(|s| expand_path(&s, &workspace_root));

        // 8c2. Resolve antigravity_mcp_source (AGENT_RUN_ANTIGRAVITY_MCP_SOURCE)
        let antigravity_mcp_source = env_vars
            .get("AGENT_RUN_ANTIGRAVITY_MCP_SOURCE")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
            .map(PathBuf::from);

        // 8d. Resolve sandbox_home (KUBEADP_SANDBOX_HOME override)
        let sandbox_home = match env_vars.get("KUBEADP_SANDBOX_HOME").map(|s| s.trim()) {
            Some(raw) if !raw.is_empty() => expand_path(raw, &workspace_root),
            _ => PathBuf::from(DEFAULT_SANDBOX_HOME),
        };

        // 8e. Resolve sandbox_ro_paths (KUBEADP_SANDBOX_RO_PATHS override or file)
        let sandbox_ro_paths = match env_vars.get("KUBEADP_SANDBOX_RO_PATHS").map(|s| s.trim()) {
            Some(raw) if !raw.is_empty() => {
                crate::sandbox::parse_sandbox_ro_paths(raw).map_err(|e| anyhow::anyhow!("{e}"))?
            }
            _ => Vec::new(),
        };

        // 8f. Resolve sandbox_env_allow (KUBEADP_SANDBOX_ENV_ALLOW override or file)
        let sandbox_env_allow = match env_vars.get("KUBEADP_SANDBOX_ENV_ALLOW").map(|s| s.trim()) {
            Some(raw) if !raw.is_empty() => {
                crate::sandbox::parse_sandbox_env_allow(raw).map_err(|e| anyhow::anyhow!("{e}"))?
            }
            _ => Vec::new(),
        };

        // 9. Resolve gc_max_age_days
        let gc_max_age_days = if let Some(env_val) = env_vars.get("AGENT_RUN_GC_MAX_AGE_DAYS") {
            let clean = env_val.trim();
            clean.parse::<u64>().map_err(|_| {
                anyhow::anyhow!(
                    "Invalid value for AGENT_RUN_GC_MAX_AGE_DAYS: '{}' (expected a positive integer)",
                    env_val
                )
            })?
        } else {
            file_cfg.gc_max_age_days.unwrap_or(DEFAULT_GC_MAX_AGE_DAYS)
        };

        // 10. Resolve max_parallel
        let max_parallel = if let Some(env_val) = env_vars.get("AGENT_RUN_MAX_PARALLEL") {
            let clean = env_val.trim();
            clean.parse::<u32>().map_err(|_| {
                anyhow::anyhow!(
                    "Invalid value for AGENT_RUN_MAX_PARALLEL: '{}' (expected a positive integer)",
                    env_val
                )
            })?
        } else {
            file_cfg.max_parallel.unwrap_or(DEFAULT_MAX_PARALLEL)
        };

        // 10b. Resolve shutdown_grace_secs
        let shutdown_grace_secs = if let Some(env_val) = env_vars.get("AGENT_RUN_SHUTDOWN_GRACE") {
            let clean = env_val.trim();
            clean.parse::<u64>().map_err(|_| {
                anyhow::anyhow!(
                    "Invalid value for AGENT_RUN_SHUTDOWN_GRACE: '{}' (expected a non-negative integer)",
                    env_val
                )
            })?
        } else {
            file_cfg
                .shutdown_grace_secs
                .unwrap_or(DEFAULT_SHUTDOWN_GRACE_SECS)
        };

        // 10c. Resolve launch_timeout_secs. Unlike the fail-loud numeric
        // settings above, an invalid or non-positive value here falls back to
        // the file/default with a warning: a mistyped launch timeout must not
        // be able to make every `kubeadp-cli job start` fail during a deploy.
        let launch_timeout_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_LAUNCH_TIMEOUT_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) if secs > 0 => secs,
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_LAUNCH_TIMEOUT_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg
                        .launch_timeout_secs
                        .unwrap_or(DEFAULT_LAUNCH_TIMEOUT_SECS)
                }
            }
        } else {
            file_cfg
                .launch_timeout_secs
                .unwrap_or(DEFAULT_LAUNCH_TIMEOUT_SECS)
        };

        // 10d. Resolve stall_minutes (same warn-and-fallback pattern as
        // launch_timeout_secs above: a mistyped stall threshold must not
        // break `status`/`list`/`info`).
        let stall_minutes = if let Some(env_val) = env_vars
            .get("AGENT_RUN_STALL_MINUTES")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(mins) if mins >= 1 => mins,
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_STALL_MINUTES",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg.stall_minutes.unwrap_or(DEFAULT_STALL_MINUTES)
                }
            }
        } else {
            file_cfg.stall_minutes.unwrap_or(DEFAULT_STALL_MINUTES)
        };

        // 10e. Resolve a2a_interrupt_min_secs: the per-job minimum interval
        // between two A2A `SendMessage` interrupts. `0` (a deliberate
        // disabling of the interval) is valid; anything unparseable falls back
        // with a warning, so a mistyped value cannot disable it or make the
        // worker refuse to start.
        let a2a_interrupt_min_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_A2A_INTERRUPT_MIN_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) => secs,
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_A2A_INTERRUPT_MIN_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg
                        .a2a_interrupt_min_secs
                        .unwrap_or(DEFAULT_A2A_INTERRUPT_MIN_SECS)
                }
            }
        } else {
            file_cfg
                .a2a_interrupt_min_secs
                .unwrap_or(DEFAULT_A2A_INTERRUPT_MIN_SECS)
        };

        // 10e2. Resolve a2a_live_stdin: whether a meshed job is launched in
        // live mode (stdin pipe for A2A messages) instead of always using the
        // interrupt-and-resume path. Boolean env values parse exactly like the
        // other boolean settings; an unparseable value fails loud (a mistyped
        // flag defaulting one way could silently change inter-A2A delivery
        // behaviour either direction, so there is no silent fallback).
        let a2a_live_stdin = if let Some(env_val) = env_vars.get("AGENT_RUN_A2A_LIVE_STDIN") {
            parse_bool_env("AGENT_RUN_A2A_LIVE_STDIN", env_val)?
        } else {
            file_cfg.a2a_live_stdin.unwrap_or(DEFAULT_A2A_LIVE_STDIN)
        };

        // 10e3. Resolve a2a_live_idle_secs: how long a live job's stdin stays
        // open after its last activity before the watchdog closes it (EOF).
        // `0` (never close) is valid; non-zero values below the floor are
        // clamped up so a live channel is never closed before antigravity can flush
        // its current turn; anything unparseable falls back with a warning.
        let a2a_live_idle_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_A2A_LIVE_IDLE_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(0) => 0,
                Ok(secs) => secs.max(MIN_A2A_LIVE_IDLE_SECS),
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_A2A_LIVE_IDLE_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    let v = file_cfg
                        .a2a_live_idle_secs
                        .unwrap_or(DEFAULT_A2A_LIVE_IDLE_SECS);
                    if v == 0 {
                        0
                    } else {
                        v.max(MIN_A2A_LIVE_IDLE_SECS)
                    }
                }
            }
        } else {
            let v = file_cfg
                .a2a_live_idle_secs
                .unwrap_or(DEFAULT_A2A_LIVE_IDLE_SECS);
            if v == 0 {
                0
            } else {
                v.max(MIN_A2A_LIVE_IDLE_SECS)
            }
        };

        // 10e4. Resolve a2a_ack_secs: the ladder's ack window (design §7.14).
        // `0` is valid (escalate the moment the run is idle); anything
        // unparseable falls back with a warning.
        let a2a_ack_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_A2A_ACK_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) => secs,
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_A2A_ACK_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg.a2a_ack_secs.unwrap_or(DEFAULT_A2A_ACK_SECS)
                }
            }
        } else {
            file_cfg.a2a_ack_secs.unwrap_or(DEFAULT_A2A_ACK_SECS)
        };

        // 10e5. Resolve a2a_force_secs: the ladder's force timeout. `0` (the
        // deliberate default: never kill) is valid; anything unparseable
        // falls back with a warning.
        let a2a_force_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_A2A_FORCE_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) => secs,
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_A2A_FORCE_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg.a2a_force_secs.unwrap_or(DEFAULT_A2A_FORCE_SECS)
                }
            }
        } else {
            file_cfg.a2a_force_secs.unwrap_or(DEFAULT_A2A_FORCE_SECS)
        };

        // 10e6. Resolve a2a_inbox_ttl_secs: the TTL for uninjected inbound
        // A2A messages. Values below the floor are clamped up (a tiny TTL
        // would drop all delivery); anything unparseable falls back.
        let a2a_inbox_ttl_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_A2A_INBOX_TTL_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) => secs.max(MIN_A2A_INBOX_TTL_SECS),
                _ => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_A2A_INBOX_TTL_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg
                        .a2a_inbox_ttl_secs
                        .unwrap_or(DEFAULT_A2A_INBOX_TTL_SECS)
                        .max(MIN_A2A_INBOX_TTL_SECS)
                }
            }
        } else {
            file_cfg
                .a2a_inbox_ttl_secs
                .unwrap_or(DEFAULT_A2A_INBOX_TTL_SECS)
                .max(MIN_A2A_INBOX_TTL_SECS)
        };

        // 10e7. Resolve a2a_echo: whether the user-visible A2A echo is ON
        // (3.7). Boolean env values parse exactly like the other
        // boolean settings; an unparseable value fails loud (a mistyped flag
        // defaulting one way could silently flip the visible echo, with no
        // reset point for the transcript).
        let a2a_echo = if let Some(env_val) = env_vars.get("AGENT_RUN_A2A_ECHO") {
            parse_bool_env("AGENT_RUN_A2A_ECHO", env_val)?
        } else {
            file_cfg.a2a_echo.unwrap_or(DEFAULT_A2A_ECHO)
        };

        // 10f. Resolve max_runtime (the server-wide DEFAULT job runtime).
        // UNSET BY DEFAULT: absent/empty means no default limit, jobs run
        // unbounded -- unlike the settings above there is NO fallback value,
        // so `None` survives all the way down. An invalid non-empty value is
        // a loud error: it only affects newly started jobs, and a mistyped
        // limit silently disabling enforcement would be worse.
        let max_runtime = match env_vars
            .get("AGENT_RUN_MAX_RUNTIME")
            .cloned()
            .or_else(|| file_cfg.max_runtime.clone())
        {
            Some(raw) if !raw.trim().is_empty() => {
                Some(
                    crate::core::commands::gc::parse_duration_string(raw.trim()).with_context(|| {
                        format!(
                            "Invalid max_runtime value '{}': expected a duration like '30m', '2h', or '14d'",
                            raw
                        )
                    })?,
                )
            }
            _ => None,
        };

        // 11. Resolve hindsight settings
        let hindsight_enabled_env = env_vars
            .get("AGENT_RUN_HINDSIGHT")
            .or_else(|| env_vars.get("AGENT_RUN_HINDSIGHT_ENABLED"));
        let mut hindsight_enabled = if let Some(env_val) = hindsight_enabled_env {
            parse_bool_env("AGENT_RUN_HINDSIGHT", env_val)?
        } else {
            file_cfg.hindsight_enabled.unwrap_or(false)
        };

        let hindsight_tag_raw = env_vars
            .get("AGENT_RUN_HINDSIGHT_TAG")
            .cloned()
            .or_else(|| file_cfg.hindsight_tag.clone());
        let hindsight_tag = hindsight_tag_raw.and_then(|t| {
            let trimmed = t.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let hindsight_path_raw = env_vars
            .get("AGENT_RUN_HINDSIGHT_PATH")
            .cloned()
            .or_else(|| file_cfg.hindsight_path.clone())
            .unwrap_or_else(|| DEFAULT_HINDSIGHT_PATH.to_string());
        let hindsight_path = expand_path(&hindsight_path_raw, &workspace_root);

        let hindsight_auto_recall =
            if let Some(env_val) = env_vars.get("AGENT_RUN_HINDSIGHT_AUTO_RECALL") {
                parse_bool_env("AGENT_RUN_HINDSIGHT_AUTO_RECALL", env_val)?
            } else {
                file_cfg.hindsight_auto_recall.unwrap_or(false)
            };

        let hindsight_auto_retain =
            if let Some(env_val) = env_vars.get("AGENT_RUN_HINDSIGHT_AUTO_RETAIN") {
                parse_bool_env("AGENT_RUN_HINDSIGHT_AUTO_RETAIN", env_val)?
            } else {
                file_cfg.hindsight_auto_retain.unwrap_or(false)
            };

        // If auto_recall or auto_retain is enabled while hindsight is disabled,
        // hindsight is implied enabled.
        let hindsight_turn_sync =
            if let Some(env_val) = env_vars.get("AGENT_RUN_HINDSIGHT_TURN_SYNC") {
                parse_bool_env("AGENT_RUN_HINDSIGHT_TURN_SYNC", env_val)?
            } else {
                file_cfg.hindsight_turn_sync.unwrap_or(false)
            };

        if hindsight_auto_recall || hindsight_auto_retain {
            hindsight_enabled = true;
        }

        let hindsight_url_raw = env_vars
            .get("AGENT_RUN_HINDSIGHT_URL")
            .cloned()
            .or_else(|| file_cfg.hindsight_url.clone());
        let hindsight_url = hindsight_url_raw.and_then(|u| {
            let trimmed = u.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let hindsight_api_key_raw = env_vars
            .get("AGENT_RUN_HINDSIGHT_API_KEY")
            .cloned()
            .or_else(|| file_cfg.hindsight_api_key.clone());
        let hindsight_api_key = hindsight_api_key_raw.and_then(|k| {
            let trimmed = k.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let hindsight_profile_raw = env_vars
            .get("AGENT_RUN_HINDSIGHT_PROFILE")
            .cloned()
            .or_else(|| file_cfg.hindsight_profile.clone());
        let hindsight_profile = hindsight_profile_raw.and_then(|p| {
            let trimmed = p.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        // 12. Resolve proxy settings:
        // Precedence: env AGENT_RUN_*_PROXY > TOML *_proxy > standard env *_PROXY / *_proxy (case-insensitive)
        let http_proxy_raw = env_vars
            .get("AGENT_RUN_HTTP_PROXY")
            .cloned()
            .or_else(|| file_cfg.http_proxy.clone())
            .or_else(|| get_env_case_insensitive(env_vars, "http_proxy"));
        let http_proxy = http_proxy_raw.and_then(|s| {
            let trimmed = s.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let https_proxy_raw = env_vars
            .get("AGENT_RUN_HTTPS_PROXY")
            .cloned()
            .or_else(|| file_cfg.https_proxy.clone())
            .or_else(|| get_env_case_insensitive(env_vars, "https_proxy"));
        let https_proxy = https_proxy_raw.and_then(|s| {
            let trimmed = s.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        let no_proxy_raw = env_vars
            .get("AGENT_RUN_NO_PROXY")
            .cloned()
            .or_else(|| file_cfg.no_proxy.clone())
            .or_else(|| get_env_case_insensitive(env_vars, "no_proxy"));
        let no_proxy = no_proxy_raw.and_then(|s| {
            let trimmed = s.trim().to_string();
            if trimmed.is_empty() {
                None
            } else {
                Some(trimmed)
            }
        });

        // 13. Resolve remote_control
        let remote_control = if let Some(env_val) = env_vars.get("AGENT_RUN_REMOTE_CONTROL") {
            parse_bool_env("AGENT_RUN_REMOTE_CONTROL", env_val)?
        } else {
            file_cfg.remote_control.unwrap_or(false)
        };

        // 13b. Resolve remote_control_autostart
        let remote_control_autostart =
            if let Some(env_val) = env_vars.get("AGENT_RUN_REMOTE_CONTROL_AUTOSTART") {
                parse_bool_env("AGENT_RUN_REMOTE_CONTROL_AUTOSTART", env_val)?
            } else {
                file_cfg.remote_control_autostart.unwrap_or(false)
            };

        // 13d. Resolve remote_control_name
        let remote_control_name = env_vars
            .get("AGENT_RUN_REMOTE_CONTROL_NAME")
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .or_else(|| {
                file_cfg
                    .remote_control_name
                    .as_deref()
                    .map(|s| s.trim().to_string())
                    .filter(|s| !s.is_empty())
            });

        // 13c. Resolve remote_control_check_secs
        let remote_control_check_secs = if let Some(env_val) = env_vars
            .get("AGENT_RUN_REMOTE_CONTROL_CHECK_SECS")
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            match env_val.parse::<u64>() {
                Ok(secs) if secs >= MIN_REMOTE_CONTROL_CHECK_SECS => secs,
                Ok(_secs) => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_REMOTE_CONTROL_CHECK_SECS",
                        min = MIN_REMOTE_CONTROL_CHECK_SECS,
                        error = "value below minimum",
                        action = "degraded",
                        "value is below minimum; clamping"
                    );
                    MIN_REMOTE_CONTROL_CHECK_SECS
                }
                Err(_) => {
                    tracing::warn!(
                        component = "config",
                        env = "AGENT_RUN_REMOTE_CONTROL_CHECK_SECS",
                        value = ?env_val,
                        error = "invalid numeric value",
                        action = "ignored",
                        "ignoring invalid value; using the default"
                    );
                    file_cfg
                        .remote_control_check_secs
                        .unwrap_or(DEFAULT_REMOTE_CONTROL_CHECK_SECS)
                        .max(MIN_REMOTE_CONTROL_CHECK_SECS)
                }
            }
        } else {
            file_cfg
                .remote_control_check_secs
                .unwrap_or(DEFAULT_REMOTE_CONTROL_CHECK_SECS)
                .max(MIN_REMOTE_CONTROL_CHECK_SECS)
        };

        // 13d. Resolve engine selection defaults (E1). These feed the
        // engine registry selection precedence level 3 (per-role default)
        // once E3/E5 route jobs/sessions behind the engine trait; until then
        // they are unused configuration. Empty strings resolve to None.
        let default_engine = env_vars
            .get("AGENT_RUN_DEFAULT_ENGINE")
            .cloned()
            .or_else(|| file_cfg.default_engine.clone())
            .and_then(|s| {
                let trimmed = s.trim().to_string();
                if trimmed.is_empty() {
                    None
                } else {
                    Some(trimmed)
                }
            });

        let default_session_engine = env_vars
            .get("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE")
            .cloned()
            .or_else(|| file_cfg.default_session_engine.clone())
            .and_then(|s| {
                let trimmed = s.trim().to_string();
                if trimmed.is_empty() {
                    None
                } else {
                    Some(trimmed)
                }
            });

        // Ensure the state directory and SQLite state database exist so that any
        // command can auto-create the layout on first use (init is not required).
        crate::core::job::ensure_state_store(&state_root)?;
        // The job-status startup scan (recompute non-terminal job statuses
        // after a crash) is O(all jobs, each with a log-tail read), so run it
        // once per process on the first config load (the daemon/CLI entry),
        // not on every per-request config reload. The worker daemon opts out
        // (`load_skipping_startup_scan`) so it can run the interrupted-job
        // continuation scan first, before these terminal statuses are persisted.
        if run_startup_scan && !STARTUP_SCAN_DONE.swap(true, std::sync::atomic::Ordering::SeqCst) {
            let _ = crate::core::job::startup_scan(&state_root);
        }

        Ok(Config {
            config_path,
            workspace_root,
            jobs_dir_name,
            antigravity_path,
            claude_code_path,
            opencode_path,
            default_model,
            default_effort,
            default_base_branch,
            state_root,
            repos_root,
            home,
            antigravity_home,
            antigravity_mcp_source,
            sandbox_home,
            sandbox_ro_paths,
            sandbox_env_allow,
            gc_max_age_days,
            max_parallel,
            shutdown_grace_secs,
            launch_timeout_secs,
            stall_minutes,
            max_runtime,
            hindsight_enabled,
            hindsight_tag,
            hindsight_path,
            hindsight_auto_recall,
            hindsight_auto_retain,
            hindsight_turn_sync,
            hindsight_url,
            hindsight_api_key,
            hindsight_profile,
            http_proxy,
            https_proxy,
            no_proxy,
            remote_control,
            remote_control_autostart,
            remote_control_check_secs,
            remote_control_name,
            default_engine,
            default_session_engine,
            a2a_interrupt_min_secs,
            a2a_live_stdin,
            a2a_live_idle_secs,
            a2a_ack_secs,
            a2a_force_secs,
            a2a_inbox_ttl_secs,
            a2a_echo,
            quota: resolve_quota_policy(file_cfg.quota.as_ref(), env_vars),
            compaction: resolve_compaction_policy(file_cfg.compaction.as_ref(), env_vars),
            boot_id: generate_boot_id(),
        })
    }
}

/// Deserializes a configuration document. A key that is not known is ignored with a warning
/// (an older agent must start with a newer operator), never silently.
pub(crate) fn parse_known<'de, T, D>(document: &str, deserializer: D) -> Result<T, D::Error>
where
    T: serde::Deserialize<'de>,
    D: serde::Deserializer<'de>,
{
    serde_ignored::deserialize(deserializer, |path| {
        tracing::warn!(component = "config", document = %document, key = %path, error = "unknown configuration key", action = "ignored", "ignoring unknown configuration key");
    })
}

/// Reads a number from the environment; an invalid value is ignored with a warning.
fn number_env<T: std::str::FromStr>(env_vars: &HashMap<String, String>, name: &str) -> Option<T> {
    let raw = env_vars.get(name)?;
    let value = raw.trim().parse().ok();
    if value.is_none() {
        tracing::warn!(component = "config", env = %name, value = ?raw, error = "invalid numeric value", action = "ignored", "ignoring invalid value");
    }
    value
}

fn resolve_quota_policy(
    file: Option<&QuotaConfigFile>,
    env_vars: &HashMap<String, String>,
) -> crate::core::quota::QuotaPolicyConfig {
    let mut p = crate::core::quota::QuotaPolicyConfig::default();
    if let Some(f) = file {
        if let Some(m) = f
            .mode
            .as_deref()
            .and_then(crate::core::quota::QuotaMode::from_str_lossy)
        {
            p.mode = m;
        }
        if let Some(v) = f.five_hour_min_remaining_percent {
            p.five_hour_min_remaining_percent = v;
        }
        if let Some(v) = f.weekly_min_remaining_percent {
            p.weekly_min_remaining_percent = v;
        }
        if let Some(v) = f.weekly_pacing {
            p.weekly_pacing = v;
        }
        if let Some(v) = f.five_hour_reserve_percent {
            p.five_hour_reserve_percent = v;
        }
        if let Some(v) = f.weekly_reserve_percent {
            p.weekly_reserve_percent = v;
        }
        if let Some(v) = f.five_hour_tokens {
            p.budgets.five_hour_tokens = Some(v);
        }
        if let Some(v) = f.five_hour_cost_usd {
            p.budgets.five_hour_cost_usd = Some(v);
        }
        if let Some(v) = f.weekly_tokens {
            p.budgets.weekly_tokens = Some(v);
        }
        if let Some(v) = f.weekly_cost_usd {
            p.budgets.weekly_cost_usd = Some(v);
        }
        if let Some(v) = f
            .account_key
            .as_ref()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            p.account_key = v.to_string();
        }
        if let Some(v) = f.min_refresh_interval_secs {
            p.min_refresh_interval_secs = v;
        }
        if let Some(v) = f.stale_after_secs {
            p.stale_after_secs = v;
        }
        if let Some(v) = f.opencode_tap {
            p.opencode_tap = v;
        }
        if let Some(v) = f.probe_opencode {
            p.probe_opencode = v;
        }
    }

    if let Some(raw) = env_vars.get("KUBEADP_QUOTA_MODE") {
        match crate::core::quota::QuotaMode::from_str_lossy(raw) {
            Some(m) => p.mode = m,
            None => {
                tracing::warn!(component = "config", env = "KUBEADP_QUOTA_MODE", value = ?raw, error = "invalid quota mode", action = "ignored", "ignoring invalid value")
            }
        }
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_FIVE_HOUR_MIN_REMAINING_PERCENT") {
        p.five_hour_min_remaining_percent = v;
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_WEEKLY_MIN_REMAINING_PERCENT") {
        p.weekly_min_remaining_percent = v;
    }
    if let Some(raw) = env_vars.get("KUBEADP_QUOTA_WEEKLY_PACING") {
        match parse_bool_env("KUBEADP_QUOTA_WEEKLY_PACING", raw) {
            Ok(v) => p.weekly_pacing = v,
            Err(e) => {
                tracing::warn!(component = "config", error = %e, action = "ignored", "ignoring invalid flag")
            }
        }
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_FIVE_HOUR_RESERVE_PERCENT") {
        p.five_hour_reserve_percent = v;
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_WEEKLY_RESERVE_PERCENT") {
        p.weekly_reserve_percent = v;
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_FIVE_HOUR_TOKENS") {
        p.budgets.five_hour_tokens = Some(v);
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_FIVE_HOUR_COST_USD") {
        p.budgets.five_hour_cost_usd = Some(v);
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_WEEKLY_TOKENS") {
        p.budgets.weekly_tokens = Some(v);
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_WEEKLY_COST_USD") {
        p.budgets.weekly_cost_usd = Some(v);
    }
    if let Some(v) = env_vars
        .get("KUBEADP_QUOTA_ACCOUNT_KEY")
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        p.account_key = v.to_string();
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_MIN_REFRESH_INTERVAL_SECS") {
        p.min_refresh_interval_secs = v;
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_QUOTA_STALE_AFTER_SECS") {
        p.stale_after_secs = v;
    }
    if let Some(raw) = env_vars.get("KUBEADP_QUOTA_OPENCODE_TAP") {
        match parse_bool_env("KUBEADP_QUOTA_OPENCODE_TAP", raw) {
            Ok(v) => p.opencode_tap = v,
            Err(e) => {
                tracing::warn!(component = "config", error = %e, action = "ignored", "ignoring invalid flag")
            }
        }
    }
    if let Some(raw) = env_vars.get("KUBEADP_QUOTA_PROBE_OPENCODE") {
        match parse_bool_env("KUBEADP_QUOTA_PROBE_OPENCODE", raw) {
            Ok(v) => p.probe_opencode = v,
            Err(e) => {
                tracing::warn!(component = "config", error = %e, action = "ignored", "ignoring invalid flag")
            }
        }
    }
    p
}

fn resolve_compaction_policy(
    file: Option<&CompactionConfigFile>,
    env_vars: &HashMap<String, String>,
) -> CompactionConfig {
    let mut c = CompactionConfig::default();
    if let Some(f) = file {
        if let Some(v) = f.auto {
            c.auto = v;
        }
        if let Some(v) = f.threshold_tokens {
            c.threshold_tokens = Some(v);
        }
        if let Some(v) = f.keep_tokens {
            c.keep_tokens = Some(v);
        }
        if let Some(v) = f.model.as_ref().map(|s| s.trim()).filter(|s| !s.is_empty()) {
            c.model = Some(v.to_string());
        }
        if let Some(v) = f
            .instructions
            .as_ref()
            .map(|s| s.trim())
            .filter(|s| !s.is_empty())
        {
            c.instructions = Some(v.to_string());
        }
        if let Some(v) = f.before_retry {
            c.before_retry = v;
        }
    }

    if let Some(raw) = env_vars.get("KUBEADP_COMPACTION_AUTO") {
        match parse_bool_env("KUBEADP_COMPACTION_AUTO", raw) {
            Ok(v) => c.auto = v,
            Err(e) => {
                tracing::warn!(component = "config", error = %e, action = "ignored", "ignoring invalid flag")
            }
        }
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_COMPACTION_THRESHOLD_TOKENS") {
        c.threshold_tokens = Some(v);
    }
    if let Some(v) = number_env(env_vars, "KUBEADP_COMPACTION_KEEP_TOKENS") {
        c.keep_tokens = Some(v);
    }
    if let Some(v) = env_vars
        .get("KUBEADP_COMPACTION_MODEL")
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        c.model = Some(v.to_string());
    }
    if let Some(v) = env_vars
        .get("KUBEADP_COMPACTION_INSTRUCTIONS")
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        c.instructions = Some(v.to_string());
    }
    if let Some(raw) = env_vars.get("KUBEADP_COMPACTION_BEFORE_RETRY") {
        match parse_bool_env("KUBEADP_COMPACTION_BEFORE_RETRY", raw) {
            Ok(v) => c.before_retry = v,
            Err(e) => {
                tracing::warn!(component = "config", error = %e, action = "ignored", "ignoring invalid flag")
            }
        }
    }
    c
}

/// Decides whether a job is compacted before it is retried.
///
/// Precedence: an explicit `compact` flag on the retry action, then the
/// job's own `compact_before_retry`, then the agent's live default
/// (`before_retry` of the hot-reloaded compaction values, `true` by
/// default). Pass [`Config::compaction_live`] for the agent default so the
/// decision always uses the live values.
pub fn decide_compact_before_retry(
    retry_compact: Option<bool>,
    job_compact_before_retry: Option<bool>,
    compaction: &CompactionConfig,
) -> bool {
    retry_compact
        .or(job_compact_before_retry)
        .unwrap_or(compaction.before_retry)
}

impl Config {
    /// Returns the live compaction settings from the process-wide
    /// [`LiveCompaction`], re-reading the hot-reloaded compaction file on
    /// every call so an operator update applies without a Pod restart. The
    /// values resolved at load are registered once on the first call; a
    /// deleted file falls back to the built-in defaults and an unreadable or
    /// invalid file to the last good values (reported as a failure episode).
    pub fn compaction_live(&self) -> CompactionConfig {
        let live = live_compaction();
        live.seed_once(&self.compaction);
        live.current()
    }
}

/// Atomically writes content to a target file via a temporary file and rename.
pub fn atomic_write(path: &Path, content: impl AsRef<[u8]>) -> Result<()> {
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)
            .with_context(|| format!("Failed to create parent directory for {}", path.display()))?;
    }
    let rand_suffix: u32 = rand::random();
    let tmp_path = path.with_extension(format!("tmp.{}.{}", std::process::id(), rand_suffix));
    std::fs::write(&tmp_path, content.as_ref())
        .with_context(|| format!("Failed to write temporary file at {}", tmp_path.display()))?;
    std::fs::rename(&tmp_path, path).with_context(|| {
        format!(
            "Failed to rename {} to {}",
            tmp_path.display(),
            path.display()
        )
    })?;
    Ok(())
}

/// Parses boolean environment variable values strictly, rejecting invalid strings with an error.
fn parse_bool_env(var_name: &str, val: &str) -> Result<bool> {
    let clean = val.trim();
    if clean.is_empty() {
        return Ok(false);
    }
    match clean.to_lowercase().as_str() {
        "true" | "1" | "yes" => Ok(true),
        "false" | "0" | "no" => Ok(false),
        other => anyhow::bail!(
            "Invalid boolean value for environment variable {}: '{}' (expected 'true', 'false', '1', or '0')",
            var_name,
            other
        ),
    }
}

/// Case-insensitive environment variable lookup in the given map.
fn get_env_case_insensitive(env_vars: &HashMap<String, String>, key: &str) -> Option<String> {
    for (k, v) in env_vars {
        if k.eq_ignore_ascii_case(key) {
            return Some(v.clone());
        }
    }
    None
}

/// Expands `~` to home directory, and replaces `{workspace_root}` placeholder with `workspace_root`.
pub fn expand_path(raw: &str, workspace_root: &Path) -> PathBuf {
    let replaced = raw.replace("{workspace_root}", &workspace_root.to_string_lossy());
    if replaced.starts_with("~/") || replaced == "~" {
        if let Some(home) = dirs::home_dir() {
            if replaced == "~" {
                return home;
            }
            return home.join(&replaced[2..]);
        }
    }
    PathBuf::from(replaced)
}

/// Returns the standard config file path `~/.agent-run/config.toml` (under the default state root).
pub fn default_config_file_path() -> Option<PathBuf> {
    default_state_root().map(|dir| dir.join("config.toml"))
}

/// Returns the default state root directory `~/.agent-run`.
pub fn default_state_root() -> Option<PathBuf> {
    dirs::home_dir().map(|home| home.join(".agent-run"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;
    use tempfile::tempdir;

    fn env_with(pairs: &[(&str, &str)]) -> HashMap<String, String> {
        pairs
            .iter()
            .map(|(k, v)| (k.to_string(), v.to_string()))
            .collect()
    }

    #[test]
    fn test_antigravity_env_override() {
        let mut env = HashMap::new();
        env.insert(
            "AGENT_RUN_ANTIGRAVITY_PATH".to_string(),
            "/tmp/custom-antigravity".to_string(),
        );
        let cfg = Config::load_with_env(&env).expect("load with env");
        assert_eq!(
            cfg.antigravity_path,
            PathBuf::from("/tmp/custom-antigravity")
        );
    }

    #[test]
    fn test_default_config() {
        let env = HashMap::new();
        // Isolate from any real ~/.agent-run/config.toml on the test host.
        let cfg = Config::load_with_env(&env).expect("load defaults");

        assert_eq!(cfg.workspace_root, PathBuf::from("/workspace"));
        assert_eq!(cfg.jobs_dir_name, ".agent-jobs");
        assert_eq!(
            cfg.antigravity_path,
            PathBuf::from("/usr/local/libexec/agy")
        );
        assert_eq!(cfg.default_base_branch, "main");
        assert_eq!(cfg.gc_max_age_days, 14);
        assert_eq!(cfg.max_parallel, 3);
        assert_eq!(cfg.shutdown_grace_secs, 25);
        assert_eq!(cfg.launch_timeout_secs, DEFAULT_LAUNCH_TIMEOUT_SECS);
        assert_eq!(cfg.stall_minutes, DEFAULT_STALL_MINUTES);
        assert!(!cfg.hindsight_enabled);
        assert_eq!(cfg.hindsight_path, PathBuf::from("hindsight"));
        assert_eq!(cfg.a2a_live_stdin, DEFAULT_A2A_LIVE_STDIN);
        assert_eq!(cfg.a2a_live_idle_secs, DEFAULT_A2A_LIVE_IDLE_SECS);
        assert_eq!(cfg.a2a_ack_secs, DEFAULT_A2A_ACK_SECS);
        assert_eq!(cfg.a2a_force_secs, DEFAULT_A2A_FORCE_SECS);
        assert_eq!(cfg.a2a_inbox_ttl_secs, DEFAULT_A2A_INBOX_TTL_SECS);
        assert_eq!(cfg.a2a_echo, DEFAULT_A2A_ECHO, "the echo defaults ON");
    }

    #[test]
    fn test_a2a_echo_env_and_fallback() {
        // Env boolean parses like the other boolean settings.
        let env = env_with(&[("AGENT_RUN_A2A_ECHO", "false")]);
        let cfg = Config::load_with_env(&env).expect("load echo false");
        assert!(!cfg.a2a_echo);
        let env = env_with(&[("AGENT_RUN_A2A_ECHO", "true")]);
        let cfg = Config::load_with_env(&env).expect("load echo true");
        assert!(cfg.a2a_echo);
        // Invalid boolean fails loud (a mistyped flag must not silently flip
        // the visible echo either way).
        let env = env_with(&[("AGENT_RUN_A2A_ECHO", "garbage")]);
        assert!(Config::load_with_env(&env).is_err());
        // Unset falls back to the default (ON).
        let env = HashMap::new();
        let cfg = Config::load_with_env(&env).expect("load echo default");
        assert_eq!(cfg.a2a_echo, DEFAULT_A2A_ECHO);
    }

    #[test]
    fn test_a2a_ladder_keys_env_and_fallback() {
        // Ack window: parsed as-is (0 = escalate the moment the run is idle).
        let env = env_with(&[("AGENT_RUN_A2A_ACK_SECS", "0")]);
        let cfg = Config::load_with_env(&env).expect("load ack 0");
        assert_eq!(cfg.a2a_ack_secs, 0);
        let env = env_with(&[("AGENT_RUN_A2A_ACK_SECS", "120")]);
        let cfg = Config::load_with_env(&env).expect("load ack 120");
        assert_eq!(cfg.a2a_ack_secs, 120);
        let env = env_with(&[("AGENT_RUN_A2A_ACK_SECS", "soon")]);
        let cfg = Config::load_with_env(&env).expect("load invalid ack");
        assert_eq!(cfg.a2a_ack_secs, DEFAULT_A2A_ACK_SECS);

        // Force timeout: 0 = never kill (the default).
        let env = env_with(&[("AGENT_RUN_A2A_FORCE_SECS", "300")]);
        let cfg = Config::load_with_env(&env).expect("load force 300");
        assert_eq!(cfg.a2a_force_secs, 300);
        let env = env_with(&[("AGENT_RUN_A2A_FORCE_SECS", "soon")]);
        let cfg = Config::load_with_env(&env).expect("load invalid force");
        assert_eq!(cfg.a2a_force_secs, DEFAULT_A2A_FORCE_SECS);

        // Inbox TTL: a sub-floor value is clamped up (a tiny TTL would drop
        // all delivery); an unparseable value falls back to the default.
        let env = env_with(&[("AGENT_RUN_A2A_INBOX_TTL_SECS", "1")]);
        let cfg = Config::load_with_env(&env).expect("load ttl 1");
        assert_eq!(cfg.a2a_inbox_ttl_secs, MIN_A2A_INBOX_TTL_SECS);
        let env = env_with(&[("AGENT_RUN_A2A_INBOX_TTL_SECS", "7200")]);
        let cfg = Config::load_with_env(&env).expect("load ttl 7200");
        assert_eq!(cfg.a2a_inbox_ttl_secs, 7200);
        let env = env_with(&[("AGENT_RUN_A2A_INBOX_TTL_SECS", "soon")]);
        let cfg = Config::load_with_env(&env).expect("load invalid ttl");
        assert_eq!(cfg.a2a_inbox_ttl_secs, DEFAULT_A2A_INBOX_TTL_SECS);
    }

    #[test]
    fn test_a2a_live_keys_env_and_fallback() {
        // Env booleans parse like the other boolean settings.
        let env = env_with(&[("AGENT_RUN_A2A_LIVE_STDIN", "false")]);
        let cfg = Config::load_with_env(&env).expect("load bool env");
        assert!(!cfg.a2a_live_stdin);

        // Invalid boolean fails loud (a mistyped default must not silently
        // flip either way).
        let env = env_with(&[("AGENT_RUN_A2A_LIVE_STDIN", "maybe")]);
        assert!(Config::load_with_env(&env).is_err());

        // Idle: 0 = never close; a non-zero sub-floor value is clamped up.
        let env = env_with(&[("AGENT_RUN_A2A_LIVE_IDLE_SECS", "0")]);
        let cfg = Config::load_with_env(&env).expect("load idle 0");
        assert_eq!(cfg.a2a_live_idle_secs, 0);

        let env = env_with(&[("AGENT_RUN_A2A_LIVE_IDLE_SECS", "1")]);
        let cfg = Config::load_with_env(&env).expect("load idle 1");
        assert_eq!(cfg.a2a_live_idle_secs, MIN_A2A_LIVE_IDLE_SECS);

        let env = env_with(&[("AGENT_RUN_A2A_LIVE_IDLE_SECS", "333")]);
        let cfg = Config::load_with_env(&env).expect("load idle 333");
        assert_eq!(cfg.a2a_live_idle_secs, 333);

        // Unparseable idle falls back to the default (not fail-loud): a
        // mistyped idle must not refuse to start the worker.
        let env = env_with(&[("AGENT_RUN_A2A_LIVE_IDLE_SECS", "soon")]);
        let cfg = Config::load_with_env(&env).expect("load invalid idle");
        assert_eq!(cfg.a2a_live_idle_secs, DEFAULT_A2A_LIVE_IDLE_SECS);
    }

    #[test]
    fn test_layering_precedence_env_over_file_over_default() {
        let temp_dir = tempdir().unwrap();
        let config_file_path = temp_dir.path().join("config.toml");

        // 1. Write config file with base settings
        let toml_content = r#"
workspace_root = "/workspace/file"
jobs_dir_name = ".file-jobs"
default_base_branch = "file-branch"
gc_max_age_days = 30
shutdown_grace_secs = 30
launch_timeout_secs = 4
"#;
        fs::write(&config_file_path, toml_content).unwrap();

        // 2. Set environment variables that override some fields (and point at the file)
        let env = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("AGENT_RUN_WORKSPACE_ROOT", "/workspace/env"),
            ("AGENT_RUN_GC_MAX_AGE_DAYS", "20"),
            ("AGENT_RUN_MAX_PARALLEL", "7"),
            ("AGENT_RUN_SHUTDOWN_GRACE", "40"),
            ("AGENT_RUN_LAUNCH_TIMEOUT_SECS", "7"),
        ]);

        let cfg = Config::load_with_env(&env).expect("load layered config");

        // ENV wins over FILE
        assert_eq!(cfg.workspace_root, PathBuf::from("/workspace/env"));
        assert_eq!(cfg.gc_max_age_days, 20);
        assert_eq!(cfg.max_parallel, 7);
        assert_eq!(cfg.shutdown_grace_secs, 40);
        assert_eq!(cfg.launch_timeout_secs, 7);

        // FILE wins over DEFAULT (when no env variable is set)
        let file_only_env = env_with(&[("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap())]);
        let cfg = Config::load_with_env(&file_only_env).expect("load file-only config");
        assert_eq!(cfg.launch_timeout_secs, 4);

        // FILE wins over DEFAULT
        assert_eq!(cfg.jobs_dir_name, ".file-jobs");
        assert_eq!(cfg.default_base_branch, "file-branch");

        // DEFAULT used for anything untouched
        assert_eq!(
            cfg.antigravity_path,
            PathBuf::from("/usr/local/libexec/agy")
        );
    }

    #[test]
    fn test_hindsight_precedence() {
        let temp_dir = tempdir().unwrap();
        let config_file_path = temp_dir.path().join("config.toml");
        let toml_content = r#"
hindsight_enabled = true
hindsight_tag = "file-tag"
hindsight_path = "file-hindsight"
hindsight_auto_recall = true
hindsight_auto_retain = true
hindsight_url = "https://file.example"
hindsight_api_key = "file-key"
hindsight_profile = "file-profile"
"#;
        fs::write(&config_file_path, toml_content).unwrap();

        let env = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("AGENT_RUN_HINDSIGHT_AUTO_RETAIN", "false"),
        ]);

        let cfg = Config::load_with_env(&env).expect("load hindsight config");

        // ENV wins over FILE
        assert!(!cfg.hindsight_auto_retain);

        // FILE wins over DEFAULT
        assert!(cfg.hindsight_enabled);
        assert_eq!(cfg.hindsight_tag, Some("file-tag".to_string()));
        assert_eq!(cfg.hindsight_path, PathBuf::from("file-hindsight"));
        assert!(cfg.hindsight_auto_recall);
        assert_eq!(cfg.hindsight_url, Some("https://file.example".to_string()));
        assert_eq!(cfg.hindsight_api_key, Some("file-key".to_string()));
        assert_eq!(cfg.hindsight_profile, Some("file-profile".to_string()));
    }

    #[test]
    fn test_hindsight_empty_strings_are_none() {
        let env = env_with(&[
            ("AGENT_RUN_HINDSIGHT_URL", ""),
            ("AGENT_RUN_HINDSIGHT_ENABLED", ""),
        ]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.hindsight_url, None);
        // empty string parses to false
        assert!(!cfg.hindsight_enabled);
    }

    #[test]
    fn test_config_file_serialization_omits_none() {
        let file = ConfigFile {
            workspace_root: Some("/custom".to_string()),
            gc_max_age_days: Some(7),
            ..Default::default()
        };
        let serialized = toml::to_string(&file).unwrap();
        assert!(serialized.contains(r#"workspace_root = "/custom""#));
        assert!(serialized.contains("gc_max_age_days = 7"));
        assert!(!serialized.contains("antigravity_path"));
        assert!(!serialized.contains("hindsight_bank"));
    }

    #[test]
    fn test_compaction_resolution_from_file_and_env() {
        // Built-in defaults when nothing is configured.
        let cfg = Config::load_with_env(&HashMap::new()).expect("load defaults");
        assert!(cfg.compaction.auto);
        assert!(cfg.compaction.before_retry);
        assert_eq!(cfg.compaction.threshold_tokens, None);
        assert_eq!(cfg.compaction.model, None);

        // File values apply where set.
        let file = CompactionConfigFile {
            auto: Some(false),
            threshold_tokens: Some(8000),
            keep_tokens: Some(2000),
            model: Some("claude-sonnet".to_string()),
            instructions: Some("keep decisions".to_string()),
            before_retry: Some(false),
        };
        let c = resolve_compaction_policy(Some(&file), &HashMap::new());
        assert!(!c.auto);
        assert!(!c.before_retry);
        assert_eq!(c.threshold_tokens, Some(8000));
        assert_eq!(c.keep_tokens, Some(2000));
        assert_eq!(c.model.as_deref(), Some("claude-sonnet"));
        assert_eq!(c.instructions.as_deref(), Some("keep decisions"));

        // Environment wins over the file.
        let env = env_with(&[
            ("KUBEADP_COMPACTION_AUTO", "true"),
            ("KUBEADP_COMPACTION_BEFORE_RETRY", "true"),
            ("KUBEADP_COMPACTION_THRESHOLD_TOKENS", "12000"),
        ]);
        let c = resolve_compaction_policy(Some(&file), &env);
        assert!(c.auto);
        assert!(c.before_retry);
        assert_eq!(c.threshold_tokens, Some(12000));
        assert_eq!(c.keep_tokens, Some(2000));

        // An invalid boolean env is ignored with a warning, keeping the file value.
        let env = env_with(&[("KUBEADP_COMPACTION_AUTO", "maybe")]);
        let c = resolve_compaction_policy(Some(&file), &env);
        assert!(!c.auto);
    }

    #[test]
    fn test_decide_compact_before_retry_table() {
        let cfg = CompactionConfig {
            before_retry: true,
            ..Default::default()
        };
        // The explicit retry flag wins over everything.
        assert!(decide_compact_before_retry(Some(true), Some(false), &cfg));
        assert!(!decide_compact_before_retry(Some(false), Some(true), &cfg));
        // The job's own preference applies when the retry flag is unset.
        assert!(decide_compact_before_retry(None, Some(true), &cfg));
        assert!(!decide_compact_before_retry(None, Some(false), &cfg));
        // Both unset falls back to the agent's live default.
        assert!(decide_compact_before_retry(None, None, &cfg));

        let cfg_off = CompactionConfig {
            before_retry: false,
            ..Default::default()
        };
        assert!(!decide_compact_before_retry(None, None, &cfg_off));
    }

    #[test]
    fn test_compaction_live_read_fresh_and_keeps_last_good() {
        let temp_dir = tempdir().unwrap();
        let path = temp_dir.path().join("compaction.toml");

        // Point the live reader at the temp file via the env override.
        let prev = std::env::var_os("KUBEADP_COMPACTION_FILE");
        unsafe { std::env::set_var("KUBEADP_COMPACTION_FILE", &path) };

        let live = LiveCompaction::new(CompactionConfig::default());

        // No file yet: the built-in defaults apply -- never stale values.
        let c = live.current();
        assert!(c.auto);
        assert!(c.before_retry);
        assert_eq!(c.threshold_tokens, None);

        // A written file is picked up fresh (no restart needed).
        std::fs::write(
            &path,
            "[compaction]\nauto = true\nthreshold_tokens = 20000\nkeep_tokens = 4000\nbefore_retry = false\n",
        )
        .unwrap();
        let c = live.current();
        assert!(c.auto);
        assert_eq!(c.threshold_tokens, Some(20000));
        assert_eq!(c.keep_tokens, Some(4000));
        assert!(!c.before_retry);

        // An updated file is reflected on the next call.
        std::fs::write(
            &path,
            "[compaction]\nauto = false\nthreshold_tokens = 30000\n",
        )
        .unwrap();
        let c = live.current();
        assert!(!c.auto);
        assert_eq!(c.threshold_tokens, Some(30000));

        // An invalid file keeps the last good values.
        std::fs::write(&path, "not valid toml [[[").unwrap();
        let c = live.current();
        assert!(!c.auto);
        assert_eq!(c.threshold_tokens, Some(30000));

        // An unreadable file also keeps the last good values. Simulate an
        // unreadable target by pointing at a directory.
        let dir_path = temp_dir.path().join("adir");
        std::fs::create_dir_all(&dir_path).unwrap();
        unsafe { std::env::set_var("KUBEADP_COMPACTION_FILE", &dir_path) };
        let c = live.current();
        assert!(!c.auto);
        assert_eq!(c.threshold_tokens, Some(30000));

        // Restore the env var.
        match prev {
            Some(v) => unsafe { std::env::set_var("KUBEADP_COMPACTION_FILE", v) },
            None => unsafe { std::env::remove_var("KUBEADP_COMPACTION_FILE") },
        }
    }

    #[test]
    fn test_resolve_config_path_precedence() {
        let temp_dir = tempdir().unwrap();
        let custom = temp_dir.path().join("custom.toml");
        let env = env_with(&[("AGENT_RUN_CONFIG", custom.to_str().unwrap())]);
        assert_eq!(Config::resolve_config_path(&env), Some(custom));

        let env_empty = HashMap::new();
        // default path exists iff the host user has ~/.agent-run (informational, not asserted)
        let _ = Config::resolve_config_path(&env_empty);
    }

    #[test]
    fn test_malformed_toml_error_includes_path_and_parse_error() {
        let temp_dir = tempdir().unwrap();
        let bad_path = temp_dir.path().join("bad.toml");
        fs::write(&bad_path, "not valid toml [[[").unwrap();
        let env = env_with(&[("AGENT_RUN_CONFIG", bad_path.to_str().unwrap())]);
        let err = Config::load_with_env(&env).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains(bad_path.to_str().unwrap()),
            "error should name the path: {msg}"
        );
    }

    #[test]
    fn test_nonexistent_config_uses_defaults() {
        let temp_dir = tempdir().unwrap();
        let missing = temp_dir.path().join("missing.toml");
        let env = env_with(&[("AGENT_RUN_CONFIG", missing.to_str().unwrap())]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.workspace_root, PathBuf::from("/workspace"));
        assert_eq!(cfg.gc_max_age_days, DEFAULT_GC_MAX_AGE_DAYS);
    }

    #[test]
    fn test_invalid_launch_timeout_env_falls_back_to_default() {
        // Unlike the fail-loud numeric settings (GC/MAX_PARALLEL/SHUTDOWN),
        // an invalid or non-positive AGENT_RUN_LAUNCH_TIMEOUT_SECS must fall
        // back to the default with a warning: a mistyped value must not be
        // able to break every `kubeadp-cli job start`.
        assert_eq!(DEFAULT_LAUNCH_TIMEOUT_SECS, 20);
        assert_eq!(Config::default().launch_timeout_secs, 20);

        for bad in ["not-a-number", "0", "-5", "1.5"] {
            let env = env_with(&[("AGENT_RUN_LAUNCH_TIMEOUT_SECS", bad)]);
            let cfg = Config::load_with_env(&env).unwrap_or_else(|e| {
                panic!(
                    "invalid launch timeout env '{}' must fall back, not error: {e}",
                    bad
                )
            });
            assert_eq!(
                cfg.launch_timeout_secs, DEFAULT_LAUNCH_TIMEOUT_SECS,
                "invalid env value '{}' must fall back to the default",
                bad
            );
        }

        // A valid env value is used as-is.
        let env = env_with(&[("AGENT_RUN_LAUNCH_TIMEOUT_SECS", "7")]);
        let cfg = Config::load_with_env(&env).expect("load config with env launch timeout");
        assert_eq!(cfg.launch_timeout_secs, 7);
    }

    #[test]
    fn test_stall_minutes_env_and_fallback() {
        assert_eq!(DEFAULT_STALL_MINUTES, 20);
        assert_eq!(Config::default().stall_minutes, 20);

        // Valid env value is used as-is.
        let env = env_with(&[("AGENT_RUN_STALL_MINUTES", "7")]);
        let cfg = Config::load_with_env(&env).expect("load config with env stall minutes");
        assert_eq!(cfg.stall_minutes, 7);

        // Invalid or non-positive values fall back to the default (with a
        // warning), same as launch_timeout_secs.
        for bad in ["not-a-number", "0", "-5", ""] {
            let env = env_with(&[("AGENT_RUN_STALL_MINUTES", bad)]);
            let cfg = Config::load_with_env(&env).unwrap_or_else(|e| {
                panic!(
                    "invalid stall-minutes env '{}' must fall back, not error: {e}",
                    bad
                )
            });
            assert_eq!(
                cfg.stall_minutes, DEFAULT_STALL_MINUTES,
                "invalid env value '{}' must fall back to the default",
                bad
            );
        }
    }

    #[test]
    fn test_invalid_gc_max_age_days_env_fails_loudly() {
        let env = env_with(&[("AGENT_RUN_GC_MAX_AGE_DAYS", "not-a-number")]);
        let err = Config::load_with_env(&env).unwrap_err();
        assert!(err.to_string().contains("AGENT_RUN_GC_MAX_AGE_DAYS"));
    }

    #[test]
    fn test_invalid_boolean_env_var_fails_loudly() {
        let env = env_with(&[("AGENT_RUN_HINDSIGHT_AUTO_RECALL", "maybe")]);
        let err = Config::load_with_env(&env).unwrap_err();
        assert!(err.to_string().contains("AGENT_RUN_HINDSIGHT_AUTO_RECALL"));
    }

    #[test]
    fn test_trim_and_empty_fields_fall_back_to_defaults_or_none() {
        let env = env_with(&[
            ("AGENT_RUN_JOBS_DIR_NAME", "   "),
            ("AGENT_RUN_DEFAULT_BASE_BRANCH", "  "),
            ("AGENT_RUN_DEFAULT_MODEL", "  "),
        ]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.jobs_dir_name, DEFAULT_JOBS_DIR_NAME);
        assert_eq!(cfg.default_base_branch, DEFAULT_BASE_BRANCH);
        assert_eq!(cfg.default_model, None);
    }

    #[test]
    fn test_atomic_write_creates_and_overwrites_atomically() {
        let temp_dir = tempdir().unwrap();
        let target = temp_dir.path().join("nested/dir/file.txt");
        atomic_write(&target, b"first").unwrap();
        assert_eq!(fs::read_to_string(&target).unwrap(), "first");
        atomic_write(&target, b"second").unwrap();
        assert_eq!(fs::read_to_string(&target).unwrap(), "second");
    }

    #[test]
    fn test_agent_run_hindsight_env_name_and_invalid_fail_loud() {
        // AGENT_RUN_HINDSIGHT works
        let env_ok = env_with(&[("AGENT_RUN_HINDSIGHT", "true")]);
        let cfg = Config::load_with_env(&env_ok).expect("load config");
        assert!(cfg.hindsight_enabled);

        // Invalid AGENT_RUN_HINDSIGHT fails loud
        let env_bad = env_with(&[("AGENT_RUN_HINDSIGHT", "invalid_bool")]);
        let err = Config::load_with_env(&env_bad).unwrap_err();
        assert!(err.to_string().contains("AGENT_RUN_HINDSIGHT"));

        // Invalid AGENT_RUN_HINDSIGHT_AUTO_RETAIN fails loud
        let env_retain_bad = env_with(&[("AGENT_RUN_HINDSIGHT_AUTO_RETAIN", "bad_value")]);
        let err = Config::load_with_env(&env_retain_bad).unwrap_err();
        assert!(err.to_string().contains("AGENT_RUN_HINDSIGHT_AUTO_RETAIN"));
    }

    #[test]
    fn test_auto_recall_or_retain_implies_hindsight_enabled() {
        let env_recall = env_with(&[("AGENT_RUN_HINDSIGHT_AUTO_RECALL", "true")]);
        let cfg_recall = Config::load_with_env(&env_recall).unwrap();
        assert!(cfg_recall.hindsight_auto_recall);
        assert!(cfg_recall.hindsight_enabled);

        let env_retain = env_with(&[("AGENT_RUN_HINDSIGHT_AUTO_RETAIN", "true")]);
        let cfg_retain = Config::load_with_env(&env_retain).unwrap();
        assert!(cfg_retain.hindsight_auto_retain);
        assert!(cfg_retain.hindsight_enabled);
    }

    #[test]
    fn test_proxy_precedence_and_case_insensitivity() {
        let temp_dir = tempdir().unwrap();
        let config_file_path = temp_dir.path().join("config.toml");
        let toml_content = r#"
http_proxy = "http://file-http:8080"
https_proxy = "http://file-https:8443"
no_proxy = "file-no-proxy"
"#;
        fs::write(&config_file_path, toml_content).unwrap();

        // 1. Inherit from standard process env (case-insensitive) when AGENT_RUN_* and TOML unset
        let env_inherited = env_with(&[
            ("http_proxy", "http://process-http:8080"),
            ("HTTPS_PROXY", "http://process-https:8443"),
            ("No_Proxy", "process-no-proxy"),
        ]);
        let cfg = Config::load_with_env(&env_inherited).unwrap();
        assert_eq!(cfg.http_proxy, Some("http://process-http:8080".to_string()));
        assert_eq!(
            cfg.https_proxy,
            Some("http://process-https:8443".to_string())
        );
        assert_eq!(cfg.no_proxy, Some("process-no-proxy".to_string()));

        // 2. TOML beats process env
        let env_toml_beats_process = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("http_proxy", "http://process-http:8080"),
        ]);
        let cfg = Config::load_with_env(&env_toml_beats_process).unwrap();
        assert_eq!(cfg.http_proxy, Some("http://file-http:8080".to_string()));
        assert_eq!(cfg.https_proxy, Some("http://file-https:8443".to_string()));
        assert_eq!(cfg.no_proxy, Some("file-no-proxy".to_string()));

        // 3. AGENT_RUN_* beats TOML and process env
        let env_agent_run_wins = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("http_proxy", "http://process-http:8080"),
            ("AGENT_RUN_HTTP_PROXY", "http://env-override:8080"),
            ("AGENT_RUN_NO_PROXY", "env-no-proxy"),
        ]);
        let cfg = Config::load_with_env(&env_agent_run_wins).unwrap();
        assert_eq!(cfg.http_proxy, Some("http://env-override:8080".to_string()));
        assert_eq!(cfg.https_proxy, Some("http://file-https:8443".to_string()));
        assert_eq!(cfg.no_proxy, Some("env-no-proxy".to_string()));
    }

    #[test]
    fn test_max_runtime_config_unset_by_default() {
        // No env, no file: there is NO default max runtime -- jobs unbounded.
        let temp_dir = tempdir().unwrap();
        let env = env_with(&[(
            "AGENT_RUN_STATE_ROOT",
            temp_dir.path().join("state").to_str().unwrap(),
        )]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.max_runtime, None);
    }

    #[test]
    fn test_max_runtime_env_and_file_precedence() {
        let temp_dir = tempfile::tempdir().unwrap();
        let config_file_path = temp_dir.path().join("config.toml");
        std::fs::write(&config_file_path, "max_runtime = \"45m\"\n").unwrap();

        // File value is honored.
        let env_file = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
        ]);
        let cfg = Config::load_with_env(&env_file).unwrap();
        assert_eq!(cfg.max_runtime, Some(chrono::Duration::minutes(45)));

        // Env beats file (same duration syntax as wait --timeout).
        let env_both = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
            ("AGENT_RUN_MAX_RUNTIME", "2h"),
        ]);
        let cfg = Config::load_with_env(&env_both).unwrap();
        assert_eq!(cfg.max_runtime, Some(chrono::Duration::hours(2)));

        // Invalid value is a hard error (no silent fallback; unset would be
        // indistinguishable from a mistake).
        let env_bad = env_with(&[
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
            ("AGENT_RUN_MAX_RUNTIME", "not-a-duration"),
        ]);
        assert!(Config::load_with_env(&env_bad).is_err());
    }

    #[test]
    fn test_remote_control_config_precedence_and_env_values() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();

        // 1. Unset by default -> false
        let env_unset = env_with(&[("AGENT_RUN_STATE_ROOT", &state_root)]);
        let cfg = Config::load_with_env(&env_unset).unwrap();
        assert!(!cfg.remote_control);

        // 2. Env values: "0", "1", "true", "TRUE"
        let env_zero = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "0"),
        ]);
        assert!(!Config::load_with_env(&env_zero).unwrap().remote_control);

        let env_one = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "1"),
        ]);
        assert!(Config::load_with_env(&env_one).unwrap().remote_control);

        let env_true = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "true"),
        ]);
        assert!(Config::load_with_env(&env_true).unwrap().remote_control);

        let env_caps = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "TRUE"),
        ]);
        assert!(Config::load_with_env(&env_caps).unwrap().remote_control);

        // 3. TOML file resolution and env precedence
        let config_file_path = temp_dir.path().join("config.toml");
        fs::write(&config_file_path, "remote_control = true\n").unwrap();

        let env_file = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("AGENT_RUN_STATE_ROOT", &state_root),
        ]);
        assert!(Config::load_with_env(&env_file).unwrap().remote_control);

        let env_override = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "0"),
        ]);
        assert!(!Config::load_with_env(&env_override).unwrap().remote_control);

        // 4. Invalid value fails
        let env_invalid = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL", "invalid_bool"),
        ]);
        assert!(Config::load_with_env(&env_invalid).is_err());
    }

    #[test]
    fn test_remote_control_autostart_and_check_secs() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();

        // 1. Defaults
        let env_unset = env_with(&[("AGENT_RUN_STATE_ROOT", &state_root)]);
        let cfg = Config::load_with_env(&env_unset).unwrap();
        assert!(!cfg.remote_control_autostart);
        assert_eq!(
            cfg.remote_control_check_secs,
            DEFAULT_REMOTE_CONTROL_CHECK_SECS
        );

        // 2. Autostart env values
        let env_as_true = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_AUTOSTART", "true"),
        ]);
        assert!(
            Config::load_with_env(&env_as_true)
                .unwrap()
                .remote_control_autostart
        );

        let env_as_one = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_AUTOSTART", "1"),
        ]);
        assert!(
            Config::load_with_env(&env_as_one)
                .unwrap()
                .remote_control_autostart
        );

        let env_as_zero = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_AUTOSTART", "0"),
        ]);
        assert!(
            !Config::load_with_env(&env_as_zero)
                .unwrap()
                .remote_control_autostart
        );

        // 3. Check secs valid, clamped, fallback
        let env_cs_valid = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_CHECK_SECS", "30"),
        ]);
        assert_eq!(
            Config::load_with_env(&env_cs_valid)
                .unwrap()
                .remote_control_check_secs,
            30
        );

        // Below minimum 10 clamps to 10
        let env_cs_small = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_CHECK_SECS", "5"),
        ]);
        assert_eq!(
            Config::load_with_env(&env_cs_small)
                .unwrap()
                .remote_control_check_secs,
            10
        );

        // Invalid integer falls back to default 60
        let env_cs_invalid = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_REMOTE_CONTROL_CHECK_SECS", "abc"),
        ]);
        assert_eq!(
            Config::load_with_env(&env_cs_invalid)
                .unwrap()
                .remote_control_check_secs,
            60
        );

        // 4. File config resolution
        let config_file_path = temp_dir.path().join("config.toml");
        fs::write(
            &config_file_path,
            "remote_control_autostart = true\nremote_control_check_secs = 45\n",
        )
        .unwrap();

        let env_file = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            ("AGENT_RUN_STATE_ROOT", &state_root),
        ]);
        let cfg_file = Config::load_with_env(&env_file).unwrap();
        assert!(cfg_file.remote_control_autostart);
        assert_eq!(cfg_file.remote_control_check_secs, 45);
    }

    #[test]
    fn test_engine_defaults_unset_by_default() {
        // E1: the engine selection defaults exist but are None unless
        // configured -- nothing changes for existing deployments.
        let temp_dir = tempdir().unwrap();
        let env = env_with(&[(
            "AGENT_RUN_STATE_ROOT",
            temp_dir.path().join("state").to_str().unwrap(),
        )]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.default_engine, None);
        assert_eq!(cfg.default_session_engine, None);
    }

    #[test]
    fn test_engine_defaults_env_and_file_precedence() {
        let temp_dir = tempdir().unwrap();
        let config_file_path = temp_dir.path().join("config.toml");
        fs::write(
            &config_file_path,
            "default_engine = \"file-engine\"\ndefault_session_engine = \"file-session\"\n",
        )
        .unwrap();

        // File values are honored.
        let env_file = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
        ]);
        let cfg = Config::load_with_env(&env_file).unwrap();
        assert_eq!(cfg.default_engine, Some("file-engine".to_string()));
        assert_eq!(cfg.default_session_engine, Some("file-session".to_string()));

        // Env beats file, per the global precedence.
        let env_both = env_with(&[
            ("AGENT_RUN_CONFIG", config_file_path.to_str().unwrap()),
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
            ("AGENT_RUN_DEFAULT_ENGINE", "env-engine"),
            ("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE", "env-session"),
        ]);
        let cfg = Config::load_with_env(&env_both).unwrap();
        assert_eq!(cfg.default_engine, Some("env-engine".to_string()));
        assert_eq!(cfg.default_session_engine, Some("env-session".to_string()));

        // Whitespace-only values resolve to None.
        let env_blank = env_with(&[
            (
                "AGENT_RUN_STATE_ROOT",
                temp_dir.path().join("state").to_str().unwrap(),
            ),
            ("AGENT_RUN_DEFAULT_ENGINE", "   "),
        ]);
        let cfg = Config::load_with_env(&env_blank).unwrap();
        assert_eq!(cfg.default_engine, None);
    }

    #[test]
    fn test_kubeadp_antigravity_home_env_knob() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();

        // 1. Unset by default -> None
        let env_unset = env_with(&[("AGENT_RUN_STATE_ROOT", &state_root)]);
        let cfg = Config::load_with_env(&env_unset).unwrap();
        assert_eq!(cfg.antigravity_home, None);

        // 2. Set to path -> Some(PathBuf)
        let custom_home = temp_dir.path().join("custom_antigravity_home");
        let env_set = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_ANTIGRAVITY_HOME", custom_home.to_str().unwrap()),
        ]);
        let cfg = Config::load_with_env(&env_set).unwrap();
        assert_eq!(cfg.antigravity_home, Some(custom_home));

        // 3. Whitespace-only -> None
        let env_blank = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_ANTIGRAVITY_HOME", "   "),
        ]);
        let cfg = Config::load_with_env(&env_blank).unwrap();
        assert_eq!(cfg.antigravity_home, None);
    }

    #[test]
    fn test_kubeadp_sandbox_home_env_knob() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();

        // 1. Unset by default -> DEFAULT_SANDBOX_HOME (/home/agent)
        let env_unset = env_with(&[("AGENT_RUN_STATE_ROOT", &state_root)]);
        let cfg = Config::load_with_env(&env_unset).unwrap();
        assert_eq!(cfg.sandbox_home, PathBuf::from(DEFAULT_SANDBOX_HOME));

        // 2. Set to path -> PathBuf
        let custom_home = temp_dir.path().join("custom_sandbox_home");
        let env_set = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_SANDBOX_HOME", custom_home.to_str().unwrap()),
        ]);
        let cfg = Config::load_with_env(&env_set).unwrap();
        assert_eq!(cfg.sandbox_home, custom_home);

        // 3. Whitespace-only -> default /home/agent
        let env_blank = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_SANDBOX_HOME", "   "),
        ]);
        let cfg = Config::load_with_env(&env_blank).unwrap();
        assert_eq!(cfg.sandbox_home, PathBuf::from(DEFAULT_SANDBOX_HOME));
    }

    #[test]
    fn test_kubeadp_sandbox_ro_paths_env_knob() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();

        // 1. Unset by default -> empty
        let env_unset = env_with(&[("AGENT_RUN_STATE_ROOT", &state_root)]);
        let cfg = Config::load_with_env(&env_unset).unwrap();
        assert!(cfg.sandbox_ro_paths.is_empty());

        // 2. Set to colon-separated paths
        let env_set = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_SANDBOX_RO_PATHS", "/opt/tools:/data/readonly"),
        ]);
        let cfg = Config::load_with_env(&env_set).unwrap();
        assert_eq!(
            cfg.sandbox_ro_paths,
            vec![PathBuf::from("/opt/tools"), PathBuf::from("/data/readonly")]
        );

        // 3. Invalid path fails closed
        let env_invalid = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_SANDBOX_RO_PATHS", "relative/path"),
        ]);
        assert!(Config::load_with_env(&env_invalid).is_err());
    }

    #[test]
    fn test_quota_env_bool_flags_accept_one_and_yes() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();
        let env = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_QUOTA_WEEKLY_PACING", "1"),
            ("KUBEADP_QUOTA_OPENCODE_TAP", "1"),
            ("KUBEADP_QUOTA_PROBE_OPENCODE", "yes"),
        ]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert!(cfg.quota.weekly_pacing);
        assert!(cfg.quota.opencode_tap);
        assert!(cfg.quota.probe_opencode);

        let env_zero = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("KUBEADP_QUOTA_WEEKLY_PACING", "0"),
            ("KUBEADP_QUOTA_OPENCODE_TAP", "no"),
            ("KUBEADP_QUOTA_PROBE_OPENCODE", "false"),
        ]);
        let cfg_zero = Config::load_with_env(&env_zero).unwrap();
        assert!(!cfg_zero.quota.weekly_pacing);
        assert!(!cfg_zero.quota.opencode_tap);
        assert!(!cfg_zero.quota.probe_opencode);
    }

    #[test]
    fn unknown_keys_and_invalid_numbers_do_not_stop_the_start() {
        let temp_dir = tempdir().unwrap();
        let state_root = temp_dir.path().join("state").to_str().unwrap().to_string();
        let file = temp_dir.path().join("config.toml");
        std::fs::write(&file, "max_paralel = 5\nmax_parallel = 4\n").unwrap();
        let env = env_with(&[
            ("AGENT_RUN_STATE_ROOT", &state_root),
            ("AGENT_RUN_CONFIG", file.to_str().unwrap()),
            ("KUBEADP_QUOTA_WEEKLY_TOKENS", "many"),
            ("KUBEADP_QUOTA_FIVE_HOUR_TOKENS", " 12 "),
        ]);
        let cfg = Config::load_with_env(&env).unwrap();
        assert_eq!(cfg.max_parallel, 4);
        assert_eq!(cfg.quota.budgets.weekly_tokens, None);
        assert_eq!(cfg.quota.budgets.five_hour_tokens, Some(12));
    }
}
