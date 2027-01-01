//! The antigravity engine (design section 4, item E3): the antigravity job driver
//! behind the [`Engine`] trait.
//!
//! This is migration step M2 of the design, scoped as a THIN ADAPTER: every
//! method delegates to the exact function the existing job command layer
//! (`core::commands::*`, `core::runner`) calls, so no behaviour moves and no
//! existing endpoint changes. Nothing is rewritten -- a job launched through
//! the engine produces the byte-identical HTTP bodies, the 137/143 taxonomy,
//! the sandbox wrapping and the launch handshake as the `commands::start`
//! path it wraps.
//!
//! The job driver is synchronous: the job monitor (`run_internal_runner`)
//! runs on an in-process OS thread, the launch handshake is a blocking poll,
//! and status classification reads the job store. The [`Engine`] trait is
//! async, so its job methods load the run's row and forward to the same sync
//! helpers -- one source of truth, no fork in behaviour between the two
//! entry points.
//!
//! `AntigravityEngine` carries only the process-wide [`Config`] (paths, the antigravity
//! binary, the sandbox launcher, the perf limits); per-run state always lives
//! in the job store (`core::job`), so the engine is stateless and cheaply
//! shared behind an `Arc`.

use std::sync::Arc;

use anyhow::Result;
use async_trait::async_trait;

use crate::core::auth::AuthManager;
use crate::core::config::Config;
use crate::core::job::{compute_status, JobMetadata, JobStatus};
use crate::core::runner::launch_background_job;

use crate::engine::capability::{Capability, CapabilityTable};
use crate::engine::claude_code::session_pty::ClaudePtyAdapter;
use crate::engine::opencode::serve::ServeProcessGuard;
use crate::engine::run::{
    Compaction, ContextId, EngineEvent, ExitInfo, Role, Run, RunId, RunKind, RunStatus,
};
use crate::engine::{
    Engine, EngineCtx, EngineError, JobSpec, LaunchPlan, MessageDelivery, ResumeMode, SessionDef,
    SessionSpec, StdinMode, TurnInput,
};
use std::path::{Path, PathBuf};

/// The stable antigravity engine id (the value `config`/request `engine` bodies and
/// the capability tables carry).
pub const ANTIGRAVITY_ENGINE_ID: &str = "antigravity";

/// Maximum size in bytes of a single rule file (`AGENTS.md`, `GEMINI.md`, or
/// `rules/*.md`) that Antigravity reads without truncating at a line boundary.
/// Observed from Antigravity's log (`rules.go:1015`, "limit 24000 bytes").
pub const RULE_FILE_MAX_BYTES: usize = 24_000;

/// Names of repository-level rule files read by Antigravity from the workdir.
pub const REPO_RULE_FILES: &[&str] = &["AGENTS.md", "GEMINI.md"];

/// The antigravity job engine: a thin wrapper over the existing antigravity job driver.
pub struct AntigravityEngine {
    config: Arc<Config>,
    /// The antigravity OAuth flow manager: the single in-progress login slot. The
    /// engine owns it (the login surface is engine-isolated, and the
    /// antigravity flow is antigravity's NATIVE facility).
    auth: Arc<AuthManager>,
    /// The supervised-session delivery handle, injected for the orchestrator
    /// (session) role. Carries the shared [`SessionsApiState`] whose live PTY
    /// the session [`deliver_message`] writes through. `None` for a
    /// worker-only engine: session compaction then answers `unsupported`.
    pty: Option<ClaudePtyAdapter>,
}

impl AntigravityEngine {
    /// Constructs the engine over the process-wide config.
    pub fn new(config: Arc<Config>) -> Self {
        Self {
            config,
            auth: Arc::new(AuthManager::new()),
            pty: None,
        }
    }

    /// Constructs the engine sharing the server's injected auth-flow manager.
    /// The API server owns one [`AuthManager`] (extension), and the
    /// engine must dispatch the `/auth/*` surface through that SAME manager so
    /// the flow lifetime/deadlines are the server's, not a private copy's.
    pub fn with_auth(config: Arc<Config>, auth: Arc<AuthManager>) -> Self {
        Self {
            config,
            auth,
            pty: None,
        }
    }

    /// Attaches the supervised-session delivery handle for the orchestrator
    /// role, making session compaction (and session delivery) live.
    pub fn with_pty(mut self, pty: ClaudePtyAdapter) -> Self {
        self.pty = Some(pty);
        self
    }

    /// The injected supervised-session adapter, or an `unsupported` answer when
    /// this engine has none (a worker-only build).
    fn adapter(&self, endpoint: &'static str) -> Result<&ClaudePtyAdapter, EngineError> {
        match self.pty.as_ref() {
            Some(pty) => Ok(pty),
            None => Err(EngineError::unsupported(self.id(), endpoint)),
        }
    }

    /// The process-wide config this engine runs jobs under.
    pub fn config(&self) -> &Config {
        &self.config
    }

    /// A registry carrying the antigravity engine (the per-role default for jobs). The
    /// worker role builds this at startup so `/api/v1/jobs` and
    /// `/api/v1/capabilities` resolve it through the trait. When the config
    /// sets `default_engine` (E1, selection precedence level 2) it
    /// becomes the registry's job fallback (level 3 is per-role "antigravity").
    ///
    /// The E4 emulation layer is armed for every control endpoint the antigravity
    /// engine lacks natively (fork/compact/revert, plus interrupt/todo from
    /// the base wrapper) so the shared control routes answer them as
    /// `emulated` -- never 501 because of the engine (S2). `pause` is
    /// declared native by the engine even though the trait default is
    /// `Unsupported`; the config-attached emulation wrapper also fronts it, so
    /// the two tables are kept in sync by the worker's `enable_all_emulated`.
    pub fn build_registry(config: Arc<Config>) -> crate::engine::EngineRegistry {
        let mut registry = crate::engine::EngineRegistry::new();
        registry.register(Arc::new(Self::new(config.clone())));
        // Arm the E4 emulation for endpoints the antigravity engine has no native
        // implementation for (fork/compact/revert; interrupt/todo already
        // emulated by the wrapper's base table). The worker entry point then
        // runs `enable_all_emulated` again -- idempotent.
        registry.enable_all_emulated();
        if let Some(default) = config
            .default_engine
            .clone()
            .filter(|s| !s.trim().is_empty())
        {
            registry.set_default(crate::engine::RunKind::Job, default);
        }
        registry
    }

    /// [`build_registry`] with the server's shared auth-flow manager:
    /// the antigravity engine in the registry dispatches `/auth/*` through `auth`
    /// instead of a private copy.
    pub fn build_registry_with_auth(
        config: Arc<Config>,
        auth: Arc<AuthManager>,
    ) -> crate::engine::EngineRegistry {
        let mut registry = crate::engine::EngineRegistry::new();
        registry.register(Arc::new(Self::with_auth(config.clone(), auth)));
        registry.enable_all_emulated();
        if let Some(default) = config
            .default_engine
            .clone()
            .filter(|s| !s.trim().is_empty())
        {
            registry.set_default(crate::engine::RunKind::Job, default);
        }
        registry
    }

    // ---- sync driver (used by the async trait impl and, unchanged, by the
    //     job command layer; each method calls the SAME function the command
    //     calls directly) ---------------------------------------------------

    /// Launches a job row in the background and returns the confirmed antigravity
    /// PID. Delegates to the shared launch path
    /// ([`launch_background_job`]) exactly as `commands::start` and
    /// `commands::retry` do -- the command layer builds the `JobMetadata`
    /// row (worktree, branch, prompt, ...), and this drives the antigravity spawn +
    /// monitor thread.
    pub fn launch(&self, meta: &mut JobMetadata) -> Result<u32> {
        launch_background_job(&self.config, meta)
    }

    /// The job's current status, classified from the row + log by the antigravity
    /// exit/log taxonomy ([`compute_status`]).
    pub(crate) fn classify(&self, meta: &JobMetadata) -> JobStatus {
        compute_status(meta, &self.config.state_root)
    }

    /// Structured events for a job, parsed from its stream-json log (the
    /// typed surface the trait exposes; the raw `/log` byte contract stays
    /// engine-independent). Each `init` / `step_update` / `result` NDJSON
    /// line becomes an [`EngineEvent`]; non-event lines are skipped. `after`
    /// is accepted for signature compatibility; the E3 adapter is
    /// cursor-ignoring (cursor semantics arrive with the emulation layer).
    pub(crate) fn events_of(&self, run: &Run, _after: u64) -> Result<Vec<EngineEvent>> {
        let log_path = JobMetadata::log_path(&self.config.state_root, &run.id);
        let bytes = match std::fs::read(&log_path) {
            Ok(bytes) => bytes,
            Err(_) => return Ok(Vec::new()),
        };
        let text = String::from_utf8_lossy(&bytes).into_owned();
        let mut events = Vec::new();
        for line in text.lines() {
            let trimmed = line.trim();
            if trimmed.is_empty() || !trimmed.starts_with('{') {
                continue;
            }
            let Ok(value) = serde_json::from_str::<serde_json::Value>(trimmed) else {
                continue;
            };
            match value.get("event").and_then(|e| e.as_str()) {
                Some("init") => events.push(EngineEvent::Status(RunStatus::Running)),
                Some("step_update") => {
                    let step = value.get("step_update");
                    let text_delta = step
                        .and_then(|s| s.get("text_delta"))
                        .and_then(|t| t.as_str())
                        .unwrap_or_default();
                    if !text_delta.is_empty() {
                        events.push(EngineEvent::MessageDelta {
                            role: Role::Assistant,
                            text: text_delta.to_string(),
                        });
                    }
                    // A `todo_write` tool step surfaces its `todos` array as
                    // [`EngineEvent::Todo`] items, feeding the emulated todo
                    // list the same way claude `TodoWrite` and opencode
                    // `todowrite` do.
                    if step
                        .and_then(|s| s.get("step_type"))
                        .and_then(|t| t.as_str())
                        == Some("tool")
                    {
                        if let Some(todos) = step
                            .and_then(|s| s.get("tool_info"))
                            .and_then(|ti| ti.get("parameters"))
                            .and_then(|p| p.get("todos"))
                            .and_then(|t| t.as_array())
                        {
                            for item in todos {
                                if let Some(content) = item.get("content").and_then(|c| c.as_str())
                                {
                                    let status = item
                                        .get("status")
                                        .and_then(|s| s.as_str())
                                        .map(|s| s.to_string());
                                    events.push(EngineEvent::Todo(crate::engine::run::TodoItem {
                                        content: content.to_string(),
                                        status,
                                    }));
                                }
                            }
                        }
                    }
                }
                Some("result") => {
                    let inner = value.get("result");
                    let ok = inner.and_then(|r| r.get("status")).and_then(|s| s.as_str())
                        == Some("SUCCESS");
                    let response = inner
                        .and_then(|r| r.get("response"))
                        .and_then(|r| r.as_str())
                        .unwrap_or_default();
                    let done = if ok {
                        RunStatus::Done
                    } else {
                        RunStatus::Failed
                    };
                    if !response.is_empty() {
                        events.push(EngineEvent::MessageDelta {
                            role: Role::Assistant,
                            text: response.to_string(),
                        });
                    }
                    events.push(EngineEvent::Done { status: done });
                }
                _ => {}
            }
        }
        Ok(events)
    }
}

/// Maps an `anyhow` error from the core auth flow to an [`EngineError`],
/// preserving the typed 404/409 outcomes (no flow / already in progress)
/// as [`EngineError::AgentRun`] so the endpoint layer answers the same
/// status/body the pre-engine handlers did; anything else becomes
/// [`EngineError::Internal`].
fn map_auth_err(err: anyhow::Error) -> EngineError {
    #[allow(clippy::needless_return)]
    if let Some(typed) = err.downcast_ref::<crate::core::error::AgentRunError>() {
        return EngineError::AgentRun(typed.clone());
    }
    EngineError::Internal(format!("{err:#}"))
}

/// Maps the antigravity job taxonomy to the engine [`RunStatus`]. Total over
/// [`JobStatus`], keeping the 137/143-relevant `Killed` distinct.
impl From<JobStatus> for RunStatus {
    fn from(status: JobStatus) -> Self {
        match status {
            JobStatus::Running => RunStatus::Running,
            JobStatus::Paused => RunStatus::Paused,
            JobStatus::Done => RunStatus::Done,
            JobStatus::Failed => RunStatus::Failed,
            JobStatus::SelfTerminated => RunStatus::Done,
            JobStatus::Killed => RunStatus::Killed,
            JobStatus::Incomplete => RunStatus::Failed,
            JobStatus::QuotaExhausted => RunStatus::Failed,
        }
    }
}

/// Internal session env key used to pass a resolved Antigravity conversation ID
/// from the orchestrator session loop into [`AntigravityEngine::session_command`].
pub const ANTIGRAVITY_CONVERSATION_ID_ENV: &str = "KUBEADP_ANTIGRAVITY_CONVERSATION_ID";

/// Resolves the Antigravity conversation ID to resume for `workdir` from the
/// CLI's own `<home>/.gemini/antigravity-cli/cache/last_conversations.json` map
/// and verifies that `<home>/.gemini/antigravity-cli/conversations/<uuid>.db`
/// exists.
///
/// Returns `(Some(uuid), None)` when both the map entry and `.db` file exist.
/// Returns `(None, Some(reason))` when starting fresh (missing, unreadable, or
/// malformed map, no entry for `workdir`, or missing `.db`), so the caller can
/// log a single line and launch fresh without crashing.
pub fn resolve_antigravity_resume_id(
    home: &Path,
    workdir: &Path,
) -> (Option<String>, Option<String>) {
    let base = home.join(".gemini").join("antigravity-cli");
    let map_path = base.join("cache").join("last_conversations.json");
    let raw = match std::fs::read_to_string(&map_path) {
        Ok(s) => s,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            return (
                None,
                Some(format!(
                    "Antigravity {} not present; starting fresh",
                    map_path.display()
                )),
            );
        }
        Err(e) => {
            return (
                None,
                Some(format!(
                    "Antigravity {} unreadable ({e}); starting fresh",
                    map_path.display()
                )),
            );
        }
    };

    let parsed: serde_json::Value = match serde_json::from_str(&raw) {
        Ok(v) => v,
        Err(e) => {
            return (
                None,
                Some(format!(
                    "Antigravity {} malformed JSON ({e}); starting fresh",
                    map_path.display()
                )),
            );
        }
    };
    let Some(map) = parsed.as_object() else {
        return (
            None,
            Some(format!(
                "Antigravity {} is not a JSON object; starting fresh",
                map_path.display()
            )),
        );
    };

    let direct_key = workdir.to_string_lossy();
    let entry = map.get(direct_key.as_ref()).or_else(|| {
        std::fs::canonicalize(workdir)
            .ok()
            .and_then(|canon| map.get(canon.to_string_lossy().as_ref()))
    });
    let Some(uuid) = entry
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    else {
        return (
            None,
            Some(format!(
                "Antigravity has no saved conversation for '{}'; starting fresh",
                workdir.display()
            )),
        );
    };

    let db_path = base.join("conversations").join(format!("{uuid}.db"));
    if db_path.is_file() {
        (Some(uuid.to_string()), None)
    } else {
        (
            None,
            Some(format!(
                "Antigravity conversation '{uuid}' missing {}; starting fresh",
                db_path.display()
            )),
        )
    }
}

