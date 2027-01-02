//! The opencode engine: a job executor over the opencode `run` CLI.
//!
//! [`OpenCodeEngine`] implements the [`crate::engine::Engine`] trait for the
//! opencode harness:
//!
//! - **job mode** invokes headless `opencode run --format json [--model
//!   provider/model] [--session <id>] [--auto] --dir <worktree>`.
//!   The prompt is delivered over piped stdin (closed after writing;
//!   `opencode run` reads `Bun.stdin.text()` when stdin is not a TTY) so it
//!   never appears on argv. A retry resumes the harness conversation via
//!   `--session <conversation_id>`.
//! - **session mode** supervises `opencode serve --hostname 127.0.0.1 --port
//!   <free port>` and delivers messages via `POST /session/{id}/prompt_async`
//!   (`opencode run -i` is not used).
//!
//! opencode has no Claude-format hooks, so its A2A injection channels
//! (SPEC §7.14) are carried by the harness's opencode plugin and config
//! (`worker::opencode_config`, materialised into `~/.config/opencode/`):
//!
//! - **`hook`**: the plugin's `experimental.chat.messages.transform` hook
//!   drains the run's inbox (via `kubeadp-agent a2a-hook transform`) and
//!   splices the framed text into the outgoing model messages.
//! - **`tool_result`**: the harness-owned `mcp-a2a` stdio server registered
//!   as `mcp.a2a` in `opencode.json`.
//! - **`idle_turn`**: a queued message resumes a FINISHED job as the next
//!   turn (`retry`); a RUNNING opencode job (`run --format json`) has no live
//!   stdin channel (it is single-turn and exits after `step_finish`), so it
//!   answers `Unsupported` for the `idle_turn` step. Sessions carry queued
//!   messages via the PTY, engine-agnostic.
//!
//! The engine carries only the process-wide [`Config`] (the opencode binary
//! path plus the state root the job rows live under); per-run state lives in
//! the job store (`core::job`), so the engine is stateless and cheaply shared
//! behind an `Arc`. The job driver is synchronous (the runner spawns and
//! monitors the process; status classification reads the job store), exactly
//! like [`crate::engine::antigravity::AntigravityEngine`].

/// The NDJSON event parser (2018 file+dir layout).
pub mod events;

/// Server-backed sessions: the supervised `opencode serve` and its loopback HTTP client.
pub mod serve;

use std::path::{Path, PathBuf};
use std::sync::Arc;

use anyhow::Result;
use async_trait::async_trait;

use crate::core::config::Config;
use crate::core::job::{compute_status, JobMetadata, JobStatus};

use crate::engine::capability::{Capability, CapabilityTable};
use crate::engine::claude_code::session_pty::ClaudePtyAdapter;
use crate::engine::run::{
    Compaction, ContextId, EngineEvent, ExitInfo, Run, RunId, RunKind, RunStatus,
};
use crate::engine::{
    Engine, EngineCtx, EngineError, JobSpec, LaunchPlan, MessageDelivery, ResumeMode,
    ServerDelivery, SessionDef, SessionSpec, StdinMode, TurnInput,
};

/// The stable opencode engine id.
pub const OPENCODE_ENGINE_ID: &str = "opencode";

/// Derives a stable run id from a workdir (jobs have no supervisor-seeded
/// name; the path's final component is the natural id).
fn run_id_from_workdir(workdir: &std::path::Path) -> String {
    workdir
        .file_name()
        .map(|n| n.to_string_lossy().to_string())
        .unwrap_or_else(|| "opencode-job".to_string())
}

/// Session naming mirrors the supervisor config: `SessionConfig.name` is the
/// canonical handle for `start`/`stop`/`message`. When starting by workdir
/// alone, the final path component is the natural name.
fn session_name_from_workdir(workdir: &std::path::Path) -> String {
    run_id_from_workdir(workdir)
}

/// A parked opencode login flow: the device-code/hangup-spinner child that
/// `opencode auth login` leaves running while the user authorizes in a
/// browser. The child polls the provider and exits by itself once
/// the flow completes; `cancel` kills it.
struct OpencodeAuthFlow {
    child: std::process::Child,
    /// The server the login talks to; it ends with the login.
    _server: Option<LoginServer>,
    /// The child's pid, mirrored because the slot may outlive the parked
    /// `Child` handle (the reaper reaps the zombie).
    pid: u32,
}

/// The opencode engine: a thin adapter over the opencode `run` CLI driven by
/// the engine-aware job runner.
pub struct OpenCodeEngine {
    config: Arc<Config>,
    pty: Option<ClaudePtyAdapter>,
    /// The at-most-one in-progress native `opencode auth login` flow. The
    /// engine owns it (the device-code flow is opencode's NATIVE facility);
    /// unlike antigravity's PTY flow the opencode CLI has no code-submission
    /// subcommand, so the child is parked until authorized or cancelled.
    auth_slot: Arc<std::sync::Mutex<Option<OpencodeAuthFlow>>>,
}

/// How long `auth_start` waits for `opencode auth login` to print the
/// device-code lines before failing (the CLI can spend a moment initialising
/// its first-run dependency install).
const OPENCODE_AUTH_URL_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(120);

/// How long `compact` waits for an opencode compaction to finish (the engine
/// runs it before its next model call).
const COMPACTION_LIMIT: std::time::Duration = std::time::Duration::from_secs(300);

/// Where the parked opencode auth child's pid lives (survives the engine's
/// in-memory slot across restarts; the pidfile is how `cancel` finds a flow
/// the current process did not start).
fn opencode_auth_pidfile(config: &Config) -> PathBuf {
    config.state_root.join("opencode-auth.pid")
}

pub(crate) fn opencode_auth_json_path(home: &Path) -> PathBuf {
    home.join(".local")
        .join("share")
        .join("opencode")
        .join("auth.json")
}

pub(crate) fn read_opencode_auth_json(path: &Path) -> serde_json::Map<String, serde_json::Value> {
    let Ok(bytes) = std::fs::read(path) else {
        return serde_json::Map::new();
    };
    match serde_json::from_slice::<serde_json::Value>(&bytes) {
        Ok(serde_json::Value::Object(map)) => map,
        _ => serde_json::Map::new(),
    }
}

pub(crate) fn write_opencode_api_key(
    path: &Path,
    provider: &str,
    api_key: &str,
) -> anyhow::Result<()> {
    let mut map = read_opencode_auth_json(path);
    map.insert(
        provider.to_string(),
        serde_json::json!({ "type": "api", "key": api_key }),
    );
    let encoded = serde_json::to_vec_pretty(&serde_json::Value::Object(map))?;
    crate::core::auth::write_secret_file_0600(path, &encoded)
}

pub(crate) fn delete_opencode_provider(path: &Path, provider: &str) -> anyhow::Result<bool> {
    let mut map = read_opencode_auth_json(path);
    let removed = map.remove(provider).is_some();
    if removed {
        let encoded = serde_json::to_vec_pretty(&serde_json::Value::Object(map))?;
        crate::core::auth::write_secret_file_0600(path, &encoded)?;
    }
    Ok(removed)
}

fn api_key_method(label: &str) -> crate::core::auth::AuthMethod {
    crate::core::auth::AuthMethod {
        id: "api".to_string(),
        label: "API Key".to_string(),
        method_type: "api".to_string(),
        fields: vec![crate::core::auth::AuthField {
            name: "api_key".to_string(),
            label: label.to_string(),
            secret: true,
        }],
    }
}

pub(crate) fn build_opencode_auth_methods(
    entries: &serde_json::Map<String, serde_json::Value>,
) -> crate::core::auth::AuthMethodsResponse {
    let mut providers: Vec<crate::core::auth::AuthProvider> = vec![
        crate::core::auth::AuthProvider {
            id: "openai".to_string(),
            name: "OpenAI".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![
                api_key_method("OpenAI API Key"),
                crate::core::auth::AuthMethod {
                    id: "chatgpt-headless".to_string(),
                    label: "ChatGPT Pro/Plus".to_string(),
                    method_type: "oauth_auto".to_string(),
                    fields: Vec::new(),
                },
            ],
        },
        crate::core::auth::AuthProvider {
            id: "anthropic".to_string(),
            name: "Anthropic".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("Anthropic API Key")],
        },
        crate::core::auth::AuthProvider {
            id: "google".to_string(),
            name: "Google".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("Google API Key")],
        },
        crate::core::auth::AuthProvider {
            id: "github-copilot".to_string(),
            name: "GitHub Copilot".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![crate::core::auth::AuthMethod {
                id: "device".to_string(),
                label: "GitHub Copilot".to_string(),
                method_type: "oauth_auto".to_string(),
                fields: Vec::new(),
            }],
        },
        crate::core::auth::AuthProvider {
            id: "openrouter".to_string(),
            name: "OpenRouter".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("OpenRouter API Key")],
        },
        crate::core::auth::AuthProvider {
            id: "xai".to_string(),
            name: "xAI".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("xAI API Key")],
        },
        crate::core::auth::AuthProvider {
            id: "deepseek".to_string(),
            name: "DeepSeek".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("DeepSeek API Key")],
        },
        crate::core::auth::AuthProvider {
            id: "mistral".to_string(),
            name: "Mistral".to_string(),
            configured: false,
            auth_type: None,
            methods: vec![api_key_method("Mistral API Key")],
        },
    ];

    for p in &mut providers {
        if let Some(entry) = entries.get(&p.id) {
            p.configured = true;
            p.auth_type = entry
                .get("type")
                .and_then(|v| v.as_str())
                .map(ToString::to_string);
        }
    }

    // Include any extra configured provider already present in auth.json.
    for (id, entry) in entries {
        if providers.iter().any(|p| p.id == *id) {
            continue;
        }
        providers.push(crate::core::auth::AuthProvider {
            id: id.clone(),
            name: id.clone(),
            configured: true,
            auth_type: entry
                .get("type")
                .and_then(|v| v.as_str())
                .map(ToString::to_string),
            methods: vec![api_key_method("API Key")],
        });
    }

    crate::core::auth::AuthMethodsResponse {
        engine: OPENCODE_ENGINE_ID.to_string(),
        providers,
    }
}

/// The data directory of a login in progress; below the home, which is what the
/// sandbox of the login may write.
fn opencode_login_dir(home: &Path) -> PathBuf {
    home.join(".local/share/kubeadp-opencode-login")
}

fn opencode_login_env(login_dir: &Path) -> std::collections::HashMap<String, String> {
    std::collections::HashMap::from([(
        "XDG_DATA_HOME".to_string(),
        login_dir.to_string_lossy().into_owned(),
    )])
}

/// Turns one entry of `opencode auth export` into its `auth.json` form, which
/// opencode imports when a job starts it for the first time.
fn auth_json_entry(value: &serde_json::Value) -> Option<serde_json::Value> {
    let text = |name: &str| value.get(name).and_then(|v| v.as_str());
    match text("type")? {
        "key" => Some(serde_json::json!({ "type": "api", "key": text("key")? })),
        "oauth" => {
            let mut entry = serde_json::json!({
                "type": "oauth",
                "refresh": text("refresh")?,
                "access": text("access")?,
                "expires": value.get("expires")?,
            });
            for (from, to) in [
                ("accountID", "accountId"),
                ("enterpriseUrl", "enterpriseUrl"),
            ] {
                if let Some(v) = value.pointer(&format!("/metadata/{from}")) {
                    entry[to] = v.clone();
                }
            }
            Some(entry)
        }
        _ => None,
    }
}

const SERVER_PASSWORD_ENV: &str = "OPENCODE_SERVER_PASSWORD";

/// The opencode server of one login.
struct LoginServer {
    child: std::process::Child,
    _tracked: crate::core::reaper::TrackedChild,
    port: u16,
    password: String,
}

impl Drop for LoginServer {
    fn drop(&mut self) {
        kill_child_tree(&mut self.child);
    }
}

/// Starts a server for a login and waits until it knows the provider and the
/// method. `None` when that does not happen: the login then starts a server of
/// its own and reports what is wrong.
fn start_login_server(
    config: &Config,
    program: &Path,
    login_env: &std::collections::HashMap<String, String>,
    provider: &str,
    method: &str,
) -> Option<LoginServer> {
    let port = serve::pick_free_port().ok()?;
    let password = serve::generate_password();
    let mut env = login_env.clone();
    env.insert(SERVER_PASSWORD_ENV.to_string(), password.clone());
    env.insert("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string());
    let mut cmd =
        crate::core::program::engine_program_with_env(program, &config.home, &[], &env).ok()?;
    cmd.args(["serve", "--hostname", "127.0.0.1", "--port"])
        .arg(port.to_string())
        .env_clear()
        .envs(crate::core::auth::auth_flow_env(&config.home, config))
        .envs(&env)
        .current_dir(&config.home)
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::null())
        .stderr(std::process::Stdio::null());
    crate::core::runner::detached_session(&mut cmd);
    let child = crate::core::spawn::spawn_command_tracked(&mut cmd, "opencode auth server").ok()?;
    let mut server = LoginServer {
        _tracked: crate::core::reaper::TrackedChild::new(child.id()),
        child,
        port,
        password,
    };
    let (port, password) = (server.port, server.password.clone());
    serve::wait_login_ready(port, &password, provider, method, || {
        matches!(server.child.try_wait(), Ok(None))
    })
    .then_some(server)
}

/// Moves the credential of a finished login to `auth.json`.
fn store_login_credential(program: &Path, home: &Path, provider: &str) -> anyhow::Result<()> {
    use anyhow::Context;
    let login_dir = opencode_login_dir(home);
    let env = opencode_login_env(&login_dir);
    let mut cmd = crate::core::program::engine_program_with_env(program, home, &[], &env)?;
    cmd.args(["auth", "export", "--standalone"])
        .stdin(std::process::Stdio::null());
    let out = crate::core::reaper::output_tracked_timeout(
        &mut cmd,
        "opencode auth export",
        OPENCODE_AUTH_PROBE_TIMEOUT,
    )?;
    // The output holds the credential: it never goes into an error message.
    let entries: Vec<serde_json::Value> =
        serde_json::from_slice(&out.stdout).context("the credential export is not readable")?;
    let entry = entries
        .iter()
        .filter(|e| e.get("integrationID").and_then(|v| v.as_str()) == Some(provider))
        .find_map(|e| auth_json_entry(e.get("value")?))
        .context("the login stored no credential")?;
    let path = opencode_auth_json_path(home);
    let mut map = read_opencode_auth_json(&path);
    map.insert(provider.to_string(), entry);
    let encoded = serde_json::to_vec_pretty(&serde_json::Value::Object(map))?;
    crate::core::auth::write_secret_file_0600(&path, &encoded)?;
    let _ = std::fs::remove_dir_all(&login_dir);
    Ok(())
}

