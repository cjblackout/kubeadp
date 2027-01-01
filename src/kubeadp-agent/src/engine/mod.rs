//! The pluggable engine layer (design section 2).
//!
//! [`Engine`] is the object-safe, async, `Send + Sync` trait every harness
//! (claude, antigravity, later engines) implements. It has a job mode and a session
//! mode plus the shared control surface whose E4 emulation layer fronts. The
//! endpoint layer only ever talks to the trait (or to an emulation wrapper)
//! -- no endpoint may name `antigravity`/`claude` after E1.
//!
//! E1 wires the module tree, the run model, the capability table and the 501
//! plumbing. E3 adds the antigravity job engine ([`antigravity::AntigravityEngine`]) behind the trait
//! (design migration step M2): a thin adapter that delegates to the exact
//! `core::commands::*` / `core::runner` functions the job API already uses,
//! so no behaviour moves and no existing endpoint changes. The registry and
//! the selection precedence (request > config > per-role default) still
//! exist; the worker role registers the antigravity engine at startup so `/api/v1`
//! resolves and reports it. The claude engine and the emulation layer follow
//! in E2/E4.
//!
//! The module is behind the `server` feature so the pure `cli` build stays
//! untouched.

pub mod antigravity;
pub mod capability;
pub mod emulate;
pub mod errors;
pub mod logs;
pub mod run;
pub mod setup;

/// The claude engine (E2): stream-json job driver, transcript parser
/// and the PTY session adapter over the supervisor machinery.
pub mod claude_code;

/// The opencode engine: a job driver over the opencode `run` CLI and a
/// PTY session adapter mirroring the antigravity live mode.
pub mod opencode;

mod agnostic;

pub use agnostic::EmptyEngineCtx;
pub use antigravity::AntigravityEngine;
pub use errors::EngineError;
pub use run::{
    Compaction, ContextId, EngineEvent, EngineId, ExitInfo, JobUsage, PodRole, Run, RunId, RunKind,
    RunStatus, Transport,
};

/// Returns the proven per-file rule-file byte limit of `engine`, if the engine
/// enforces one. Only engines with a proven truncation limit report `Some`.
pub fn rule_file_max_bytes(engine: &str) -> Option<usize> {
    match engine {
        antigravity::ANTIGRAVITY_ENGINE_ID => Some(antigravity::RULE_FILE_MAX_BYTES),
        _ => None,
    }
}

use crate::core::job::{JobMetadata, JobStatus};
use crate::engine::capability::CapabilityTable;
pub use crate::orchestrate::config::SessionConfig as SessionDef;
use async_trait::async_trait;
use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::Arc;
/// Everything the trait methods need that today is globbed in `Config` /
/// `SupervisorConfig` (paths, perf limits, kill bounds, sandbox launcher),
/// kept behind an object-safe handle so trait methods stay testable without a
/// live pod. E1 carries an empty context; drivers populate it in E2/E3.
pub trait EngineCtx: Send + Sync {
    /// The engine selection requested for this run, if any (precedence
    /// level 1).
    fn requested_engine(&self) -> Option<&str> {
        None
    }
    /// The per-run configured engine (precedence level 2).
    fn configured_engine(&self) -> Option<&str> {
        None
    }
    /// The role hosting the run (precedence level 3 fallback).
    fn role(&self) -> PodRole {
        PodRole::Worker
    }
    /// The engine the run resolved to (filled by the registry on spawn).
    fn engine(&self) -> Option<&str> {
        None
    }
}

/// Specification for [`Engine::start_job`].
#[derive(Debug, Clone, serde::Deserialize, serde::Serialize)]
pub struct JobSpec {
    /// Prompt text to start the job with.
    pub prompt: String,
    /// `None` for a fresh job, `Some(conversation_id)` for a retry/resume.
    pub conversation_id: Option<ContextId>,
    /// The job mode string (`"normal"`, `"plan"`, ...).
    pub mode: String,
    /// The run's worktree.
    pub workdir: PathBuf,
    /// The project name (for git/registry bookkeeping).
    pub project: String,
    /// Engine-specific start options (opaque JSON; interpreted by the engine
    /// that resolves the run). Absent/`null` means "engine defaults".
    #[serde(default)]
    pub options: serde_json::Value,
}

/// Specification for [`Engine::start_session`].
#[derive(Debug, Clone)]
pub struct SessionSpec {
    /// The session's workspace directory.
    pub workdir: PathBuf,
    /// The claude transport to use for this session (`None` for engines
    /// without transports).
    pub transport: Option<Transport>,
}

/// Standard input delivery mode for [`LaunchPlan`].
#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub enum StdinMode {
    /// No stdin delivered (or /dev/null).
    Null,
    /// Piped stdin with an optional first line to write upon launch.
    Pipe { first_line: Option<String> },
}

/// Execution launch plan describing program, argv, env, stdin mode and PTY requirement.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LaunchPlan {
    /// Program executable path.
    pub program: PathBuf,
    /// Command line arguments.
    pub args: Vec<String>,
    /// Environment variables to set.
    pub env: Vec<(String, String)>,
    /// Standard input delivery mode.
    pub stdin: StdinMode,
    /// Whether execution requires allocation of a pseudo-terminal (PTY).
    pub pty: bool,
}

/// Turn input for [`Engine::job_command`].
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TurnInput<'a> {
    /// Initial start turn with prompt.
    Start { prompt: &'a str, live: bool },
    /// Resumed/retry turn with prompt, optional conversation identifier, and live mode flag.
    Resume {
        prompt: &'a str,
        conversation: Option<&'a str>,
        live: bool,
        /// Whether the resume's prompt is an A2A message that must reach the
        /// engine as a synthetic (non-user) line rather than a user prompt.
        synthetic: bool,
    },
}

impl<'a> TurnInput<'a> {
    /// Convenience helper returning the prompt text for this turn.
    pub fn prompt(&self) -> &'a str {
        match self {
            TurnInput::Start { prompt, .. } => prompt,
            TurnInput::Resume { prompt, .. } => prompt,
        }
    }

    /// Convenience helper returning whether live stdin mode was requested.
    pub fn is_live(&self) -> bool {
        match self {
            TurnInput::Start { live, .. } => *live,
            TurnInput::Resume { live, .. } => *live,
        }
    }

    /// Convenience helper returning the resume conversation identifier, if any.
    pub fn conversation(&self) -> Option<&'a str> {
        match self {
            TurnInput::Start { .. } => None,
            TurnInput::Resume { conversation, .. } => *conversation,
        }
    }
}