/// Returns `true` when Antigravity CLI output indicates a requested `--conversation`
/// ID no longer exists (e.g. `conversation "<id>" not found`,
/// `warning: conversation "<id>" not found`, or
/// `Conversation <id> not found, ignoring --conversation flag`). The ID is a
/// quoted string or a bare token containing a digit or a hyphen, so engine
/// or tool output that merely mentions a missing "conversation file" does
/// not trip it.
pub fn output_contains_antigravity_resume_not_found(output: &str) -> bool {
    output.lines().any(conversation_not_found_line)
}

/// Case-insensitive check of one output line for the CLI's not-found
/// message.
fn conversation_not_found_line(line: &str) -> bool {
    let lower = line.to_ascii_lowercase();
    if lower.contains("ignoring --conversation flag") {
        return true;
    }
    let mut rest = lower.as_str();
    while let Some(pos) = rest.find("conversation") {
        let after = &rest[pos + "conversation".len()..];
        rest = after;
        if after_conversation_id(after) {
            return true;
        }
    }
    false
}

/// `after` is the text right after a "conversation" occurrence (already
/// lowercased). Returns `true` when it is `"<quoted id>" not found` or
/// `<id> not found` with an ID-like bare token.
fn after_conversation_id(after: &str) -> bool {
    let after = after.trim_start();
    let remainder = if let Some(stripped) = after.strip_prefix('"') {
        match stripped.find('"') {
            Some(end) => &stripped[end + 1..],
            None => return false,
        }
    } else {
        let Some((token, tail)) = after.split_once(char::is_whitespace) else {
            return false;
        };
        if !token.chars().any(|c| c.is_ascii_digit() || c == '-') {
            return false;
        }
        tail
    };
    remainder.trim_start().starts_with("not found")
}

/// How long a compaction may take before its outcome is judged.
const COMPACTION_LIMIT: std::time::Duration = std::time::Duration::from_secs(300);
/// Upper bound on joining a compaction stdout reader after the child exits.
const READER_JOIN_LIMIT: std::time::Duration = std::time::Duration::from_secs(5);
/// How many times a job compaction is attempted before the retry is refused.
/// A clean end that answered `/compact` as a text prompt (no checkpoint) is
/// retried up to this many times in all, because the engine may simply not
/// have finished loading its slash commands yet.
const COMPACTION_ATTEMPTS: usize = 3;
/// How long the input of a compaction waits for the engine's `init` event. An
/// engine that reads its input before it says anything never sends the event
/// first, so the input is delivered after this time in any case.
const COMPACTION_READY_LIMIT: std::time::Duration = std::time::Duration::from_secs(5);
/// Pause between compaction attempts.
const COMPACTION_RETRY_PAUSE: std::time::Duration = std::time::Duration::from_secs(3);

/// The compaction evidence collected by the stdout reader: whether the child
/// signalled it was ready (its `init` stream event), whether a checkpoint step
/// was seen at all and whether it confirmed the compaction, and the last
/// assistant text seen.
#[derive(Default)]
struct AntigravityCompactProbe {
    /// An `init` stream event was seen: the engine signalled it was ready to
    /// process a turn, which is when `/compact` is delivered.
    ready: bool,
    /// A checkpoint `step_update` was seen (whatever its state). Distinguishes
    /// a clean end that answered `/compact` as a text prompt (none) from a
    /// genuine refusal that ran a checkpoint that failed to reach DONE.
    saw_checkpoint: bool,
    confirmed: bool,
    last_text: String,
}

/// The error shape of an antigravity compaction child.
#[derive(Debug)]
enum CompactError {
    /// A checkpoint step ran but did not reach DONE: the engine explicitly
    /// refused the compaction. Not retried.
    EngineFailure {
        text: String,
    },
    /// A clean end (exit 0, SUCCESS result) with no checkpoint at all: the
    /// `/compact` line was consumed as a text prompt. Retried by the caller.
    NotConfirmed {
        text: String,
    },
    NonZero {
        code: Option<i32>,
        last: String,
    },
    Timeout,
    Probe(String),
}

/// The input of a compaction child, delivered once by whoever comes first: the
/// reader at the `init` event or the timer at [`COMPACTION_READY_LIMIT`].
type PendingInput = std::sync::Arc<std::sync::Mutex<Option<(std::process::ChildStdin, String)>>>;

/// Writes the pending input and closes stdin, which ends the child's turn.
fn deliver_input(pending: &PendingInput) {
    use std::io::Write;
    let taken = pending.lock().unwrap_or_else(|e| e.into_inner()).take();
    if let Some((mut stdin, line)) = taken {
        let _ = stdin.write_all(line.as_bytes());
        let _ = stdin.flush();
    }
}

/// Delivers the input after `limit` when the engine has not become ready.
fn deliver_input_after(pending: PendingInput, limit: std::time::Duration) {
    std::thread::spawn(move || {
        std::thread::sleep(limit);
        deliver_input(&pending);
    });
}

/// Reads the antigravity `stream-json` compaction output and delivers the
/// `/compact` input, then records whether a checkpoint step confirmed the
/// compaction. The `/compact` line is written to the child's stdin only after
/// the engine signals it is ready -- its `init` stream event -- and then the
/// stdin is closed (the EOF that ends the turn), so a too-early delivery that
/// the engine would answer as a plain text prompt is avoided. The caller also
/// starts [`deliver_input_after`] for an engine that waits for its input first.
///
/// A `step_update` whose `step_type` is `checkpoint` and `state` is `DONE` is
/// the confirmation (the 1.6.1 `/compact` contract emits exactly that,
/// followed by a `result` with `status == "SUCCESS"`). Assistant text deltas
/// are kept as the last output, and a failing `result` is captured too.
fn read_antigravity_compact_stream(
    stdout: std::process::ChildStdout,
    input: PendingInput,
    probe: std::sync::Arc<std::sync::Mutex<AntigravityCompactProbe>>,
) {
    use std::io::BufRead;
    let reader = std::io::BufReader::new(stdout);
    for line in reader.lines() {
        let Ok(line) = line else { break };
        if !line.starts_with('{') {
            continue;
        }
        let Ok(v) = serde_json::from_str::<serde_json::Value>(&line) else {
            continue;
        };
        let mut p = probe.lock().unwrap_or_else(|e| e.into_inner());
        match v.get("event").and_then(|e| e.as_str()) {
            Some("init") => {
                p.ready = true;
                deliver_input(&input);
            }
            Some("step_update") => {
                let su = v.get("step_update");
                if su.and_then(|s| s.get("step_type")).and_then(|s| s.as_str())
                    == Some("checkpoint")
                {
                    p.saw_checkpoint = true;
                    if su.and_then(|s| s.get("state")).and_then(|s| s.as_str()) == Some("DONE") {
                        p.confirmed = true;
                    }
                } else if let Some(t) = su
                    .and_then(|s| s.get("text_delta"))
                    .and_then(|s| s.as_str())
                {
                    p.last_text = t.to_string();
                }
            }
            Some("result") => {
                let success = v
                    .get("result")
                    .and_then(|r| r.get("status"))
                    .and_then(|s| s.as_str())
                    == Some("SUCCESS");
                if !success && p.last_text.is_empty() {
                    p.last_text = v
                        .get("result")
                        .and_then(|r| r.get("response"))
                        .and_then(|s| s.as_str())
                        .unwrap_or("")
                        .to_string();
                }
            }
            _ => {}
        }
    }
}

/// Waits for an antigravity compaction child to exit and judges the outcome.
/// A confirmed checkpoint with exit 0 is success; a clean exit without a
/// confirmation is a failure (a retry must never start without the compaction
/// the caller forbade): a checkpoint that ran but did not reach DONE is an
/// engine refusal, while a clean end that answered `/compact` as a plain text
/// prompt (no checkpoint at all) is [`CompactError::NotConfirmed`], which the
/// caller retries. A loss of the reader is a probe error; running past
/// `limit` is a timeout. Antigravity has no "not enough messages" answer, so
/// there is no [`CompactError`]/outcome for it on the job path.
async fn antigravity_compact_await(
    guard: &mut ServeProcessGuard,
    probe: &std::sync::Arc<std::sync::Mutex<AntigravityCompactProbe>>,
    reader: std::thread::JoinHandle<()>,
) -> Result<(), CompactError> {
    let deadline = std::time::Instant::now() + COMPACTION_LIMIT;
    let status = loop {
        match guard.child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {}
            Err(e) => return Err(CompactError::Probe(e.to_string())),
        }
        if std::time::Instant::now() >= deadline {
            return Err(CompactError::Timeout);
        }
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    };
    // Join the reader (bounded) so the whole stream, including the confirming
    // checkpoint and its tail, is consumed before judging the outcome.
    let join_deadline = std::time::Instant::now() + READER_JOIN_LIMIT;
    while !reader.is_finished() && std::time::Instant::now() < join_deadline {
        tokio::time::sleep(std::time::Duration::from_millis(20)).await;
    }
    if reader.is_finished() {
        let _ = reader.join();
    }
    let p = probe.lock().unwrap_or_else(|e| e.into_inner());
    if !status.success() {
        return Err(CompactError::NonZero {
            code: status.code(),
            last: p.last_text.clone(),
        });
    }
    if p.confirmed {
        return Ok(());
    }
    if p.saw_checkpoint {
        // A checkpoint ran but did not reach DONE: the engine itself refused.
        return Err(CompactError::EngineFailure {
            text: "the engine did not confirm the compaction".to_string(),
        });
    }
    // Clean end with a plain model answer and no checkpoint: `/compact` was
    // consumed as a text prompt before the engine processed it as a command.
    // This is its own retryable case, not counted as a job result.
    Err(CompactError::NotConfirmed {
        text: p.last_text.clone(),
    })
}

/// Maps a non-retryable compaction error to the engine error a job caller
/// sees.
fn antigravity_compact_error(run_id: &str, e: CompactError) -> EngineError {
    match e {
        CompactError::Timeout => EngineError::Internal(format!(
            "job '{run_id}' did not compact: the compaction did not finish within the time limit"
        )),
        CompactError::Probe(e) => {
            EngineError::Internal(format!("job '{run_id}' did not compact: {e}"))
        }
        CompactError::EngineFailure { text } => {
            EngineError::Internal(format!("job '{run_id}' did not compact: {text}"))
        }
        CompactError::NotConfirmed { text } => {
            EngineError::Internal(format!("job '{run_id}' did not compact: {text}"))
        }
        CompactError::NonZero { code, last } => {
            let tail = antigravity_compact_tail(&last);
            EngineError::Internal(format!(
                "job '{run_id}' did not compact: the program exited with code {}. Last output: {tail}",
                code.map(|c| c.to_string()).unwrap_or_else(|| "?".to_string())
            ))
        }
    }
}

/// Renders the last assistant text for an error message, with a clear
/// placeholder when none was emitted.
fn antigravity_compact_tail(last: &str) -> String {
    if last.trim().is_empty() {
        "no assistant text was emitted".to_string()
    } else {
        last.to_string()
    }
}

/// Real compaction implementation for antigravity, kept in its own [`impl`]
/// block (separate from the [`Engine`] trait) so the two responsibilities stay
/// distinct: the trait dispatches a run's kind, these methods carry out the
/// job and session paths.
impl AntigravityEngine {
    /// `/compact` for a job: resume the ended conversation through the same
    /// sandboxed start a retry uses and confirm the compaction through a
    /// checkpoint step in the program's stream output, then wait for the
    /// program itself to end.
    ///
    /// The `/compact` line is delivered only after the engine signals it is
    /// ready (`init`), so it cannot be answered as a plain text prompt. A clean
    /// end that still answered it as text (no checkpoint) is retried, at most
    /// [`COMPACTION_ATTEMPTS`] times in all with a pause between, before the
    /// compaction is refused.
    async fn compact_job(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        let config = self.config.clone();
        let meta =
            JobMetadata::load(&config.state_root, &run.id).map_err(|_| EngineError::NotFound {
                run: run.id.clone(),
            })?;
        if compute_status(&meta, &config.state_root) == JobStatus::Running
            && !crate::core::compacting::is_own(&run.id)
        {
            return Err(EngineError::Conflict(format!(
                "job '{}' is still running; wait for it to finish before compacting",
                run.id
            )));
        }
        let Some(conversation_id) = run.context_id.clone() else {
            return Ok(Compaction::NothingToCompact);
        };
        let run_id = run.id.clone();

        for attempt in 0..COMPACTION_ATTEMPTS {
            // The plan is rebuilt per attempt; each compaction runs as its own
            // sandboxed child on the same conversation.
            let plan = self.compact_job_plan(&meta, &conversation_id, instructions)?;
            // The `/compact` input travels as the piped first framed stdin line,
            // the same way a normal retry turn delivers its prompt; remember it
            // before the plan is consumed to build the sandboxed command.
            let first_line = match &plan.stdin {
                StdinMode::Pipe { first_line } => first_line.clone(),
                _ => None,
            };
            let (mut cmd, policy_path, _) = crate::core::runner::sandboxed_with_policy_tag(
                plan,
                &config,
                &meta,
                Some("compact"),
            )
            .map_err(|e| {
                EngineError::Internal(format!("build antigravity compaction start: {e}"))
            })?;
            cmd.current_dir(&meta.worktree_path);
            // The compaction child must be its own process-group leader so the whole
            // group can be killed, matching the other engines' compaction children.
            // Its stdin is piped so the framed `/compact` line can be delivered once
            // the engine signals it is ready.
            std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
            cmd.stdin(std::process::Stdio::piped());
            cmd.stdout(std::process::Stdio::piped());
            let mut child = cmd
                .spawn()
                .map_err(|e| EngineError::Internal(format!("start antigravity compaction: {e}")))?;
            // Both stdin (to deliver `/compact` after `init`) and stdout move into
            // the reader thread, which writes the line when the engine is ready.
            let input: PendingInput =
                std::sync::Arc::new(std::sync::Mutex::new(child.stdin.take().zip(first_line)));
            let stdout = child.stdout.take().ok_or_else(|| {
                EngineError::Internal("antigravity compaction stdout not piped".to_string())
            })?;
            // The guard guarantees the process group is killed and reaped and the
            // sandbox policy file removed on every path, including a panic.
            let mut guard = ServeProcessGuard::new(child, policy_path);

            let probe =
                std::sync::Arc::new(std::sync::Mutex::new(AntigravityCompactProbe::default()));
            let reader_probe = std::sync::Arc::clone(&probe);
            deliver_input_after(std::sync::Arc::clone(&input), COMPACTION_READY_LIMIT);
            let reader = std::thread::spawn(move || {
                read_antigravity_compact_stream(stdout, input, reader_probe)
            });

            match antigravity_compact_await(&mut guard, &probe, reader).await {
                Ok(()) => {
                    return Ok(Compaction::Done {
                        tokens_before: None,
                        tokens_after: None,
                    });
                }
                Err(CompactError::NotConfirmed { text }) => {
                    // A clean end that answered `/compact` as a text prompt: the
                    // engine had not finished loading its commands. Retry it.
                    if attempt + 1 < COMPACTION_ATTEMPTS {
                        tokio::time::sleep(COMPACTION_RETRY_PAUSE).await;
                        continue;
                    }
                    return Err(EngineError::Internal(format!(
                        "job '{run_id}' did not compact after {COMPACTION_ATTEMPTS} attempts: {text}"
                    )));
                }
                Err(e) => return Err(antigravity_compact_error(&run_id, e)),
            }
        }
        Err(EngineError::Internal(format!(
            "job '{run_id}' did not compact"
        )))
    }