/// Whether `opencode auth list` names a credential: a stored one or one from
/// the environment.
fn auth_list_has_credential(output: &str) -> bool {
    crate::core::job::strip_ansi_escapes(output)
        .lines()
        .any(|l| l.trim_end().ends_with(" stored") || l.trim_end().ends_with(" environment"))
}

/// Results of `opencode auth list` by program and home. The environment of the
/// agent does not change while it runs, so a poll does not start the program.
type AuthProbes =
    std::sync::Mutex<std::collections::HashMap<(PathBuf, PathBuf), (std::time::Instant, bool)>>;
static OPENCODE_AUTH_PROBES: std::sync::LazyLock<AuthProbes> =
    std::sync::LazyLock::new(Default::default);
const OPENCODE_AUTH_PROBE_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(60);

impl OpenCodeEngine {
    /// Waits for the login in the background and stores its credential.
    fn watch_login(&self, config: &Config, program: PathBuf, provider: String, pid: u32) {
        let slot = self.auth_slot.clone();
        let home = config.home.clone();
        let pidfile = opencode_auth_pidfile(config);
        std::thread::spawn(move || loop {
            std::thread::sleep(std::time::Duration::from_millis(500));
            let status = {
                let mut slot = slot.lock().unwrap_or_else(|e| e.into_inner());
                match slot.as_mut() {
                    // Cancelled, or replaced by another login.
                    None => return,
                    Some(flow) if flow.pid != pid => return,
                    Some(flow) => match flow.child.try_wait() {
                        Ok(None) => continue,
                        Ok(Some(status)) => Some(status),
                        Err(_) => None,
                    },
                }
            };
            // Without a status (the exit was collected elsewhere) the export decides.
            if status.is_none_or(|s| s.success()) {
                match store_login_credential(&program, &home, &provider) {
                    Ok(()) => {
                        tracing::info!(component = "engine", engine = "opencode", provider = %provider, "login finished; the credential is stored")
                    }
                    Err(e) => {
                        tracing::warn!(component = "engine", engine = "opencode", provider = %provider, error = %format!("{e:#}"), action = "failed", "the credential of the login could not be stored")
                    }
                }
            } else {
                tracing::warn!(component = "engine", engine = "opencode", provider = %provider, error = "the opencode login did not succeed", action = "failed", "the login ended without a credential");
            }
            let mut slot = slot.lock().unwrap_or_else(|e| e.into_inner());
            if slot.as_ref().is_some_and(|flow| flow.pid == pid) {
                *slot = None;
                let _ = std::fs::remove_file(&pidfile);
            }
            return;
        });
    }

    /// Constructs the engine over the process-wide config.
    pub fn new(config: Arc<Config>) -> Self {
        Self {
            config,
            pty: None,
            auth_slot: Arc::new(std::sync::Mutex::new(None)),
        }
    }

    /// Constructs the engine with an optional supervisor-adapter (`pty`) and config.
    /// `None` disables session mode operations (answering `unsupported`).
    pub fn with_pty(config: Arc<Config>, pty: Option<ClaudePtyAdapter>) -> Self {
        Self {
            config,
            pty,
            auth_slot: Arc::new(std::sync::Mutex::new(None)),
        }
    }

    fn adapter(&self, endpoint: &'static str) -> Result<&ClaudePtyAdapter, EngineError> {
        self.pty
            .as_ref()
            .ok_or_else(|| EngineError::unsupported(OPENCODE_ENGINE_ID, endpoint))
    }

    /// Compacts an ended opencode job by serving its stored conversation:
    /// starts `opencode serve` with the exact environment a retry of the job
    /// uses, waits for readiness, compacts the conversation, and always stops
    /// the serve process again (also on error or on the time limit) so no
    /// process or port is left behind. A job still running answers a conflict;
    /// a job that never reached a conversation compacts to nothing. The shared
    /// per-job conversation-writer marker (checked by the emulating surface
    /// every engine's compact goes through) refuses a second concurrent
    /// compaction and any concurrent start/retry of the same job.
    async fn compact_job(&self, run: &Run) -> Result<Compaction, EngineError> {
        self.compact_job_inner(run).await
    }

    async fn compact_job_inner(&self, run: &Run) -> Result<Compaction, EngineError> {
        // A dropped job row (or one that was never materialized) is an error,
        // not "nothing to compact": nothing-to-compact is reserved for a job
        // that exists but has no conversation to compress.
        let meta = JobMetadata::load(&self.config.state_root, &run.id).map_err(|_| {
            EngineError::NotFound {
                run: run.id.clone(),
            }
        })?;
        if compute_status(&meta, &self.config.state_root) == JobStatus::Running
            && !crate::core::compacting::is_own(&run.id)
        {
            return Err(EngineError::Conflict(format!(
                "opencode job '{}' is still running; wait for it to finish before compacting",
                run.id
            )));
        }
        let Some(session_id) = run.context_id.clone() else {
            return Ok(Compaction::NothingToCompact);
        };
        // The serve process for the job's conversation is launched exactly as a
        // retry of this job would be, through core::runner::sandboxed(), so it
        // runs under the job's sandbox policy with its cleaned environment and
        // working directory; the serve password is the only addition.
        let port = serve::pick_free_port()
            .map_err(|e| EngineError::Internal(format!("pick a free port: {e}")))?;
        let password = serve::generate_password();
        let config = self.config.clone();
        let limit = COMPACTION_LIMIT;
        tokio::task::spawn_blocking(move || {
            serve::compact_job_serve(&config, &meta, port, &password, &session_id, limit)
        })
        .await
        .map_err(|e| EngineError::Internal(format!("opencode compaction task failed: {e}")))?
        .map_err(|e| EngineError::Internal(format!("opencode compaction failed: {e}")))
    }

    /// Delivers a message to a RUNNING opencode job through the job's private
    /// `opencode serve` child, which stores it in the job's conversation:
    /// the message survives a restart and a compaction, and the model sees it
    /// as the newest message of the conversation -- steered into the running
    /// turn at its next step (`Live` when the session was busy) or at the
    /// start of the next turn (`Stored`). Only the 2xx store response of the
    /// engine counts as delivered, never a harness-side record. For a job
    /// whose process is not running the message cannot be stored yet, so the
    /// call answers unsupported and the emulation layer queues it for the
    /// next resume or retry (`Queued`).
    async fn send_job_message(
        &self,
        run: &Run,
        text: &str,
    ) -> Result<MessageDelivery, EngineError> {
        let meta = JobMetadata::load(&self.config.state_root, &run.id).map_err(|_| {
            EngineError::NotFound {
                run: run.id.clone(),
            }
        })?;
        let running = compute_status(&meta, &self.config.state_root) == JobStatus::Running;
        let Some(pid) = running.then_some(meta.pid).flatten() else {
            // Not running: nothing to steer into; the message waits in the
            // run queue until the next resume or retry.
            return Err(EngineError::unsupported(
                OPENCODE_ENGINE_ID,
                "a2a.send_message",
            ));
        };
        let message_id = format!("msg_{}", uuid::Uuid::new_v4().simple());
        let text = text.to_string();
        let job_id = run.id.clone();
        tokio::task::spawn_blocking(move || {
            // Nothing was stored yet when the conversation cannot be reached (the
            // run is starting or ending): the message goes to the run queue.
            let (port, password, session_id) =
                serve::job_conversation(pid as i32, meta.conversation_id.as_deref()).map_err(
                    |e| {
                        tracing::info!(
                            component = "opencode",
                            job = %job_id,
                            reason = %e,
                            "the message is queued: the conversation of the run is not reachable"
                        );
                        EngineError::unsupported(OPENCODE_ENGINE_ID, "a2a.send_message")
                    },
                )?;
            serve::job_message(
                port,
                Some(password.as_str()),
                &session_id,
                &message_id,
                &text,
                "job message",
                &serde_json::json!({}),
            )
            .map_err(|e| EngineError::Internal(format!("store the job message: {e}")))
        })
        .await
        .map_err(|e| EngineError::Internal(format!("opencode job message task failed: {e}")))?
    }

    /// The process-wide config this engine runs jobs under.
    pub fn config(&self) -> &Config {
        &self.config
    }

    /// Structured events for a job, parsed from its opencode JSON-event log
    /// (the typed surface the trait exposes; the raw `/log` byte contract stays
    /// engine-independent). Each NDJSON event line becomes an
    /// [`EngineEvent`]; non-`{` lines are skipped. `after` is accepted for
    /// signature compatibility; like the antigravity adapter this is cursor-ignoring
    /// (cursor semantics arrive with the emulation layer).
    pub(crate) fn events_of(&self, run: &Run, _after: u64) -> Result<Vec<EngineEvent>> {
        let log_path = JobMetadata::log_path(&self.config.state_root, &run.id);
        let bytes = match std::fs::read(&log_path) {
            Ok(bytes) => bytes,
            Err(_) => return Ok(Vec::new()),
        };
        let text = String::from_utf8_lossy(&bytes).into_owned();
        let mut events = Vec::new();
        for line in text.lines() {
            events.extend(events::parse_opencode_line(line));
        }
        Ok(events)
    }
}

/// Maps the opencode job taxonomy to the engine [`RunStatus`]. The
/// `From<JobStatus> for RunStatus` implementation is shared with the antigravity
/// engine (defined in [`crate::engine::antigravity`]): every engine maps the same
/// `JobStatus` taxonomy to the same `RunStatus` union.
#[async_trait]
impl Engine for OpenCodeEngine {
    fn id(&self) -> String {
        OPENCODE_ENGINE_ID.to_string()
    }

    async fn start_job(
        &self,
        _spec: JobSpec,
        _ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        // The opencode job launch needs the fully-built `JobMetadata` row
        // (worktree, branch, prompt, ...) that the job command layer
        // (`commands::start`) constructs before launching; the row is not
        // derivable from the trait's `JobSpec`. Today's `/api/v1/jobs` endpoint
        // drives the engine's `job_command` (through `core::runner`) and never
        // reaches this async seam. It therefore answers `Internal` (never
        // 501), exactly like the antigravity engine.
        Err(EngineError::Internal(
            "opencode start_job is driven by the job command layer (built JobMetadata row)"
                .to_string(),
        ))
    }