/// Resume mode for [`Engine::session_command`].
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ResumeMode {
    /// Fresh start turn (e.g. `--session-id`).
    Start,
    /// Resumed turn (e.g. `--resume`).
    Resume,
}

/// The outcome of a server-backed session message delivery (the
/// [`Engine::deliver_session_message`] `Some(..)` branch).
pub enum ServerDelivery {
    /// The message was queued by the engine's server.
    Ok,
    /// The engine's server is up but still warming up: the delivery may be
    /// retried (mapped to a `503 not_ready` by the sessions API).
    NotReady(String),
    /// The engine's server is dead or the delivery failed (mapped to a
    /// `409 not_running`, the pre-warm-up behaviour).
    Err(String),
}

/// The per-session observation of an engine's remote control. The session read
/// loop feeds it the PTY output and polls it on its timer; each engine reports
/// remote control the way it exposes it (Antigravity in the terminal, Claude
/// Code in a state file beside the process). The session asks this trait and
/// never compares engine names.
pub trait RemoteControlObserver: Send {
    /// Feed one raw PTY output chunk. Returns the new status only when the
    /// detected state, name, URL, or message changed.
    fn feed(
        &mut self,
        chunk: &[u8],
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus>;

    /// Read the engine's own report (a state file beside the process). Returns
    /// the new status only when it changed. Reads at most once per second
    /// while `switch_active` (a live remote-control switch is in progress and
    /// the turn-end decision must not rest on a stale report) or the state is
    /// still unsettled, otherwise at most every 10 seconds.
    fn poll(
        &mut self,
        switch_active: bool,
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus>;

    /// Read the engine's report immediately, ignoring the poll interval: used
    /// right before the switch command is sent or the engine process is
    /// restarted, so the decision is made on the freshest report.
    fn refresh_now(
        &mut self,
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        None
    }

    /// The session terminal changed size (or its size is reported for the
    /// first time): re-align the screen model to it, so wrapping matches what
    /// the engine actually renders.
    fn set_screen_size(&mut self, _rows: u16, _cols: u16) {}

    /// The currently observed status.
    fn current(&self) -> crate::orchestrate::remote_control::SessionRemoteControlStatus;

    /// The detected link, if any.
    fn url(&self) -> Option<&str>;

    /// The engine's remote-control toggle command for the requested state,
    /// sent as terminal input when the engine's turn ends.
    fn switch_command(&self, target_on: bool) -> Option<String>;

    /// The turn in progress right now, from the engine's own report; `None`
    /// when the engine does not report it (the session falls back to its turn
    /// hooks / output silence).
    fn turn_busy(&self) -> Option<bool> {
        None
    }

    /// Redact the observed link from a log line.
    fn redact(&self, line: &str) -> String {
        line.to_string()
    }
}

/// Where a delivered message landed, reported by [`Engine::send_message`].
///
/// "Delivered" or "injected" may only be claimed for `Live` and `Stored`:
/// in both cases the engine itself has stored the message, so the inbox is
/// right that it reached the agent. `Queued` means the harness held it in
/// the run's message queue and it will be delivered at the next resume or
/// retry; the caller must not claim delivery for it.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum MessageDelivery {
    /// The engine carried the message into the run's live turn or session
    /// (stored by the engine and visible to the model in the turn that is
    /// running right now).
    Live,
    /// The engine stored the message in the run's conversation; the model
    /// sees it as the newest message at the next step or turn.
    Stored,
    /// The harness consumed the queued message(s) and started a new turn of
    /// the run with them (an interrupted job resumed by its message). The
    /// message is part of the conversation from the new turn on.
    Turn,
    /// The harness queued the message for the run; it is delivered at the
    /// next resume or retry. Not delivered yet.
    Queued,
}

impl MessageDelivery {
    /// The wire label used in worker responses and CLI output.
    pub fn as_str(self) -> &'static str {
        match self {
            MessageDelivery::Live => "live",
            MessageDelivery::Stored => "stored",
            MessageDelivery::Turn => "turn",
            MessageDelivery::Queued => "queued",
        }
    }

    /// Whether the engine stored the message (the truthful "delivered" claim).
    pub fn is_delivered(self) -> bool {
        !matches!(self, MessageDelivery::Queued)
    }
}

/// The engine trait (design 2.2). Object-safe, async where needed,
/// `Send + Sync`. Methods without an explicit default return an
/// `Unsupported` error via [`agnostic`] so a partial engine implementation
/// still satisfies the conformance contract honestly.
#[async_trait]
pub trait Engine: Send + Sync {
    /// The stable engine identifier (`"claude-code"`, `"antigravity"`, ...).
    fn id(&self) -> EngineId;

    // ---- job mode -------------------------------------------------------

    /// Starts a job and returns the run id.
    async fn start_job(&self, spec: JobSpec, ctx: &mut dyn EngineCtx)
        -> Result<RunId, EngineError>;

    /// Resumes a running/stopped job with a continuation prompt.
    async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError>;

    /// The job's current status.
    async fn job_status(&self, run: &Run) -> Result<run::RunStatus, EngineError>;

    // ---- session mode ----------------------------------------------------