    /// Builds the launch plan for a `/compact` job resume: exactly the launch a
    /// retry turn uses — the same headless antigravity argv and environment
    /// (sign-in key, model, sandbox, worktree) — with only the prompt replaced
    /// by `/compact[/ <instructions>]`. The compaction child must authenticate
    /// and run the same model as the job it resumes, so delegating to
    /// [`Engine::job_command`] (the single builder of a retry turn) is what
    /// makes the compaction faithful to a real retry. Antigravity does not
    /// confirm whether compaction instructions were honoured, which the
    /// capability table reports.
    fn compact_job_plan(
        &self,
        meta: &JobMetadata,
        conversation_id: &ContextId,
        instructions: Option<&str>,
    ) -> Result<LaunchPlan, EngineError> {
        let prompt = match instructions {
            Some(text) if !text.trim().is_empty() => format!("/compact {}", text.trim()),
            _ => "/compact".to_string(),
        };
        self.job_command(
            meta,
            TurnInput::Resume {
                prompt: &prompt,
                conversation: Some(conversation_id),
                live: false,
                synthetic: false,
            },
        )
    }

    /// `/compact` for a session: deliver `/compact[/ <instructions>]` into the
    /// live antigravity session over the same delivery path the session
    /// messages use, then confirm by a NEW checkpoint line (`type=CHECKPOINT`,
    /// `source=SYSTEM`, `state=DONE`) appearing in the session transcript
    /// behind the position recorded before the send. Without a session
    /// conversation there is nothing to compact; a session that cannot take
    /// input now (mid-turn, paused or stopped) answers a conflict through the
    /// delivery outcome; no new checkpoint within the limit is a failure.
    async fn compact_session(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        let adapter = self.adapter("session.compact")?;
        let state_home =
            crate::core::antigravity_home::session_state_home(&self.config.state_root, &run.id);
        let (Some(conv_id), _) = resolve_antigravity_resume_id(&state_home, &run.workdir) else {
            return Ok(Compaction::NothingToCompact);
        };
        let Some(transcript) = antigravity_transcript_path(&state_home, &conv_id) else {
            return Ok(Compaction::NothingToCompact);
        };

        let input = match instructions {
            Some(text) if !text.trim().is_empty() => format!("/compact {}", text.trim()),
            _ => "/compact".to_string(),
        };

        // Only a checkpoint line the `/compact` produces — strictly behind the
        // last line already present — confirms, so an earlier compaction (or a
        // historical checkpoint) never counts.
        let initial_lines = count_transcript_lines(&transcript);
        // Deliver `/compact` into the live session. A session that cannot take
        // input now answers a conflict/not-ready outcome here.
        adapter.send_message(&run.id, &input)?;

        let deadline = std::time::Instant::now() + COMPACTION_LIMIT;
        let mut last = String::new();
        loop {
            if let Some(lines) = read_transcript_lines(&transcript) {
                for line in lines.iter().skip(initial_lines) {
                    if let Some(ok) = is_checkpoint_line(line) {
                        if ok {
                            return Ok(Compaction::Done {
                                tokens_before: None,
                                tokens_after: None,
                            });
                        }
                    } else {
                        last = line.clone();
                    }
                }
            }
            if std::time::Instant::now() >= deadline {
                break;
            }
            tokio::time::sleep(std::time::Duration::from_millis(100)).await;
        }
        let tail = antigravity_compact_tail(&last);
        Err(EngineError::Internal(format!(
            "session '{}' did not compact: no new checkpoint was seen after the /compact. Last transcript line: {tail}",
            run.id
        )))
    }
}

/// Resolves the antigravity session transcript path for a conversation id:
/// `<home>/.gemini/antigravity-cli/brain/<conv_id>/.system_generated/logs/transcript.jsonl`.
/// `conv_id` is validated as a single path component so a caller-supplied id
/// can never escape the brain directory. Kept here (not in `core::a2a`, which
/// is feature-gated) so session compaction works in every build.
fn antigravity_transcript_path(home: &Path, conv_id: &str) -> Option<PathBuf> {
    let trimmed = conv_id.trim();
    if trimmed.is_empty()
        || trimmed.contains('/')
        || trimmed.contains('\\')
        || trimmed.contains("..")
    {
        return None;
    }
    Some(
        home.join(".gemini")
            .join("antigravity-cli")
            .join("brain")
            .join(trimmed)
            .join(".system_generated")
            .join("logs")
            .join("transcript.jsonl"),
    )
}

/// Counts the lines of a transcript file, used as the pre-send cursor.
fn count_transcript_lines(path: &Path) -> usize {
    read_transcript_lines(path)
        .map(|lines| lines.len())
        .unwrap_or(0)
}

/// Reads the non-empty lines of a transcript file, or `None` when it cannot
/// (absent file, unreadable, etc.).
fn read_transcript_lines(path: &Path) -> Option<Vec<String>> {
    let content = std::fs::read_to_string(path).ok()?;
    Some(
        content
            .lines()
            .map(str::trim)
            .filter(|l| !l.is_empty())
            .map(str::to_string)
            .collect(),
    )
}

/// Recognises a compaction checkpoint line (`type=CHECKPOINT`,
/// `source=SYSTEM`, `state=DONE`) as emitted by an antigravity session that
/// processed `/compact`. Non-checkpoint lines answer `Some(false)`; lines that
/// cannot be parsed answer `None`.
fn is_checkpoint_line(line: &str) -> Option<bool> {
    if !line.starts_with('{') {
        return Some(false);
    }
    let v = serde_json::from_str::<serde_json::Value>(line).ok()?;
    let ty = v.get("type").and_then(|t| t.as_str());
    let source = v.get("source").and_then(|t| t.as_str());
    let status = v.get("status").and_then(|t| t.as_str());
    Some(ty == Some("CHECKPOINT") && source == Some("SYSTEM") && status == Some("DONE"))
}

#[async_trait]
impl Engine for AntigravityEngine {
    fn id(&self) -> String {
        ANTIGRAVITY_ENGINE_ID.to_string()
    }

    async fn start_job(
        &self,
        spec: JobSpec,
        ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        // The antigravity job launch needs the fully-built `JobMetadata` row (worktree,
        // branch, prompt, hindsight, ...) that the job command layer
        // (`commands::start`) constructs before launching; the row is not
        // derivable from the trait's `JobSpec` (a superset lives in the state
        // store). Until E5 makes the row build engine-independent, today's
        // `/api/v1/jobs` endpoint drives the engine's sync driver
        // (`AntigravityEngine::launch`) through `commands::start` and never reaches
        // this async seam. It therefore answers `Internal` (never 501): this
        // is a "not wired yet" state, not a gap in the engine's capabilities.
        let _ = (spec, ctx);
        Err(EngineError::Internal(
            "antigravity start_job is driven by the job command layer (built JobMetadata row)"
                .to_string(),
        ))
    }