    async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
        // Same wiring note as `start_job`: `commands::retry` drives the resume
        // path; this async seam becomes reachable when the endpoint layer
        // routes through the trait.
        let _ = (run, prompt);
        Err(EngineError::Internal(
            "opencode resume_job is driven by the job command layer (built JobMetadata row)"
                .to_string(),
        ))
    }

    async fn job_status(&self, run: &Run) -> Result<RunStatus, EngineError> {
        let meta = JobMetadata::load(&self.config.state_root, &run.id)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        Ok(RunStatus::from(compute_status(
            &meta,
            &self.config.state_root,
        )))
    }

    fn is_idle(&self, run: &Run) -> Result<bool, EngineError> {
        // A finished opencode job is idle (the next turn can be started with
        // the message); a RUNNING opencode job is never idle -- its
        // `run --format json` mode is single-turn with no live stdin channel,
        // so the `idle_turn` step cannot inject mid-run (the `hook` and
        // `tool_result` channels cover the mid-run window instead).
        // A session is idle when it is RUNNING (between turns: the PTY is idle,
        // so the user line of the `idle_turn` can be delivered). Everything else
        // (starting, stopped, failed, backoff) is not idle.
        match run.kind {
            RunKind::Job => {
                let meta = JobMetadata::load(&self.config.state_root, &run.id)
                    .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
                Ok(compute_status(&meta, &self.config.state_root) != JobStatus::Running)
            }
            RunKind::Session => {
                let adapter = self.adapter("a2a.inject.idle_turn")?;
                let st = adapter
                    .state
                    .supervisor_state
                    .lock()
                    .unwrap_or_else(|e| e.into_inner());
                Ok(st
                    .sessions
                    .get(&run.id)
                    .is_some_and(|s| s.status == crate::orchestrate::state::SessionStatus::Running))
            }
        }
    }

    async fn idle_turn(&self, run: &Run, joined: &str) -> Result<(), EngineError> {
        // The `idle_turn` step of §7.14: the message is started as the run's
        // NEXT turn. A finished job is resumed with the joined text as the
        // follow-up turn (same conversation), never killed. A RUNNING opencode
        // job answers Unsupported (the `hook`/`tool_result` channels deliver
        // its mid-run messages instead). An interactive session receives the
        // message delivered as user input over the supervisor PTY adapter.
        match run.kind {
            RunKind::Job => {
                let meta = JobMetadata::load(&self.config.state_root, &run.id)
                    .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
                if compute_status(&meta, &self.config.state_root) == JobStatus::Running {
                    return Err(EngineError::unsupported(self.id(), "a2a.inject.idle_turn"));
                }
                let args = crate::core::args::RetryArgs {
                    model: None,
                    job_id: run.id.clone(),
                    prompt: Some(joined.to_string()),
                    ..Default::default()
                };
                crate::core::commands::retry::run(&self.config, &args).map_err(|e| {
                    EngineError::Internal(format!("failed to resume job '{}': {e}", run.id))
                })?;
                Ok(())
            }
            RunKind::Session => {
                let adapter = self.adapter("a2a.inject.idle_turn")?;
                let run_for = Run::new(run.id.clone(), RunKind::Session, &run.workdir);
                let outcome = crate::orchestrate::sessions_api::deliver_message(
                    &adapter.state,
                    &run.id,
                    crate::orchestrate::sessions_api::REST_SENDER,
                    joined,
                    false,
                );
                crate::engine::claude_code::session_pty::outcome_to_error(outcome, &run_for)
            }
        }
    }

    async fn start_session(
        &self,
        spec: SessionSpec,
        _ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        let adapter = self.adapter("session.start")?;
        let name = session_name_from_workdir(&spec.workdir);
        adapter.start(&name)?;
        Ok(name)
    }

    async fn send_message(&self, run: &Run, text: &str) -> Result<MessageDelivery, EngineError> {
        match run.kind {
            RunKind::Session => {
                let adapter = self.adapter("session.message")?;
                adapter.send_message(&run.id, text)?;
                Ok(MessageDelivery::Live)
            }
            RunKind::Job => self.send_job_message(run, text).await,
        }
    }

    async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
        let adapter = self.adapter("session.stop")?;
        adapter.stop(&run.id, restart)
    }

    async fn compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        // opencode's own way is to compact its server-backed session: queue the
        // session's `/compact` and wait for `session.compaction.ended`/`.failed`
        // in the session event log. The opencode endpoint does not take per-run
        // compaction instructions, so they are surfaced (not dropped silently)
        // before compacting.
        if instructions.is_some() {
            tracing::warn!(
                run_id = %run.id,
                error = "per-run instructions unsupported by opencode compaction",
                action = "ignored",
                "opencode compaction ignores per-run instructions; using the engine default"
            );
        }
        let Some(state) = serve::read_state(&serve::state_path(&self.config.state_root, &run.id))
        else {
            // No served session for this run. A session is compacted once its
            // serve backend exists; an opencode job runs headless through the
            // engine command layer, so its conversation is compacted by
            // serving it (start `opencode serve` for the job, compact, stop).
            return match run.kind {
                RunKind::Session => Ok(Compaction::NothingToCompact),
                RunKind::Job => self.compact_job(run).await,
            };
        };
        let Some(session_id) = state.session_id.as_deref() else {
            return Ok(Compaction::NothingToCompact);
        };
        // `serve::compact` polls the session event log with a blocking sleep; run
        // it on the blocking pool so it never stalls an async worker.
        let port = state.port;
        let password = state.password.clone();
        let session_id = session_id.to_string();
        let limit = COMPACTION_LIMIT;
        tokio::task::spawn_blocking(move || {
            serve::compact(
                port,
                password.as_deref(),
                &session_id,
                limit,
                &std::sync::atomic::AtomicBool::new(false),
            )
        })
        .await
        .map_err(|e| EngineError::Internal(format!("opencode compaction task failed: {e}")))?
        .map_err(|e| EngineError::Internal(format!("opencode compaction failed: {e}")))
    }

    fn job_command(
        &self,
        job: &JobMetadata,
        turn: TurnInput<'_>,
    ) -> Result<LaunchPlan, EngineError> {
        let mut args: Vec<String> = vec![
            "run".to_string(),
            "--standalone".to_string(),
            "--format".to_string(),
            "json".to_string(),
        ];

        // The model is passed as `provider/model`. The effort is the variant of
        // the model, `provider/model#high`; a model that already names one
        // keeps it, and OpenCode refuses a variant the model does not have.
        if let Some(m) = &job.model {
            args.push("--model".to_string());
            args.push(match job.effort.as_deref() {
                Some(effort) if !effort.is_empty() && !m.contains('#') => format!("{m}#{effort}"),
                _ => m.clone(),
            });
        }

        // Headless auto-approve: opencode's `--auto` bypasses permission
        // prompts, which cannot be answered in a background job.
        args.push("--auto".to_string());

        let prompt = match turn {
            TurnInput::Start { prompt, .. } => prompt.to_string(),
            TurnInput::Resume {
                prompt,
                conversation,
                ..
            } => {
                if let Some(conv_id) = conversation {
                    // opencode's `run --session <id>` continues the harness
                    // conversation.
                    args.push("--session".to_string());
                    args.push(conv_id.to_string());
                } else {
                    // Bare `run --continue` (opencode's `-c`) resumes the last
                    // session. `retry` refuses a resume without a conversation
                    // id before reaching here; kept so this remains a total
                    // mapping over TurnInput.
                    args.push("--continue".to_string());
                }
                prompt.to_string()
            }
        };

        // The runner sets the process cwd to job.worktree_path (preserved
        // through the sandbox wrapper); opencode v2.5.1 has no --dir flag.

        // Deliver the prompt over piped stdin (closed after writing) so it never
        // appears on argv; `opencode run` reads `Bun.stdin.text()` when stdin
        // is not a TTY.
        let stdin = if prompt.is_empty() {
            StdinMode::Null
        } else {
            StdinMode::Pipe {
                first_line: Some(prompt),
            }
        };

        // An `opencode run --standalone` job spawns a private `opencode serve`
        // child: A2A messages are stored in the job's conversation through that
        // serve by the escalation ladder, not through the plugin's `a2a-hook
        // transform` channel -- mark the run so the hook does not drain the
        // job's inbox and race the synthetic store. Only meaningful when the
        // A2A hook exists.
        #[cfg(feature = "a2a")]
        let env: Vec<(String, String)> = vec![
            ("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string()),
            (
                crate::core::a2a::inject::A2A_SYNTHETIC_ENV.to_string(),
                "1".to_string(),
            ),
        ];
        #[cfg(not(feature = "a2a"))]
        let env: Vec<(String, String)> =
            vec![("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string())];

        Ok(LaunchPlan {
            program: self.config.opencode_path.clone(),
            args,
            env,
            stdin,
            pty: false,
        })
    }

    fn session_command(
        &self,
        session: &SessionDef,
        _resume: ResumeMode,
    ) -> Result<LaunchPlan, EngineError> {
        // The supervised process is the headless `opencode serve`, loopback only
        // (`opencode run -i` answers its first message and exits, so it cannot be a
        // long-lived session). The port of this start and the opencode session id
        // (kept across restarts) live in a per-session state file that the HTTP
        // delivery path reads (`deliver_session_message`).
        let port = serve::pick_free_port().map_err(|e| {
            EngineError::Internal(format!("cannot pick a port for opencode serve: {e}"))
        })?;
        let password = serve::select_password(&session.env);
        let state_file = serve::state_path(&self.config.state_root, &session.name);
        let session_id = serve::read_state(&state_file).and_then(|s| s.session_id);
        serve::write_state(
            &state_file,
            &serve::ServeState {
                port,
                session_id,
                ready: false,
                password: Some(password.clone()),
            },
        )
        .map_err(|e| {
            EngineError::Internal(format!("cannot write {}: {e}", state_file.display()))
        })?;

        let args: Vec<String> = vec![
            "serve".to_string(),
            "--hostname".to_string(),
            "127.0.0.1".to_string(),
            "--port".to_string(),
            port.to_string(),
        ];

        let mut env: Vec<(String, String)> = session
            .env
            .iter()
            .filter(|(k, _)| {
                k.as_str() != "OPENCODE_SERVER_PASSWORD" && k.as_str() != "OPENCODE_PASSWORD"
            })
            .map(|(k, v)| (k.clone(), v.clone()))
            .collect();
        env.push(("OPENCODE_SERVER_PASSWORD".to_string(), password.clone()));
        env.push(("OPENCODE_PASSWORD".to_string(), password));
        if !env.iter().any(|(k, _)| k == "OPENCODE_DISABLE_AUTOUPDATE") {
            env.push(("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string()));
        }
        // `opencode serve` has no model option: the model goes into the inline
        // config, which opencode merges over its config file.
        if let Some(model) = session.model.as_deref().filter(|m| !m.is_empty()) {
            const INLINE: &str = "OPENCODE_CONFIG_CONTENT";
            let base = env
                .iter()
                .find(|(k, _)| k == INLINE)
                .map(|(_, v)| v.clone())
                .or_else(|| std::env::var(INLINE).ok());
            env.retain(|(k, _)| k != INLINE);
            env.push((
                INLINE.to_string(),
                config_with_model(base.as_deref(), model),
            ));
        }
        // A serve-backed session delivers A2A messages as synthetic messages
        // over the `serve` API (the ladder), not through the plugin's
        // `a2a-hook transform` channel: mark it so the harness hook does not
        // drain the session's inbox and race the synthetic delivery. (Opencode
        // JOBS set the same marker: their `run --standalone` process spawns a
        // private serve child that the ladder stores into, see `job_command`.)
        // Only meaningful when the A2A hook exists.
        #[cfg(feature = "a2a")]
        env.push((
            crate::core::a2a::inject::A2A_SYNTHETIC_ENV.to_string(),
            "1".to_string(),
        ));
        env.sort_by(|a, b| a.0.cmp(&b.0));

        Ok(LaunchPlan {
            program: self.config.opencode_path.clone(),
            args,
            env,
            stdin: StdinMode::Null,
            pty: true,
        })
    }

    /// opencode sessions run the engine's own binary (the configured
    /// `opencode_path`), not the per-session antigravity/claude binaries.
    fn readiness(
        &self,
        session: &SessionDef,
        poll_interval: std::time::Duration,
        shutdown: &std::sync::atomic::AtomicBool,
        _paused: &std::sync::atomic::AtomicBool,
        _on_wait: &dyn Fn(&str),
    ) -> (bool, String) {
        crate::orchestrate::readiness::binary_ready(
            &self.config.opencode_path,
            &session.env,
            poll_interval,
            shutdown,
        )
    }

    fn classify_exit(&self, exit: ExitInfo, log_tail: &[u8]) -> JobStatus {
        let log = String::from_utf8_lossy(log_tail);
        crate::core::job::determine_status_from_opencode(exit.code, &log)
    }

    fn conversation_id(&self, job: &JobMetadata) -> Option<ContextId> {
        if let Some(ref conv_id) = job.conversation_id {
            if !conv_id.trim().is_empty() {
                return Some(conv_id.clone());
            }
        }
        let log_path = JobMetadata::log_path(&self.config.state_root, &job.job_id);
        crate::core::job::extract_conversation_id_from_log(&log_path)
    }

    async fn events(&self, run: &Run, after: u64) -> Result<Vec<EngineEvent>, EngineError> {
        self.events_of(run, after)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    fn extract_todos(&self, log: &str) -> Vec<crate::engine::run::TodoItem> {
        let mut latest: Vec<crate::engine::run::TodoItem> = Vec::new();
        for line in log.lines() {
            let Ok(val) = serde_json::from_str::<serde_json::Value>(line) else {
                continue;
            };
            if val.get("type").and_then(|v| v.as_str()) != Some("tool_use") {
                continue;
            }
            let Some(part) = val.get("part") else {
                continue;
            };
            if part.get("tool").and_then(|v| v.as_str()) != Some("todowrite") {
                continue;
            }
            let Some(todos) = part
                .get("state")
                .and_then(|s| s.get("input"))
                .and_then(|i| i.get("todos"))
                .and_then(|t| t.as_array())
            else {
                continue;
            };
            let parsed: Vec<crate::engine::run::TodoItem> = todos
                .iter()
                .filter_map(|item| {
                    let content = item.get("content")?.as_str()?.to_string();
                    let status = item
                        .get("status")
                        .and_then(|s| s.as_str())
                        .map(|s| s.to_string());
                    Some(crate::engine::run::TodoItem { content, status })
                })
                .collect();
            latest = parsed;
        }
        latest
    }

    fn list_models(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<(String, String)>, EngineError> {
        list_opencode_models(config)
    }

    fn supports_auth(&self) -> bool {
        true
    }

    fn auth_status(&self, config: &crate::core::config::Config) -> Result<bool, EngineError> {
        let entries = read_opencode_auth_json(&opencode_auth_json_path(&config.home));
        if !entries.is_empty() {
            return Ok(true);
        }
        let program = self.configured_program(config);
        let key = (program.clone(), config.home.clone());
        // The lock is held during the probe: concurrent polls start one program.
        let mut probes = OPENCODE_AUTH_PROBES
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some((at, found)) = probes.get(&key) {
            if at.elapsed() < OPENCODE_MODELS_CACHE_TTL {
                return Ok(*found);
            }
        }
        let mut cmd = crate::core::program::engine_program(&program, &config.home, &[])
            .map_err(|e| EngineError::Internal(format!("opencode auth list: {e}")))?;
        cmd.args(["auth", "list", "--standalone"])
            .stdin(std::process::Stdio::null());
        // Each start needs some 300 MB: never at the same time as the model list.
        let _flight = models_flight_lock()
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        let output = crate::core::reaper::output_tracked_timeout(
            &mut cmd,
            "opencode auth list",
            OPENCODE_AUTH_PROBE_TIMEOUT,
        )
        .map_err(|e| {
            EngineError::Internal(format!(
                "failed to run `{} auth list`: {e}",
                program.display()
            ))
        })?;
        // A failed probe is not an answer to keep.
        if !output.status.is_some_and(|s| s.success()) {
            return Ok(false);
        }
        let found = auth_list_has_credential(&String::from_utf8_lossy(&output.stdout));
        probes.insert(key, (std::time::Instant::now(), found));
        Ok(found)
    }

    fn auth_start(
        &self,
        config: &crate::core::config::Config,
        provider: Option<&str>,
        method: Option<&str>,
    ) -> Result<crate::core::auth::AuthStart, EngineError> {
        let program = self.configured_program(config);

        // opencode's `auth login` has no single default provider: an omitted
        // provider opens an interactive picker (a hung prompt on a non-TTY)
        // and an unknown method exits with
        // `Authentication method not found: X. Available: ...`.
        // Both must therefore be supplied by the caller.
        let provider = provider.unwrap_or_default();
        if provider.is_empty() {
            return Err(EngineError::Internal(
                "opencode `auth login` requires a provider (e.g. openai); \
                 pass provider in the request body"
                    .to_string(),
            ));
        }
        let method = method.unwrap_or_default();
        if method.is_empty() {
            return Err(EngineError::Internal(
                "opencode `auth login` requires an auth method (e.g. \
                 \"chatgpt-headless\"); pass method in the request body"
                    .to_string(),
            ));
        }

        // One flow per engine instance (mirrors the antigravity single-slot contract).
        {
            let mut slot = self.auth_slot.lock().unwrap();
            if let Some(flow) = slot.as_mut() {
                let dead = flow
                    .child
                    .try_wait()
                    .map(|st| st.is_some())
                    .unwrap_or(false);
                if !dead {
                    return Err(EngineError::AgentRun(
                        crate::core::error::AgentRunError::conflict(
                            "auth_in_progress",
                            "authentication is already in progress on this server",
                        ),
                    ));
                }
            }
            // A stale (dead) parked flow is cleared below by taking the slot.
        }

        let home = &config.home;
        // The login stores its credential in a data directory of its own, from
        // where it goes to `auth.json`, the file every new job starts from.
        let login_dir = opencode_login_dir(home);
        let _ = std::fs::remove_dir_all(&login_dir);
        let mut login_env = opencode_login_env(&login_dir);
        let server = start_login_server(config, &program, &login_env, provider, method);
        if let Some(server) = &server {
            login_env.insert(SERVER_PASSWORD_ENV.to_string(), server.password.clone());
        }
        let mut cmd =
            crate::core::program::engine_program_with_env(&program, home, &[], &login_env)
                .map_err(|e| EngineError::Internal(format!("opencode auth login: {e}")))?;
        cmd.args(["auth", "login", provider, "--method", method]);
        match &server {
            Some(server) => cmd
                .arg("--server")
                .arg(format!("http://127.0.0.1:{}", server.port)),
            None => cmd.arg("--standalone"),
        };
        cmd.env_clear()
            .envs(crate::core::auth::auth_flow_env(home, config))
            .envs(&login_env)
            .current_dir(home)
            .stdin(std::process::Stdio::null())
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::piped());
        crate::core::runner::detached_session(&mut cmd);
        let mut child = crate::core::spawn::spawn_command_tracked(&mut cmd, "opencode auth")
            .map_err(|e| {
                EngineError::Internal(format!(
                    "Failed to spawn opencode for the auth flow (configured path: {}): {e}",
                    program.display()
                ))
            })?;
        let _tracked = crate::core::reaper::TrackedChild::new(child.id());
        let pid = child.id();
        let stdout = child.stdout.take().expect("stdout was piped");
        let stderr = child.stderr.take().expect("stderr was piped");

        // Capture the child's output line-by-line (ANSI stripped) so we can
        // surface the printed URL/code lines as the "prompt" guidance.
        let out_lines = std::sync::Arc::new(std::sync::Mutex::new(Vec::new()));
        let err_lines = std::sync::Arc::new(std::sync::Mutex::new(Vec::new()));
        let readers = [
            spawn_auth_line_reader(stdout, out_lines.clone()),
            spawn_auth_line_reader(stderr, err_lines.clone()),
        ];

        // Wait for the device-code lines. The opencode child *polls* (it does
        // not exit) until the user authorizes or it is cancelled, so we watch
        // the transcript for `●  Enter code: <CODE>` rather than process exit.
        let deadline = std::time::Instant::now() + OPENCODE_AUTH_URL_TIMEOUT;
        let mut found_code: Option<String> = None;
        let mut url: Option<String> = None;
        loop {
            let all = {
                let o = out_lines.lock().unwrap();
                let e = err_lines.lock().unwrap();
                let mut v = o.clone();
                v.extend(e.iter().cloned());
                v
            };
            for line in &all {
                let trimmed = line.trim();
                if url.is_none() {
                    if let Some(u) = extract_url_from_line(trimmed) {
                        url = Some(u);
                    }
                }
                if found_code.is_none() {
                    if let Some(tail) = trimmed.split_once("Enter code:").map(|(_, t)| t.trim()) {
                        if !tail.is_empty() {
                            found_code = Some(tail.to_string());
                        }
                    }
                }
            }
            // The link follows the code on a line of its own.
            if found_code.is_some() && url.is_some() {
                break;
            }
            match child.try_wait() {
                Ok(Some(status)) => {
                    // The child exited before printing a code: the method was
                    // probably rejected (e.g. unknown method). Its last lines
                    // name the cause: let the readers reach the end of the
                    // pipes, but do not wait for a grandchild holding them.
                    let drained = std::time::Instant::now() + std::time::Duration::from_secs(2);
                    while !readers.iter().all(|r| r.is_finished())
                        && std::time::Instant::now() < drained
                    {
                        std::thread::sleep(std::time::Duration::from_millis(10));
                    }
                    let mut all = out_lines.lock().unwrap().clone();
                    all.extend(err_lines.lock().unwrap().iter().cloned());
                    return Err(EngineError::Internal(format!(
                        "opencode auth login exited before printing a device code (exit code {}):\n{}",
                        status.code().unwrap_or(-1),
                        all.join("\n")
                    )));
                }
                Ok(None) => {}
                Err(e) => {
                    return Err(EngineError::Internal(format!(
                        "Failed to poll the opencode auth child: {e}"
                    )));
                }
            }
            if std::time::Instant::now() >= deadline {
                kill_child_tree(&mut child);
                return Err(EngineError::Internal(format!(
                    "opencode auth login timed out waiting for the device code ({}s). Output so far:\n{}",
                    OPENCODE_AUTH_URL_TIMEOUT.as_secs(),
                    all.join("\n")
                )));
            }
            std::thread::sleep(std::time::Duration::from_millis(50));
        }

        // If we never saw a "Go to:" URL line, try to extract any https URL
        // from the transcript as the fallback.
        let oauth_url = url.clone().unwrap_or_else(|| {
            let all = {
                let o = out_lines.lock().unwrap();
                let e = err_lines.lock().unwrap();
                let mut v = o.clone();
                v.extend(e.iter().cloned());
                v
            };
            all.iter()
                .find_map(|l| extract_url_from_line(l.trim()))
                .unwrap_or_default()
        });
        let prompt_lines = {
            let o = out_lines.lock().unwrap();
            let e = err_lines.lock().unwrap();
            let mut v = o.clone();
            v.extend(e.iter().cloned());
            v
        };

        // Park the flow; a parallel start that won the slot first wins.
        let flow = OpencodeAuthFlow {
            child,
            _server: server,
            pid,
        };
        {
            let mut taken = None;
            {
                let mut slot = self.auth_slot.lock().unwrap();
                if let Some(prev) = slot.as_mut() {
                    let dead = prev
                        .child
                        .try_wait()
                        .map(|st| st.is_some())
                        .unwrap_or(false);
                    if !dead {
                        taken = slot.take();
                    }
                }
                *slot = Some(flow);
            }
            if let Some(mut taken) = taken {
                kill_child_tree(&mut taken.child);
            }
        }
        let _ = std::fs::write(opencode_auth_pidfile(config), format!("{pid}\n"));
        self.watch_login(config, program, provider.to_string(), pid);

        Ok(crate::core::auth::AuthStart::Pending {
            oauth_url,
            engine: OPENCODE_ENGINE_ID.to_string(),
            code: found_code,
            prompt_lines,
        })
    }

    fn auth_submit_code(
        &self,
        config: &crate::core::config::Config,
        _code: &str,
    ) -> Result<crate::core::auth::AuthResult, EngineError> {
        let no_flow = || {
            EngineError::AgentRun(crate::core::error::AgentRunError::not_found(
                "auth_not_in_progress",
                "no authentication is in progress on this server",
            ))
        };
        // opencode's NATIVE OAuth is the device/browser flow: there is no
        // code-submission subcommand (`opencode auth --help` exposes only
        // `list`/`login [url]`/`logout`), so this endpoint only reports that
        // the flow is self-completing. It does not kill the parked child.
        let mut slot = self.auth_slot.lock().unwrap();
        if let Some(flow) = slot.as_mut() {
            let dead = flow
                .child
                .try_wait()
                .map(|st| st.is_some())
                .unwrap_or(false);
            if dead {
                return Err(no_flow());
            }
            let _ = config;
            return Ok(crate::core::auth::AuthResult {
                engine: OPENCODE_ENGINE_ID.to_string(),
                stdout_lines: vec![
                    "opencode uses the device-code/browser flow: complete authorization at the \
                     shown URL and the flow completes itself. There is no code to paste."
                        .to_string(),
                ],
                stderr_lines: Vec::new(),
            });
        }
        Err(no_flow())
    }

    fn auth_providers_status(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<crate::core::auth::AuthProviderStatus>, EngineError> {
        let entries = read_opencode_auth_json(&opencode_auth_json_path(&config.home));
        let mut out: Vec<crate::core::auth::AuthProviderStatus> = entries
            .iter()
            .map(|(id, val)| {
                let auth_type = val
                    .get("type")
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                crate::core::auth::AuthProviderStatus {
                    id: id.clone(),
                    authenticated: true,
                    auth_type,
                }
            })
            .collect();
        out.sort_by(|a, b| a.id.cmp(&b.id));
        Ok(out)
    }

    fn auth_methods(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::auth::AuthMethodsResponse, EngineError> {
        let entries = read_opencode_auth_json(&opencode_auth_json_path(&config.home));
        Ok(build_opencode_auth_methods(&entries))
    }

    fn auth_set_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
        _method: Option<&str>,
        api_key: &str,
    ) -> Result<(), EngineError> {
        let provider = provider.trim();
        let api_key = api_key.trim();
        if provider.is_empty() || api_key.is_empty() {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid(
                    "invalid_input",
                    "provider and api_key are required",
                ),
            ));
        }
        write_opencode_api_key(&opencode_auth_json_path(&config.home), provider, api_key)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    fn auth_delete_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
    ) -> Result<(), EngineError> {
        let provider = provider.trim();
        if provider.is_empty() {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid("invalid_input", "provider is required"),
            ));
        }
        let _ = delete_opencode_provider(&opencode_auth_json_path(&config.home), provider)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        Ok(())
    }

    fn auth_cancel(&self, config: &crate::core::config::Config) -> Result<(), EngineError> {
        let no_flow = || {
            EngineError::AgentRun(crate::core::error::AgentRunError::not_found(
                "auth_not_in_progress",
                "no authentication is in progress on this server",
            ))
        };
        let mut slot = self.auth_slot.lock().unwrap();
        match slot.take() {
            Some(mut flow) => {
                let _ = flow.pid;
                kill_child_tree(&mut flow.child);
                let _ = std::fs::remove_file(opencode_auth_pidfile(config));
                Ok(())
            }
            None => {
                // Fall back to the persisted pidfile (a flow started by a
                // previous process).
                let pidfile = opencode_auth_pidfile(config);
                let pid = std::fs::read_to_string(&pidfile)
                    .ok()
                    .and_then(|s| s.trim().parse::<i32>().ok());
                match pid {
                    Some(pid) => {
                        // SAFETY: `kill` takes only integers.
                        let _ = unsafe { libc::kill(-pid, libc::SIGTERM) };
                        let _ = std::fs::remove_file(&pidfile);
                        Ok(())
                    }
                    None => Err(no_flow()),
                }
            }
        }
    }

    fn refresh_quota(
        &self,
        config: &crate::core::config::Config,
        conn: &rusqlite::Connection,
        account_key: &str,
    ) -> Result<Vec<crate::core::quota::model::QuotaSnapshot>, EngineError> {
        let now = chrono::Utc::now();
        // Configured budgets are enforced locally from the usage ledger; the
        // native provider probe would otherwise shadow them.
        if let Some(snap) = crate::core::quota::providers::ledger::ledger_snapshot_if_budgeted(
            conn,
            "opencode",
            account_key,
            &config.quota.budgets,
            now,
        ) {
            return Ok(vec![snap]);
        }
        if config.quota.probe_opencode {
            crate::core::quota::providers::opencode::refresh_opencode(config, account_key)
                .map_err(|e| EngineError::Internal(format!("{e:#}")))
        } else {
            crate::core::quota::providers::ledger::snapshot_from_ledger(
                conn,
                "opencode",
                account_key,
                &config.quota.budgets,
                now,
            )
            .map(|s| vec![s])
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
        }
    }

    fn parse_log_line(&self, line: &str, job_id: &str) -> Vec<crate::engine::logs::LogEntry> {
        use crate::engine::logs::{
            extract_ts, has_quota_marker, parse_plain_control_line, value_text, LogEntry, LogKind,
            LogLevel, LogPlane,
        };
        let trimmed = line.trim();
        let Ok(val) = serde_json::from_str::<serde_json::Value>(trimmed) else {
            return vec![parse_plain_control_line(line, job_id)];
        };
        let Some(obj) = val.as_object() else {
            return vec![parse_plain_control_line(line, job_id)];
        };
        let ts = extract_ts(&val);
        let ev_type = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
        let entry = match ev_type {
            "text" => {
                let text = obj
                    .get("part")
                    .and_then(|p| p.get("text"))
                    .or_else(|| obj.get("text"))
                    .and_then(|v| v.as_str())
                    .unwrap_or("")
                    .to_string();
                LogEntry::new(
                    LogPlane::Data,
                    LogKind::Assistant,
                    LogLevel::Info,
                    text,
                    job_id,
                )
                .with_ts(ts)
            }
            "reasoning" => {
                let text = obj
                    .get("part")
                    .and_then(|p| p.get("text"))
                    .or_else(|| obj.get("text"))
                    .and_then(|v| v.as_str())
                    .unwrap_or("")
                    .to_string();
                LogEntry::new(
                    LogPlane::Data,
                    LogKind::Reasoning,
                    LogLevel::Debug,
                    text,
                    job_id,
                )
                .with_ts(ts)
            }
            "tool_use" => {
                let part = obj.get("part").unwrap_or(&val);
                let tool = part
                    .get("tool")
                    .or_else(|| part.get("name"))
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let state = part.get("state").unwrap_or(part);
                let status = state
                    .get("status")
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let is_result = status.as_deref() == Some("completed")
                    || status.as_deref() == Some("error")
                    || state.get("output").is_some();
                let kind = if is_result {
                    LogKind::ToolResult
                } else {
                    LogKind::ToolCall
                };
                let level = if status.as_deref() == Some("error") {
                    LogLevel::Error
                } else {
                    LogLevel::Info
                };
                let text = if is_result {
                    state
                        .get("output")
                        .or_else(|| state.get("error"))
                        .map(value_text)
                        .unwrap_or_default()
                } else {
                    state
                        .get("input")
                        .map(|v| v.to_string())
                        .unwrap_or_else(|| trimmed.to_string())
                };
                LogEntry::new(LogPlane::Data, kind, level, text, job_id)
                    .with_ts(ts)
                    .with_tool(tool)
                    .with_status(status)
                    .with_input(state.get("input").cloned())
                    .with_step(
                        part.get("callID")
                            .or_else(|| part.get("id"))
                            .and_then(|v| v.as_str())
                            .map(ToString::to_string),
                    )
            }
            "step_start" | "step_finish" => {
                let reason = obj
                    .get("part")
                    .and_then(|p| p.get("reason"))
                    .and_then(|v| v.as_str())
                    .unwrap_or(ev_type);
                LogEntry::new(
                    LogPlane::Data,
                    LogKind::Status,
                    LogLevel::Debug,
                    reason,
                    job_id,
                )
                .with_ts(ts)
                .with_status(Some(ev_type.to_string()))
            }
            "error" => {
                // Quota detection may inspect the raw message, but the
                // control-plane entry carries a fixed label plus a safe
                // numeric code, never message content.
                let msg = obj
                    .get("error")
                    .and_then(|e| {
                        e.get("data")
                            .and_then(|d| d.get("message"))
                            .or_else(|| e.get("message"))
                    })
                    .map(value_text)
                    .unwrap_or_default();
                let kind = if has_quota_marker(&msg) || has_quota_marker(trimmed) {
                    LogKind::Quota
                } else {
                    LogKind::ProviderError
                };
                let code = obj
                    .get("error")
                    .and_then(|e| e.get("data"))
                    .and_then(|d| d.get("statusCode"))
                    .or_else(|| {
                        obj.get("error")
                            .and_then(|e| e.get("data"))
                            .and_then(|d| d.get("code"))
                    })
                    .and_then(|c| {
                        c.as_u64()
                            .or_else(|| c.as_f64().map(|f| f as u64))
                            .or_else(|| c.as_str().and_then(|s| s.parse::<u64>().ok()))
                    });
                let label = match kind {
                    LogKind::Quota => "Quota error",
                    _ => "Provider error",
                };
                let text = match code {
                    Some(c) => format!("{label} (code {c})"),
                    None => label.to_string(),
                };
                LogEntry::new(LogPlane::Control, kind, LogLevel::Error, text, job_id).with_ts(ts)
            }
            _ => LogEntry::unrecognized_event(Some(ev_type), job_id).with_ts(ts),
        };
        vec![entry]
    }

    fn capabilities(&self) -> CapabilityTable {
        // opencode is engine-parity with antigravity/claude for the job surface (the
        // engine-aware runner provides the same start/status/retry/events
        // lifecycle over the JSON-event log) plus `workspace.*` (operates on
        // the job row / worktree, engine-independent). Session mode mirrors
        // the antigravity live-stream PTY. `compact` is native: it is the
        // server-backed session's own `/compact` (POST + `session.compaction`
        // events). `interrupt`/`pause`/`fork`/`revert`/`todo` are emulated by
        // the E4 layer, never 501. `a2a.send_message` stays declared
        // `emulated` like the batch harnesses (parity, SPEC §3.5), but a
        // running job's delivery is the engine's own: its private `opencode
        // serve` child stores the message in the conversation (steered into
        // the running turn or starting the next one), and a not-running job
        // queues via the E4 layer. The A2A inject channels are `hook`,
        // `tool_result` and `idle_turn`, carried by the harness plugin +
        // `mcp-a2a` config (SPEC §7.14).
        let native: &[crate::engine::capability::CapEndpointKey] = &[
            "job.start",
            "job.status",
            "job.list",
            "job.kill",
            "job.retry",
            "job.events",
            "job.result",
            "workspace.*",
            "a2a.inject",
            "compact",
        ];
        let emulated: &[crate::engine::capability::CapEndpointKey] = &[
            "interrupt",
            "pause",
            "a2a.send_message",
            "fork",
            "revert",
            "todo",
            "session.start",
            "session.stop",
            "session.restart",
            "session.log",
            "session.message",
        ];
        // `Emulated` wins over `Native` in the builder (see capability.rs), so
        // the declared sets mirror the antigravity fixture exactly.
        let _ = Capability::Emulated;
        CapabilityTable::builder(OPENCODE_ENGINE_ID)
            .native(native)
            .emulated(emulated)
            .build()
    }

    fn display_name(&self) -> &str {
        "opencode"
    }

    fn classify_status(&self, exit_code: Option<i32>, log: &str) -> JobStatus {
        crate::core::job::determine_status_from_opencode(exit_code, log)
    }

    fn extract_response(&self, log: &str) -> Option<String> {
        crate::core::job::extract_opencode_response(log)
    }

    fn extract_error(&self, log: &str) -> Option<String> {
        crate::core::job::extract_opencode_error(log)
    }

    fn extract_usage(&self, log: &str) -> Option<crate::engine::JobUsage> {
        crate::core::job::extract_opencode_usage(log)
    }

    fn configured_program(&self, config: &crate::core::config::Config) -> PathBuf {
        config.opencode_path.clone()
    }

    fn session_file(
        &self,
        _supervisor_config: &crate::orchestrate::config::SupervisorConfig,
        _session: &SessionDef,
    ) -> PathBuf {
        PathBuf::new()
    }

    fn has_session_transcript(&self) -> bool {
        false
    }

    fn supports_legacy_memory_file(&self) -> bool {
        false
    }

    fn prepare_home(
        &self,
        home: &std::path::Path,
        _workdir: &std::path::Path,
        _accept_terms: bool,
        _terms: Option<&crate::engine::setup::EngineTerms>,
    ) -> Result<crate::engine::setup::EngineSetupOutcome, String> {
        crate::engine::setup::prepare_opencode_home(home)
    }

    fn prepare_session(
        &self,
        session: &SessionDef,
        _cfg_path: &std::path::Path,
        _settings_path: &std::path::Path,
    ) -> Result<(), String> {
        // Materialise the opencode plugin and mcp.a2a config into ~/.config/opencode/
        // for the session environment.
        let home = session
            .env
            .iter()
            .find(|(k, _)| k.as_str() == "HOME")
            .map(|(_, v)| std::path::PathBuf::from(v))
            .unwrap_or_else(|| self.config.home.clone());
        match self.prepare_home(&home, &session.workdir, true, None)? {
            crate::engine::setup::EngineSetupOutcome::Ready => Ok(()),
            crate::engine::setup::EngineSetupOutcome::Required(reason) => Err(reason),
        }
    }

    fn deliver_session_message(&self, session: &SessionDef, text: &str) -> Option<ServerDelivery> {
        let state_file = serve::state_path(&self.config.state_root, &session.name);
        match serve::deliver(&state_file, text, SESSION_DELIVERY_WAIT) {
            Ok(()) => Some(ServerDelivery::Ok),
            // A cold server (up but not yet answering) is retryable; a dead
            // server or any other failure keeps the historical 409 mapping.
            Err(e) if serve::is_not_ready(&e) => Some(ServerDelivery::NotReady(e)),
            Err(e) => Some(ServerDelivery::Err(e)),
        }
    }

    fn deliver_session_synthetic(
        &self,
        session: &SessionDef,
        id: &str,
        text: &str,
        description: &str,
        metadata: &serde_json::Value,
    ) -> Option<ServerDelivery> {
        let state_file = serve::state_path(&self.config.state_root, &session.name);
        match serve::deliver_synthetic(
            &state_file,
            id,
            text,
            description,
            metadata,
            SESSION_DELIVERY_WAIT,
        ) {
            Ok(()) => Some(ServerDelivery::Ok),
            // A cold server (up but not yet answering) is retryable; a dead
            // server or any other failure keeps the historical 409 mapping.
            Err(e) if serve::is_not_ready(&e) => Some(ServerDelivery::NotReady(e)),
            Err(e) => Some(ServerDelivery::Err(e)),
        }
    }

    /// Starts the background warm-up for the just-spawned `opencode serve`: a
    /// thread tied to this spawn's stop flag that polls readiness with the long
    /// warm-up deadline and then creates (and persists) the opencode session,
    /// so the first user message never waits for a cold server.
    fn after_session_spawn(
        &self,
        session: &SessionDef,
        stop: &std::sync::Arc<std::sync::atomic::AtomicBool>,
    ) {
        let state_file = serve::state_path(&self.config.state_root, &session.name);
        if serve::read_state(&state_file).is_none() {
            return;
        }
        let stop = std::sync::Arc::clone(stop);
        let session_name = session.name.clone();
        let _ = std::thread::Builder::new()
            .name(format!("opencode-warmup-{session_name}"))
            .spawn(move || {
                if let Err(e) = serve::warm_up(
                    &state_file,
                    &stop,
                    serve::WARMUP_DEADLINE,
                    std::time::Duration::from_millis(500),
                ) {
                    tracing::warn!(
                        component = "supervisor",
                        session = %session_name,
                        engine = "opencode",
                        error = %e,
                        action = "retry",
                        "opencode serve warm-up failed"
                    );
                }
            });
    }

    /// The session's engine is warm once the background warm-up has finished
    /// (the `ready` flag in the per-session state file).
    fn engine_ready(&self, session: &SessionDef) -> Option<bool> {
        let state_file = serve::state_path(&self.config.state_root, &session.name);
        serve::read_state(&state_file)
            .map(|s| s.ready || serve::probe_ready(s.port, s.password.as_deref()))
    }

    fn materialize_instructions(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        global_text: Option<(PathBuf, String)>,
        per_session_text: Option<(PathBuf, String)>,
        log: &mut Vec<String>,
    ) -> bool {
        // The A2A injection channels: write the harness opencode plugin
        // (the `hook` channel) and merge the `mcp.a2a` local server (the
        // `tool_result` channel) into the opencode global config
        // (`~/.config/opencode/opencode.json`), idempotent. Same target as the
        // AGENTS.md materialisation below; never touches the user's committed
        // files. Best effort: an error is logged and the `tool_result` channel
        // still delivers.
        if let Err(e) = crate::worker::opencode_config::prepare_opencode_home(home) {
            log.push(format!(
                "ERROR: opencode A2A plugin/config write failed: {e} (continuing; tool_result channel still delivers)"
            ));
        }
        crate::core::instructions::materialize_opencode(
            home,
            workdir,
            global_text,
            per_session_text,
            log,
        )
    }
}

/// How long a session message waits for the supervised `opencode serve` to
/// answer. The background warm-up (see `after_session_spawn`) normally has the
/// server ready well before the first message; this bounds a delivery that
/// races a still-cold server and is answered with a retryable `503 not_ready`
/// when it elapses.
const SESSION_DELIVERY_WAIT: std::time::Duration = std::time::Duration::from_secs(30);

/// Resolves the opencode configuration file(s) the way `opencode` itself does:
/// `OPENCODE_CONFIG` first (the worker's own config file), then the global
/// config at `$XDG_CONFIG_HOME/opencode/opencode.json` / `~/.config/opencode`.
fn opencode_config_paths() -> Vec<std::path::PathBuf> {
    crate::core::quota::providers::opencode::opencode_config_paths()
}

/// Extracts `(id, label)` model entries from a parsed `opencode.json`.
pub fn parse_opencode_models_from_json(val: &serde_json::Value) -> Vec<(String, String)> {
    let mut models: Vec<(String, String)> = Vec::new();
    let mut push_unique = |id: String, label: String| {
        if !id.is_empty() && !models.iter().any(|(existing, _)| existing == &id) {
            models.push((id, label));
        }
    };

    for key in ["provider", "providers"] {
        if let Some(providers) = val.get(key).and_then(|v| v.as_object()) {
            for (provider_id, provider_val) in providers {
                if let Some(model_map) = provider_val.get("models").and_then(|v| v.as_object()) {
                    for (model_id, model_val) in model_map {
                        let full_id = if model_id.contains('/') {
                            model_id.clone()
                        } else {
                            format!("{provider_id}/{model_id}")
                        };
                        let label = model_val
                            .get("name")
                            .and_then(|v| v.as_str())
                            .map(str::trim)
                            .filter(|s| !s.is_empty())
                            .unwrap_or(model_id)
                            .to_string();
                        push_unique(full_id, label);
                    }
                }
            }
        }
    }

    if let Some(default_model) = val.get("model").and_then(|v| v.as_str()) {
        let trimmed = default_model.trim();
        if !trimmed.is_empty() {
            push_unique(trimmed.to_string(), trimmed.to_string());
        }
    }

    models
}

/// Reads every opencode config file (see [`opencode_config_paths`]) and merges
/// their `(model id, label)` entries, de-duplicating by id. Returns an empty
/// vector when no config file exists or none carries models.
fn parse_configured_opencode_models() -> Vec<(String, String)> {
    let mut models: Vec<(String, String)> = Vec::new();
    for path in opencode_config_paths() {
        let Ok(raw) = std::fs::read_to_string(&path) else {
            continue;
        };
        let Ok(val) = serde_json::from_str::<serde_json::Value>(&raw) else {
            continue;
        };
        for (id, label) in parse_opencode_models_from_json(&val) {
            if !models.iter().any(|(existing, _)| existing == &id) {
                models.push((id, label));
            }
        }
    }
    models
}

const OPENCODE_MODELS_CACHE_TTL: std::time::Duration = std::time::Duration::from_secs(600);
const OPENCODE_MODELS_ERR_TTL: std::time::Duration = std::time::Duration::from_secs(15);

/// The `opencode models` probe budget. A cold start can have to install the
/// prebaked dependency tree, so this is deliberately larger than the previous
/// 15 s. Tests shrink it via `OPENCODE_MODELS_TIMEOUT_MS` so a timeout probe
/// finishes fast.
fn opencode_models_timeout() -> std::time::Duration {
    if let Ok(ms) = std::env::var("OPENCODE_MODELS_TIMEOUT_MS") {
        if let Ok(ms) = ms.trim().parse::<u64>() {
            if ms > 0 {
                return std::time::Duration::from_millis(ms);
            }
        }
    }
    std::time::Duration::from_secs(30)
}

#[derive(Clone)]
struct CachedModels {
    /// `None` = the probe failed or timed out (retryable); `Some(models)` = the
    /// probe succeeded, possibly with an empty model list. The distinction
    /// matters: a failed probe with nothing configured must answer `not_ready`,
    /// not a successful-but-empty list.
    listed: Option<Vec<(String, String)>>,
    expires_at: std::time::Instant,
}

/// Turns a cached probe result (successful listing or failed probe) plus the
/// configured models into the answer, preserving the not-ready distinction.
fn cached_list_opencode_models(
    configured: Vec<(String, String)>,
    entry: &CachedModels,
) -> Result<Vec<(String, String)>, EngineError> {
    match &entry.listed {
        Some(listed) => Ok(merge_models(configured, listed.clone())),
        None => {
            if configured.is_empty() {
                Err(EngineError::NotReady(
                    "opencode model list is not ready yet; retry the call".to_string(),
                ))
            } else {
                Ok(configured)
            }
        }
    }
}

static OPENCODE_MODELS_FLIGHT: std::sync::OnceLock<std::sync::Mutex<()>> =
    std::sync::OnceLock::new();
static OPENCODE_MODELS_CACHE: std::sync::OnceLock<
    std::sync::Mutex<std::collections::HashMap<PathBuf, CachedModels>>,
> = std::sync::OnceLock::new();

fn models_flight_lock() -> &'static std::sync::Mutex<()> {
    OPENCODE_MODELS_FLIGHT.get_or_init(|| std::sync::Mutex::new(()))
}

fn models_cache() -> &'static std::sync::Mutex<std::collections::HashMap<PathBuf, CachedModels>> {
    OPENCODE_MODELS_CACHE.get_or_init(|| std::sync::Mutex::new(std::collections::HashMap::new()))
}