    /// Starts a session and returns the run id.
    async fn start_session(
        &self,
        spec: SessionSpec,
        ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError>;

    /// Delivers a message into a running session (or a running job, for
    /// engines that can carry it live). Returns where the message landed:
    /// `Live` (carried into the live turn/session), `Stored` (kept in the
    /// engine's conversation, seen at the next step or turn) or `Queued`
    /// (harness queue, delivered at the next resume or retry).
    async fn send_message(&self, run: &Run, text: &str) -> Result<MessageDelivery, EngineError>;

    /// Stops (or stops-and-arms-for-restart) a session.
    async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError>;

    // ---- launch description ----------------------------------------------

    /// Builds the execution launch plan for a job turn.
    fn job_command(
        &self,
        job: &JobMetadata,
        turn: TurnInput<'_>,
    ) -> Result<LaunchPlan, EngineError>;

    /// Builds the execution launch plan for a session.
    fn session_command(
        &self,
        session: &SessionDef,
        resume: ResumeMode,
    ) -> Result<LaunchPlan, EngineError>;

    /// Classifies terminal status of an exited process from exit information and log tail.
    fn classify_exit(&self, exit: ExitInfo, log_tail: &[u8]) -> JobStatus;

    /// Extracts or returns the engine-specific conversation context identifier.
    fn conversation_id(&self, job: &JobMetadata) -> Option<ContextId>;

    /// Whether the engine's job mode speaks `stream-json` over a live stdin
    /// pipe (so A2A messages can be delivered into a running process without
    /// closing stdin). Engines that read stdin until EOF must return `false`.
    fn supports_live_stdin(&self) -> bool {
        false
    }

    // ---- A2A idle step (design §7.14, stream-3 C3) -----------------

    /// Whether the run is idle at a turn boundary -- the `idle_turn` step of
    /// the A2A escalation ladder (§7.14) may start the next turn with a queued
    /// message only when this is true. A finished job is idle; a RUNNING antigravity
    /// job is idle only while a live stdin channel can carry the message; a
    /// running interactive session is idle between turns. The ladder watchers
    /// (`core/a2a/sink.rs`) consult this through the engine before applying an
    /// `idle_turn`. Default: unsupported.
    fn is_idle(&self, run: &Run) -> Result<bool, EngineError> {
        let _ = run;
        Err(EngineError::unsupported(self.id(), "a2a.inject.idle_turn"))
    }

    /// Starts the run's next turn with `joined` (the joined framed text of the
    /// claimed pending messages) as the input to the agent's context -- the
    /// `idle_turn` channel of §7.14. For a finished job this resumes the same
    /// conversation with the message as the follow-up turn; for a RUNNING live
    /// antigravity job it writes the framed message into the live stdin channel; for a
    /// running interactive session it delivers the message as the next user
    /// input. Never kills. Default: unsupported.
    async fn idle_turn(&self, run: &Run, joined: &str) -> Result<(), EngineError> {
        let _ = (run, joined);
        Err(EngineError::unsupported(self.id(), "a2a.inject.idle_turn"))
    }

    // ---- shared control (E4 emulation layer fronts these) -----------------

    /// Interrupts a run. Default: unsupported.
    async fn interrupt(&self, run: &Run) -> Result<(), EngineError> {
        let _ = run;
        Err(EngineError::unsupported(self.id(), "interrupt"))
    }

    /// Pauses (`true`) or resumes (`false`) a run.
    async fn pause(&self, run: &Run, paused: bool) -> Result<(), EngineError> {
        let _ = (run, paused);
        Err(EngineError::unsupported(self.id(), "pause"))
    }

    /// Forks a run into a new run, returning the new run id.
    async fn fork(&self, run: &Run, from: &Run) -> Result<RunId, EngineError> {
        let _ = (run, from);
        Err(EngineError::unsupported(self.id(), "fork"))
    }

    /// Compacts a run's context for real (the harness's own compaction),
    /// returning the outcome. `instructions` carries the user's guidance for
    /// what the summary must keep, when the engine supports it. Default:
    /// unsupported.
    async fn compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        let _ = (run, instructions);
        Err(EngineError::unsupported(self.id(), "compact"))
    }

    /// Reverts a run's worktree to `commit`. Default: unsupported.
    async fn revert(&self, run: &Run, commit: &str) -> Result<(), EngineError> {
        let _ = (run, commit);
        Err(EngineError::unsupported(self.id(), "revert"))
    }

    // ---- structured read -------------------------------------------------

    /// Structured events after cursor `after` (the raw `/log` byte contract
    /// stays engine-independent).
    async fn events(&self, run: &Run, after: u64) -> Result<Vec<EngineEvent>, EngineError> {
        let _ = (run, after);
        Err(EngineError::unsupported(self.id(), "job.events"))
    }

    /// The engine's capability report (see [`capability`]).
    fn capabilities(&self) -> CapabilityTable;

    /// Parses one raw job log line into typed [`logs::LogEntry`] items; one
    /// engine event can carry several (a text and a tool call).
    ///
    /// Unknown lines become `kind=raw` on the control plane and increment the
    /// unknown-line warning counter.
    fn parse_log_line(&self, line: &str, job_id: &str) -> Vec<logs::LogEntry> {
        vec![logs::parse_plain_control_line(line, job_id)]
    }

    /// Parses a slice of raw log lines into typed [`logs::LogEntry`] items.
    fn parse_stream(&self, lines: &[&str], job_id: &str) -> Vec<logs::LogEntry> {
        lines
            .iter()
            .filter(|l| !l.trim().is_empty())
            .flat_map(|l| self.parse_log_line(l, job_id))
            .collect()
    }