    async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
        // Same wiring note as `start_job`: `commands::retry` drives the resume
        // path through the engine's sync driver; this async seam becomes
        // reachable when the endpoint layer routes through the trait (E5).
        let _ = (run, prompt);
        Err(EngineError::Internal(
            "antigravity resume_job is driven by the job command layer (built JobMetadata row)"
                .to_string(),
        ))
    }

    async fn job_status(&self, run: &Run) -> Result<RunStatus, EngineError> {
        let meta = JobMetadata::load(&self.config.state_root, &run.id)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        Ok(self.classify(&meta).into())
    }

    fn is_idle(&self, run: &Run) -> Result<bool, EngineError> {
        // A finished job is idle (the next turn can be started with the
        // message); a RUNNING job is idle only while a live stdin channel can
        // carry the framed message (§7.14). Mirrors the worker sink's
        // `idle_turn_available`.
        let meta = JobMetadata::load(&self.config.state_root, &run.id)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        if compute_status(&meta, &self.config.state_root) != JobStatus::Running {
            return Ok(true);
        }
        Ok(self.config.a2a_live_stdin && crate::core::a2a_live::lookup(&run.id).is_some())
    }

    async fn idle_turn(&self, run: &Run, _joined: &str) -> Result<(), EngineError> {
        // The `idle_turn` step of §7.14: the queued message starts the run's
        // NEXT turn. An antigravity stdin line is always a request of the
        // user, so the idle wake is ONE fixed, content-free line
        // (`WAKE_LINE`); the framed message itself follows as a system
        // message through the PreInvocation hook of the woken turn (which
        // claims and acknowledges it). A RUNNING live-channel job gets the
        // wake line over the pipe; a finished job is resumed with it. Never
        // kills.
        let wake = crate::core::a2a_live::WAKE_LINE;
        let meta = JobMetadata::load(&self.config.state_root, &run.id)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        if compute_status(&meta, &self.config.state_root) == JobStatus::Running {
            if !self.config.a2a_live_stdin {
                return Err(EngineError::unsupported(self.id(), "a2a.inject.idle_turn"));
            }
            if let Some(channel) = crate::core::a2a_live::lookup(&run.id) {
                if channel.is_alive_for(meta.pid, meta.pid_start_time) {
                    if channel.deliver_line(wake, false).is_ok() {
                        channel.touch();
                        return Ok(());
                    }
                    crate::core::a2a_live::close_for(&run.id);
                }
            }
            return Err(EngineError::Internal(
                "no live stdin channel for the RUNNING job".to_string(),
            ));
        }
        // A finished job is resumed with the wake line as the follow-up turn.
        // The resume goes through `commands::retry` with a follow-up prompt,
        // which continues the SAME conversation (conversation_id) with the new
        // turn; it never marks the job user-killed or failed. (A RUNNING job
        // was already handled above; the worker's `resume_with` additionally
        // stops the running attempt, but the `idle_turn` step never needs to
        // kill -- the live-channel path is the only RUNNING case.)
        let args = crate::core::args::RetryArgs {
            model: None,
            job_id: run.id.clone(),
            prompt: Some(wake.to_string()),
            ..Default::default()
        };
        crate::core::commands::retry::run(&self.config, &args).map_err(|e| {
            EngineError::Internal(format!("failed to resume job '{}': {e}", run.id))
        })?;
        Ok(())
    }

    async fn start_session(
        &self,
        spec: SessionSpec,
        ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        // antigravity has no session mode; sessions (E5) run on the claude engine.
        let _ = (spec, ctx);
        Err(EngineError::unsupported(self.id(), "session.start"))
    }

    async fn send_message(&self, run: &Run, text: &str) -> Result<MessageDelivery, EngineError> {
        // antigravity has no live message channel (sessions run on the claude
        // engine); the E4 layer queues for the next turn boundary.
        let _ = (run, text);
        Err(EngineError::unsupported(self.id(), "session.message"))
    }

    async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
        let _ = (run, restart);
        Err(EngineError::unsupported(self.id(), "session.stop"))
    }

    fn supports_live_stdin(&self) -> bool {
        true
    }

    fn supports_remote_control(&self) -> bool {
        true
    }

    fn new_remote_control_observer(
        &self,
        session: &crate::orchestrate::config::SessionConfig,
        _pid: i32,
    ) -> Option<Box<dyn crate::engine::RemoteControlObserver>> {
        if session.remote_control.unwrap_or(true) {
            Some(Box::new(AntigravityRemoteControlObserver {
                detector: crate::orchestrate::remote_control::RemoteControlDetector::new(
                    session.remote_name.clone(),
                ),
            }))
        } else {
            None
        }
    }

    async fn compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        // antigravity consolidation is native: a job compacts by running the
        // `/compact` slash command as a retry turn; a session by delivering
        // `/compact` into the live PTY and confirming a new checkpoint line.
        match run.kind {
            RunKind::Job => self.compact_job(run, instructions).await,
            RunKind::Session => self.compact_session(run, instructions).await,
        }
    }

    fn job_command(
        &self,
        job: &JobMetadata,
        turn: TurnInput<'_>,
    ) -> Result<LaunchPlan, EngineError> {
        let mut args: Vec<String> = vec![
            "--dangerously-skip-permissions".to_string(),
            "--mode".to_string(),
            job.mode.clone(),
            "--output-format".to_string(),
            "stream-json".to_string(),
        ];

        // The prompt never travels on the command line: it is written to the
        // child's stdin as the first NDJSON user envelope (the SAME framing the
        // live A2A path uses, so argv is identical for live and non-live jobs
        // and the prompt is invisible in the process list). antigravity therefore
        // always takes an empty `--print ""` placeholder plus
        // `--input-format stream-json`; the runner keeps stdin open for live
        // jobs and writes the framed first line (then EOF) for non-live ones.
        let (prompt, conversation) = match turn {
            TurnInput::Start { prompt, .. } => (prompt, None),
            TurnInput::Resume {
                prompt,
                conversation,
                ..
            } => (prompt, conversation),
        };

        if let Some(conv_id) = conversation {
            args.push("--conversation".to_string());
            args.push(conv_id.to_string());
        } else if matches!(turn, TurnInput::Resume { .. }) {
            args.push("--continue".to_string());
        }

        let stdin = if prompt.is_empty() {
            StdinMode::Null
        } else {
            args.push("--print".to_string());
            args.push("".to_string());
            args.push("--input-format".to_string());
            args.push("stream-json".to_string());
            StdinMode::Pipe {
                first_line: Some(crate::core::a2a_live::frame_user_line(prompt)),
            }
        };

        if let Some(m) = &job.model {
            args.push("--model".to_string());
            args.push(m.clone());
        }

        if let Some(e) = &job.effort {
            args.push("--effort".to_string());
            args.push(e.clone());
        }

        if job.sandbox {
            args.push("--sandbox".to_string());
        }

        args.push("--add-dir".to_string());
        args.push(job.worktree_path.to_string_lossy().to_string());

        for dir in &job.add_dirs {
            args.push("--add-dir".to_string());
            args.push(dir.to_string_lossy().to_string());
        }

        if let Some(timeout) = &job.print_timeout {
            args.push("--print-timeout".to_string());
            args.push(timeout.clone());
        }

        let mut env: Vec<(String, String)> = Vec::new();
        if let Some(key) = read_antigravity_api_key(&self.config.home) {
            env.push(("GEMINI_API_KEY".to_string(), key));
        }
        // The live compaction settings (the threshold override) apply from
        // this launch.
        env.extend(live_compaction_env());

        Ok(LaunchPlan {
            program: self.config.antigravity_path.clone(),
            args,
            env,
            stdin,
            pty: false,
        })
    }

    fn session_command(
        &self,
        session: &SessionDef,
        resume: ResumeMode,
    ) -> Result<LaunchPlan, EngineError> {
        let resume_conv_id = session
            .env
            .get(ANTIGRAVITY_CONVERSATION_ID_ENV)
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty());

        let mut env: Vec<(String, String)> = session
            .env
            .iter()
            .filter(|(k, _)| k.as_str() != ANTIGRAVITY_CONVERSATION_ID_ENV)
            .map(|(k, v)| (k.clone(), v.clone()))
            .collect();

        let use_interactive = crate::server::attach::antigravity_interactive_enabled()
            && crate::server::attach::probe_antigravity_interactive(&session.antigravity_binary);

        let mut args = if use_interactive {
            if !env.iter().any(|(k, _)| k == "TERM") {
                env.push(("TERM".to_string(), "xterm-256color".to_string()));
            }
            let mut a = vec![
                "--dangerously-skip-permissions".to_string(),
                "--mode".to_string(),
                "accept-edits".to_string(),
                "--add-dir".to_string(),
                session.workdir.to_string_lossy().to_string(),
            ];
            // Per-session remote control (on by default; `false` opts out).
            if session.remote_control.unwrap_or(true) {
                a.push("--remote-control".to_string());
            }
            match (resume, resume_conv_id) {
                (ResumeMode::Resume, Some(conv_id)) => {
                    a.push("--conversation".to_string());
                    a.push(conv_id);
                }
                _ => {
                    a.push("--prompt-interactive".to_string());
                    a.push(format!("Session '{}' ready.", session.name));
                }
            }
            a
        } else {
            let mut a = vec![
                "--dangerously-skip-permissions".to_string(),
                "--mode".to_string(),
                "accept-edits".to_string(),
                "--output-format".to_string(),
                "stream-json".to_string(),
                "--print".to_string(),
                "".to_string(),
                "--input-format".to_string(),
                "stream-json".to_string(),
                "--add-dir".to_string(),
                session.workdir.to_string_lossy().to_string(),
            ];
            if matches!(resume, ResumeMode::Resume) {
                if let Some(conv_id) = resume_conv_id {
                    a.push("--conversation".to_string());
                    a.push(conv_id);
                }
            }
            a
        };

        if let Some(model) = session.model.as_deref().filter(|m| !m.is_empty()) {
            args.push("--model".to_string());
            args.push(model.to_string());
        }

        // The live compaction settings join the session env; an explicitly
        // set session variable always wins (no duplicate keys).
        for (k, v) in live_compaction_env() {
            if !env.iter().any(|(ek, _)| ek == &k) {
                env.push((k, v));
            }
        }
        env.sort_by(|a, b| a.0.cmp(&b.0));

        Ok(LaunchPlan {
            program: session.antigravity_binary.clone(),
            args,
            env,
            stdin: StdinMode::Null,
            pty: true,
        })
    }

    fn classify_exit(&self, exit: ExitInfo, log_tail: &[u8]) -> JobStatus {
        let log = String::from_utf8_lossy(log_tail);
        crate::core::job::determine_status_from_signals(exit.code, &log)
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

    fn list_models(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<(String, String)>, EngineError> {
        crate::core::commands::models::list_antigravity_models(config)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    fn supports_auth(&self) -> bool {
        true
    }

    fn auth_status(&self, config: &Config) -> Result<bool, EngineError> {
        if read_antigravity_api_key(&config.home).is_some() {
            return Ok(true);
        }
        if !crate::core::auth::credentials_valid(&config.home) {
            return Ok(false);
        }
        if config.antigravity_path.exists() {
            match crate::core::commands::models::run_antigravity_models(config) {
                Ok((stdout, stderr)) => {
                    let combined = format!("{stdout}\n{stderr}");
                    if crate::core::commands::models::is_signed_out_text(&combined) {
                        return Ok(false);
                    }
                    return Ok(true);
                }
                Err(e) => {
                    let msg = e.to_string();
                    if crate::core::commands::models::is_signed_out_text(&msg) {
                        return Ok(false);
                    }
                    if let Some(last) =
                        crate::core::commands::models::antigravity_last_known_signed_in(
                            &config.antigravity_path,
                            &config.home,
                        )
                    {
                        return Ok(last);
                    }
                    // Valid credentials exist and nothing is known yet; the
                    // error is surfaced in models_probe.
                    return Ok(true);
                }
            }
        }
        Ok(true)
    }

    fn auth_start(
        &self,
        config: &Config,
        _provider: Option<&str>,
        _method: Option<&str>,
    ) -> Result<crate::core::auth::AuthStart, EngineError> {
        self.auth.start(config).map_err(map_auth_err)
    }

    fn auth_submit_code(
        &self,
        config: &Config,
        code: &str,
    ) -> Result<crate::core::auth::AuthResult, EngineError> {
        let res = self.auth.submit_code(code).map_err(map_auth_err)?;
        crate::core::antigravity_home::hand_out_sign_in_to_sessions(
            &config.home,
            &config.state_root,
        );
        crate::core::commands::models::invalidate_antigravity_models_cache();
        Ok(res)
    }

    fn auth_cancel(&self, _config: &Config) -> Result<(), EngineError> {
        self.auth.cancel().map_err(map_auth_err)
    }

    fn auth_providers_status(
        &self,
        config: &Config,
    ) -> Result<Vec<crate::core::auth::AuthProviderStatus>, EngineError> {
        if read_antigravity_api_key(&config.home).is_some() {
            return Ok(vec![crate::core::auth::AuthProviderStatus {
                id: "google".to_string(),
                authenticated: true,
                auth_type: Some("api".to_string()),
            }]);
        }
        let oauth_ok = self.auth_status(config).unwrap_or(false);
        Ok(vec![crate::core::auth::AuthProviderStatus {
            id: "google".to_string(),
            authenticated: oauth_ok,
            auth_type: oauth_ok.then(|| "oauth".to_string()),
        }])
    }

    fn auth_methods(
        &self,
        config: &Config,
    ) -> Result<crate::core::auth::AuthMethodsResponse, EngineError> {
        let status = self.auth_providers_status(config)?;
        let st = status.into_iter().next();
        Ok(crate::core::auth::AuthMethodsResponse {
            engine: "antigravity".to_string(),
            providers: vec![crate::core::auth::AuthProvider {
                id: "google".to_string(),
                name: "Google".to_string(),
                configured: st.as_ref().is_some_and(|s| s.authenticated),
                auth_type: st.and_then(|s| s.auth_type),
                methods: vec![
                    crate::core::auth::AuthMethod {
                        id: "oauth".to_string(),
                        label: "OAuth (Google)".to_string(),
                        method_type: "oauth_code".to_string(),
                        fields: Vec::new(),
                    },
                    crate::core::auth::AuthMethod {
                        id: "api".to_string(),
                        label: "API Key".to_string(),
                        method_type: "api".to_string(),
                        fields: vec![crate::core::auth::AuthField {
                            name: "api_key".to_string(),
                            label: "Gemini API Key".to_string(),
                            secret: true,
                        }],
                    },
                ],
            }],
        })
    }

    fn auth_set_credentials(
        &self,
        config: &Config,
        provider: &str,
        _method: Option<&str>,
        api_key: &str,
    ) -> Result<(), EngineError> {
        let provider = provider.trim();
        if !provider.is_empty() && provider != "google" {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid(
                    "invalid_input",
                    format!(
                        "unsupported provider '{provider}' for antigravity (expected 'google')"
                    ),
                ),
            ));
        }
        let api_key = api_key.trim();
        if api_key.is_empty() {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid("invalid_input", "api_key is required"),
            ));
        }
        let home = &config.home;
        write_antigravity_api_key(home, api_key)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        crate::core::commands::models::invalidate_antigravity_models_cache();
        Ok(())
    }

    fn auth_delete_credentials(&self, config: &Config, provider: &str) -> Result<(), EngineError> {
        let provider = provider.trim();
        if !provider.is_empty() && provider != "google" {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid(
                    "invalid_input",
                    format!(
                        "unsupported provider '{provider}' for antigravity (expected 'google')"
                    ),
                ),
            ));
        }
        let home = &config.home;
        let _ = delete_antigravity_api_key(home);
        for rel in crate::core::run_home::ANTIGRAVITY_SIGN_IN
            .iter()
            .chain([&crate::core::run_home::ANTIGRAVITY_UNIFIED_MARKER])
        {
            let _ = crate::core::auth::remove_secret_file(&home.join(rel));
        }
        let removed =
            crate::core::antigravity_home::remove_sign_in_from_sessions(&config.state_root);
        crate::core::commands::models::invalidate_antigravity_models_cache();
        removed.map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    fn refresh_quota(
        &self,
        config: &Config,
        conn: &rusqlite::Connection,
        account_key: &str,
    ) -> Result<Vec<crate::core::quota::model::QuotaSnapshot>, EngineError> {
        let now = chrono::Utc::now();
        // Configured budgets are enforced locally from the usage ledger; the
        // native provider probe would otherwise shadow them.
        if let Some(snap) = crate::core::quota::providers::ledger::ledger_snapshot_if_budgeted(
            conn,
            "antigravity",
            account_key,
            &config.quota.budgets,
            now,
        ) {
            return Ok(vec![snap]);
        }
        crate::core::quota::providers::antigravity::refresh_antigravity(config, account_key)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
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
        let ev = obj.get("event").and_then(|v| v.as_str()).unwrap_or("");
        let entry = match ev {
            "init" => LogEntry::new(LogPlane::Data, LogKind::Status, LogLevel::Debug, ev, job_id)
                .with_ts(ts),
            "step_update" => {
                let step = obj.get("step_update").unwrap_or(&val);
                let field = |name: &str| step.get(name).and_then(|v| v.as_str());
                let step_type = field("step_type").unwrap_or("");
                let step_id = step
                    .get("step_index")
                    .map(|index| format!("{}/{index}", field("conversation_id").unwrap_or("")));
                match (step_type, field("text_delta")) {
                    ("tool", _) => {
                        let info = step.get("tool_info");
                        let input = info.and_then(|i| i.get("parameters")).cloned();
                        let state = field("state").unwrap_or("ACTIVE");
                        let level = if state == "ERROR" {
                            LogLevel::Error
                        } else {
                            LogLevel::Info
                        };
                        let (kind, text) = if state == "ACTIVE" {
                            (LogKind::ToolCall, input.as_ref().map(value_text))
                        } else {
                            let output = info.and_then(|i| i.get("output"));
                            (LogKind::ToolResult, output.map(value_text))
                        };
                        let text = text.unwrap_or_default();
                        LogEntry::new(LogPlane::Data, kind, level, text, job_id)
                            .with_tool(field("tool_name").map(ToString::to_string))
                            .with_status(Some(state.to_ascii_lowercase()))
                            .with_input(input)
                    }
                    ("agent_response" | "", Some(text)) => LogEntry::new(
                        LogPlane::Data,
                        LogKind::Assistant,
                        LogLevel::Info,
                        text,
                        job_id,
                    ),
                    // Usage counters and internal steps carry nothing to read.
                    _ => LogEntry::new(
                        LogPlane::Data,
                        LogKind::Status,
                        LogLevel::Debug,
                        step_type,
                        job_id,
                    ),
                }
                .with_ts(ts)
                .with_step(step_id)
            }
            "result" => {
                let result = obj.get("result").unwrap_or(&val);
                let field = |name: &str| result.get(name).and_then(|v| v.as_str());
                let status = field("status").unwrap_or("SUCCESS");
                let ok = status.eq_ignore_ascii_case("SUCCESS")
                    || status.eq_ignore_ascii_case("OK")
                    || status.eq_ignore_ascii_case("DONE");
                let text = if ok {
                    field("response").unwrap_or(trimmed).to_string()
                } else {
                    "Run ended with an error".to_string()
                };
                let (plane, kind, level) = if ok {
                    (LogPlane::Data, LogKind::Final, LogLevel::Info)
                } else if has_quota_marker(trimmed) {
                    (LogPlane::Control, LogKind::Quota, LogLevel::Error)
                } else {
                    (LogPlane::Control, LogKind::ProviderError, LogLevel::Error)
                };
                LogEntry::new(plane, kind, level, text, job_id)
                    .with_ts(ts)
                    .with_status(Some(status.to_string()))
            }
            "" => {
                // Legacy top-level `status` field
                if let Some(status) = obj.get("status").and_then(|v| v.as_str()) {
                    let ok = status.eq_ignore_ascii_case("SUCCESS")
                        || status.eq_ignore_ascii_case("OK")
                        || status.eq_ignore_ascii_case("DONE");
                    if ok {
                        return vec![LogEntry::new(
                            LogPlane::Data,
                            LogKind::Final,
                            LogLevel::Info,
                            trimmed,
                            job_id,
                        )
                        .with_ts(ts)
                        .with_status(Some(status.to_string()))];
                    } else {
                        let kind = if has_quota_marker(trimmed) {
                            LogKind::Quota
                        } else {
                            LogKind::ProviderError
                        };
                        return vec![LogEntry::new(
                            LogPlane::Control,
                            kind,
                            LogLevel::Error,
                            "Run ended with an error",
                            job_id,
                        )
                        .with_ts(ts)
                        .with_status(Some(status.to_string()))];
                    }
                }
                LogEntry::unrecognized_event(None, job_id).with_ts(ts)
            }
            _ => LogEntry::unrecognized_event(Some(ev), job_id).with_ts(ts),
        };
        vec![entry]
    }

    fn capabilities(&self) -> CapabilityTable {
        // The antigravity job endpoints are native; the control surface the E4
        // emulation layer fronts (interrupt via kill, the session surface for
        // E5 cross-use, mid-run messages) is reported emulated from the start;
        // permissions are unsupported-by-design (headless auto-approve) -- a
        // documented gap, never a 501.
        let native: &[crate::engine::capability::CapEndpointKey] = &[
            "job.start",
            "job.status",
            "job.list",
            "job.kill",
            "job.retry",
            "job.events",
            "job.result",
            "workspace.*",
            // Design §7.14: the harness puts queued A2A messages into
            // the model's context (the mcp-a2a tool_result channel); the
            // supported channels are listed in `inject_channels`.
            "a2a.inject",
            // Antigravity compaction is native (the `/compact` slash command over
            // the retry turn), so both job.compact and session.compact are native.
            "compact",
        ];
        let emulated: &[crate::engine::capability::CapEndpointKey] = &[
            "interrupt",
            "pause",
            "fork",
            "revert",
            "todo",
            "session.start",
            "session.stop",
            "session.restart",
            "session.log",
            "session.message",
            "a2a.send_message",
        ];
        // `Emulated` wins over `Native` in the builder (see capability.rs), so
        // the declared sets mirror the E1 no-op fixture exactly.
        let _ = Capability::Emulated;
        CapabilityTable::builder(ANTIGRAVITY_ENGINE_ID)
            .native(native)
            .emulated(emulated)
            .build()
    }

    fn display_name(&self) -> &str {
        "antigravity"
    }

    fn normalize_prompt(&self, prompt: &str, job_id: &str, retry_count: u32) -> String {
        crate::core::antigravity_conversations::normalize_ref_prompt(prompt, job_id, retry_count)
    }

    fn extract_usage(&self, log: &str) -> Option<crate::engine::JobUsage> {
        crate::core::job::extract_antigravity_usage(log)
    }

    fn extract_todos(&self, log: &str) -> Vec<crate::engine::run::TodoItem> {
        let mut latest: Vec<crate::engine::run::TodoItem> = Vec::new();
        for line in log.lines() {
            let trimmed = line.trim();
            if trimmed.is_empty() || !trimmed.starts_with('{') {
                continue;
            }
            let Ok(value) = serde_json::from_str::<serde_json::Value>(trimmed) else {
                continue;
            };
            if value.get("event").and_then(|e| e.as_str()) != Some("step_update") {
                continue;
            }
            let Some(step) = value.get("step_update") else {
                continue;
            };
            if step.get("step_type").and_then(|s| s.as_str()) != Some("tool") {
                continue;
            }
            let Some(tool_info) = step.get("tool_info") else {
                continue;
            };
            let Some(params) = tool_info.get("parameters") else {
                continue;
            };
            let Some(todos) = params.get("todos").and_then(|t| t.as_array()) else {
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
            if !parsed.is_empty() {
                latest = parsed;
            }
        }
        latest
    }

    fn configured_program(&self, config: &crate::core::config::Config) -> PathBuf {
        config.antigravity_path.clone()
    }

    fn prepare_home(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        accept_terms: bool,
        terms: Option<&crate::engine::setup::EngineTerms>,
    ) -> Result<crate::engine::setup::EngineSetupOutcome, String> {
        crate::engine::setup::prepare_antigravity_home(home, workdir, accept_terms, terms)
    }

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

    fn materialize_instructions(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        global_text: Option<(PathBuf, String)>,
        per_session_text: Option<(PathBuf, String)>,
        log: &mut Vec<String>,
    ) -> bool {
        // On-demand home preparation: this worker may not run antigravity as its
        // default engine (in which case the startup prep was skipped), so ensure
        // the antigravity home (~/.gemini/config) and any sourced MCP config are
        // in place before the run reads them. Idempotent and best-effort, exactly
        // like the startup path.
        if let Err(e) = crate::worker::antigravity_home::prepare_antigravity_home(
            home,
            self.config.antigravity_mcp_source.as_deref(),
        ) {
            log.push(format!("ERROR: antigravity home setup: {e} (continuing)"));
        }
        crate::core::instructions::materialize_antigravity(
            home,
            workdir,
            global_text,
            per_session_text,
            log,
        )
    }
}