fn run_opencode_models_bounded(
    opencode_path: &std::path::Path,
    home: &std::path::Path,
) -> Result<Vec<(String, String)>, ()> {
    use std::io::Read;
    // Seed the prebaked @opencode/plugin dependency tree into the opencode
    // config dir BEFORE spawning `opencode models`. Without this, a fresh pod's
    // first probe would trigger opencode's own multi-minute npm install, which
    // this probe's timeout then kills mid-flight, leaving half-installed
    // temp directories. Seeding is idempotent and near-instant once the tree is
    // present (opencode then skips its install), so doing it here is cheap.
    if !home.as_os_str().is_empty() {
        match crate::worker::opencode_config::seed_opencode_deps(home) {
            Ok(false) => tracing::info!(
                component = "engine",
                engine = "opencode",
                "no prebaked opencode dependency tree to seed from (opencode will install at first start)"
            ),
            Err(e) => tracing::warn!(component = "engine", engine = "opencode", error = %e, action = "degraded", "opencode dependency seed failed (continuing)"),
            Ok(true) => {}
        }
    }
    let mut cmd = crate::core::program::engine_program(opencode_path, home, &[]).map_err(|e| {
        tracing::warn!(component = "engine", engine = "opencode", error = %e, action = "degraded", "the model list cannot start in the sandbox");
    })?;
    // Without --standalone the program starts a background server that is never
    // stopped and keeps several hundred megabytes of the agent's memory.
    cmd.args(["models", "--standalone"])
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::null());
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        cmd.process_group(0);
    }
    let mut child =
        crate::core::spawn::spawn_command_tracked(&mut cmd, "opencode models").map_err(|_| ())?;
    let pid = child.id();
    let tracked = crate::core::reaper::TrackedChild::new(pid);
    let mut stdout_pipe = child.stdout.take();
    let deadline = std::time::Instant::now() + opencode_models_timeout();
    let status = loop {
        match child.try_wait() {
            Ok(Some(st)) => break Some(st),
            Ok(None) => {
                if std::time::Instant::now() >= deadline {
                    #[cfg(unix)]
                    unsafe {
                        libc::kill(-(pid as libc::pid_t), libc::SIGKILL);
                    }
                    let _ = child.kill();
                    let _ = child.wait();
                    break None;
                }
                std::thread::sleep(std::time::Duration::from_millis(25));
            }
            Err(e) => match tracked.recover_echild(&e) {
                Some(st) => break Some(st),
                None => break None,
            },
        }
    };
    let Some(st) = status else {
        return Err(());
    };
    if !st.success() {
        return Err(());
    }
    let mut buf = String::new();
    if let Some(mut pipe) = stdout_pipe.take() {
        let _ = pipe.read_to_string(&mut buf);
    }
    let mut models = Vec::new();
    for line in buf.lines() {
        let id = line.trim();
        if !id.is_empty() && !models.iter().any(|(existing, _)| existing == id) {
            models.push((id.to_string(), id.to_string()));
        }
    }
    Ok(models)
}