    /// Lists the models configured or available for this engine as `(id, label)` pairs.
    fn list_models(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<(String, String)>, EngineError> {
        let _ = config;
        Ok(Vec::new())
    }

    /// Whether this engine supports the `/api/v1/auth*` login endpoints.
    fn supports_auth(&self) -> bool {
        false
    }

    /// Whether the server's own home already holds valid credentials for
    /// this engine's account surface (no engine spawn). Default:
    /// unsupported -- engines without a native credential store answer 501.
    fn auth_status(&self, _config: &crate::core::config::Config) -> Result<bool, EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Starts (or no-ops) the engine's NATIVE login flow.
    ///
    /// `provider` and `method` are engine-specific selectors (e.g. opencode's
    /// provider id and method label); `None` means "the engine's default /
    /// interactive selection". Returns either "already authenticated" or a
    /// parked in-progress flow carrying the actionable URL (+ optional device
    /// code) and any guidance the engine printed. Default: unsupported.
    fn auth_start(
        &self,
        _config: &crate::core::config::Config,
        _provider: Option<&str>,
        _method: Option<&str>,
    ) -> Result<crate::core::auth::AuthStart, EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Submits the user's code/verification to the in-progress NATIVE flow and
    /// waits for it to finish. A device-code flow that auto-completes without
    /// a user-typed code returns the engine's post-start guidance. Default:
    /// unsupported.
    fn auth_submit_code(
        &self,
        _config: &crate::core::config::Config,
        _code: &str,
    ) -> Result<crate::core::auth::AuthResult, EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Cancels the in-progress NATIVE flow (kills the parked engine child /
    /// device-code poller). Default: unsupported.
    fn auth_cancel(&self, _config: &crate::core::config::Config) -> Result<(), EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Returns per-provider authentication status for this engine.
    fn auth_providers_status(
        &self,
        _config: &crate::core::config::Config,
    ) -> Result<Vec<crate::core::auth::AuthProviderStatus>, EngineError> {
        Ok(Vec::new())
    }

    /// Returns available providers and auth methods for this engine.
    fn auth_methods(
        &self,
        _config: &crate::core::config::Config,
    ) -> Result<crate::core::auth::AuthMethodsResponse, EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Stores a write-only credential (e.g. API key) for `provider` on disk (`0600`).
    fn auth_set_credentials(
        &self,
        _config: &crate::core::config::Config,
        _provider: &str,
        _method: Option<&str>,
        _api_key: &str,
    ) -> Result<(), EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Removes stored credentials for `provider`.
    fn auth_delete_credentials(
        &self,
        _config: &crate::core::config::Config,
        _provider: &str,
    ) -> Result<(), EngineError> {
        Err(EngineError::unsupported(self.id(), "auth"))
    }

    /// Refreshes quota snapshots using the engine's native provider.
    fn refresh_quota(
        &self,
        config: &crate::core::config::Config,
        conn: &rusqlite::Connection,
        account_key: &str,
    ) -> Result<Vec<crate::core::quota::model::QuotaSnapshot>, EngineError> {
        let now = chrono::Utc::now();
        crate::core::quota::providers::ledger::snapshot_from_ledger(
            conn,
            self.id().as_str(),
            account_key,
            &config.quota.budgets,
            now,
        )
        .map(|s| vec![s])
        .map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    // ---- engine identity and normalization -------------------------------

    /// User-facing display name of the engine (defaults to `id()`).
    fn display_name(&self) -> &str {
        "engine"
    }

    /// Classifies terminal status of an exited process from the recorded exit code and captured log.
    /// Default implementation delegates to [`crate::core::job::determine_status_from_signals`].
    fn classify_status(&self, exit_code: Option<i32>, log: &str) -> JobStatus {
        crate::core::job::determine_status_from_signals(exit_code, log)
    }

    /// Extracts the final response text from the job log.
    /// Default implementation delegates to [`crate::core::job::extract_final_response`].
    fn extract_response(&self, log: &str) -> Option<String> {
        crate::core::job::extract_final_response(log)
    }

    /// Extracts the latest structured todo list from the engine's log output.
    fn extract_todos(&self, _log: &str) -> Vec<crate::engine::run::TodoItem> {
        Vec::new()
    }

    /// Extracts the final error text from the job log.
    /// Default implementation delegates to [`crate::core::job::final_error_text`].
    fn extract_error(&self, log: &str) -> Option<String> {
        crate::core::job::final_error_text(log)
    }

    /// Extracts token usage and cost accounting from the job log.
    /// Returns `None` when usage information is unavailable or unsupported.
    fn extract_usage(&self, _log: &str) -> Option<JobUsage> {
        None
    }

    /// Normalizes a prompt before execution (e.g. adding reference tags or normalizing retries).
    /// Default: identity.
    fn normalize_prompt(&self, prompt: &str, _job_id: &str, _retry_count: u32) -> String {
        prompt.to_string()
    }

    /// Returns the engine's configured program binary path from `Config`.
    fn configured_program(&self, config: &crate::core::config::Config) -> PathBuf {
        config.antigravity_path.clone()
    }

    // ---- session lifecycle and inspection --------------------------------

    /// Prepares the engine's home directory before a session or job starts.
    ///
    /// Answers purely technical prompts without overwriting existing user keys.
    /// Jobs accept the terms of the engine, a session says so itself: without
    /// `accept_terms` an engine whose `home` has not passed its terms screen
    /// returns [`setup::EngineSetupOutcome::Required`] with the reason.
    fn prepare_home(
        &self,
        _home: &std::path::Path,
        _workdir: &std::path::Path,
        _accept_terms: bool,
        _terms: Option<&setup::EngineTerms>,
    ) -> Result<setup::EngineSetupOutcome, String> {
        Ok(setup::EngineSetupOutcome::Ready)
    }

    /// Performs engine-specific session directory and configuration preparation.
    fn prepare_session(
        &self,
        _session: &SessionDef,
        _cfg_path: &std::path::Path,
        _settings_path: &std::path::Path,
    ) -> Result<(), String> {
        Ok(())
    }

    /// Performs engine-specific readiness checks for a session. `on_wait` gets
    /// the reason whenever the session has to wait for a new one.
    fn readiness(
        &self,
        session: &SessionDef,
        poll_interval: std::time::Duration,
        shutdown: &std::sync::atomic::AtomicBool,
        _paused: &std::sync::atomic::AtomicBool,
        _on_wait: &dyn Fn(&str),
    ) -> (bool, String) {
        crate::orchestrate::readiness::binary_ready(
            &session.antigravity_binary,
            &session.env,
            poll_interval,
            shutdown,
        )
    }

    /// Resolves the transcript/session file path for a session, if supported by the engine.
    fn session_file(
        &self,
        _supervisor_config: &crate::orchestrate::config::SupervisorConfig,
        _session: &SessionDef,
    ) -> PathBuf {
        PathBuf::new()
    }

    /// Whether this engine has session transcripts tracked and managed by the supervisor.
    fn has_session_transcript(&self) -> bool {
        false
    }

    /// Whether this engine supports falling back to the legacy `memory_file` when `instructions_file` is absent.
    fn supports_legacy_memory_file(&self) -> bool {
        false
    }

    /// Delivers a user message into a running session over the engine's own channel
    /// instead of the session PTY. `None` (the default) means the supervisor pastes
    /// the framed message into the PTY; `Some(result)` is the outcome of a
    /// server-backed delivery (opencode talks to its `serve` process over loopback
    /// HTTP). The call may block for a few seconds while the server comes up.
    fn deliver_session_message(
        &self,
        _session: &SessionDef,
        _text: &str,
    ) -> Option<ServerDelivery> {
        None
    }

    /// Delivers a message into a running session as a synthetic message over the
    /// engine's own channel, instead of as a user message on the session PTY.
    /// `None` (the default) means the engine has no synthetic channel and the
    /// caller falls back to a user-message delivery (`deliver_session_message`
    /// or the PTY). `Some(result)` is the outcome of a server-backed delivery
    /// (opencode posts to its `serve` process `/api/session/{id}/synthetic` over
    /// loopback HTTP). The synthetic message is stored by the engine as its own
    /// message kind with `description`; it is never a user message. The call may
    /// block for a few seconds while the server comes up.
    fn deliver_session_synthetic(
        &self,
        _session: &SessionDef,
        _id: &str,
        _text: &str,
        _description: &str,
        _metadata: &serde_json::Value,
    ) -> Option<ServerDelivery> {
        None
    }

    /// Called by the supervisor right after the session process is spawned. A
    /// server-backed engine (opencode) uses it to start a background warm-up
    /// that brings the supervised server up and creates the session before any
    /// user message arrives (a cold `opencode serve` answers its first request
    /// only after a long first-start install). `stop` is set by the supervisor
    /// when this spawn's iteration ends (stop, restart, or supervisor shutdown
    /// all leave the iteration) and must make the warm-up exit; the thread must
    /// not outlive the spawn. Default: no-op.
    fn after_session_spawn(
        &self,
        _session: &SessionDef,
        _stop: &std::sync::Arc<std::sync::atomic::AtomicBool>,
    ) {
    }

    /// Whether the session's engine is warm (its server is up and its session
    /// is ready to take a message). `None` for engines without a warm-up
    /// (the field is then omitted from the session JSON). `Some(true)` once
    /// the warm-up has succeeded, `Some(false)` while the engine is still
    /// starting.
    fn engine_ready(&self, _session: &SessionDef) -> Option<bool> {
        None
    }

    /// Whether the session's engine is past its start screens, for a process
    /// started at `since`. `None` when the engine gives no such signal: the
    /// supervisor then looks for a selection menu in the terminal.
    fn past_start_screens(
        &self,
        _session: &SessionDef,
        _since: std::time::SystemTime,
    ) -> Option<bool> {
        None
    }

    /// Whether the engine reports the remote control of its sessions at all
    /// (Claude Code and Antigravity do; OpenCode has no remote control).
    fn supports_remote_control(&self) -> bool {
        false
    }

    /// Creates the per-session remote-control observer for a running session,
    /// or `None` when the engine does not report its remote control (OpenCode
    /// has no remote control) or the session was started without it. `pid` is
    /// the session's child process.
    fn new_remote_control_observer(
        &self,
        _session: &SessionDef,
        _pid: i32,
    ) -> Option<Box<dyn RemoteControlObserver>> {
        None
    }

    /// Materialises instruction files into the engine's witness file(s).
    fn materialize_instructions(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        global_text: Option<(PathBuf, String)>,
        per_session_text: Option<(PathBuf, String)>,
        log: &mut Vec<String>,
    ) -> bool {
        crate::core::instructions::materialize_antigravity(
            home,
            workdir,
            global_text,
            per_session_text,
            log,
        )
    }
}

// ---------------------------------------------------------------------------
// Registry and selection (design 2.4)
// ---------------------------------------------------------------------------

/// The `{ job, session }` per-role default engines.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RoleDefaults {
    pub job: EngineId,
    pub session: EngineId,
}

impl Default for RoleDefaults {
    fn default() -> Self {
        Self {
            job: "antigravity".to_string(),
            session: "claude-code".to_string(),
        }
    }
}

/// The engine registry: every engine a pod registered, plus the per-role
/// defaults used when a request/config does not select an engine.
///
/// E1 registers a no-op test engine in tests only; production registration
/// (from config, before the role entry points) lands with the drivers in
/// E3/E5. Since E4 every registered engine is stored wrapped in
/// [`emulate::EmulatingEngine`], which fronts the shared control surface; the
/// registry exposes it both as the opaque `Arc<dyn Engine>` trait objects the
/// endpoint layer talks to and (via [`EngineRegistry::emulating`]) as the
/// concrete wrapper the E4 run-control routes use for the emulated `/todo`
/// list. The registry is `Send + Sync` so it can be shared behind `Arc`.
#[derive(Default)]
pub struct EngineRegistry {
    engines: HashMap<EngineId, Arc<emulate::EmulatingEngine>>,
    defaults: RoleDefaults,
}

impl EngineRegistry {
    /// Resolves the engine for an existing job metadata record.
    pub fn for_job(&self, job: &JobMetadata) -> Result<Arc<dyn Engine>, EngineError> {
        self.resolve(RunKind::Job, job.engine.as_deref(), None)
    }

    /// The final response of a job, read from its log in the format of the
    /// engine that ran it.
    pub fn job_response(
        config: &crate::core::config::Config,
        job: &JobMetadata,
        log: &str,
    ) -> Option<String> {
        match Self::with_builtin(config).for_job(job) {
            Ok(engine) => engine.extract_response(log),
            Err(_) => crate::core::job::extract_final_response(log),
        }
    }

    /// Creates an engine registry pre-populated with the builtin engines (antigravity, claude, opencode).
    pub fn with_builtin(config: &crate::core::config::Config) -> Self {
        let mut reg = Self::new();
        reg.register(Arc::new(AntigravityEngine::new(Arc::new(config.clone()))));
        reg.register(Arc::new(
            claude_code::ClaudeCodeEngine::new(config.claude_code_path.clone(), None)
                .with_config(std::sync::Arc::new(config.clone())),
        ));
        reg.register(Arc::new(opencode::OpenCodeEngine::new(Arc::new(
            config.clone(),
        ))));
        reg
    }

    /// [`with_builtin`] with the antigravity engine sharing the server's injected
    /// auth-flow manager: the API server owns the single
    /// [`AuthManager`] extension, and the antigravity engine dispatches `/auth/*`
    /// through it instead of a private copy, so flow lifetime and deadlines
    /// are the server's.
    pub fn with_builtin_auth(
        config: &crate::core::config::Config,
        auth: Arc<crate::core::auth::AuthManager>,
    ) -> Self {
        let mut reg = Self::new();
        reg.register(Arc::new(AntigravityEngine::with_auth(
            Arc::new(config.clone()),
            auth,
        )));
        reg.register(Arc::new(
            claude_code::ClaudeCodeEngine::new(config.claude_code_path.clone(), None)
                .with_config(std::sync::Arc::new(config.clone())),
        ));
        reg.register(Arc::new(opencode::OpenCodeEngine::new(Arc::new(
            config.clone(),
        ))));
        reg
    }

    /// A registry with the default per-role engines, initially empty.
    pub fn new() -> Self {
        Self {
            engines: HashMap::new(),
            defaults: RoleDefaults::default(),
        }
    }

    /// Registers an engine, wrapped in the E4 emulation layer so every
    /// registered engine answers the shared control surface (`interrupt`,
    /// `pause`, `fork`, `compact`, `revert`, `todo`). The wrapper is
    /// transparent until a key is enabled: dispatching is decided from the
    /// inner engine's own capability report, and `EmulatingEngine::enable*`
    /// only flips the reported table.
    pub fn register(&mut self, engine: Arc<dyn Engine>) {
        let wrapped = Arc::new(emulate::EmulatingEngine::new_over(engine));
        self.engines.insert(wrapped.id(), wrapped);
    }

    /// Sets the per-role default engine (precedence level 3).
    pub fn set_default(&mut self, kind: RunKind, engine: impl Into<EngineId>) {
        let engine = engine.into();
        match kind {
            RunKind::Job => self.defaults.job = engine,
            RunKind::Session => self.defaults.session = engine,
        }
    }

    /// The id of the per-role default engine for `kind`.
    pub fn default_for(&self, kind: RunKind) -> &EngineId {
        match kind {
            RunKind::Job => &self.defaults.job,
            RunKind::Session => &self.defaults.session,
        }
    }

    /// Whether `engine_id` is registered (used by `resolve` to turn a
    /// request for an unknown engine into 400, not 501).
    pub fn contains(&self, engine_id: &str) -> bool {
        self.engines.contains_key(engine_id)
    }

    /// Returns the registered engine for `engine_id`, if any.
    pub fn engine(&self, engine_id: &str) -> Option<Arc<dyn Engine>> {
        self.engines
            .get(engine_id)
            .cloned()
            .map(|e| e as Arc<dyn Engine>)
    }

    /// The registered engine count (for tests / `/info`).
    pub fn len(&self) -> usize {
        self.engines.len()
    }

    /// Whether no engine is registered.
    pub fn is_empty(&self) -> bool {
        self.engines.is_empty()
    }

    /// The registered engine ids, sorted (deterministic for `/capabilities`).
    pub fn enabled_ids(&self) -> Vec<EngineId> {
        let mut ids: Vec<EngineId> = self.engines.keys().cloned().collect();
        ids.sort();
        ids
    }

    /// The [`CapabilityTable`] for one registered engine, or `None`.
    pub fn capability_table(&self, engine_id: &str) -> Option<CapabilityTable> {
        self.engines.get(engine_id).map(|engine| engine.table())
    }

    /// The concrete E4 emulation wrapper for one registered engine, or `None`.
    /// The run-control routes use this to reach the emulated `/todo` list and
    /// the enabled capability gates without naming `antigravity`/`claude` in the
    /// endpoint layer.
    pub fn emulating(&self, engine_id: &str) -> Option<Arc<emulate::EmulatingEngine>> {
        self.engines.get(engine_id).cloned()
    }

    /// Attaches the host `Config` to every registered wrapper so the emulation
    /// layer can drive job-mode control that needs real process state (the
    /// emulated interrupt of the job's child process group). Called by the
    /// role entry points after registration; idempotent for later registrations
    /// (they pick the config up at the next attach).
    pub fn attach_config(&self, config: Arc<crate::core::config::Config>) {
        for wrapped in self.engines.values() {
            wrapped.set_config(Arc::clone(&config));
        }
    }

    /// Arms the emulation (E4) for every control endpoint the inner engine
    /// does not implement natively, for every registered wrapper. The worker
    /// role calls this after registration so claude/antigravity jobs report
    /// interrupt/pause/fork/compact/revert/todo emulated (never unsupported);
    /// the capability table and the endpoint guard then agree. A self-recursive
    /// call is impossible: [`emulate::EMULATED_KEYS`] are the only keys it
    /// enables.
    pub fn enable_all_emulated(&self) {
        for wrapped in self.engines.values() {
            wrapped.enable_all();
        }
    }

    /// Whether some registered wrapper adopts the config (for tests).
    pub fn config_attached(&self) -> bool {
        self.engines.values().any(|w| w.config().is_some())
    }

    /// Resolves the engine to use for `kind`, applying the
    /// precedence: request field > per-run config > per-kind default. A
    /// request/config naming an unregistered engine is
    /// [`EngineError::UnknownEngine`] (400 in the endpoint layer) -- the
    /// hard rule of design 2.4 (an unregistered engine is a selection error,
    /// never a 501).
    pub fn resolve(
        &self,
        kind: RunKind,
        request: Option<&str>,
        configured: Option<&str>,
    ) -> Result<Arc<dyn Engine>, EngineError> {
        let selected = request.or(configured);
        let engine_id = match selected {
            Some(id) => id.to_string(),
            None => self.default_for(kind).clone(),
        };
        if let Some(engine) = self.engines.get(&engine_id) {
            let wrapped: Arc<dyn Engine> = engine.clone();
            return Ok(wrapped);
        }
        Err(EngineError::UnknownEngine { engine: engine_id })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A no-op engine used to test the registry/selection and the trait
    /// defaults. Not the E2/E3 drivers -- a minimal stand-in so the trait
    /// contract is exercised without a live harness.
    pub(crate) struct NoopEngine {
        id: &'static str,
        capabilities: CapabilityTable,
    }

    impl NoopEngine {
        pub(crate) fn antigravity() -> Self {
            Self {
                id: "antigravity",
                capabilities: CapabilityTable::builder("antigravity")
                    .native(&[
                        "job.start",
                        "job.status",
                        "job.list",
                        "pause",
                        "workspace.*",
                    ])
                    .emulated(&["job.kill", "interrupt"])
                    .build(),
            }
        }

        pub(crate) fn claude_code() -> Self {
            Self {
                id: "claude-code",
                capabilities: CapabilityTable::builder("claude-code")
                    .transport(Transport::StreamJson)
                    .native(&[
                        "session.start",
                        "session.stop",
                        "session.restart",
                        "session.log",
                    ])
                    .build(),
            }
        }
    }

    #[async_trait]
    impl Engine for NoopEngine {
        fn id(&self) -> EngineId {
            self.id.to_string()
        }

        async fn start_job(
            &self,
            _spec: JobSpec,
            _ctx: &mut dyn EngineCtx,
        ) -> Result<RunId, EngineError> {
            Ok("noop-job".to_string())
        }

        async fn resume_job(&self, _run: &Run, _prompt: &str) -> Result<(), EngineError> {
            Ok(())
        }

        async fn job_status(&self, run: &Run) -> Result<run::RunStatus, EngineError> {
            Ok(run.status)
        }

        async fn start_session(
            &self,
            _spec: SessionSpec,
            _ctx: &mut dyn EngineCtx,
        ) -> Result<RunId, EngineError> {
            Ok("noop-session".to_string())
        }

        async fn send_message(
            &self,
            _run: &Run,
            _text: &str,
        ) -> Result<MessageDelivery, EngineError> {
            Ok(MessageDelivery::Queued)
        }

        async fn stop_session(&self, _run: &Run, _restart: bool) -> Result<(), EngineError> {
            Ok(())
        }

        fn job_command(
            &self,
            job: &JobMetadata,
            _turn: TurnInput<'_>,
        ) -> Result<LaunchPlan, EngineError> {
            Ok(LaunchPlan {
                program: PathBuf::from("/bin/true"),
                args: vec![job.job_id.clone()],
                env: Vec::new(),
                stdin: StdinMode::Null,
                pty: false,
            })
        }

        fn session_command(
            &self,
            session: &SessionDef,
            _resume: ResumeMode,
        ) -> Result<LaunchPlan, EngineError> {
            Ok(LaunchPlan {
                program: PathBuf::from("/bin/true"),
                args: vec![session.name.clone()],
                env: Vec::new(),
                stdin: StdinMode::Null,
                pty: true,
            })
        }

        fn classify_exit(&self, exit: ExitInfo, _log_tail: &[u8]) -> JobStatus {
            match exit.code {
                Some(0) => JobStatus::Done,
                _ => JobStatus::Failed,
            }
        }

        fn conversation_id(&self, job: &JobMetadata) -> Option<ContextId> {
            job.conversation_id.clone()
        }

        fn capabilities(&self) -> CapabilityTable {
            self.capabilities.clone()
        }
    }

    fn registry_with_defaults() -> EngineRegistry {
        let mut reg = EngineRegistry::new();
        reg.register(Arc::new(NoopEngine::antigravity()));
        reg.register(Arc::new(NoopEngine::claude_code()));
        reg
    }

    #[test]
    fn registry_reports_enabled_ids_and_capabilities() {
        let reg = registry_with_defaults();
        assert_eq!(reg.len(), 2);
        assert_eq!(
            reg.enabled_ids(),
            vec!["antigravity".to_string(), "claude-code".to_string()]
        );
        let table = reg.capability_table("claude-code").unwrap();
        assert_eq!(table.engine, "claude-code");
        assert_eq!(table.transport, Some(Transport::StreamJson));
        assert_eq!(reg.capability_table("bogus"), None);
    }

    #[test]
    fn resolve_prefers_request_over_config_over_default() {
        let reg = registry_with_defaults();
        let kind = RunKind::Job;

        // No request/config: the per-role default ("antigravity" for jobs) wins.
        let engine = reg.resolve(kind, None, None).expect("default resolve");
        assert_eq!(engine.id(), "antigravity");

        // Config (level 2) beats the default: "claude-code" is registered.
        let engine = reg
            .resolve(kind, None, Some("claude-code"))
            .expect("config resolve");
        assert_eq!(engine.id(), "claude-code");

        // Request (level 1) beats config.
        let engine = reg
            .resolve(kind, Some("antigravity"), Some("claude-code"))
            .expect("request resolve");
        assert_eq!(engine.id(), "antigravity");
    }

    #[test]
    fn resolve_per_kind_session_default() {
        let reg = registry_with_defaults();
        // Sessions default to "claude-code"; callers can still pick antigravity
        // explicitly (any role, any engine).
        let engine = reg
            .resolve(RunKind::Session, None, None)
            .expect("session default");
        assert_eq!(engine.id(), "claude-code");
        let engine = reg
            .resolve(RunKind::Session, Some("antigravity"), None)
            .expect("explicit session engine");
        assert_eq!(engine.id(), "antigravity");
    }

    #[test]
    fn resolve_unknown_engine_is_unknown_engine_not_unsupported() {
        let reg = registry_with_defaults();
        let err = reg
            .resolve(RunKind::Job, Some("bogus"), None)
            .err()
            .expect("unknown engine must error");
        assert_eq!(
            err,
            EngineError::UnknownEngine {
                engine: "bogus".to_string()
            }
        );
        let err = reg
            .resolve(RunKind::Job, None, Some("also-bogus"))
            .err()
            .expect("unknown config engine must error");
        assert!(matches!(err, EngineError::UnknownEngine { .. }));
    }

    #[test]
    fn set_default_changes_fallback() {
        let mut reg = registry_with_defaults();
        assert_eq!(reg.default_for(RunKind::Job), "antigravity");
        reg.set_default(RunKind::Job, "claude-code");
        assert_eq!(reg.default_for(RunKind::Job), "claude-code");
    }

    #[tokio::test]
    async fn unsupported_defaults_answer_documented_keys() {
        // Methods the no-op engine does not implement fall back to the
        // default Unsupported answer -- the honest 501 contract surface.
        let engine: Arc<dyn Engine> = Arc::new(NoopEngine::claude_code());
        let run = Run::new("r", RunKind::Session, "/workspace/proj");
        let cases: [(EngineError, &str); 6] = [
            (engine.interrupt(&run).await.unwrap_err(), "interrupt"),
            (engine.pause(&run, true).await.unwrap_err(), "pause"),
            (
                engine
                    .fork(&run, &Run::new("from", RunKind::Session, "/w"))
                    .await
                    .unwrap_err(),
                "fork",
            ),
            (engine.compact(&run, None).await.unwrap_err(), "compact"),
            (engine.revert(&run, "abc").await.unwrap_err(), "revert"),
            (engine.events(&run, 0).await.unwrap_err(), "job.events"),
        ];
        for (err, key) in cases {
            assert!(
                matches!(err, EngineError::Unsupported { endpoint, .. } if endpoint == key),
                "expected Unsupported('{key}'), got {err:?}"
            );
        }
    }

    #[test]
    fn engine_trait_parity_unit_tests() {
        let config = crate::core::config::Config {
            antigravity_path: PathBuf::from("/bin/custom-antigravity"),
            claude_code_path: PathBuf::from("/bin/custom-claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        };
        let antigravity = AntigravityEngine::new(std::sync::Arc::new(config.clone()));
        let claude = crate::engine::claude_code::ClaudeCodeEngine::new(
            config.claude_code_path.clone(),
            None,
        );
        let opencode =
            crate::engine::opencode::OpenCodeEngine::new(std::sync::Arc::new(config.clone()));

        // 1. Display name
        assert_eq!(antigravity.display_name(), "antigravity");
        assert_eq!(claude.display_name(), "claude-code");

        // 2. Normalization
        let raw_prompt = "Fix bug";
        let norm_antigravity = antigravity.normalize_prompt(raw_prompt, "job-1", 1);
        assert!(norm_antigravity.contains("[agent-run ref job-1#1]"));
        let norm_claude = claude.normalize_prompt(raw_prompt, "job-1", 1);
        assert_eq!(norm_claude, raw_prompt);

        // 3. Configured program
        assert_eq!(
            antigravity.configured_program(&config),
            PathBuf::from("/bin/custom-antigravity")
        );
        assert_eq!(
            claude.configured_program(&config),
            PathBuf::from("/bin/custom-claude")
        );

        // 4. Session transcript tracking
        assert!(!antigravity.has_session_transcript());
        assert!(claude.has_session_transcript());

        // 5. Legacy memory_file support
        assert!(!antigravity.supports_legacy_memory_file());
        assert!(claude.supports_legacy_memory_file());

        // 5a. Auth surface (antigravity and claude both support the native
        // surfaces; opencode supports auth natively).
        assert!(antigravity.supports_auth());
        assert!(claude.supports_auth());
        assert!(opencode.supports_auth());
    }

    struct CustomNoopEngine {
        id: &'static str,
        capabilities: CapabilityTable,
        custom_status: JobStatus,
        custom_response: Option<String>,
        custom_error: Option<String>,
    }

    #[async_trait]
    impl Engine for CustomNoopEngine {
        fn id(&self) -> EngineId {
            self.id.to_string()
        }

        async fn start_job(
            &self,
            _spec: JobSpec,
            _ctx: &mut dyn EngineCtx,
        ) -> Result<RunId, EngineError> {
            Ok("custom-job".to_string())
        }

        async fn resume_job(&self, _run: &Run, _prompt: &str) -> Result<(), EngineError> {
            Ok(())
        }

        async fn job_status(&self, run: &Run) -> Result<run::RunStatus, EngineError> {
            Ok(run.status)
        }

        async fn start_session(
            &self,
            _spec: SessionSpec,
            _ctx: &mut dyn EngineCtx,
        ) -> Result<RunId, EngineError> {
            Ok("custom-session".to_string())
        }

        async fn send_message(
            &self,
            _run: &Run,
            _text: &str,
        ) -> Result<MessageDelivery, EngineError> {
            Ok(MessageDelivery::Queued)
        }

        async fn stop_session(&self, _run: &Run, _restart: bool) -> Result<(), EngineError> {
            Ok(())
        }

        fn job_command(
            &self,
            job: &JobMetadata,
            _turn: TurnInput<'_>,
        ) -> Result<LaunchPlan, EngineError> {
            Ok(LaunchPlan {
                program: PathBuf::from("/bin/true"),
                args: vec![job.job_id.clone()],
                env: Vec::new(),
                stdin: StdinMode::Null,
                pty: false,
            })
        }

        fn session_command(
            &self,
            session: &SessionDef,
            _resume: ResumeMode,
        ) -> Result<LaunchPlan, EngineError> {
            Ok(LaunchPlan {
                program: PathBuf::from("/bin/true"),
                args: vec![session.name.clone()],
                env: Vec::new(),
                stdin: StdinMode::Null,
                pty: true,
            })
        }

        fn classify_exit(&self, _exit: ExitInfo, _log_tail: &[u8]) -> JobStatus {
            self.custom_status
        }

        fn classify_status(&self, _exit_code: Option<i32>, _log: &str) -> JobStatus {
            self.custom_status
        }

        fn extract_response(&self, _log: &str) -> Option<String> {
            self.custom_response.clone()
        }

        fn extract_error(&self, _log: &str) -> Option<String> {
            self.custom_error.clone()
        }

        fn conversation_id(&self, job: &JobMetadata) -> Option<ContextId> {
            job.conversation_id.clone()
        }

        fn capabilities(&self) -> CapabilityTable {
            self.capabilities.clone()
        }
    }

    #[test]
    fn custom_noop_engine_seam_classification_and_result() {
        let mut reg = EngineRegistry::new();
        let custom = Arc::new(CustomNoopEngine {
            id: "custom",
            capabilities: CapabilityTable::builder("custom").build(),
            custom_status: JobStatus::Done,
            custom_response: Some("custom answer".to_string()),
            custom_error: Some("custom error text".to_string()),
        });
        reg.register(custom);

        let resolved = reg.resolve(RunKind::Job, Some("custom"), None).unwrap();
        assert_eq!(
            resolved.classify_status(Some(1), "arbitrary log"),
            JobStatus::Done
        );
        assert_eq!(
            resolved.extract_response("arbitrary log").as_deref(),
            Some("custom answer")
        );
        assert_eq!(
            resolved.extract_error("arbitrary log").as_deref(),
            Some("custom error text")
        );
    }

    #[test]
    fn engine_registry_ids_are_the_declared_set() {
        const EXPECTED: &[&str] = &["antigravity", "claude-code", "opencode"];
        let cfg = Arc::new(
            crate::core::config::Config::load_with_env(&std::collections::HashMap::new())
                .expect("load config"),
        );
        let mut ids: Vec<String> = vec![
            AntigravityEngine::new(cfg.clone()).id(),
            claude_code::ClaudeCodeEngine::new(PathBuf::from("claude"), None).id(),
            opencode::OpenCodeEngine::new(cfg).id(),
        ];
        ids.sort();
        let actual: Vec<&str> = ids.iter().map(String::as_str).collect();
        assert_eq!(actual, EXPECTED);
    }
}