pub(crate) fn antigravity_api_key_path(home: &std::path::Path) -> std::path::PathBuf {
    home.join(".gemini").join("api-key")
}

pub(crate) fn read_antigravity_api_key(home: &std::path::Path) -> Option<String> {
    crate::core::auth::read_trimmed_secret_file(&antigravity_api_key_path(home))
}

pub(crate) fn write_antigravity_api_key(
    home: &std::path::Path,
    api_key: &str,
) -> anyhow::Result<()> {
    crate::core::auth::write_secret_file_0600(
        &antigravity_api_key_path(home),
        format!("{}\n", api_key.trim()).as_bytes(),
    )
}

pub(crate) fn delete_antigravity_api_key(home: &std::path::Path) -> anyhow::Result<bool> {
    crate::core::auth::remove_secret_file(&antigravity_api_key_path(home))
}

/// The Antigravity remote-control observer: reads the engine's own banner
/// lines from the session's terminal output (the Antigravity engine reports
/// its remote control in the PTY).
pub(crate) struct AntigravityRemoteControlObserver {
    detector: crate::orchestrate::remote_control::RemoteControlDetector,
}

impl crate::engine::RemoteControlObserver for AntigravityRemoteControlObserver {
    fn feed(
        &mut self,
        chunk: &[u8],
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        self.detector.feed(chunk)
    }

    fn poll(
        &mut self,
        _switch_active: bool,
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        // Antigravity reports in the terminal; there is no file to poll.
        None
    }

    fn set_screen_size(&mut self, rows: u16, cols: u16) {
        self.detector.resize(rows, cols);
    }

    fn current(&self) -> crate::orchestrate::remote_control::SessionRemoteControlStatus {
        self.detector.current()
    }

    fn url(&self) -> Option<&str> {
        self.detector.url()
    }

    fn switch_command(&self, target_on: bool) -> Option<String> {
        Some(if target_on {
            "/remote-control on".to_string()
        } else {
            "/remote-control off".to_string()
        })
    }

    fn redact(&self, line: &str) -> String {
        self.detector.redact(line)
    }
}

/// The compaction environment for an Antigravity launch, from the live
/// compaction settings: `AGY_CLI_AUTO_COMPACT_OVERRIDE` carries the token
/// threshold. The engine exposes no other compaction knobs, so auto, keep
/// tokens, model and instructions have no engine-level mapping here. An unset
/// threshold produces no variable (the engine default applies).
pub(crate) fn compaction_env(c: &crate::core::config::CompactionConfig) -> Vec<(String, String)> {
    match c.threshold_tokens {
        Some(tokens) => vec![(
            "AGY_CLI_AUTO_COMPACT_OVERRIDE".to_string(),
            tokens.to_string(),
        )],
        None => Vec::new(),
    }
}