/// Lists the models of the opencode engine, ready or not.
///
/// - Configured models (from every opencode config file) are always merged in,
///   never hidden behind the engine's own listing.
/// - When the `opencode models` probe succeeds its output is merged in too; a
///   listing that succeeds with no lines is a valid empty result.
/// - When the probe fails or times out, the configured models are still
///   returned when there are any; with nothing configured this is a
///   retryable [`EngineError::NotReady`] (503 `code: not_ready`), so clients
///   can tell "not ready yet" from "no models".
///
/// The single-flight and caching behaviour is preserved: concurrent callers
/// spawn at most one child, successful listings are cached, and probe
/// failures are cached briefly so a storm of callers does not hammer a
/// still-cold child.
pub fn list_opencode_models(
    config: &crate::core::config::Config,
) -> Result<Vec<(String, String)>, EngineError> {
    let configured = parse_configured_opencode_models();

    let now = std::time::Instant::now();
    {
        let cache = models_cache().lock().unwrap_or_else(|e| e.into_inner());
        if let Some(entry) = cache.get(&config.opencode_path) {
            if entry.expires_at > now {
                return cached_list_opencode_models(configured, entry);
            }
        }
    }

    // Single-flight: at most one `opencode models` child process at a time.
    let _flight = models_flight_lock()
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let now = std::time::Instant::now();
    {
        let cache = models_cache().lock().unwrap_or_else(|e| e.into_inner());
        if let Some(entry) = cache.get(&config.opencode_path) {
            if entry.expires_at > now {
                return cached_list_opencode_models(configured, entry);
            }
        }
    }

    let (listed, ttl) = match run_opencode_models_bounded(&config.opencode_path, &config.home) {
        Ok(m) => (Some(m), OPENCODE_MODELS_CACHE_TTL),
        Err(()) => (None, OPENCODE_MODELS_ERR_TTL),
    };
    let mut cache = models_cache().lock().unwrap_or_else(|e| e.into_inner());
    cache.insert(
        config.opencode_path.clone(),
        CachedModels {
            listed: listed.clone(),
            expires_at: std::time::Instant::now() + ttl,
        },
    );
    drop(cache);

    cached_list_opencode_models(
        configured,
        &CachedModels {
            listed,
            expires_at: std::time::Instant::now(),
        },
    )
}

fn merge_models(mut a: Vec<(String, String)>, b: Vec<(String, String)>) -> Vec<(String, String)> {
    for (id, label) in b {
        if !a.iter().any(|(existing, _)| existing == &id) {
            a.push((id, label));
        }
    }
    a
}

/// Warms the opencode models cache in the background at worker start, so the
/// first client request does not pay the (potentially cold) probe cost and get
/// a `503 not_ready`. Runs the same single-flight probe; a failure is simply
/// cached briefly, exactly like a caller-driven probe.
pub fn warm_opencode_models_cache(config: &crate::core::config::Config) {
    let config = std::sync::Arc::new(config.clone());
    std::thread::Builder::new()
        .name("opencode-models-warmup".to_string())
        .spawn(move || {
            // Take the single-flight lock so the warm-up probe never races a
            // concurrent client probe (at most one `opencode models` child at a
            // time, even during the startup window).
            let _flight = models_flight_lock()
                .lock()
                .unwrap_or_else(|e| e.into_inner());
            {
                let now = std::time::Instant::now();
                let cache = models_cache().lock().unwrap_or_else(|e| e.into_inner());
                if let Some(entry) = cache.get(&config.opencode_path) {
                    if entry.expires_at > now {
                        return;
                    }
                }
            }
            let configured = parse_configured_opencode_models();
            let listed = run_opencode_models_bounded(&config.opencode_path, &config.home);
            let (cached_listed, ttl) = match &listed {
                Ok(models) => (Some(models.clone()), OPENCODE_MODELS_CACHE_TTL),
                Err(()) => (None, OPENCODE_MODELS_ERR_TTL),
            };
            let mut cache = models_cache().lock().unwrap_or_else(|e| e.into_inner());
            cache.insert(
                config.opencode_path.clone(),
                CachedModels {
                    listed: cached_listed,
                    expires_at: std::time::Instant::now() + ttl,
                },
            );
            drop(cache);
            if configured.is_empty() && listed.is_err() {
                tracing::info!(
                    component = "engine",
                    engine = "opencode",
                    "models warm-up probe not ready yet (cold start); will retry on first client call"
                );
            }
        })
        .ok();
}

/// Maximum lines retained per stream (stdout/stderr) during an opencode auth
/// flow so a misbehaving child cannot grow the in-memory transcript without
/// bound.
const MAX_OPENCODE_AUTH_TRANSCRIPT_LINES: usize = 512;

/// Captures one pipe line-by-line on a detached thread, appending each
/// line (ANSI-stripped) to the shared transcript up to the cap.
fn spawn_auth_line_reader<R>(
    pipe: R,
    lines: std::sync::Arc<std::sync::Mutex<Vec<String>>>,
) -> std::thread::JoinHandle<()>
where
    R: std::io::Read + Send + 'static,
{
    std::thread::spawn(move || {
        use std::io::BufRead;
        let reader = std::io::BufReader::new(pipe);
        for line in reader.lines() {
            match line {
                Ok(text) => {
                    let cleaned = crate::core::job::strip_ansi_escapes(&text);
                    let mut guard = lines.lock().unwrap();
                    if guard.len() < MAX_OPENCODE_AUTH_TRANSCRIPT_LINES {
                        guard.push(cleaned);
                    }
                }
                Err(_) => break,
            }
        }
    })
}

/// The first `https://`/`http://` URL in one transcript line (trailing
/// sentence punctuation trimmed).
fn extract_url_from_line(line: &str) -> Option<String> {
    let mut from = 0;
    while from < line.len() {
        let rest = &line[from..];
        let plain = rest.find("http://").map(|i| from + i);
        let secure = rest.find("https://").map(|i| from + i);
        match (plain, secure) {
            (Some(a), Some(b)) => from = a.min(b),
            (Some(a), None) => from = a,
            (None, Some(b)) => from = b,
            (None, None) => return None,
        }
        let token = line[from..].split_whitespace().next().unwrap_or("");
        let url = token.trim_end_matches(['.', ',', ';', ':', ')', ']', '"', '\'', '!', '?']);
        if !url.is_empty() {
            return Some(url.to_string());
        }
        from += 1;
    }
    None
}

/// Kills the child's process group (SIGTERM, 2s grace, then SIGKILL) and
/// reaps it: the same pattern the antigravity auth flow uses (the child is a session
/// leader via `runner::detached_session`).
fn kill_child_tree(child: &mut std::process::Child) {
    let pid = child.id() as i32;
    // SAFETY: `kill` takes only integer arguments; the kernel dereferences
    // nothing. ESRCH (group gone) is expected and ignored.
    if unsafe { libc::kill(-pid, libc::SIGTERM) } == -1 {
        // SAFETY: as above; single-pid signal.
        let _ = unsafe { libc::kill(pid, libc::SIGTERM) };
    }
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(2);
    loop {
        match child.try_wait() {
            Ok(Some(_)) => return,
            Ok(None) => {}
            Err(_) => return, // already reaped
        }
        if std::time::Instant::now() >= deadline {
            break;
        }
        std::thread::sleep(std::time::Duration::from_millis(100));
    }
    // SAFETY: as above.
    if unsafe { libc::kill(-pid, libc::SIGKILL) } == -1 {
        // SAFETY: as above; single-pid signal.
        let _ = unsafe { libc::kill(pid, libc::SIGKILL) };
    }
    let _ = child.wait();
}