/// The compaction environment for the next Antigravity launch: the live
/// settings, re-read on every launch so an operator update applies from the
/// next start.
pub(crate) fn live_compaction_env() -> Vec<(String, String)> {
    compaction_env(&crate::core::config::live_compaction().current())
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::Utc;
    use std::fs;
    #[cfg(feature = "test-hooks")]
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;
    use tempfile::tempdir;

    #[test]
    fn compaction_env_passes_the_sandbox_filter() {
        let c = crate::core::config::CompactionConfig {
            auto: false,
            threshold_tokens: Some(8000),
            ..Default::default()
        };
        let policy = crate::sandbox::SandboxPolicy::default();
        for (name, _) in compaction_env(&c) {
            assert!(
                policy.is_env_allowed(&name, "value"),
                "{name} must reach the engine"
            );
        }
    }

    #[test]
    fn compaction_env_maps_only_the_threshold_override() {
        use crate::core::config::CompactionConfig;

        // No threshold: no variable (the engine default applies).
        assert!(compaction_env(&CompactionConfig::default()).is_empty());

        // The threshold renders AGY_CLI_AUTO_COMPACT_OVERRIDE and nothing else
        // (auto, keep tokens, model and instructions have no engine mapping).
        let c = CompactionConfig {
            auto: false,
            threshold_tokens: Some(8000),
            keep_tokens: Some(2000),
            model: Some("gemini-3".to_string()),
            ..Default::default()
        };
        assert_eq!(
            compaction_env(&c),
            vec![(
                "AGY_CLI_AUTO_COMPACT_OVERRIDE".to_string(),
                "8000".to_string()
            )]
        );
    }

    /// A minimal job row for launch/classify tests (mirrors `runner.rs`'s
    /// test meta shape).
    fn test_meta(job_id: &str, worktree: &std::path::Path) -> JobMetadata {
        JobMetadata {
            job_id: job_id.to_string(),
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
            worktree_path: worktree.to_path_buf(),
            branch: format!("job/{job_id}"),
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
    fn job_status_maps_taxonomy_to_run_status() {
        // The mapping from the antigravity `JobStatus` taxonomy to the engine
        // `RunStatus` is total and keeps the 137/143-relevant Killed distinct.
        let cases: [(JobStatus, RunStatus); 7] = [
            (JobStatus::Running, RunStatus::Running),
            (JobStatus::Done, RunStatus::Done),
            (JobStatus::Failed, RunStatus::Failed),
            (JobStatus::Killed, RunStatus::Killed),
            (JobStatus::SelfTerminated, RunStatus::Done),
            (JobStatus::Incomplete, RunStatus::Failed),
            (JobStatus::QuotaExhausted, RunStatus::Failed),
        ];
        for (job, run) in cases {
            let mapped: RunStatus = job.into();
            assert_eq!(mapped, run);
        }
    }

    #[test]
    fn capabilities_report_native_job_endpoints() {
        // The antigravity engine's own capability table: job endpoints native, pause native
        // (SPEC §3.5), a2a.send_message native, the E4 control surface emulated,
        // permissions unsupported (never a 501).
        let engine = AntigravityEngine::new(Arc::new(Config::default()));
        let table = engine.capabilities();
        assert_eq!(table.engine, "antigravity");
        assert_eq!(table.capability("job.start"), Some(Capability::Native));
        assert_eq!(table.capability("job.kill"), Some(Capability::Native));
        assert_eq!(
            table.capability("session.start"),
            Some(Capability::Emulated)
        );
        assert_eq!(table.capability("interrupt"), Some(Capability::Emulated));
        assert_eq!(table.capability("pause"), Some(Capability::Emulated));
        assert_eq!(
            table.capability("permissions"),
            Some(Capability::Unsupported)
        );
        assert_eq!(table.capability("fork"), Some(Capability::Emulated));
        // Antigravity consolidation is native (the `/compact` slash command), so
        // job.compact and session.compact answer native, not the E4 emulation.
        assert_eq!(table.capability("compact"), Some(Capability::Native));
        assert_eq!(
            table.capability("a2a.send_message"),
            Some(Capability::Emulated)
        );
        assert_eq!(table.transport, None);
    }

    #[test]
    fn compact_job_plan_is_a_retry_turn_with_the_compact_prompt() {
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);
        let tmp = tempdir().unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let mut meta = test_meta("cpp1", &wt);
        meta.conversation_id = Some("conv-1".to_string());
        let plan = engine
            .compact_job_plan(
                &meta,
                &crate::engine::run::ContextId::from("conv-1"),
                Some("notes"),
            )
            .expect("compact plan");
        // The compaction resumes the exact conversation (`--conversation`) and
        // passes the model through, so `/compact` runs as a true retry turn.
        let joined = plan.args.join(" ");
        assert!(joined.contains("--conversation conv-1"), "args: {joined}");
        // The prompt never travels on argv; it is the piped first framed stdin
        // line, mirroring how a retry delivers its prompt.
        let line = match &plan.stdin {
            StdinMode::Pipe { first_line } => first_line.as_deref().unwrap_or(""),
            _ => "",
        };
        assert!(line.contains("/compact notes"), "stdin: {line}");
        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/antigravity"));
    }

    #[tokio::test]
    async fn compact_job_returns_conflict_when_the_job_is_running() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        fs::create_dir_all(&state_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let engine = AntigravityEngine::new(Arc::new(Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));
        let job_id = format!("cjr{}", std::process::id());
        let mut meta = test_meta(&job_id, &wt);
        meta.pid = Some(std::process::id()); // a live PID classifies running.
        meta.save(&state_root).unwrap();
        let mut run = Run::new(job_id.clone(), RunKind::Job, wt.to_path_buf());
        run.context_id = Some("conv-1".to_string());
        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(matches!(err, EngineError::Conflict(_)), "{err:?}");
    }

    #[tokio::test]
    async fn compact_job_nothing_to_compact_without_conversation() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        fs::create_dir_all(&state_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let engine = AntigravityEngine::new(Arc::new(Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));
        let job_id = format!("cjn{}", std::process::id());
        test_meta(&job_id, &wt).save(&state_root).unwrap();
        let run = Run::new(job_id.clone(), RunKind::Job, wt.to_path_buf());
        let outcome = engine.compact(&run, None).await.expect("compact");
        assert_eq!(outcome, Compaction::NothingToCompact);
    }

    #[tokio::test]
    async fn compact_session_without_supervisor_answers_unsupported() {
        let engine = AntigravityEngine::new(Arc::new(Config::default()));
        let run = Run::new("csu1", RunKind::Session, PathBuf::from("/w"));
        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(
            matches!(err, EngineError::Unsupported { endpoint, .. } if endpoint == "session.compact"),
            "{err:?}"
        );
    }

    #[test]
    fn compact_input_reaches_an_engine_that_reads_before_it_speaks() {
        let mut child = std::process::Command::new("sh")
            .arg("-c")
            .arg(r#"line=$(cat); printf '%s\n' '{"event":"init","init":{}}'; printf 'got %s' "$line""#)
            .stdin(std::process::Stdio::piped())
            .stdout(std::process::Stdio::piped())
            .spawn()
            .unwrap();
        let input: PendingInput = std::sync::Arc::new(std::sync::Mutex::new(
            child.stdin.take().zip(Some("/compact".to_string())),
        ));
        deliver_input_after(
            std::sync::Arc::clone(&input),
            std::time::Duration::from_millis(50),
        );
        let out = child.wait_with_output().unwrap();
        assert!(String::from_utf8_lossy(&out.stdout).ends_with("got /compact"));
        // Delivered once: the event that comes later finds nothing to write.
        assert!(input.lock().unwrap().is_none());
    }

    #[test]
    fn compact_reader_confirms_checkpoint_and_joins_after_exit() {
        // The `/compact` input is only delivered after the engine's `init`
        // event; the checkpoint that confirms the compaction then arrives.
        let dir = tempdir().unwrap();
        let script = dir.path().join("fake-anti.sh");
        std::fs::write(
            &script,
            r#"#!/bin/sh
printf '%s\n' '{"event":"init","init":{}}'
line=$(head -n 1)
printf '%s\n' '{"event":"step_update","step_update":{"step_type":"checkpoint","state":"DONE"}}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":""}}'
exit 0
"#,
        )
        .unwrap();
        #[allow(unused_imports)]
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut cmd = std::process::Command::new(&script);
        std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
        cmd.stdin(std::process::Stdio::piped());
        cmd.stdout(std::process::Stdio::piped());
        let mut child = cmd.spawn().unwrap();
        let payload = crate::core::a2a_live::frame_user_line("/compact");
        let input: PendingInput =
            std::sync::Arc::new(std::sync::Mutex::new(child.stdin.take().zip(Some(payload))));
        let stdout = child.stdout.take().unwrap();
        let policy_path = script.with_extension("policy.json");
        let mut guard = ServeProcessGuard::new(child, policy_path);
        let probe = std::sync::Arc::new(std::sync::Mutex::new(AntigravityCompactProbe::default()));
        let pr = std::sync::Arc::clone(&probe);
        let reader = std::thread::spawn(move || read_antigravity_compact_stream(stdout, input, pr));
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_time()
            .build()
            .unwrap();
        match rt.block_on(antigravity_compact_await(&mut guard, &probe, reader)) {
            Ok(()) => {}
            other => panic!("expected success after checkpoint, got {other:?}"),
        }
    }

    #[test]
    fn registry_resolves_antigravity_and_rejects_unknown_engine() {
        let registry = AntigravityEngine::build_registry(Arc::new(Config::default()));
        assert!(registry.contains("antigravity"));
        let resolved = registry
            .resolve(crate::engine::run::RunKind::Job, Some("antigravity"), None)
            .expect("antigravity must resolve");
        assert_eq!(resolved.id(), "antigravity");
        // The per-role default (no request/config) is antigravity for jobs.
        let resolved = registry
            .resolve(crate::engine::run::RunKind::Job, None, None)
            .expect("default job engine must resolve");
        assert_eq!(resolved.id(), "antigravity");
        // A named-but-unregistered engine is a selection error (400), never a
        // 501 (design 2.4 hard rule).
        let err = registry
            .resolve(crate::engine::run::RunKind::Job, Some("claude-code"), None)
            .err()
            .expect("unregistered engine must not resolve");
        assert!(matches!(err, EngineError::UnknownEngine { .. }), "{err:?}");
    }

    #[tokio::test]
    async fn classify_reads_job_row_via_compute_status() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        fs::create_dir_all(&state_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();

        let engine = AntigravityEngine::new(Arc::new(Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));

        // A row with a live PID (this test process) classifies running.
        let job_id = format!("cls{}", std::process::id());
        let mut meta = test_meta(&job_id, &wt);
        meta.pid = Some(std::process::id());
        meta.save(&state_root).unwrap();
        assert_eq!(engine.classify(&meta), JobStatus::Running);

        // Once the process is gone with exit 0 but no real response was
        // recorded, `compute_status` classifies it incomplete.
        meta.pid = None;
        meta.exit_code = Some(0);
        meta.save(&state_root).unwrap();
        assert_eq!(engine.classify(&meta), JobStatus::Incomplete);

        // The trait surface produces the engine `RunStatus` from the row.
        let run = Run::new(job_id.clone(), crate::engine::run::RunKind::Job, "/w");
        let status = engine.job_status(&run).await.expect("job_status");
        assert_eq!(status, RunStatus::Failed);
    }

    #[test]
    fn events_parse_stream_json_log_lines() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        fs::create_dir_all(&state_root).unwrap();
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();

        let engine = AntigravityEngine::new(Arc::new(Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));

        let job_id = format!("evx{}", std::process::id());
        test_meta(&job_id, &wt).save(&state_root).unwrap();
        let log_path = JobMetadata::log_path(&state_root, &job_id);
        fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        fs::write(
            &log_path,
            "\
some non-json noise line
{\"event\":\"init\",\"init\":{\"conversation_id\":\"c1\"}}
{\"event\":\"step_update\",\"step_update\":{\"step_index\":1,\"state\":\"DONE\",\"step_type\":\"agent_response\",\"text_delta\":\"hello world\"}}
{\"event\":\"result\",\"result\":{\"conversation_id\":\"c1\",\"status\":\"SUCCESS\",\"response\":\"done\"}}
",
        )
        .unwrap();

        let run = Run {
            id: job_id.clone(),
            engine: "antigravity".to_string(),
            transport: None,
            kind: crate::engine::run::RunKind::Job,
            context_id: Some("c1".to_string()),
            status: RunStatus::Done,
            workdir: PathBuf::from("/w"),
            started_at: None,
            ended_at: None,
            exit: None,
            events_seq: 0,
            meta: serde_json::Value::Object(Default::default()),
        };
        let events = engine.events_of(&run, 0).unwrap();
        assert!(
            events.iter().any(|e| matches!(
                e,
                EngineEvent::MessageDelta { text, .. } if text == "hello world"
            )),
            "expected the step_update text delta, got {events:?}"
        );
        assert!(
            events
                .iter()
                .any(|e| matches!(e, EngineEvent::Done { status } if *status == RunStatus::Done)),
            "expected a Done event, got {events:?}"
        );
    }

    #[test]
    fn extract_todos_parses_latest_tool_todo_step() {
        let engine = AntigravityEngine::new(Arc::new(Config::default()));
        let log = "\
{\"event\":\"init\",\"init\":{\"conversation_id\":\"c1\"}}
{\"event\":\"step_update\",\"step_update\":{\"conversation_id\":\"c1\",\"step_index\":2,\"state\":\"DONE\",\"step_type\":\"tool\",\"tool_name\":\"todo_write\",\"tool_info\":{\"name\":\"todo_write\",\"parameters\":{\"todos\":[{\"content\":\"First\",\"status\":\"in_progress\"}]}}}}
{\"event\":\"step_update\",\"step_update\":{\"conversation_id\":\"c1\",\"step_index\":3,\"state\":\"DONE\",\"step_type\":\"tool\",\"tool_name\":\"todo_write\",\"tool_info\":{\"name\":\"todo_write\",\"parameters\":{\"todos\":[{\"content\":\"First\",\"status\":\"completed\"},{\"content\":\"Second\",\"status\":\"pending\"}]}}}}
{\"event\":\"result\",\"result\":{\"conversation_id\":\"c1\",\"status\":\"SUCCESS\",\"response\":\"done\"}}
";
        let todos = engine.extract_todos(log);
        assert_eq!(
            todos,
            vec![
                crate::engine::run::TodoItem {
                    content: "First".to_string(),
                    status: Some("completed".to_string()),
                },
                crate::engine::run::TodoItem {
                    content: "Second".to_string(),
                    status: Some("pending".to_string()),
                },
            ],
            "antigravity todo extraction must take the LATEST todo_write step"
        );

        // Non-tool steps and missing todos arrays are skipped.
        let plain = engine.extract_todos(
            "{\"event\":\"step_update\",\"step_update\":{\"step_index\":1,\"state\":\"DONE\",\"step_type\":\"agent_response\",\"text_delta\":\"hi\"}}\n",
        );
        assert!(
            plain.is_empty(),
            "agent_response steps carry no todos: {plain:?}"
        );
    }

    #[cfg(feature = "test-hooks")]
    fn poll_until(deadline_ms: u64, mut check: impl FnMut() -> bool) -> bool {
        let deadline = std::time::Instant::now() + std::time::Duration::from_millis(deadline_ms);
        while std::time::Instant::now() < deadline {
            if check() {
                return true;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        check()
    }

    /// Hermetic end-to-end across the engine's sync launch driver (`launch`,
    /// the exact path `commands::start`/`commands::retry` use): a fake antigravity
    /// that records its argv must be spawned with the exact antigravity contract
    /// arguments. Runs under `test-hooks` where the sandbox passthrough seam
    /// (default ON) returns the plain antigravity argv, so the assertion sees the
    /// real command line.
    #[cfg(feature = "test-hooks")]
    #[test]
    fn start_path_spawns_antigravity_with_exact_argv() {
        let tmp = tempdir().unwrap();
        let state_root = tmp.path().join("state");
        let workspace_root = tmp.path().join("ws");
        fs::create_dir_all(&state_root).unwrap();
        fs::create_dir_all(&workspace_root).unwrap();

        let antigravity = tmp.path().join("fake-antigravity");
        let argvfile = tmp.path().join("fake-antigravity.argv");
        let pidfile = tmp.path().join("fake-antigravity.pid");
        // Record argv (one element per line) so the test can assert the exact
        // command, then park until the launcher confirms the PID (saving the
        // pid lets the test kill the process group cleanly at the end).
        fs::write(
            &antigravity,
            format!(
                "#!/bin/sh\nprintf '%s\\n' \"$@\" > {}\necho $$ > {}\nsleep 30\n",
                argvfile.display(),
                pidfile.display()
            ),
        )
        .unwrap();
        fs::set_permissions(&antigravity, fs::Permissions::from_mode(0o755)).unwrap();

        let engine = AntigravityEngine::new(Arc::new(Config {
            workspace_root,
            state_root: state_root.clone(),
            antigravity_path: antigravity.clone(),
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            antigravity_home: Some(tmp.path().join("antigravity-home")),
            ..Default::default()
        }));

        let job_id = format!("antigravityargv{}", std::process::id());
        let wt = tmp.path().join("wt");
        fs::create_dir_all(&wt).unwrap();
        let mut meta = test_meta(&job_id, &wt);
        meta.resolved_prompt = "do the thing".to_string();

        // Route the launch through the engine (the same function the commands
        // use).
        let pid = engine.launch(&mut meta).expect("launch through the engine");
        assert!(pid > 1, "the engine must return a real antigravity PID");

        let argv = poll_until(4000, || fs::read_to_string(&argvfile).is_ok())
            .then(|| fs::read_to_string(&argvfile).unwrap())
            .expect("fake antigravity must record its argv");
        let args: Vec<&str> = argv.lines().collect();
        assert!(
            args.contains(&"--dangerously-skip-permissions"),
            "antigravity argv missing --dangerously-skip-permissions: {args:?}"
        );
        // The prompt must NOT appear on the command line (no -p, and no argv
        // element carrying the prompt text): it travels as the framed first
        // stdin line.
        assert!(
            !args.contains(&"-p"),
            "antigravity argv must not pass -p: {args:?}"
        );
        assert!(
            !args.iter().any(|a| a.contains("do the thing")),
            "antigravity argv must not carry the prompt: {args:?}"
        );
        assert!(
            args.iter()
                .position(|a| *a == "--add-dir")
                .and_then(|i| args.get(i + 1).copied())
                .map(|s| s.contains(wt.to_string_lossy().as_ref()))
                .unwrap_or(false),
            "antigravity argv must pass the worktree as --add-dir: {args:?}"
        );

        // Clean up: terminate the spawned fake antigravity process group so the test
        // host is left clean (the job monitor thread reaps the child).
        let _ = crate::core::commands::kill::send_signal(pid, "KILL");
        crate::core::reaper::untrack_child(pid);
    }

    /// S2 parity: through the exact production registry wiring
    /// (`build_registry` + claude registration + `attach_config` +
    /// `enable_all_emulated`, mirroring `worker/entry.rs`), antigravity and claude
    /// report the SAME effective capability for every job-control endpoint
    /// the emulation layer fronts -- `Native` for the proven job lifecycle,
    /// `Emulated` for interrupt/pause/message/fork/compact/revert/todo. No
    /// control endpoint may be `Unsupported` for one engine and declared for
    /// the other (owner rule: no job-control route answers 501 because of the
    /// engine). Table-driven over the endpoint keys.
    #[test]
    fn antigravity_claude_job_control_parity_after_enable_all_emulated() {
        use crate::engine::capability::CapEndpointKey;
        use crate::engine::capability::Capability;
        use crate::engine::claude_code::ClaudeCodeEngine;
        use crate::engine::opencode::OpenCodeEngine;

        let config = Arc::new(Config::default());
        let mut registry = AntigravityEngine::build_registry(Arc::clone(&config));
        registry.register(Arc::new(ClaudeCodeEngine::new(
            std::path::PathBuf::from("claude"),
            None,
        )));
        registry.register(Arc::new(OpenCodeEngine::new(Arc::clone(&config))));
        registry.attach_config(Arc::clone(&config));
        registry.enable_all_emulated();

        // Job lifecycle endpoints stay native for all engines (parity with the
        // black-box suite's T172-T180 proof for claude, T02-T46 for antigravity, and
        // opencode job lifecycle).
        for key in [
            "job.start",
            "job.status",
            "job.list",
            "job.kill",
            "job.retry",
            "job.events",
            "job.result",
            "workspace.*",
        ] {
            let antigravity_cap = registry
                .emulating("antigravity")
                .expect("antigravity wrapper")
                .capability(key);
            let claude_cap = registry
                .emulating("claude-code")
                .expect("claude wrapper")
                .capability(key);
            let opencode_cap = registry
                .emulating("opencode")
                .expect("opencode wrapper")
                .capability(key);
            assert_eq!(
                antigravity_cap, claude_cap,
                "parity: antigravity and claude must both report the same effective capability for '{key}' (antigravity={antigravity_cap:?} claude={claude_cap:?})"
            );
            assert_eq!(
                antigravity_cap, opencode_cap,
                "parity: antigravity and opencode must both report the same effective capability for '{key}' (antigravity={antigravity_cap:?} opencode={opencode_cap:?})"
            );
            assert_eq!(
                antigravity_cap,
                Capability::Native,
                "proven job endpoint '{key}' must stay native for antigravity"
            );
        }

        // The emulated job-control surface: identical, non-unsupported
        // declarations for all engines.
        // `compact` is in transition to a native engine way: opencode already
        // declares it native this turn, claude and antigravity follow in later
        // ones, so it is not part of the identity-parity loop below (its
        // per-engine declarations intentionally differ until then). The owner
        // rule still requires it never be unsupported.
        // `a2a.send_message` is engine-specific (asserted per engine below):
        // opencode stores a job message in the engine's conversation through
        // the job's private `opencode serve` child (native; a not-running job
        // queues via the E4 layer), while claude-code and antigravity have no
        // live job message channel and queue through the E4 layer (emulated).
        let control_keys: &[CapEndpointKey] = &["interrupt", "pause", "fork", "revert", "todo"];
        for key in control_keys {
            let antigravity_cap = registry
                .emulating("antigravity")
                .expect("antigravity wrapper")
                .capability(key);
            let claude_cap = registry
                .emulating("claude-code")
                .expect("claude wrapper")
                .capability(key);
            let opencode_cap = registry
                .emulating("opencode")
                .expect("opencode wrapper")
                .capability(key);
            assert_eq!(
                antigravity_cap, claude_cap,
                "parity: antigravity and claude must declare '{key}' identically (antigravity={antigravity_cap:?} claude={claude_cap:?})"
            );
            assert_eq!(
                antigravity_cap, opencode_cap,
                "parity: antigravity and opencode must declare '{key}' identically (antigravity={antigravity_cap:?} opencode={opencode_cap:?})"
            );
            assert_ne!(
                antigravity_cap,
                Capability::Unsupported,
                "owner rule: job-control endpoint '{key}' must never be unsupported for antigravity"
            );
            assert_ne!(
                claude_cap,
                Capability::Unsupported,
                "owner rule: job-control endpoint '{key}' must never be unsupported for claude"
            );
            assert_ne!(
                opencode_cap,
                Capability::Unsupported,
                "owner rule: job-control endpoint '{key}' must never be unsupported for opencode"
            );
        }

        // `compact` is never unsupported for any engine (all three are native
        // this turn).
        for id in ["antigravity", "claude-code", "opencode"] {
            let cap = registry
                .emulating(id)
                .expect("compact wrapper")
                .capability("compact");
            assert_ne!(
                cap,
                Capability::Unsupported,
                "owner rule: job-control endpoint 'compact' must never be unsupported for {id}"
            );
        }

        // `a2a.send_message`: opencode is native (the running job's private
        // serve child stores the message in the conversation), the batch
        // harnesses emulated (the E4 layer queues for the next turn boundary);
        // none may be unsupported.
        assert_eq!(
            registry
                .emulating("opencode")
                .expect("opencode wrapper")
                .capability("a2a.send_message"),
            Capability::Native,
            "opencode stores a job message in the engine conversation (private serve); a not-running job queues via the E4 layer"
        );
        for id in ["antigravity", "claude-code"] {
            assert_eq!(
                registry
                    .emulating(id)
                    .expect("batch wrapper")
                    .capability("a2a.send_message"),
                Capability::Emulated,
                "{id} has no live job message channel; the E4 layer queues"
            );
        }
    }

    #[test]
    fn test_antigravity_job_command_start_normal_pinned() {
        use std::path::Path;
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);
        let mut meta = test_meta("job-antigravity-start", Path::new("/tmp/wt"));
        meta.mode = "normal".to_string();
        meta.model = Some("gemini-2.5-flash".to_string());
        meta.effort = Some("medium".to_string());
        meta.sandbox = true;
        meta.add_dirs = vec![PathBuf::from("/extra/dir")];
        meta.print_timeout = Some("60s".to_string());

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Start {
                    prompt: "initial task prompt",
                    live: false,
                },
            )
            .expect("plan");

        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/antigravity"));
        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "--mode",
                "normal",
                "--output-format",
                "stream-json",
                "--print",
                "",
                "--input-format",
                "stream-json",
                "--model",
                "gemini-2.5-flash",
                "--effort",
                "medium",
                "--sandbox",
                "--add-dir",
                "/tmp/wt",
                "--add-dir",
                "/extra/dir",
                "--print-timeout",
                "60s",
            ]
        );
        assert_eq!(plan.env, Vec::<(String, String)>::new());
        // The prompt travels as the framed first stdin line, never on argv.
        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("framed first line");
                assert!(
                    line.contains("initial task prompt"),
                    "argv-free prompt: {line}"
                );
                assert!(line.ends_with('\n'));
            }
            _ => panic!("antigravity must deliver the prompt via StdinMode::Pipe"),
        }
        assert!(!plan.args.iter().any(|a| a.contains("initial task prompt")));
        assert!(!plan.pty);
    }

    #[test]
    fn test_antigravity_job_command_resume_with_conversation_pinned() {
        use std::path::Path;
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);
        let mut meta = test_meta("job-antigravity-resume", Path::new("/tmp/wt"));
        meta.mode = "normal".to_string();

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Resume {
                    prompt: "continue with next step",
                    conversation: Some("conv-12345"),
                    live: false,
                    synthetic: false,
                },
            )
            .expect("plan");

        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/antigravity"));
        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "--mode",
                "normal",
                "--output-format",
                "stream-json",
                "--conversation",
                "conv-12345",
                "--print",
                "",
                "--input-format",
                "stream-json",
                "--add-dir",
                "/tmp/wt",
            ]
        );
        // The prompt travels as the framed first stdin line, never on argv.
        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("framed first line");
                assert!(
                    line.contains("continue with next step"),
                    "argv-free prompt: {line}"
                );
                assert!(line.ends_with('\n'));
            }
            _ => panic!("antigravity must deliver the prompt via StdinMode::Pipe"),
        }
        assert!(!plan
            .args
            .iter()
            .any(|a| a.contains("continue with next step")));
        assert!(!plan.pty);
    }

    #[test]
    fn test_antigravity_job_command_resume_without_conversation_pinned() {
        use std::path::Path;
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);
        let mut meta = test_meta("job-antigravity-resume-bare", Path::new("/tmp/wt"));
        meta.mode = "plan".to_string();

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Resume {
                    prompt: "continue prompt",
                    conversation: None,
                    live: false,
                    synthetic: false,
                },
            )
            .expect("plan");

        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "--mode",
                "plan",
                "--output-format",
                "stream-json",
                "--continue",
                "--print",
                "",
                "--input-format",
                "stream-json",
                "--add-dir",
                "/tmp/wt",
            ]
        );
        // The prompt travels as the framed first stdin line, never on argv.
        match &plan.stdin {
            StdinMode::Pipe { first_line } => {
                let line = first_line.as_deref().expect("framed first line");
                assert!(line.contains("continue prompt"), "argv-free prompt: {line}");
                assert!(line.ends_with('\n'));
            }
            _ => panic!("antigravity must deliver the prompt via StdinMode::Pipe"),
        }
        assert!(!plan.args.iter().any(|a| a.contains("continue prompt")));
    }

    #[test]
    fn test_antigravity_job_command_live_mode_pinned() {
        use std::path::Path;
        let temp = tempfile::tempdir().unwrap();
        let state_root = temp.path().to_path_buf();
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            state_root: state_root.clone(),
            a2a_live_stdin: true,
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);
        let mut meta = test_meta("job-live-1", Path::new("/tmp/wt"));
        meta.mode = "normal".to_string();

        // Mark as live member
        crate::core::a2a_live::set_live_member(&state_root, "job-live-1", true);

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Start {
                    prompt: "live mesh prompt",
                    live: true,
                },
            )
            .expect("plan");

        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "--mode",
                "normal",
                "--output-format",
                "stream-json",
                "--print",
                "",
                "--input-format",
                "stream-json",
                "--add-dir",
                "/tmp/wt",
            ]
        );
        // The prompt is the framed first stdin line (argv is identical for
        // live and non-live; framing is stripped by antigravity, so the content the
        // model sees is the raw prompt).
        assert_eq!(
            plan.stdin,
            StdinMode::Pipe {
                first_line: Some(crate::core::a2a_live::frame_user_line("live mesh prompt")),
            }
        );
    }

    #[test]
    fn test_antigravity_classify_exit_and_conversation_id() {
        use std::path::Path;
        let temp = tempfile::tempdir().unwrap();
        let state_root = temp.path().to_path_buf();
        let config = Arc::new(Config {
            antigravity_path: PathBuf::from("/usr/local/bin/antigravity"),
            state_root: state_root.clone(),
            ..Config::default()
        });
        let engine = AntigravityEngine::new(config);

        let exit_0 = ExitInfo {
            code: Some(0),
            signal: None,
        };
        let exit_137 = ExitInfo {
            code: Some(137),
            signal: None,
        };

        assert_eq!(
            engine.classify_exit(exit_137, b"killed by sigkill"),
            JobStatus::SelfTerminated
        );

        let success_log =
            b"{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"done\"}}\n";
        assert_eq!(engine.classify_exit(exit_0, success_log), JobStatus::Done);

        let mut meta = test_meta("job-conv", Path::new("/tmp/wt"));
        meta.conversation_id = Some("c-stored-123".to_string());
        assert_eq!(
            engine.conversation_id(&meta).as_deref(),
            Some("c-stored-123")
        );

        meta.conversation_id = None;
        let log_dir = JobMetadata::log_dir(&state_root);
        fs::create_dir_all(&log_dir).unwrap();
        let log_file = JobMetadata::log_path(&state_root, "job-conv");
        fs::write(&log_file, "Conversation ID: c-from-log-456\n").unwrap();
        assert_eq!(
            engine.conversation_id(&meta).as_deref(),
            Some("c-from-log-456")
        );
    }

    #[test]
    fn test_antigravity_session_command() {
        let config = Arc::new(Config::default());
        let engine = AntigravityEngine::new(config);

        let mut env_map = std::collections::HashMap::new();
        env_map.insert("FOO".to_string(), "bar".to_string());
        env_map.insert("ALPHA".to_string(), "1".to_string());

        let session = SessionDef {
            name: "test-sess".to_string(),
            workdir: PathBuf::from("/workspace/repo"),
            session_id: "sid-123".to_string(),
            claude_code_binary: PathBuf::from("claude"),
            claude_args: vec![],
            antigravity_binary: PathBuf::from("/opt/tools/antigravity"),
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

        let plan_start = engine
            .session_command(&session, ResumeMode::Start)
            .expect("session_command Start");
        assert_eq!(plan_start.program, PathBuf::from("/opt/tools/antigravity"));
        assert_eq!(
            plan_start.args,
            vec![
                "--dangerously-skip-permissions",
                "--mode",
                "accept-edits",
                "--output-format",
                "stream-json",
                "--print",
                "",
                "--input-format",
                "stream-json",
                "--add-dir",
                "/workspace/repo",
            ]
        );
        assert!(plan_start.pty);
        assert_eq!(plan_start.stdin, StdinMode::Null);
        assert_eq!(
            plan_start.env,
            vec![
                ("ALPHA".to_string(), "1".to_string()),
                ("FOO".to_string(), "bar".to_string())
            ]
        );

        let plan_resume = engine
            .session_command(&session, ResumeMode::Resume)
            .expect("session_command Resume");
        // antigravity has identical arguments on resume (stream-json idle PTY)
        assert_eq!(plan_resume.args, plan_start.args);
        assert_eq!(plan_resume.program, plan_start.program);
    }

    #[cfg(unix)]
    #[test]
    fn auth_status_mirrors_home_credentials() {
        let tmp = tempdir().unwrap();
        let home = tmp.path().join("home");
        fs::create_dir_all(home.join(".gemini")).unwrap();

        let cfg = Config {
            home: home.clone(),
            ..Default::default()
        };
        let engine = AntigravityEngine::new(Arc::new(cfg.clone()));

        // No credentials on disk: unauthenticated.
        assert!(
            !engine.auth_status(&cfg).expect("status"),
            "empty home must be unauthenticated"
        );

        // A valid refresh_token in <home>/.gemini/oauth_creds.json: authenticated.
        fs::write(
            home.join(".gemini/oauth_creds.json"),
            r#"{"refresh_token":"rt", "access_token":"at"}"#,
        )
        .unwrap();
        assert!(
            engine.auth_status(&cfg).expect("status"),
            "valid credentials must report authenticated"
        );
    }

    #[test]
    fn antigravity_api_key_file_roundtrip_and_0600() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(read_antigravity_api_key(dir.path()), None);
        write_antigravity_api_key(dir.path(), "AIza-test-key").unwrap();
        let path = antigravity_api_key_path(dir.path());
        let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);
        assert_eq!(
            read_antigravity_api_key(dir.path()).as_deref(),
            Some("AIza-test-key")
        );
        assert!(delete_antigravity_api_key(dir.path()).unwrap());
        assert_eq!(read_antigravity_api_key(dir.path()), None);
    }

    #[cfg(unix)]
    fn write_strict_mock_antigravity_cli(dir: &Path, mock_state: &Path) -> PathBuf {
        use std::os::unix::fs::PermissionsExt;
        let script_path = dir.join("mock-antigravity");
        let state_dir = mock_state.to_string_lossy();
        let script = format!(
            r#"#!/bin/sh
set -eu
STATE_DIR="{state_dir}"
mkdir -p "$STATE_DIR"

if [ "${{1:-}}" = "--help" ]; then
    cat <<'EOF'
Usage of agy:
  --add-dir
  --continue
  --conversation
  --dangerously-skip-permissions
  --mode
  --prompt-interactive
  --remote-control
EOF
    exit 0
fi

if [ "${{1:-}}" = "remote-control" ]; then
    shift
    sub="${{1:-}}"
    shift || true
    case "$sub" in
        start)
            rc_name=""
            rc_session=0
            while [ "$#" -gt 0 ]; do
                case "$1" in
                    --session) rc_session=1; shift ;;
                    --name) rc_name="${{2:-}}"; shift 2 ;;
                    *) echo "unknown flag: $1" >&2; exit 2 ;;
                esac
            done
            if [ "$rc_session" -ne 1 ] || [ -z "$rc_name" ]; then
                echo "missing --session or --name" >&2
                exit 2
            fi
            printf '%s\n' "$rc_name" > "$STATE_DIR/rc_active_name"
            printf '%s\n' "$rc_name" >> "$STATE_DIR/rc_start_log"
            echo "Daemon started (instance: $rc_name)"
            exit 0
            ;;
        stop)
            if [ "$#" -gt 0 ]; then
                echo "unknown flag: $1" >&2
                exit 2
            fi
            rm -f "$STATE_DIR/rc_active_name"
            echo "Daemon stopped"
            exit 0
            ;;
        status)
            if [ "$#" -gt 0 ]; then
                echo "unknown flag: $1" >&2
                exit 2
            fi
            if [ -f "$STATE_DIR/rc_active_name" ]; then
                name="$(cat "$STATE_DIR/rc_active_name")"
                echo "Daemon status: active (background process, PID 4242)"
                echo "Instance name: $name (find it at https://antigravity.google.com)"
            else
                echo "Daemon status: inactive"
            fi
            exit 0
            ;;
        *)
            echo "unknown subcommand: $sub" >&2
            exit 2
            ;;
    esac
fi

has_dsp=0
mode=""
add_dir=""
prompt_interactive=""
conversation=""
rc=0

while [ "$#" -gt 0 ]; do
    case "$1" in
        --dangerously-skip-permissions) has_dsp=1; shift ;;
        --mode) mode="${{2:-}}"; shift 2 ;;
        --add-dir) add_dir="${{2:-}}"; shift 2 ;;
        --prompt-interactive) prompt_interactive="${{2:-}}"; shift 2 ;;
        --conversation) conversation="${{2:-}}"; shift 2 ;;
        --remote-control) rc=1; shift ;;
        *) echo "unknown flag: $1" >&2; exit 2 ;;
    esac
done

if [ "$has_dsp" -ne 1 ] || [ -z "$add_dir" ]; then
    echo "BLOCKED_ON_START_PAGE: folder trust confirmation required" >&2
    exit 99
fi

AGY_DIR="$HOME/.gemini/antigravity-cli"
CACHE_DIR="$AGY_DIR/cache"
CONV_DIR="$AGY_DIR/conversations"
MAP_FILE="$CACHE_DIR/last_conversations.json"
mkdir -p "$CACHE_DIR" "$CONV_DIR"

if [ -n "$conversation" ]; then
    if [ ! -f "$CONV_DIR/$conversation.db" ]; then
        echo "warning: conversation \"$conversation\" not found" >&2
        exit 1
    fi
    printf 'resumed:%s\n' "$conversation" >> "$STATE_DIR/invocations.log"
    echo "session active"
    exit 0