/// The inline opencode config `base` with `model` as its model.
fn config_with_model(base: Option<&str>, model: &str) -> String {
    let mut config = base
        .and_then(|s| serde_json::from_str::<serde_json::Value>(s).ok())
        .filter(serde_json::Value::is_object)
        .unwrap_or_else(|| serde_json::json!({}));
    config["model"] = serde_json::json!(model);
    config.to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn session_model_joins_the_inline_config() {
        let parse = |s: String| serde_json::from_str::<serde_json::Value>(&s).unwrap();
        assert_eq!(
            parse(config_with_model(None, "a/b")),
            serde_json::json!({"model": "a/b"})
        );
        assert_eq!(
            parse(config_with_model(
                Some(r#"{"model":"x","mcp":{"m":1}}"#),
                "a/b"
            )),
            serde_json::json!({"model": "a/b", "mcp": {"m": 1}})
        );
    }
    use crate::core::auth::AuthStart;
    use crate::engine::capability::Capability;
    use crate::orchestrate::session_control::SessionControlRegistry;
    use crate::orchestrate::session_log::SessionLogs;
    use crate::orchestrate::sessions_api::SessionsApiState;
    use crate::orchestrate::state::{SessionState, SessionStatus, SupervisorState};
    use std::io::{Read, Write};
    use std::sync::Mutex;

    #[test]
    fn id_is_stable() {
        let engine = OpenCodeEngine::new(Arc::new(Config::default()));
        assert!(
            !engine.supports_live_stdin(),
            "opencode reads stdin until EOF and must not use live stdin"
        );
        assert_eq!(engine.id(), "opencode");
    }

    #[tokio::test]
    async fn compact_with_an_absent_job_row_answers_nothing_to_compact() {
        let dir = tempfile::tempdir().unwrap();
        let config = Config {
            state_root: dir.path().to_path_buf(),
            ..Config::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(config));
        // A job run whose row is gone answers NotFound (a missing job is an
        // error, not "nothing to compact").
        let run = Run::new("job-1", RunKind::Job, dir.path().join("w"));
        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(
            matches!(err, EngineError::NotFound { .. }),
            "expected NotFound for an absent job row, got {err:?}"
        );
        // A session with no serve backend yet is nothing to compact.
        let run = Run::new("sess-1", RunKind::Session, dir.path().join("w"));
        let outcome = engine.compact(&run, None).await.unwrap();
        assert_eq!(outcome, Compaction::NothingToCompact);
    }

    /// A finished (or never-started) opencode job has no running serve child to
    /// steer into: the engine answers unsupported, which the E4 layer turns
    /// into a queue entry delivered at the next resume or retry.
    #[tokio::test]
    async fn send_message_to_a_finished_job_is_unsupported_so_it_queues() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path().to_path_buf();
        let work = state_root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        crate::state::StateDb::open(&state_root).unwrap();

        let job = crate::core::job::JobMetadata {
            job_id: "msg-done-job".to_string(),
            project: "proj".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "normal".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: work.clone(),
            branch: "job/msg-done-job".to_string(),
            base_ref: "main".to_string(),
            conversation_id: Some("conv-msg".to_string()),
            retry_count: 0,
            pid: None,
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: Some("opencode".to_string()),
            finished_at: Some(chrono::Utc::now()),
            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        job.insert_new(&state_root, None).unwrap();

        let config = Config {
            state_root: state_root.clone(),
            ..Config::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(config));
        let run = Run::from_job(&job, "opencode", &state_root);
        let err = engine
            .send_message(&run, "fix the thing")
            .await
            .unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "a2a.send_message"
            ),
            "a finished job has no live channel; the message must queue via the E4 layer, got {err:?}"
        );
    }

    #[tokio::test]
    async fn send_message_to_an_absent_job_row_is_not_found() {
        let dir = tempfile::tempdir().unwrap();
        let config = Config {
            state_root: dir.path().to_path_buf(),
            ..Config::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(config));
        let run = Run::new("ghost-job", RunKind::Job, dir.path().join("w"));
        let err = engine
            .send_message(&run, "fix the thing")
            .await
            .unwrap_err();
        assert!(
            matches!(err, EngineError::NotFound { .. }),
            "expected NotFound for an absent job row, got {err:?}"
        );
    }

    #[tokio::test]
    async fn a_second_compaction_of_the_same_job_answers_conflict() {
        let dir = tempfile::tempdir().unwrap();
        let config = Config {
            state_root: dir.path().to_path_buf(),
            ..Config::default()
        };
        // The conversation-writer marker that guards "exactly one program
        // writes a conversation" lives in the emulating surface every engine's
        // `compact` goes through, so exercise it there, wrapped over opencode.
        let engine = crate::engine::emulate::EmulatingEngine::new_over_with(
            Arc::new(OpenCodeEngine::new(Arc::new(config))),
            Arc::new(crate::engine::emulate::EngineRunRegistry::default()),
        );
        let run = Run::new("job-1", RunKind::Job, dir.path().join("w"));

        // Order A: a compaction of this job is already in progress (its id is
        // held in the shared per-job set, which a live compaction holds for its
        // whole lifetime) -- a second one must be refused with a conflict that
        // names the job and the holder.
        crate::core::job::begin_conversation_write(
            "job-1",
            crate::core::job::ConversationWriter::Compact,
        )
        .unwrap();
        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(
            matches!(&err, EngineError::Conflict(msg) if msg.contains("job-1") && msg.contains("a compaction")),
            "a second compaction while one runs must be a conflict, got {err:?}"
        );

        // Order B: once the first compaction has finished (its id was removed
        // from the set), a new compaction proceeds past the lock and reaches
        // the job row -- here an absent row, so NotFound, not a conflict.
        crate::core::job::end_conversation_write("job-1");
        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(
            matches!(err, EngineError::NotFound { .. }),
            "after release a compaction must proceed past the lock, got {err:?}"
        );
    }

    #[tokio::test]
    async fn compact_compacts_a_run_via_its_serve_session() {
        let dir = tempfile::tempdir().unwrap();
        let sock = std::net::TcpListener::bind(("127.0.0.1", 0)).unwrap();
        let port = sock.local_addr().unwrap().port();
        let answers: Vec<String> = vec![
            // POST /compact answers the id of the compaction message.
            "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"data\":{\"id\":\"msg_1\",\"sessionID\":\"ses_abc\",\"type\":\"compaction\",\"payload\":{},\"delivery\":\"steer\"}}"
                .to_string(),
            // The message list shows the compaction completed, with the input
            // token count (the context size before the compaction).
            "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"data\":[{\"type\":\"compaction\",\"id\":\"msg_1\",\"status\":\"completed\",\"tokens\":{\"input\":300}}]}"
                .to_string(),
        ];
        std::thread::spawn(move || {
            for answer in answers {
                let Ok((mut s, _)) = sock.accept() else {
                    return;
                };
                let mut buf = [0u8; 4096];
                let _ = s.read(&mut buf);
                let _ = s.write_all(answer.as_bytes());
            }
        });

        let config = Config {
            state_root: dir.path().to_path_buf(),
            ..Config::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(config));
        let run = Run::new("sess-x", RunKind::Session, dir.path().join("w"));
        crate::engine::opencode::serve::write_state(
            &crate::engine::opencode::serve::state_path(&engine.config.state_root, "sess-x"),
            &crate::engine::opencode::serve::ServeState {
                port,
                session_id: Some("ses_abc".to_string()),
                password: None,
                ready: true,
            },
        )
        .unwrap();
        let outcome = engine.compact(&run, None).await.unwrap();
        assert_eq!(
            outcome,
            Compaction::Done {
                tokens_before: Some(300),
                tokens_after: None,
            }
        );
    }

    #[test]
    fn run_id_and_session_name_derive_from_workdir() {
        assert_eq!(
            run_id_from_workdir(std::path::Path::new("/workspace/proj")),
            "proj"
        );
        assert_eq!(
            session_name_from_workdir(std::path::Path::new("/workspace/proj")),
            "proj"
        );
        assert_eq!(
            session_name_from_workdir(std::path::Path::new("/")),
            "opencode-job"
        );
    }

    #[test]
    fn session_ops_without_supervisor_answer_unsupported() {
        let engine = OpenCodeEngine::new(Arc::new(Config::default()));
        assert!(
            !engine.supports_live_stdin(),
            "opencode reads stdin until EOF and must not use live stdin"
        );
        let mut ctx = crate::engine::EmptyEngineCtx;
        let spec = SessionSpec {
            workdir: PathBuf::from("/workspace/proj"),
            transport: None,
        };
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();

        let err = rt
            .block_on(engine.start_session(spec, &mut ctx))
            .unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "session.start"
            ),
            "expected session.start unsupported, got {err:?}"
        );

        let run = Run::new("sess-1", RunKind::Session, "/workspace/proj");
        let err = rt.block_on(engine.send_message(&run, "hi")).unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "session.message"
            ),
            "expected session.message unsupported, got {err:?}"
        );

        let err = rt.block_on(engine.stop_session(&run, false)).unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "session.stop"
            ),
            "expected session.stop unsupported, got {err:?}"
        );

        let err = engine.is_idle(&run).unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "a2a.inject.idle_turn"
            ),
            "expected is_idle unsupported, got {err:?}"
        );

        let err = rt.block_on(engine.idle_turn(&run, "msg")).unwrap_err();
        assert!(
            matches!(
                err,
                EngineError::Unsupported { endpoint, .. } if endpoint == "a2a.inject.idle_turn"
            ),
            "expected idle_turn unsupported, got {err:?}"
        );
    }

    #[test]
    fn session_ops_with_supervisor_adapter() {
        let registry = SessionControlRegistry::new();
        let state = Arc::new(Mutex::new(SupervisorState::new(1)));
        {
            let mut st = state.lock().unwrap();
            let mut sess = SessionState::new("sess-1".to_string());
            sess.status = SessionStatus::Running;
            st.sessions.insert("sess-1".to_string(), sess);
        }
        let adapter = ClaudePtyAdapter {
            state: SessionsApiState::new(state, registry, Arc::new(SessionLogs::new(1024))),
            claude_dir: PathBuf::from("/home/agent/.opencode"),
        };

        let engine = OpenCodeEngine::with_pty(Arc::new(Config::default()), Some(adapter));
        let run = Run::new("sess-1", RunKind::Session, "/workspace/proj");

        // is_idle checks SessionStatus::Running
        let idle = engine.is_idle(&run).expect("is_idle query");
        assert!(idle, "running session must be idle between turns");

        let stopped_run = Run::new("sess-missing", RunKind::Session, "/workspace/proj");
        let idle_missing = engine.is_idle(&stopped_run).expect("is_idle for missing");
        assert!(!idle_missing, "missing/non-running session is not idle");
    }

    #[test]
    fn test_opencode_session_command() {
        let state_dir = tempfile::tempdir().unwrap();
        let cfg = Config {
            state_root: state_dir.path().to_path_buf(),
            ..Config::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(cfg));
        let mut env_map = std::collections::HashMap::new();
        env_map.insert("BBB".to_string(), "2".to_string());
        env_map.insert("AAA".to_string(), "1".to_string());

        let session = SessionDef {
            name: "test-sess".to_string(),
            workdir: PathBuf::from("/workspace/test-repo"),
            session_id: "sess-123".to_string(),
            claude_code_binary: PathBuf::from("claude"),
            claude_args: Vec::new(),
            antigravity_binary: PathBuf::from("antigravity"),
            env: env_map,
            session_file: None,
            transcript_path: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 5.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 5.0,
            pty_eof_grace_secs: 10.0,
            kill_wait_secs: 15.0,
            sandbox: true,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 2.0,
            max_backoff_secs: 60.0,
            healthy_run_secs: 30.0,
            max_crashes: 5,
            crash_window_secs: 60.0,
            prefix_output: false,
            failed_cooldown_secs: 300.0,
            backoff_window_secs: 600.0,
            resume_fail_quarantine_after: 5,
            resume_fail_uptime_secs: 5.0,
            repository: None,
        };

        let plan = engine
            .session_command(&session, ResumeMode::Start)
            .expect("session_command Start");
        assert_eq!(plan.program, engine.config.opencode_path);
        // `opencode serve` on loopback with the port chosen for this start; the
        // port is recorded in the per-session state file.
        assert_eq!(
            &plan.args[..4],
            ["serve", "--hostname", "127.0.0.1", "--port"]
        );
        let port: u16 = plan.args[4].parse().expect("a numeric port");
        let state = serve::read_state(&serve::state_path(&engine.config.state_root, "test-sess"))
            .expect("the state file of the session");
        assert_eq!(state.port, port);
        assert!(state.session_id.is_none());
        let generated_pw = state
            .password
            .clone()
            .expect("per-session password must be persisted");
        assert!(generated_pw.len() >= 32);
        assert!(plan.pty);
        assert_eq!(plan.stdin, StdinMode::Null);
        let mut expected_env = vec![
            ("AAA".to_string(), "1".to_string()),
            ("BBB".to_string(), "2".to_string()),
            ("OPENCODE_DISABLE_AUTOUPDATE".to_string(), "1".to_string()),
            ("OPENCODE_PASSWORD".to_string(), generated_pw.clone()),
            ("OPENCODE_SERVER_PASSWORD".to_string(), generated_pw),
        ];
        // A serve-backed session is marked so the A2A hook does not drain its
        // inbox (delivery goes over the serve API synthetic message); the
        // marker is only present when the A2A feature builds the hook.
        #[cfg(feature = "a2a")]
        expected_env.push((
            crate::core::a2a::inject::A2A_SYNTHETIC_ENV.to_string(),
            "1".to_string(),
        ));
        expected_env.sort_by(|a, b| a.0.cmp(&b.0));
        assert_eq!(plan.env, expected_env);

        // A restart keeps the opencode session id and takes a fresh port.
        serve::write_state(
            &serve::state_path(&engine.config.state_root, "test-sess"),
            &serve::ServeState {
                port,
                session_id: Some("ses_keep".to_string()),
                ready: true,
                password: None,
            },
        )
        .unwrap();
        let again = engine
            .session_command(&session, ResumeMode::Resume)
            .unwrap();
        let state2 =
            serve::read_state(&serve::state_path(&engine.config.state_root, "test-sess")).unwrap();
        assert_eq!(state2.session_id.as_deref(), Some("ses_keep"));
        assert_eq!(again.args[4], state2.port.to_string());
    }

    #[test]
    fn capabilities_honest_transport_and_keys() {
        let engine = OpenCodeEngine::new(Arc::new(Config::default()));
        assert!(
            !engine.supports_live_stdin(),
            "opencode reads stdin until EOF and must not use live stdin"
        );
        let table = engine.capabilities();
        assert_eq!(table.engine, "opencode");
        assert_eq!(table.transport, None);
        assert_eq!(table.capability("job.start"), Some(Capability::Native));
        assert_eq!(table.capability("job.status"), Some(Capability::Native));
        assert_eq!(table.capability("a2a.inject"), Some(Capability::Native));
        assert_eq!(
            table.capability("session.start"),
            Some(Capability::Emulated)
        );
    }

    #[cfg(unix)]
    #[test]
    fn concurrent_list_opencode_models_spawns_once() {
        use std::os::unix::fs::PermissionsExt;
        // Serialize against the env-manipulating tests below (list_opencode_models
        // reads OPENCODE_CONFIG/HOME; the probe timeout is also env-tunable).
        let _lock = crate::test_env_lock();

        let dir = tempfile::tempdir().unwrap();
        let counter = dir.path().join("count");
        let script = dir.path().join("fake-opencode");
        std::fs::write(
            &script,
            format!(
                "#!/bin/sh\necho x >> {}\nsleep 0.1\necho gpt-4o\n",
                counter.display()
            ),
        )
        .unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();

        let cfg = Arc::new(Config {
            opencode_path: script,
            ..Default::default()
        });

        let handles: Vec<_> = (0..6)
            .map(|_| {
                let c = Arc::clone(&cfg);
                std::thread::spawn(move || list_opencode_models(&c))
            })
            .collect();
        for h in handles {
            let res = h.join().unwrap().expect("listing must succeed");
            assert_eq!(res, vec![("gpt-4o".to_string(), "gpt-4o".to_string())]);
        }
        let lines = std::fs::read_to_string(&counter).unwrap();
        assert_eq!(lines.lines().count(), 1, "expected single-flight spawn");
    }

    #[test]
    fn extract_todos_parses_latest_todowrite_event() {
        let log = concat!(
            "{\"type\":\"tool_use\",\"part\":{\"type\":\"tool\",\"tool\":\"todowrite\",\"state\":{\"status\":\"completed\",\"input\":{\"todos\":[{\"content\":\"First\",\"status\":\"in_progress\",\"priority\":\"high\"}]}}}}\n",
            "{\"type\":\"tool_use\",\"part\":{\"type\":\"tool\",\"tool\":\"todowrite\",\"state\":{\"status\":\"completed\",\"input\":{\"todos\":[{\"content\":\"First\",\"status\":\"completed\",\"priority\":\"high\"},{\"content\":\"Second\",\"status\":\"pending\",\"priority\":\"medium\"}]}}}}\n"
        );
        let engine = OpenCodeEngine::new(Arc::new(Config::default()));
        assert!(
            !engine.supports_live_stdin(),
            "opencode reads stdin until EOF and must not use live stdin"
        );
        let todos = engine.extract_todos(log);
        assert_eq!(todos.len(), 2);
        assert_eq!(todos[0].content, "First");
        assert_eq!(todos[0].status.as_deref(), Some("completed"));
        assert_eq!(todos[1].content, "Second");
        assert_eq!(todos[1].status.as_deref(), Some("pending"));
    }

    #[cfg(unix)]
    /// Restores the environment variables the model-list probe reads, so tests
    /// that set them do not leak state into later tests in the same process.
    struct EnvGuard {
        vars: Vec<(&'static str, Option<String>)>,
    }

    #[cfg(unix)]
    impl EnvGuard {
        fn capture() -> Self {
            let vars = [
                "OPENCODE_CONFIG",
                "XDG_CONFIG_HOME",
                "OPENCODE_MODELS_TIMEOUT_MS",
            ]
            .into_iter()
            .map(|name| (name, std::env::var(name).ok()))
            .collect();
            EnvGuard { vars }
        }

        fn set(name: &str, value: &std::path::Path) {
            std::env::set_var(name, value);
        }

        fn set_str(name: &str, value: &str) {
            std::env::set_var(name, value);
        }

        fn remove(name: &str) {
            std::env::remove_var(name);
        }
    }

    #[cfg(unix)]
    impl Drop for EnvGuard {
        fn drop(&mut self) {
            for (name, value) in std::mem::take(&mut self.vars) {
                match value {
                    Some(v) => std::env::set_var(name, v),
                    None => std::env::remove_var(name),
                }
            }
        }
    }

    #[cfg(unix)]
    fn fake_opencode_script(dir: &tempfile::TempDir, body: &str) -> std::path::PathBuf {
        let script = dir.path().join("fake-opencode");
        crate::core::spawn::write_executable_script(&script, &format!("#!/bin/sh\n{body}\n"))
            .unwrap();
        script
    }

    #[cfg(unix)]
    #[test]
    fn list_models_merges_open_code_config_and_engine_listing() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();

        // OPENCODE_CONFIG points at a config that lists configured models.
        let cfg_file = dir.path().join("opencode.json");
        std::fs::write(
            &cfg_file,
            r#"{"provider":{"chat-herd":{"models":{
                "deepseek-r1":{"name":"DeepSeek R1"},
                "shared/listed":{"name":"Shared"}
            }}}}"#,
        )
        .unwrap();
        EnvGuard::set("OPENCODE_CONFIG", &cfg_file);

        // The engine listing reports one extra model plus a shared id.
        let op = fake_opencode_script(&dir, "echo shared/listed\necho gpt-4o\n");
        let cfg = Config {
            opencode_path: op,
            ..Default::default()
        };

        let models = list_opencode_models(&cfg).expect("listing must succeed");
        let ids: Vec<&str> = models.iter().map(|(id, _)| id.as_str()).collect();
        // Configured models first (no '/'-qualified override), then engine-only.
        assert_eq!(
            ids,
            vec!["chat-herd/deepseek-r1", "shared/listed", "gpt-4o"]
        );
        let shared = models.iter().find(|(id, _)| id == "shared/listed").unwrap();
        assert_eq!(shared.1, "Shared");
    }

    #[cfg(unix)]
    #[test]
    fn list_models_timeout_is_not_ready() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();

        EnvGuard::remove("OPENCODE_CONFIG");
        EnvGuard::remove("XDG_CONFIG_HOME");

        // A leaf-env isolation: point HOME at an empty dir so no global config
        // exists.
        let home = dir.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        // Sleep longer than the (shrunk) timeout so the probe is killed.
        EnvGuard::set_str("OPENCODE_MODELS_TIMEOUT_MS", "200");
        let op = fake_opencode_script(&dir, "sleep 5\n");
        let cfg = Config {
            opencode_path: op,
            home,
            ..Default::default()
        };

        let res = list_opencode_models(&cfg);
        match res {
            Err(EngineError::NotReady(msg)) => {
                assert!(msg.contains("not ready"), "unexpected message: {msg}")
            }
            other => panic!("expected NotReady, got {other:?}"),
        }
    }

    #[cfg(unix)]
    #[test]
    fn list_models_empty_listing_is_empty_success() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();

        EnvGuard::remove("OPENCODE_CONFIG");
        let home = dir.path().join("home");
        std::fs::create_dir_all(&home).unwrap();
        EnvGuard::remove("XDG_CONFIG_HOME");

        // The probe succeeds with no lines: still a successful empty list.
        let op = fake_opencode_script(&dir, "true\n");
        let cfg = Config {
            opencode_path: op,
            home,
            ..Default::default()
        };

        let models = list_opencode_models(&cfg).expect("empty listing must succeed");
        assert!(models.is_empty(), "expected no models, got {models:?}");
    }

    #[cfg(unix)]
    #[test]
    fn configured_models_are_returned_when_probe_fails() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();

        let cfg_file = dir.path().join("opencode.json");
        std::fs::write(
            &cfg_file,
            r#"{"provider":{"chat-herd":{"models":{"deepseek-r1":{}}}}}"#,
        )
        .unwrap();
        EnvGuard::set("OPENCODE_CONFIG", &cfg_file);

        // The probe fails (does not produce a clean success exit).
        let op = fake_opencode_script(&dir, "exit 1\n");
        let cfg = Config {
            opencode_path: op,
            ..Default::default()
        };

        let models = list_opencode_models(&cfg).expect("configured models must still be returned");
        assert_eq!(
            models,
            vec![(
                "chat-herd/deepseek-r1".to_string(),
                "deepseek-r1".to_string()
            )]
        );
    }

    #[cfg(unix)]
    #[test]
    fn auth_status_reflects_credentials_count() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();

        let authed = fake_opencode_script(
            &dir,
            "case \"$1\" in auth) if [ \"$2\" = list ]; then echo 'OpenAI  OPENAI_API_KEY  environment'; exit 0; fi;; esac\nexit 0\n",
        );
        let cfg = Config {
            opencode_path: authed,
            ..Default::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(cfg));
        assert!(
            engine.auth_status(&engine.config).expect("status probe"),
            "one credential must report authenticated"
        );

        let dir2 = tempfile::tempdir().unwrap();
        let unauth = fake_opencode_script(
            &dir2,
            "case \"$1\" in auth) if [ \"$2\" = list ]; then echo 'No authenticated integrations'; exit 0; fi;; esac\nexit 0\n",
        );
        let cfg2 = Config {
            opencode_path: unauth,
            ..Default::default()
        };
        let engine2 = OpenCodeEngine::new(Arc::new(cfg2));
        assert!(
            !engine2.auth_status(&engine2.config).expect("status probe"),
            "zero credentials must report unauthenticated"
        );
    }

    #[cfg(unix)]
    #[test]
    fn auth_status_false_when_probe_fails() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();
        let op = fake_opencode_script(&dir, "exit 1\n");
        let cfg = Config {
            opencode_path: op,
            ..Default::default()
        };
        let engine = OpenCodeEngine::new(Arc::new(cfg));
        assert!(
            !engine.auth_status(&engine.config).expect("status probe"),
            "a failing `auth list` probe must report unauthenticated"
        );
    }

    #[cfg(unix)]
    #[test]
    fn auth_start_requires_provider_and_method() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        let op = fake_opencode_script(&dir, "exit 0\n");
        let cfg = Arc::new(Config {
            opencode_path: op,
            home,
            ..Default::default()
        });
        let engine = OpenCodeEngine::new(cfg);

        let no_provider = engine
            .auth_start(&engine.config, None, Some("method"))
            .unwrap_err();
        match no_provider {
            EngineError::Internal(msg) => {
                assert!(msg.contains("requires a provider"), "unexpected: {msg}")
            }
            other => panic!("expected Internal for missing provider, got {other:?}"),
        }

        let no_method = engine
            .auth_start(&engine.config, Some("openai"), None)
            .unwrap_err();
        match no_method {
            EngineError::Internal(msg) => {
                assert!(msg.contains("requires an auth method"), "unexpected: {msg}")
            }
            other => panic!("expected Internal for missing method, got {other:?}"),
        }
    }

    #[cfg(unix)]
    #[test]
    fn auth_start_parks_pending_flow_with_url_and_code() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        let state = dir.path().join("state");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&state).unwrap();

        let op = fake_opencode_script(
            &dir,
            "case \"$1\" in auth)\n  if [ \"$2\" = login ]; then\n    echo 'Go to https://auth.example/device and sign in'\n    echo '●  Enter code: ABCD-EFGH'\n    sleep 30\n  fi\n;;esac\nexit 0\n",
        );
        let cfg = Arc::new(Config {
            opencode_path: op,
            state_root: state.clone(),
            home,
            ..Default::default()
        });
        let engine = OpenCodeEngine::new(cfg);

        let start = engine
            .auth_start(&engine.config, Some("openai"), Some("chatgpt-headless"))
            .expect("auth start");
        let AuthStart::Pending {
            oauth_url,
            engine: engine_id,
            code,
            prompt_lines,
        } = start
        else {
            panic!("expected a Pending flow, got {start:?}");
        };
        assert_eq!(engine_id, "opencode");
        assert_eq!(oauth_url, "https://auth.example/device");
        assert_eq!(code.as_deref(), Some("ABCD-EFGH"));
        assert!(
            prompt_lines.iter().any(|l| l.contains("auth.example")),
            "prompt must surface the URL: {prompt_lines:?}"
        );

        // The flow is parked: a second start conflicts (409) until cancelled.
        let conflict = engine
            .auth_start(&engine.config, Some("openai"), Some("chatgpt-headless"))
            .expect_err("second start must conflict");
        match conflict {
            EngineError::AgentRun(err) => {
                assert_eq!(err.kind, crate::core::error::ErrorKind::Conflict);
                assert_eq!(err.code, "auth_in_progress");
            }
            other => panic!("expected AgentRun conflict, got {other:?}"),
        }

        // submit_code reports the self-completing device flow.
        let result = engine
            .auth_submit_code(&engine.config, "ignored")
            .expect("submit code");
        assert_eq!(result.engine, "opencode");
        assert!(
            result
                .stdout_lines
                .iter()
                .any(|l| l.contains("device-code/browser flow")),
            "unexpected stdout: {:?}",
            result.stdout_lines
        );

        // The pidfile was written under state_root.
        let pid: u32 = std::fs::read_to_string(state.join("opencode-auth.pid"))
            .expect("pidfile written")
            .trim()
            .parse()
            .expect("numeric pid");

        // Cancel kills the parked child and removes the pidfile.
        engine.auth_cancel(&engine.config).expect("cancel");
        let leftover = state.join("opencode-auth.pid").exists();
        assert!(!leftover, "pidfile must be removed on cancel");
        let killed = std::process::Command::new("kill")
            .arg("-0")
            .arg(pid.to_string())
            .status()
            .map(|s| !s.success())
            .unwrap_or(true);
        assert!(killed, "parked child pid {pid} must be gone after cancel");
    }

    #[cfg(unix)]
    #[test]
    fn a_finished_login_reaches_auth_json() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        let state = dir.path().join("state");
        std::fs::create_dir_all(&home).unwrap();
        std::fs::create_dir_all(&state).unwrap();
        let op = fake_opencode_script(
            &dir,
            "case \"$1 $2\" in\n  'auth login') [ \"$3 $4 $5 $6\" = 'openai --method chatgpt-headless --standalone' ] || exit 1\n    echo '●  Enter code: ABCD-EFGH'; echo '●  https://auth.example/device'; sleep 1;;\n  'auth export') echo '[{\"id\":\"cred_1\",\"integrationID\":\"openai\",\"value\":{\"type\":\"oauth\",\"methodID\":\"chatgpt-headless\",\"refresh\":\"r\",\"access\":\"a\",\"expires\":5,\"metadata\":{\"accountID\":\"acc\"}}}]';;\nesac\nexit 0\n",
        );
        let engine = OpenCodeEngine::new(Arc::new(Config {
            opencode_path: op,
            state_root: state.clone(),
            home: home.clone(),
            ..Default::default()
        }));
        engine
            .auth_start(&engine.config, Some("openai"), Some("chatgpt-headless"))
            .expect("auth start");
        let path = opencode_auth_json_path(&home);
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(20);
        while !path.exists() && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
        assert_eq!(
            serde_json::Value::Object(read_opencode_auth_json(&path)),
            serde_json::json!({"openai": {
                "type": "oauth", "refresh": "r", "access": "a", "expires": 5, "accountId": "acc"
            }})
        );
        assert!(engine.auth_status(&engine.config).unwrap());
        while state.join("opencode-auth.pid").exists() && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(50));
        }
        assert!(engine.auth_slot.lock().unwrap().is_none());
    }

    #[cfg(unix)]
    #[test]
    fn auth_start_reports_child_exit_before_code() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        std::fs::create_dir_all(&home).unwrap();

        // The login "fails" (unknown method) and exits before printing a code.
        let op = fake_opencode_script(
            &dir,
            "case \"$1\" in auth)\n  if [ \"$2\" = login ]; then\n    echo 'Error: Unknown method \"bogus\" for openai. Available: ...'\n    exit 1\n  fi\n;;esac\nexit 0\n",
        );
        let cfg = Arc::new(Config {
            opencode_path: op,
            home,
            ..Default::default()
        });
        let engine = OpenCodeEngine::new(cfg);
        let err = engine
            .auth_start(&engine.config, Some("openai"), Some("bogus"))
            .expect_err("child exit before code must error");
        match err {
            EngineError::Internal(msg) => {
                assert!(
                    msg.contains("exited before printing a device code"),
                    "unexpected: {msg}"
                );
                assert!(msg.contains("Unknown method"), "transcript missing: {msg}");
            }
            other => panic!("expected Internal, got {other:?}"),
        }
    }

    #[cfg(unix)]
    #[test]
    fn auth_submit_code_and_cancel_without_flow_404() {
        let _lock = crate::test_env_lock();
        let _env = EnvGuard::capture();
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        std::fs::create_dir_all(&state).unwrap();
        let op = fake_opencode_script(&dir, "exit 0\n");
        let cfg = Arc::new(Config {
            opencode_path: op,
            state_root: state,
            ..Default::default()
        });
        let engine = OpenCodeEngine::new(cfg);

        let no_submit = engine
            .auth_submit_code(&engine.config, "x")
            .expect_err("no flow");
        match no_submit {
            EngineError::AgentRun(err) => {
                assert_eq!(err.code, "auth_not_in_progress");
                assert_eq!(err.kind, crate::core::error::ErrorKind::NotFound);
            }
            other => panic!("expected auth_not_in_progress, got {other:?}"),
        }

        let no_cancel = engine.auth_cancel(&engine.config).expect_err("no flow");
        match no_cancel {
            EngineError::AgentRun(err) => {
                assert_eq!(err.code, "auth_not_in_progress");
                assert_eq!(err.kind, crate::core::error::ErrorKind::NotFound);
            }
            other => panic!("expected auth_not_in_progress, got {other:?}"),
        }
    }

    #[test]
    fn job_command_delivers_prompt_via_piped_stdin_not_argv() {
        let dir = tempfile::tempdir().expect("tempdir");
        let engine = OpenCodeEngine::new(Arc::new(Config::default()));
        assert!(
            !engine.supports_live_stdin(),
            "opencode reads stdin until EOF and must not use live stdin"
        );
        let job = JobMetadata {
            job_id: "job-1".to_string(),
            project: "project-a".to_string(),
            prompt: "Test prompt".to_string(),
            resolved_prompt: "Test prompt".to_string(),
            model: Some("openai/gpt-5".to_string()),
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: dir.path().to_path_buf(),
            branch: "job/job-1".to_string(),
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
            engine: Some("opencode".to_string()),
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };

        for (model, effort, expected) in [
            ("openai/gpt-5", Some("high"), "openai/gpt-5#high"),
            ("openai/gpt-5#low", Some("high"), "openai/gpt-5#low"),
            ("openai/gpt-5", None, "openai/gpt-5"),
        ] {
            let mut job = job.clone();
            job.model = Some(model.to_string());
            job.effort = effort.map(String::from);
            let turn = TurnInput::Start {
                prompt: "hello",
                live: false,
            };
            let args = engine.job_command(&job, turn).expect("plan").args;
            assert!(
                args.windows(2).any(|w| w == ["--model", expected]),
                "{model} with {effort:?}: {args:?}"
            );
        }

        let start_plan = engine
            .job_command(
                &job,
                TurnInput::Start {
                    prompt: "hello from start",
                    live: false,
                },
            )
            .expect("job_command Start");
        assert!(
            !start_plan
                .args
                .iter()
                .any(|a| a.contains("hello from start")),
            "start prompt must not appear on argv: {:?}",
            start_plan.args
        );
        assert_eq!(
            start_plan.stdin,
            StdinMode::Pipe {
                first_line: Some("hello from start".to_string()),
            }
        );

        let resume_plan = engine
            .job_command(
                &job,
                TurnInput::Resume {
                    prompt: "hello from retry",
                    conversation: Some("ses_123"),
                    live: false,
                    synthetic: false,
                },
            )
            .expect("job_command Resume");
        assert!(
            !resume_plan
                .args
                .iter()
                .any(|a| a.contains("hello from retry")),
            "resume prompt must not appear on argv: {:?}",
            resume_plan.args
        );
        assert!(resume_plan
            .args
            .windows(2)
            .any(|w| w == ["--session", "ses_123"]));
        assert_eq!(
            resume_plan.stdin,
            StdinMode::Pipe {
                first_line: Some("hello from retry".to_string()),
            }
        );

        let empty_plan = engine
            .job_command(
                &job,
                TurnInput::Start {
                    prompt: "",
                    live: false,
                },
            )
            .expect("job_command empty");
        assert_eq!(empty_plan.stdin, StdinMode::Null);
    }

    #[test]
    fn opencode_auth_json_merges_and_deletes_with_0600() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tempfile::tempdir().unwrap();
        let path = opencode_auth_json_path(dir.path());
        write_opencode_api_key(&path, "anthropic", "sk-ant-1").unwrap();
        write_opencode_api_key(&path, "openai", "sk-oai-2").unwrap();

        let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);

        let entries = read_opencode_auth_json(&path);
        assert_eq!(entries.len(), 2);
        assert_eq!(entries["anthropic"]["type"], "api");
        assert_eq!(entries["openai"]["key"], "sk-oai-2");

        let methods = build_opencode_auth_methods(&entries);
        assert_eq!(methods.engine, "opencode");
        assert!(methods
            .providers
            .iter()
            .any(|p| p.id == "anthropic" && p.configured && p.auth_type.as_deref() == Some("api")));

        assert!(delete_opencode_provider(&path, "anthropic").unwrap());
        let after = read_opencode_auth_json(&path);
        assert!(!after.contains_key("anthropic"));
        assert!(after.contains_key("openai"));
    }
}