fi

if [ -n "$prompt_interactive" ]; then
    count_file="$STATE_DIR/conv_counter"
    n=1
    if [ -f "$count_file" ]; then
        n=$(( $(cat "$count_file") + 1 ))
    fi
    printf '%s' "$n" > "$count_file"
    conv_id="00000000-0000-4000-8000-00000000000$n"
    printf 'sqlite-mock-%s\n' "$conv_id" > "$CONV_DIR/$conv_id.db"
    python3 -c '
import json, os, sys
p, wd, cid = sys.argv[1], sys.argv[2], sys.argv[3]
data = {{}}
if os.path.exists(p):
    try:
        with open(p, "r") as f:
            loaded = json.load(f)
            if isinstance(loaded, dict):
                data = loaded
    except Exception:
        pass
data[wd] = cid
with open(p, "w") as f:
    json.dump(data, f)
' "$MAP_FILE" "$add_dir" "$conv_id"
    printf 'started:%s:%s:rc=%s:mode=%s\n' "$add_dir" "$conv_id" "$rc" "$mode" >> "$STATE_DIR/invocations.log"
    if [ -n "${{MOCK_READY_FILE:-}}" ]; then
        printf 'ready\n' > "$MOCK_READY_FILE"
        sleep 30
    fi
    echo "session active"
    exit 0
fi

echo "BLOCKED_ON_START_PAGE: waiting for prompt" >&2
exit 99
"#
        );
        std::fs::write(&script_path, script).unwrap();
        let mut perms = std::fs::metadata(&script_path).unwrap().permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&script_path, perms).unwrap();
        script_path
    }

    #[cfg(unix)]
    fn test_session_def_with_binary(bin: PathBuf, workdir: PathBuf) -> SessionDef {
        SessionDef {
            name: "ops-session".to_string(),
            workdir,
            session_id: "sid-ops".to_string(),
            claude_code_binary: PathBuf::from("claude"),
            claude_args: vec![],
            antigravity_binary: bin,
            env: std::collections::HashMap::new(),
            session_file: None,
            transcript_path: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 5.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 5.0,
            pty_eof_grace_secs: 10.0,
            kill_wait_secs: 15.0,
            sandbox: false,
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
        }
    }

    #[cfg(unix)]
    #[test]
    fn antigravity_strict_mock_sigkill_resume_missing_db_malformed_json_and_workdir_isolation() {
        let _lock = crate::test_env_lock();
        let tmp = tempdir().unwrap();
        let mock_state = tmp.path().join("mock-state");
        let home = tmp.path().join("home");
        let workdir_a = tmp.path().join("workdir-a");
        let workdir_b = tmp.path().join("workdir-b");
        fs::create_dir_all(&home).unwrap();
        fs::create_dir_all(&workdir_a).unwrap();
        fs::create_dir_all(&workdir_b).unwrap();
        let mock_bin = write_strict_mock_antigravity_cli(tmp.path(), &mock_state);

        let cfg = Config {
            antigravity_path: mock_bin.clone(),
            ..Default::default()
        };
        let engine = AntigravityEngine::new(Arc::new(cfg));

        // 1. First start (no last_conversations.json yet) + SIGKILL while running.
        let (none_id, reason) = resolve_antigravity_resume_id(&home, &workdir_a);
        assert_eq!(none_id, None);
        assert!(reason.is_some());

        let mut sess_a = test_session_def_with_binary(mock_bin.clone(), workdir_a.clone());
        sess_a.remote_control = Some(true);
        sess_a
            .env
            .insert("HOME".to_string(), home.to_string_lossy().to_string());
        let ready_file = tmp.path().join("ready");
        sess_a.env.insert(
            "MOCK_READY_FILE".to_string(),
            ready_file.to_string_lossy().to_string(),
        );

        let plan_start = engine
            .session_command(&sess_a, ResumeMode::Start)
            .expect("Start launch plan");
        assert!(plan_start
            .args
            .contains(&"--dangerously-skip-permissions".to_string()));
        assert!(plan_start
            .args
            .contains(&"--prompt-interactive".to_string()));
        assert!(plan_start.args.contains(&"--remote-control".to_string()));
        assert!(!plan_start.args.contains(&"--conversation".to_string()));
        assert!(!plan_start.args.contains(&"--continue".to_string()));

        let mut child = std::process::Command::new(&plan_start.program)
            .args(&plan_start.args)
            .envs(plan_start.env.iter().cloned())
            .spawn()
            .expect("spawn strict mock");
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        while !ready_file.exists() && std::time::Instant::now() < deadline {
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        assert!(ready_file.exists(), "mock CLI did not reach ready state");
        // Simulate abrupt pod kill (SIGKILL) -- process never exits cleanly.
        child.kill().expect("SIGKILL mock");
        let _ = child.wait();
        sess_a.env.remove("MOCK_READY_FILE");

        // 2. Restart after SIGKILL: resolves the same UUID from last_conversations.json + .db.
        let (resumed_id_a, reason_a) = resolve_antigravity_resume_id(&home, &workdir_a);
        assert_eq!(reason_a, None);
        let conv_a = resumed_id_a.expect("UUID must survive SIGKILL via last_conversations.json");
        sess_a
            .env
            .insert(ANTIGRAVITY_CONVERSATION_ID_ENV.to_string(), conv_a.clone());
        let plan_resume = engine
            .session_command(&sess_a, ResumeMode::Resume)
            .expect("Resume launch plan");
        assert!(plan_resume.args.contains(&"--conversation".to_string()));
        assert!(plan_resume.args.contains(&conv_a));
        assert!(!plan_resume
            .args
            .contains(&"--prompt-interactive".to_string()));

        let out_resume = std::process::Command::new(&plan_resume.program)
            .args(&plan_resume.args)
            .envs(plan_resume.env.iter().cloned())
            .output()
            .expect("run strict mock resume");
        assert!(
            out_resume.status.success(),
            "resume after SIGKILL must succeed; stderr={}",
            String::from_utf8_lossy(&out_resume.stderr)
        );
        // Mock prints no ID.
        assert!(!String::from_utf8_lossy(&out_resume.stdout).contains(&conv_a));

        // 3. Second session with a different workdir does not mix with workdir-a.
        let (none_b, _) = resolve_antigravity_resume_id(&home, &workdir_b);
        assert_eq!(
            none_b, None,
            "workdir-b must not inherit workdir-a's conversation"
        );
        let mut sess_b = test_session_def_with_binary(mock_bin.clone(), workdir_b.clone());
        sess_b.name = "second-session".to_string();
        sess_b
            .env
            .insert("HOME".to_string(), home.to_string_lossy().to_string());
        let plan_b = engine
            .session_command(&sess_b, ResumeMode::Start)
            .expect("Start launch plan for workdir-b");
        let out_b = std::process::Command::new(&plan_b.program)
            .args(&plan_b.args)
            .envs(plan_b.env.iter().cloned())
            .output()
            .expect("run strict mock start for workdir-b");
        assert!(out_b.status.success());
        let (id_a_after, _) = resolve_antigravity_resume_id(&home, &workdir_a);
        let (id_b_after, _) = resolve_antigravity_resume_id(&home, &workdir_b);
        assert_eq!(id_a_after.as_deref(), Some(conv_a.as_str()));
        assert!(id_b_after.is_some());
        assert_ne!(id_a_after, id_b_after);

        // 4. Missing .db file gives a fresh start (never --conversation or --continue).
        let db_a = home
            .join(".gemini/antigravity-cli/conversations")
            .join(format!("{conv_a}.db"));
        fs::remove_file(&db_a).unwrap();
        let (after_del, del_reason) = resolve_antigravity_resume_id(&home, &workdir_a);
        assert_eq!(after_del, None);
        assert!(del_reason.unwrap_or_default().contains("missing"));
        sess_a.env.remove(ANTIGRAVITY_CONVERSATION_ID_ENV);
        let plan_fresh = engine
            .session_command(&sess_a, ResumeMode::Start)
            .expect("Fresh Start launch plan");
        assert!(plan_fresh
            .args
            .contains(&"--prompt-interactive".to_string()));
        assert!(!plan_fresh.args.contains(&"--conversation".to_string()));

        // 5. Malformed last_conversations.json gives a fresh start and never panics.
        let map_path = home.join(".gemini/antigravity-cli/cache/last_conversations.json");
        fs::write(&map_path, "{not-valid-json").unwrap();
        let (malformed_id, malformed_reason) = resolve_antigravity_resume_id(&home, &workdir_a);
        assert_eq!(malformed_id, None);
        assert!(malformed_reason.unwrap_or_default().contains("malformed"));

        // 6. Real CLI not-found messages all match output_contains_antigravity_resume_not_found.
        assert!(output_contains_antigravity_resume_not_found(
            r#"conversation "abc-123" not found"#
        ));
        assert!(output_contains_antigravity_resume_not_found(
            r#"warning: conversation "abc-123" not found"#
        ));
        assert!(output_contains_antigravity_resume_not_found(
            "Conversation abc-123 not found, ignoring --conversation flag"
        ));
    }

    #[test]
    fn mentioning_a_missing_conversation_file_is_not_a_resume_failure() {
        // Engine or tool output that merely mentions a missing conversation
        // file must not be taken for the CLI's not-found message.
        assert!(!output_contains_antigravity_resume_not_found(
            "reading the workspace\nconversation file not found\ncontinuing\n"
        ));
        assert!(!output_contains_antigravity_resume_not_found(
            "the conversation about the bug was interesting; not found in the archive"
        ));
        // The CLI's own messages still match, even among other output.
        assert!(output_contains_antigravity_resume_not_found(
            "starting session\nwarning: conversation \"abc-123\" not found\nexiting\n"
        ));
        assert!(output_contains_antigravity_resume_not_found(
            "Conversation abc-123 not found, ignoring --conversation flag"
        ));
    }

    /// An antigravity job on a worker whose default engine is NOT antigravity
    /// still gets its home prepared: `materialize_instructions` runs the
    /// on-demand `prepare_antigravity_home` before materialising the
    /// instructions, so the home exists even though the startup prep was
    /// skipped for this (non-default) engine.
    #[test]
    fn antigravity_job_prepares_home_on_demand_when_not_the_default_engine() {
        let t = tempdir().unwrap();
        let home = t.path().join("home");
        // A fresh home: no antigravity home prepared at startup.
        fs::create_dir_all(&home).unwrap();
        assert!(!home.join(".gemini").exists());

        let engine = AntigravityEngine::new(std::sync::Arc::new(Config {
            home: home.clone(),
            antigravity_mcp_source: None,
            ..Default::default()
        }));
        let mut log = Vec::new();
        engine.materialize_instructions(&home, t.path(), None, None, &mut log);

        // The on-demand prep created the antigravity home directory.
        assert!(
            home.join(".gemini").join("config").is_dir(),
            "on-demand prep must create the antigravity home: {log:?}"
        );
        // The prep is best-effort: no error is surfaced to the job log.
        assert!(
            !log.iter().any(|l| l.starts_with("ERROR")),
            "on-demand prep must not log an error: {log:?}"
        );
    }
}
