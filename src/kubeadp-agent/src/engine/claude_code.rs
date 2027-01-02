//! The claude engine (design E2).
//!
//! [`ClaudeCodeEngine`] implements the E1 [`crate::engine::Engine`] trait for the
//! claude harness, supporting both transports:
//!
//! - **job mode** via headless `claude -p --input-format stream-json
//!   --output-format stream-json` ([`stream_json`]),
//! - **session mode** by delegating to the existing supervisor machinery
//!   ([`session_pty`]) that today runs claude in an interactive PTY with
//!   `--remote-control`.
//!
//! Nothing routes through the trait yet (E1 state): this is the engine-side
//! implementation that E3/E5 wire the endpoint layer onto.

use crate::core::job::{compute_status, JobMetadata, JobStatus};
use crate::engine::capability::CapabilityTable;
use crate::engine::claude_code::session_pty::ClaudePtyAdapter;
use crate::engine::claude_code::stream_json::{
    parse_result_session_id, parse_stream_json_line, render_text_request, stream_events,
    StreamJsonArgs, StreamJsonMode, StreamMessage,
};
use crate::engine::opencode::serve::ServeProcessGuard;
use crate::engine::run::{
    Compaction, ContextId, EngineEvent, EngineId, ExitInfo, Role, Run, RunId, RunKind, RunStatus,
};
use crate::engine::{
    Engine, EngineCtx, EngineError, JobSpec, LaunchPlan, MessageDelivery, ResumeMode, SessionDef,
    SessionSpec, StdinMode, Transport, TurnInput,
};
use async_trait::async_trait;
use std::collections::{HashMap, VecDeque};
use std::io::Write as _;
use std::os::fd::{AsRawFd, OwnedFd};
use std::path::{Path, PathBuf};
use std::process::{Child, ChildStdin, ChildStdout};
use std::sync::{Arc, Mutex};

// ---------------------------------------------------------------------------
// Sub-modules (2018 file+dir layout): transcript parser, headless stream-json
// driver and the PTY session adapter.
// ---------------------------------------------------------------------------
pub mod session_pty;
pub mod stream_json;
pub mod transcript;

/// The stable engine identifier.
pub const ENGINE_ID: &str = "claude-code";

/// Bounded event buffer size per job (drop-oldest), so an idle engine does not
/// accumulate an unbounded transcript for a long-lived job.
const JOB_EVENT_BUFFER_CAP: usize = 10_000;

/// Upper bound on how long a native `/compact` resume may take before the
/// engine gives up and reports the compaction as failed.
const COMPACTION_LIMIT: std::time::Duration = std::time::Duration::from_secs(300);

/// Upper bound on joining the compaction reader after the child has exited:
/// the reader drains the tail of the stream into the probe, so the outcome
/// can be judged only once it has been joined (a fixed sleep would race the
/// tail). A bounded join keeps a stuck reader from blocking the caller.
const READER_JOIN_LIMIT: std::time::Duration = std::time::Duration::from_secs(5);

/// Upper bound on the number of in-memory `JobHandle`s the engine tracks.
///
/// A job handle is inserted on `start_job` and never removed by a terminal
/// `job_status` (the `events` cursor and `resume_job` read the same handle),
/// so without a bound the map would grow one entry per job ever started. When
/// a NEW job would exceed the cap, only *terminal* (already-exited) handles
/// are evicted -- the oldest first -- so a live child is never evicted while
/// it runs (evicting a live handle would leak its process). Terminal entries
/// are safe to drop: the durable job row on disk remains the authoritative
/// state and is re-materialized on demand.
const MAX_JOBS: usize = 1024;

/// A bounded, ordered in-memory event buffer appended by a job's output reader
/// thread. Cursor semantics mirror the session path: a cursor is a 0-based
/// index into the retained events (`after` saturates at the end, so a cursor
/// past the last event yields an empty tail).
struct JobEvents {
    events: Vec<EngineEvent>,
    cap: usize,
}

impl JobEvents {
    fn new(cap: usize) -> Self {
        Self {
            events: Vec::new(),
            cap,
        }
    }

    /// Appends `event`, dropping the oldest when the buffer is at capacity.
    fn push(&mut self, event: EngineEvent) {
        if self.events.len() >= self.cap {
            self.events.remove(0);
        }
        self.events.push(event);
    }

    /// The events at and after index `after` (saturating).
    fn after(&self, after: u64) -> Vec<EngineEvent> {
        events_after_index(&self.events, after)
    }
}

fn claude_auth_home() -> Option<PathBuf> {
    std::env::var_os("HOME")
        .filter(|v| !v.is_empty())
        .map(PathBuf::from)
        .or_else(dirs::home_dir)
}

pub(crate) fn claude_api_key_path(home: &Path) -> PathBuf {
    home.join(".claude").join("api-key")
}

pub(crate) fn read_claude_api_key(home: &Path) -> Option<String> {
    crate::core::auth::read_trimmed_secret_file(&claude_api_key_path(home))
}

/// How long an answer of `claude auth status` holds while the sign-in file
/// does not change. Every read of the worker status asks for it, and each
/// answer costs a start of the program.
const AUTH_ANSWER_TTL: std::time::Duration = std::time::Duration::from_secs(300);

/// Size and time of the sign-in file; a login, a renewal and a logout change it.
type CredentialsStamp = Option<(u64, std::time::SystemTime)>;

struct AuthAnswer {
    signed_in: bool,
    credentials: CredentialsStamp,
    asked: std::time::Instant,
}

/// The last answer per program and home.
static AUTH_ANSWERS: std::sync::LazyLock<Mutex<HashMap<(PathBuf, PathBuf), AuthAnswer>>> =
    std::sync::LazyLock::new(|| Mutex::new(HashMap::new()));

fn credentials_stamp(home: &Path) -> CredentialsStamp {
    let meta = std::fs::metadata(home.join(".claude/.credentials.json")).ok()?;
    Some((meta.len(), meta.modified().ok()?))
}

/// The next question starts the program again (after a login or logout here).
fn forget_auth_answers() {
    AUTH_ANSWERS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .clear();
}

pub(crate) fn write_claude_api_key(home: &Path, api_key: &str) -> anyhow::Result<()> {
    crate::core::auth::write_secret_file_0600(
        &claude_api_key_path(home),
        format!("{}\n", api_key.trim()).as_bytes(),
    )
}

pub(crate) fn delete_claude_api_key(home: &Path) -> anyhow::Result<bool> {
    crate::core::auth::remove_secret_file(&claude_api_key_path(home))
}

/// The compaction environment for a Claude Code launch, from the live
/// compaction settings: `CLAUDE_CODE_AUTO_COMPACT_WINDOW` carries the token
/// threshold (the engine applies its own minimum window below it), and
/// `DISABLE_AUTO_COMPACT=1` switches automatic compaction off while leaving
/// the manual `/compact` available (never `DISABLE_COMPACT`, which would
/// disable the manual command too). `auto` on and an unset threshold produce
/// no variables (the engine defaults apply).
pub(crate) fn compaction_env(c: &crate::core::config::CompactionConfig) -> Vec<(String, String)> {
    let mut env = Vec::new();
    if let Some(tokens) = c.threshold_tokens {
        env.push((
            "CLAUDE_CODE_AUTO_COMPACT_WINDOW".to_string(),
            tokens.to_string(),
        ));
    }
    if !c.auto {
        env.push(("DISABLE_AUTO_COMPACT".to_string(), "1".to_string()));
    }
    env
}

/// The compaction environment for the next Claude Code launch: the live
/// settings, re-read on every launch so an operator update applies from the
/// next start.
pub(crate) fn live_compaction_env() -> Vec<(String, String)> {
    compaction_env(&crate::core::config::live_compaction().current())
}

/// Pure cursor helper shared by the job event buffer and [`JobEvents::after`]
/// so the "index at/after `after`, saturating" contract is unit-testable
/// without a child process.
fn events_after_index(events: &[EngineEvent], after: u64) -> Vec<EngineEvent> {
    let start = (after as usize).min(events.len());
    events[start..].to_vec()
}

/// A single live claude job child (stream-json headless mode).
struct JobHandle {
    child: Child,
    /// The child's stdin, kept so further user messages can be delivered over
    /// the harness's stream-json input (`None` while a resume is spawning).
    #[allow(dead_code)] // held open on purpose: dropping it would close the child's input
    stdin: Option<ChildStdin>,
    /// The harness session id captured from the stream-json output
    /// (`parse_result_session_id`), shared with the reader thread and used by
    /// `resume_job` to derive the `--resume` target when the caller passes no
    /// `context_id`.
    session_id: Arc<Mutex<Option<ContextId>>>,
    /// The bounded, ordered event buffer appended by the reader thread.
    events: Arc<Mutex<JobEvents>>,
    /// Observed terminal status, `None` while the child is (or may be)
    /// running or already reaped. `Child::try_wait` only reports an exit once,
    /// so after a `job_status` reaps the child a later probe answers
    /// `Ok(None)`; this slot keeps the observed outcome so `resume_job` can
    /// tell "exited" from "still running".
    terminal: Option<RunStatus>,
}

impl Drop for JobHandle {
    fn drop(&mut self) {
        crate::core::reaper::untrack_child(self.child.id());
    }
}

/// A parked `claude auth login` flow: the child running the interactive
/// browser login. Unlike opencode's self-completing device-code
/// flow, Claude Code's browser flow hands a code back to the terminal at the
/// "Paste code here if prompted" prompt, so the child keeps a PTY master open
/// and blocks reading it; [`ClaudeCodeEngine::auth_submit_code`] writes the pasted
/// code to that master and [`ClaudeCodeEngine::auth_cancel`] kills the child.
struct ClaudeAuthFlow {
    child: Child,
    /// The PTY master: writing a line here delivers it to the child's stdin
    /// (the "paste the code" prompt). Held open for the life of the flow.
    pty_master: OwnedFd,
    /// The captured stdout/stderr transcripts (the line readers append).
    out_lines: Arc<Mutex<Vec<String>>>,
    err_lines: Arc<Mutex<Vec<String>>>,
}

/// How long `auth_start` waits for `claude auth login` to print the login URL
/// before failing (the CLI can spend a moment initialising its first run).
const CLAUDE_AUTH_URL_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(120);

/// How long `auth_submit_code` waits for `claude auth login` to finish the
/// credential exchange after the code is pasted.
const CLAUDE_AUTH_CODE_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(120);

/// The claude engine.
pub struct ClaudeCodeEngine {
    /// The claude binary path.
    binary: std::path::PathBuf,
    /// Session-mode adapter over the supervisor API state (`None` when the
    /// engine runs without a supervising process, e.g. the worker role;
    /// session operations then answer `unsupported`).
    pty: Option<ClaudePtyAdapter>,
    /// Live job children keyed by run id.
    jobs: Mutex<HashMap<RunId, JobHandle>>,
    /// First-appearance order of the tracked job handles (FIFO eviction of
    /// terminal handles); see [`MAX_JOBS`].
    job_order: Mutex<VecDeque<RunId>>,
    /// The `--mode` value for jobs.
    mode: StreamJsonMode,
    /// The at-most-one in-progress native `claude auth login` flow (the
    /// interactive browser flow is claude's NATIVE facility, driven over a
    /// PTY exactly like antigravity's). `None` when no flow is parked.
    auth_slot: Mutex<Option<ClaudeAuthFlow>>,
    /// The worker config jobs run under, attached by the registry/server at
    /// construction (the same way [`crate::engine::opencode::OpenCodeEngine`]
    /// holds its config) so a native compact can rebuild the exact sandboxed
    /// retry start. `None` in tests and bare (`new`) usages; job compaction
    /// then answers an error rather than guessing a config.
    config: Option<std::sync::Arc<crate::core::config::Config>>,
}

impl ClaudeCodeEngine {
    /// Builds the engine with a supervisor-adapter (`pty`) and a binary.
    /// `None` disables session mode (operations answer `unsupported`).
    pub fn new(binary: std::path::PathBuf, pty: Option<ClaudePtyAdapter>) -> Self {
        Self {
            binary,
            pty,
            jobs: Mutex::new(HashMap::new()),
            job_order: Mutex::new(VecDeque::new()),
            mode: StreamJsonMode::Normal,
            auth_slot: Mutex::new(None),
            config: None,
        }
    }

    /// Attaches the worker config the job runs and compacts under, mirroring
    /// how [`crate::engine::opencode::OpenCodeEngine`] carries its own config.
    /// Consumers that construct the engine through its bare [`Self::new`]
    /// (tests, registry-less use) leave it `None`.
    pub fn with_config(mut self, config: std::sync::Arc<crate::core::config::Config>) -> Self {
        self.config = Some(config);
        self
    }

    /// Evicts terminal handles (oldest first) until the map is under `max`,
    /// leaving live handles untouched. Called under the `jobs`/`job_order`
    /// locks before a new handle is inserted.
    fn evict_terminal_jobs(
        jobs: &mut HashMap<RunId, JobHandle>,
        order: &mut VecDeque<RunId>,
        max: usize,
    ) {
        while jobs.len() >= max {
            // Find the oldest candidate with a terminal (exited) handle.
            let evicted = order
                .iter()
                .position(|run_id| jobs.get(run_id).is_some_and(|h| h.terminal.is_some()));
            match evicted {
                Some(idx) => {
                    let run_id = order.remove(idx).expect("index from position");
                    jobs.remove(&run_id);
                }
                None => {
                    // Every tracked handle is still live: an engine saturated
                    // with running jobs evicts nothing (a live child must not
                    // be dropped and leaked); the newest insert still counts
                    // toward the cap, so the map is at most
                    // `max + (live jobs over the cap)` when all are live.
                    break;
                }
            }
        }
    }

    fn adapter(&self, endpoint: &'static str) -> Result<&ClaudePtyAdapter, EngineError> {
        self.pty
            .as_ref()
            .ok_or_else(|| EngineError::unsupported(ENGINE_ID, endpoint))
    }
}

/// Spawns a claude stream-json child for `run` (fresh job or resume),
/// configures piped stdio, delivers the first user message and starts a
/// reader thread that maps output lines to [`EngineEvent`]s in `events`
/// and records the harness session id into `session_id`. Returns the child
/// and its stdin handle; the caller owns them (the job map is only
/// touched by the caller, so a resume can reuse the same `events` /
/// `session_id` buffers across child spawns).
///
/// A free function (not `&self`) so `resume_job` can spawn while it holds a
/// mutable borrow of the `jobs` map entry it is replacing.
///
/// The worktree policy file is written into `run.workdir`'s parent
/// (mirroring the job launcher's state root) so it can fail closed
/// alongside the run's other artifacts.
fn spawn_job(
    binary: &Path,
    mode: &StreamJsonMode,
    run: &Run,
    resume: Option<&str>,
    prompt: &str,
    events: Arc<Mutex<JobEvents>>,
    session_id: Arc<Mutex<Option<ContextId>>>,
) -> Result<(Child, ChildStdin), EngineError> {
    let binary_str = binary.to_string_lossy().to_string();
    let args = StreamJsonArgs {
        binary: binary_str.clone(),
        workdir: run.workdir.clone(),
        session_id: None,
        resume: resume.map(|s| s.to_string()),
        mode: mode.clone(),
        dangerous: true,
    };
    let argv = args.argv();

    let run_id = run.id.clone();
    let workdir = run.workdir.clone();
    let state_root = workdir
        .parent()
        .unwrap_or_else(|| Path::new("/tmp"))
        .to_path_buf();
    std::fs::create_dir_all(&state_root)
        .map_err(|e| EngineError::Internal(format!("failed to create job state root: {e}")))?;
    let policy_path = state_root.join(format!("{run_id}.claude.policy.json"));
    // Every pod credential (operator token, jobset root key, the mesh token
    // directory) is hidden from the engine run; the run authenticates with
    // its own per-run credentials only.
    let base_policy =
        crate::sandbox::SandboxPolicy::for_job(&run_id, &workdir, None, Some(binary), None)
            .hide_agent_credentials();
    crate::sandbox::SandboxPolicy::write_policy_file(&base_policy, &policy_path)
        .map_err(|e| EngineError::Internal(format!("failed to write sandbox policy: {e}")))?;

    let launch =
        crate::engine::claude_code::stream_json::launch_argv(binary, &argv[1..], &policy_path);
    let mut cmd = std::process::Command::new(&launch[0]);
    cmd.args(&launch[1..]);
    cmd.current_dir(&workdir);
    cmd.stdin(std::process::Stdio::piped());
    cmd.stdout(std::process::Stdio::piped());
    crate::core::runner::detached_session(&mut cmd);
    let mut child =
        crate::core::spawn::spawn_command_tracked(&mut cmd, "claude job").map_err(|e| {
            EngineError::Internal(format!("failed to spawn claude job '{run_id}': {e}"))
        })?;

    let stdin = child
        .stdin
        .take()
        .ok_or_else(|| EngineError::Internal("claude job stdin is not piped".to_string()))?;
    let stdout = child
        .stdout
        .take()
        .ok_or_else(|| EngineError::Internal("claude job stdout is not piped".to_string()))?;

    // Deliver the first user message (the job's prompt) over stdin.
    let request_line = render_text_request(prompt);
    let mut stdin_buf = stdin;
    stdin_buf
        .write_all(format!("{request_line}\n").as_bytes())
        .map_err(|e| EngineError::Internal(format!("failed to write claude job prompt: {e}")))?;
    stdin_buf
        .flush()
        .map_err(|e| EngineError::Internal(format!("failed to flush claude job stdin: {e}")))?;

    let events_reader = Arc::clone(&events);
    let session_reader = Arc::clone(&session_id);
    let reader_run = run_id.clone();
    std::thread::Builder::new()
        .name(format!("claude-job:{reader_run}"))
        .spawn(move || read_job_stream(stdout, events_reader, session_reader))
        .map_err(|e| {
            EngineError::Internal(format!("failed to spawn claude job reader thread: {e}"))
        })?;

    Ok((child, stdin_buf))
}

/// The `--mcp-config` JSON: the harness-owned `mcp-a2a` stdio server (this
/// very binary with the `mcp-a2a` subcommand) plus the Agent-declared npm MCP
/// servers (`spec.mcpServers`, resolved by the worker's `mcp_servers` module
/// from the shared /plugins volume). The a2a server reads its credential file
/// and A2A env from the job's own environment. `None` when there is nothing
/// to register (no user servers and no resolvable current executable).
#[cfg(feature = "a2a")]
fn mcp_config() -> Option<String> {
    let mut doc = serde_json::json!({ "mcpServers": {} });
    {
        let servers = doc["mcpServers"].as_object_mut().expect("literal object");
        if let Ok(exe) = std::env::current_exe() {
            servers.insert(
                "a2a".to_string(),
                serde_json::json!({
                    "command": exe.to_string_lossy(),
                    "args": ["mcp-a2a"],
                }),
            );
        }
    }
    crate::worker::mcp_servers::merge_stdio_into(&mut doc);
    let servers = doc["mcpServers"].as_object().expect("literal object");
    if servers.is_empty() {
        None
    } else {
        Some(doc.to_string())
    }
}

#[async_trait]
impl Engine for ClaudeCodeEngine {
    fn id(&self) -> EngineId {
        ENGINE_ID.to_string()
    }

    async fn start_job(
        &self,
        spec: JobSpec,
        _ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        let run_id = run_id_from_workdir(&spec.workdir);
        let mut run = Run::new(run_id.clone(), RunKind::Job, &spec.workdir);
        run.engine = ENGINE_ID.to_string();
        run.transport = Some(Transport::StreamJson);
        run.context_id = spec.conversation_id.clone();

        // Fast path: a workdir that already has a live job is a conflict, so
        // no child is spawned at all. The authoritative check happens again
        // under the same lock at insert time (below) to close the race where
        // a second `start_job` for the same workdir lands between this probe
        // and the insert.
        if self
            .jobs
            .lock()
            .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?
            .contains_key(&run_id)
        {
            return Err(EngineError::Conflict(format!(
                "a claude job for workdir '{}' is already running",
                spec.workdir.display()
            )));
        }

        let events = Arc::new(Mutex::new(JobEvents::new(JOB_EVENT_BUFFER_CAP)));
        let session_id = Arc::new(Mutex::new(None));
        let (child, stdin) = spawn_job(
            &self.binary,
            &self.mode,
            &run,
            spec.conversation_id.as_deref(),
            &spec.prompt,
            events.clone(),
            session_id.clone(),
        )?;

        // Two jobs cannot silently overwrite each other in the `jobs` map: a
        // run id that already has a live handle is a conflict, not a replace
        // (the check and the insert share one lock acquisition so a racing
        // start_job with the same workdir cannot interleave in between).
        let mut jobs = self
            .jobs
            .lock()
            .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?;
        let mut order = self
            .job_order
            .lock()
            .map_err(|e| EngineError::Internal(format!("claude job order poisoned: {e}")))?;
        if jobs.contains_key(&run_id) {
            // The freshly spawned child must not be leaked by replacing the
            // handle; it is a new process for a workdir that already has a
            // live job, so it is killed, reaped, and untracked.
            let mut stray = child;
            let stray_pid = stray.id();
            let _ = stray.kill();
            let _ = stray.wait();
            crate::core::reaper::untrack_child(stray_pid);
            return Err(EngineError::Conflict(format!(
                "a claude job for workdir '{}' is already running",
                spec.workdir.display()
            )));
        }
        // Keep the map bounded: evict terminal handles (oldest first) before
        // inserting a new one; live handles are never evicted.
        Self::evict_terminal_jobs(&mut jobs, &mut order, MAX_JOBS);
        order.push_back(run_id.clone());
        jobs.insert(
            run_id.clone(),
            JobHandle {
                child,
                stdin: Some(stdin),
                session_id,
                events,
                terminal: None,
            },
        );
        Ok(run_id)
    }

    async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
        let mut jobs = self
            .jobs
            .lock()
            .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?;
        let handle = jobs.get_mut(&run.id).ok_or_else(|| EngineError::NotFound {
            run: run.id.clone(),
        })?;
        // A resume is keyed on the harness conversation/session id.
        let resume_session = if let Some(id) = run.context_id.clone() {
            id
        } else {
            // A caller that lost the resolved id can still resume through the
            // harness session id the output stream captured.
            handle
                .session_id
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .clone()
                .unwrap_or_default()
        };
        if resume_session.is_empty() {
            return Err(EngineError::Conflict(format!(
                "job '{}' has no conversation id; cannot resume",
                run.id
            )));
        }
        // One resume at a time: the previous child must have exited. The
        // `terminal` slot keeps the observed outcome across `job_status`
        // probes, because `Child::try_wait` reports an exit only once.
        let exited = match handle.terminal {
            Some(RunStatus::Done) | Some(RunStatus::Failed) | Some(RunStatus::Killed) => true,
            Some(_) => false,
            None => match handle.child.try_wait() {
                Ok(Some(status)) => {
                    crate::core::reaper::untrack_child(handle.child.id());
                    handle.terminal = Some(if status.success() {
                        RunStatus::Done
                    } else {
                        RunStatus::Failed
                    });
                    true
                }
                Ok(None) => false,
                Err(e) => {
                    return Err(EngineError::Internal(format!(
                        "failed to probe claude job child: {e}"
                    )))
                }
            },
        };
        if !exited {
            return Err(EngineError::Conflict(format!(
                "job '{}' is still running; cannot resume",
                run.id
            )));
        }
        // Reuse the handle's event/session buffers so the resumed turn's
        // events are contiguous with the previous run's.
        let run_events = Arc::clone(&handle.events);
        let run_session = Arc::clone(&handle.session_id);
        let (child, stdin) = spawn_job(
            &self.binary,
            &self.mode,
            run,
            Some(&resume_session),
            prompt,
            Arc::clone(&run_events),
            Arc::clone(&run_session),
        )?;
        *handle = JobHandle {
            child,
            stdin: Some(stdin),
            session_id: run_session,
            events: run_events,
            terminal: None,
        };
        Ok(())
    }

    /// Real (`/compact`) context compaction for a claude run.
    ///
    /// A job is compacted by resuming its conversation through the same
    /// sandboxed start as a retry, sending `/compact` (with the caller's
    /// instructions, when given) as the turn input. The outcome is reported as
    /// successful only when the program itself says it compacted: the stream-json
    /// output carries a `system` message with `subtype:"compact_boundary"` once
    /// the context has been summarised and the program then exits cleanly. Any
    /// other end — the program exits without a boundary, exits non-zero after
    /// one, or exceeds the time limit — is a failure carrying the program's
    /// last output text.
    async fn compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        match run.kind {
            RunKind::Job => self.compact_job(run, instructions).await,
            RunKind::Session => self.compact_session(run, instructions).await,
        }
    }

    async fn job_status(&self, run: &Run) -> Result<RunStatus, EngineError> {
        let mut jobs = self
            .jobs
            .lock()
            .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?;
        let handle = jobs.get_mut(&run.id).ok_or_else(|| EngineError::NotFound {
            run: run.id.clone(),
        })?;
        if let Some(terminal) = handle.terminal {
            return Ok(terminal);
        }
        match handle.child.try_wait() {
            Ok(Some(status)) => {
                crate::core::reaper::untrack_child(handle.child.id());
                let outcome = if status.success() {
                    RunStatus::Done
                } else {
                    RunStatus::Failed
                };
                handle.terminal = Some(outcome);
                Ok(outcome)
            }
            Ok(None) => Ok(RunStatus::Running),
            Err(e) => Err(EngineError::Internal(format!(
                "failed to probe claude job child: {e}"
            ))),
        }
    }

    fn is_idle(&self, run: &Run) -> Result<bool, EngineError> {
        // A finished job is idle (its next turn can be started with the queued
        // message); a live job child is busy until it exits. A session is idle
        // when it is RUNNING (between turns: the PTY is idle, so the bracketed
        // paste of the `idle_turn` can be delivered). Everything else (pending,
        // stopped, failed, backoff) is not idle.
        match run.kind {
            RunKind::Job => {
                let jobs = self
                    .jobs
                    .lock()
                    .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?;
                let handle = jobs.get(&run.id).ok_or_else(|| EngineError::NotFound {
                    run: run.id.clone(),
                })?;
                Ok(handle.terminal.is_some())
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
        // The `idle_turn` step of §7.14: the queued message starts the run's
        // NEXT turn. A finished job is resumed with the joined framed text; a
        // running interactive session gets it as the next user input (the PTY
        // bracketed paste). Never kills.
        match run.kind {
            RunKind::Job => self.resume_job(run, joined).await,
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
        // A claude job has no live channel for mid-turn messages (its stdin is
        // consumed by the driver); only the interactive PTY session can carry
        // a message live. Jobs answer unsupported and the E4 layer queues.
        let adapter = self.adapter("session.message")?;
        adapter.send_message(&run.id, text)?;
        Ok(MessageDelivery::Live)
    }

    async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
        let adapter = self.adapter("session.stop")?;
        adapter.stop(&run.id, restart)
    }

    fn supports_live_stdin(&self) -> bool {
        true
    }

    fn supports_remote_control(&self) -> bool {
        true
    }

    /// The program writes its state file only after its start screens (theme,
    /// sign-in, folder trust), so the file is the signal; the transcript is
    /// not, it appears with the first message.
    fn past_start_screens(
        &self,
        session: &crate::engine::SessionDef,
        since: std::time::SystemTime,
    ) -> Option<bool> {
        let mut state = ClaudeRemoteControlObserver::new(session);
        state.started = since;
        Some(state.read_sessions_file().is_some())
    }

    fn new_remote_control_observer(
        &self,
        session: &crate::orchestrate::config::SessionConfig,
        _pid: i32,
    ) -> Option<Box<dyn crate::engine::RemoteControlObserver>> {
        if session.remote_control.unwrap_or(true) {
            Some(Box::new(ClaudeRemoteControlObserver::new(session)))
        } else {
            None
        }
    }

    fn job_command(
        &self,
        job: &JobMetadata,
        turn: TurnInput<'_>,
    ) -> Result<LaunchPlan, EngineError> {
        let mut args: Vec<String> = vec![
            "--dangerously-skip-permissions".to_string(),
            "-p".to_string(),
            "--input-format".to_string(),
            "stream-json".to_string(),
            "--output-format".to_string(),
            "stream-json".to_string(),
            "--verbose".to_string(),
        ];

        if job.mode.eq_ignore_ascii_case("plan") {
            args.push("--permission-mode".to_string());
            args.push("plan".to_string());
        }

        if let Some(m) = &job.model {
            args.push("--model".to_string());
            args.push(m.clone());
        }

        if let Some(effort) = job.effort.as_deref().filter(|e| !e.is_empty()) {
            args.push("--effort".to_string());
            args.push(effort.to_string());
        }

        // The harness-owned `mcp-a2a` server is the agent's only way to send
        // A2A messages (SPEC §8); the Agent's npm MCP servers ride along in
        // the same `--mcp-config` document.
        #[cfg(feature = "a2a")]
        if let Some(config) = mcp_config() {
            args.push("--mcp-config".to_string());
            args.push(config);
        }

        // A synthetic resume carries an A2A message, not a user prompt: its
        // first line is the marked synthetic user line (stored by Claude Code as
        // "[MESSAGE FROM NON-USER SOURCE - NOT USER INPUT]"). Start turns and
        // plain retries keep the ordinary user line.
        let (prompt, synthetic) = match turn {
            TurnInput::Start { prompt, .. } => (prompt, false),
            TurnInput::Resume {
                prompt,
                conversation,
                synthetic,
                ..
            } => {
                if let Some(conv_id) = conversation {
                    args.push("--resume".to_string());
                    args.push(conv_id.to_string());
                }
                (prompt, synthetic)
            }
        };

        let mut first_line = if synthetic {
            stream_json::render_synthetic_request(prompt)
        } else {
            render_text_request(prompt)
        };
        if !first_line.ends_with('\n') {
            first_line.push('\n');
        }

        let mut env: Vec<(String, String)> = Vec::new();
        if let Some(key) = claude_auth_home().and_then(|h| read_claude_api_key(&h)) {
            env.push(("ANTHROPIC_API_KEY".to_string(), key));
        }
        // The live compaction settings (threshold window, auto on/off) apply
        // from this launch.
        env.extend(live_compaction_env());

        Ok(LaunchPlan {
            program: self.binary.clone(),
            args,
            env,
            stdin: StdinMode::Pipe {
                first_line: Some(first_line),
            },
            pty: false,
        })
    }

    fn session_command(
        &self,
        session: &SessionDef,
        resume: ResumeMode,
    ) -> Result<LaunchPlan, EngineError> {
        let is_resume = matches!(resume, ResumeMode::Resume);
        // Per-session remote control (on by default; `false` opts out). Claude
        // Code honours the wished name and adds the option itself; the
        // controller renders remote_control/remote_name rather than baking the
        // option into the args.
        let remote_control = session.remote_control.unwrap_or(true);
        let mut args: Vec<String> = Vec::new();
        let mut session_arg_inserted = false;
        let mut has_remote_control = false;

        let claude_args = &session.claude_args;
        let mut i = 0;
        while i < claude_args.len() {
            let arg = claude_args[i].as_str();
            if let Some(value) = arg.strip_prefix("--remote-control=") {
                // Inline form `--remote-control=<name>`: kept only when remote
                // control is enabled.
                has_remote_control = true;
                if remote_control {
                    args.push(format!("--remote-control={value}"));
                }
                i += 1;
                continue;
            }
            if arg == "--remote-control" {
                // Bare flag; the following token is its value unless it is
                // another flag. A user-supplied form is kept as-is (dedup).
                has_remote_control = true;
                if !remote_control {
                    // Opted out: drop the flag and its separate value.
                    if i + 1 < claude_args.len() && !claude_args[i + 1].starts_with('-') {
                        i += 1;
                    }
                    i += 1;
                    continue;
                }
                args.push(arg.to_string());
                if i + 1 < claude_args.len() && !claude_args[i + 1].starts_with('-') {
                    i += 1;
                    args.push(claude_args[i].clone());
                }
                i += 1;
                continue;
            }
            args.push(arg.to_string());
            if arg == "--dangerously-skip-permissions" && !session_arg_inserted {
                if is_resume {
                    args.push("--resume".to_string());
                    args.push(session.session_id.clone());
                } else {
                    args.push("--session-id".to_string());
                    args.push(session.session_id.clone());
                }
                session_arg_inserted = true;
            }
            i += 1;
        }

        if !session_arg_inserted {
            if is_resume {
                args.push("--resume".to_string());
                args.push(session.session_id.clone());
            } else {
                args.push("--session-id".to_string());
                args.push(session.session_id.clone());
            }
        }

        // An option given in the arguments wins over the model of the session.
        if let Some(model) = session.model.as_deref().filter(|m| !m.is_empty()) {
            if !args
                .iter()
                .any(|a| a == "--model" || a.starts_with("--model="))
            {
                args.push("--model".to_string());
                args.push(model.to_string());
            }
        }

        // Add the remote-control option when enabled and not already present.
        if remote_control && !has_remote_control {
            args.push("--remote-control".to_string());
            if let Some(name) = session.remote_name.as_deref() {
                if !name.is_empty() {
                    args.push(name.to_string());
                }
            }
        }

        let mut env: Vec<(String, String)> = session
            .env
            .iter()
            .map(|(k, v)| (k.clone(), v.clone()))
            .collect();
        // The live compaction settings join the session env; an explicitly
        // set session variable always wins (no duplicate keys).
        for (k, v) in live_compaction_env() {
            if !env.iter().any(|(ek, _)| ek == &k) {
                env.push((k, v));
            }
        }
        env.sort_by(|a, b| a.0.cmp(&b.0));

        Ok(LaunchPlan {
            program: session.claude_code_binary.clone(),
            args,
            env,
            stdin: StdinMode::Null,
            pty: true,
        })
    }

    fn classify_exit(&self, exit: ExitInfo, log_tail: &[u8]) -> JobStatus {
        let log = String::from_utf8_lossy(log_tail);
        crate::core::job::determine_status_from_claude(exit.code, &log)
    }

    fn conversation_id(&self, job: &JobMetadata) -> Option<ContextId> {
        if let Some(ref conv_id) = job.conversation_id {
            if !conv_id.trim().is_empty() {
                return Some(conv_id.clone());
            }
        }
        let run_id = run_id_from_workdir(&job.worktree_path);
        if let Ok(jobs) = self.jobs.lock() {
            if let Some(handle) = jobs.get(&run_id) {
                if let Ok(slot) = handle.session_id.lock() {
                    if let Some(ref id) = *slot {
                        if !id.trim().is_empty() {
                            return Some(id.clone());
                        }
                    }
                }
            }
        }
        None
    }

    async fn events(&self, run: &Run, after: u64) -> Result<Vec<EngineEvent>, EngineError> {
        match run.kind {
            RunKind::Job => {
                let jobs = self
                    .jobs
                    .lock()
                    .map_err(|e| EngineError::Internal(format!("claude job map poisoned: {e}")))?;
                let handle = jobs.get(&run.id).ok_or_else(|| EngineError::NotFound {
                    run: run.id.clone(),
                })?;
                let buffer = handle.events.lock().map_err(|e| {
                    EngineError::Internal(format!("claude job events poisoned: {e}"))
                })?;
                Ok(buffer.after(after))
            }
            // Session structured reads come from the claude transcript.
            RunKind::Session => {
                let adapter = self.adapter("session.log")?;
                adapter.events(run, after)
            }
        }
    }

    fn extract_todos(&self, log: &str) -> Vec<crate::engine::run::TodoItem> {
        let mut latest: Vec<crate::engine::run::TodoItem> = Vec::new();
        for line in log.lines() {
            let Ok(val) = serde_json::from_str::<serde_json::Value>(line) else {
                continue;
            };
            let Some(content_arr) = val
                .get("message")
                .and_then(|m| m.get("content"))
                .and_then(|c| c.as_array())
                .or_else(|| val.get("content").and_then(|c| c.as_array()))
            else {
                continue;
            };
            for block in content_arr {
                if block.get("type").and_then(|v| v.as_str()) == Some("tool_use")
                    && block.get("name").and_then(|v| v.as_str()) == Some("TodoWrite")
                {
                    if let Some(todos) = block
                        .get("input")
                        .and_then(|i| i.get("todos"))
                        .and_then(|t| t.as_array())
                    {
                        latest = todos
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
                    }
                }
            }
        }
        latest
    }

    /// Returns the stable model aliases accepted by the `claude` CLI (`--model`)
    /// along with any configured default model or `ANTHROPIC_MODEL` /
    /// `CLAUDE_MODEL` env override.
    fn list_models(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<(String, String)>, EngineError> {
        let mut out = vec![
            ("sonnet".to_string(), "Sonnet".to_string()),
            ("opus".to_string(), "Opus".to_string()),
            ("haiku".to_string(), "Haiku".to_string()),
        ];
        if let Some(ref m) = config.default_model {
            let trimmed = m.trim();
            if !trimmed.is_empty() && !out.iter().any(|(id, _)| id == trimmed) {
                out.push((trimmed.to_string(), trimmed.to_string()));
            }
        }
        for var in ["ANTHROPIC_MODEL", "CLAUDE_MODEL"] {
            if let Ok(val) = std::env::var(var) {
                let trimmed = val.trim();
                if !trimmed.is_empty() && !out.iter().any(|(id, _)| id == trimmed) {
                    out.push((trimmed.to_string(), trimmed.to_string()));
                }
            }
        }
        Ok(out)
    }

    fn supports_auth(&self) -> bool {
        true
    }

    fn auth_status(&self, config: &crate::core::config::Config) -> Result<bool, EngineError> {
        if read_claude_api_key(&config.home).is_some() {
            return Ok(true);
        }
        let program = self.configured_program(config);
        let credentials = credentials_stamp(&config.home);
        let key = (program.clone(), config.home.clone());
        // Held while the program runs: callers that arrive meanwhile share its answer.
        let mut answers = AUTH_ANSWERS.lock().unwrap_or_else(|e| e.into_inner());
        if let Some(known) = answers.get(&key) {
            if known.credentials == credentials && known.asked.elapsed() < AUTH_ANSWER_TTL {
                return Ok(known.signed_in);
            }
        }
        let mut cmd = crate::core::program::engine_program(&program, &config.home, &[])
            .map_err(|e| EngineError::Internal(format!("claude auth status failed: {e}")))?;
        cmd.args(["auth", "status"]);
        let out = crate::core::reaper::output_tracked(&mut cmd)
            .map_err(|e| EngineError::Internal(format!("claude auth status failed: {e}")))?;
        let signed_in = out.status.success();
        answers.insert(
            key,
            AuthAnswer {
                signed_in,
                credentials,
                asked: std::time::Instant::now(),
            },
        );
        Ok(signed_in)
    }

    fn auth_providers_status(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<crate::core::auth::AuthProviderStatus>, EngineError> {
        if read_claude_api_key(&config.home).is_some() {
            return Ok(vec![crate::core::auth::AuthProviderStatus {
                id: "anthropic".to_string(),
                authenticated: true,
                auth_type: Some("api".to_string()),
            }]);
        }
        let oauth_ok = self.auth_status(config).unwrap_or(false);
        Ok(vec![crate::core::auth::AuthProviderStatus {
            id: "anthropic".to_string(),
            authenticated: oauth_ok,
            auth_type: oauth_ok.then(|| "oauth".to_string()),
        }])
    }

    fn auth_methods(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::auth::AuthMethodsResponse, EngineError> {
        let status = self.auth_providers_status(config)?;
        let st = status.into_iter().next();
        Ok(crate::core::auth::AuthMethodsResponse {
            engine: "claude-code".to_string(),
            providers: vec![crate::core::auth::AuthProvider {
                id: "anthropic".to_string(),
                name: "Anthropic".to_string(),
                configured: st.as_ref().is_some_and(|s| s.authenticated),
                auth_type: st.and_then(|s| s.auth_type),
                methods: vec![
                    crate::core::auth::AuthMethod {
                        id: "oauth_claudeai".to_string(),
                        label: "OAuth (Claude Subscription)".to_string(),
                        method_type: "oauth_code".to_string(),
                        fields: Vec::new(),
                    },
                    crate::core::auth::AuthMethod {
                        id: "oauth_console".to_string(),
                        label: "OAuth (Anthropic Console)".to_string(),
                        method_type: "oauth_code".to_string(),
                        fields: Vec::new(),
                    },
                    crate::core::auth::AuthMethod {
                        id: "api".to_string(),
                        label: "API Key".to_string(),
                        method_type: "api".to_string(),
                        fields: vec![crate::core::auth::AuthField {
                            name: "api_key".to_string(),
                            label: "Anthropic API Key".to_string(),
                            secret: true,
                        }],
                    },
                ],
            }],
        })
    }

    fn auth_set_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
        _method: Option<&str>,
        api_key: &str,
    ) -> Result<(), EngineError> {
        let provider = provider.trim();
        if !provider.is_empty() && provider != "anthropic" {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid(
                    "invalid_input",
                    format!(
                        "unsupported provider '{provider}' for claude-code (expected 'anthropic')"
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
        write_claude_api_key(&config.home, api_key)
            .map_err(|e| EngineError::Internal(format!("{e:#}")))
    }

    fn auth_delete_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
    ) -> Result<(), EngineError> {
        let provider = provider.trim();
        if !provider.is_empty() && provider != "anthropic" {
            return Err(EngineError::AgentRun(
                crate::core::error::AgentRunError::invalid(
                    "invalid_input",
                    format!(
                        "unsupported provider '{provider}' for claude-code (expected 'anthropic')"
                    ),
                ),
            ));
        }
        let _ = delete_claude_api_key(&config.home);
        let program = self.configured_program(config);
        let mut cmd = std::process::Command::new(&program);
        cmd.args(["auth", "logout"]);
        let _ = crate::core::reaper::output_tracked(&mut cmd);
        let _ = crate::core::auth::remove_secret_file(
            &config.home.join(".claude").join(".credentials.json"),
        );
        if let Err(e) = crate::core::run_home::remove_sign_in_from_all_runs(
            &config.state_root,
            crate::core::run_home::CLAUDE_SIGN_IN,
        ) {
            tracing::warn!(
                component = "claude-code",
                error = %format!("{e:#}"),
                action = "ignored",
                "failed to remove Claude Code sign-in copies from runs"
            );
        }
        forget_auth_answers();
        Ok(())
    }

    fn auth_start(
        &self,
        config: &crate::core::config::Config,
        _provider: Option<&str>,
        method: Option<&str>,
    ) -> Result<crate::core::auth::AuthStart, EngineError> {
        let program = self.configured_program(config);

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

        // Claude Code's `claude auth login` is an INTERACTIVE browser flow
        // (CLI reference: "Sign in to your Anthropic account"; the login page
        // opens a browser and, when it shows a code instead of redirecting
        // back, prompts "Paste code here if prompted", ending with "Login
        // successful"). The code is therefore handed to the child's TTY --
        // exactly the way the antigravity OAuth flow is driven (a PTY on stdin, wait
        // for the URL, paste the code, wait for completion). No
        // provider/method selectors exist for `claude auth login`, so the
        // request body's fields are ignored here.
        let (pty_master, pty_slave) =
            crate::core::pty::open_pty().map_err(|e| EngineError::Internal(format!("{e:#}")))?;
        let home = &config.home;

        let mut cmd = crate::core::program::engine_program(&program, home, &[])
            .map_err(|e| EngineError::Internal(format!("claude auth login: {e}")))?;
        cmd.arg("auth").arg("login");
        match method.map(str::trim) {
            Some("oauth_console") | Some("OAuth (Anthropic Console)") => {
                cmd.arg("--console");
            }
            Some("oauth_claudeai") | Some("OAuth (Claude Subscription)") => {
                cmd.arg("--claudeai");
            }
            _ => {}
        }
        cmd.env_clear()
            .envs(crate::core::auth::auth_flow_env(home, config))
            .current_dir(home)
            .stdin(std::process::Stdio::from(pty_slave))
            .stdout(std::process::Stdio::piped())
            .stderr(std::process::Stdio::piped());
        crate::core::runner::detached_session(&mut cmd);
        let mut child = crate::core::spawn::spawn_command_tracked(&mut cmd, "claude auth")
            .map_err(|e| {
                EngineError::Internal(format!(
                    "Failed to spawn claude for the auth flow (configured path: {}): {e}",
                    program.display()
                ))
            })?;
        let _tracked = crate::core::reaper::TrackedChild::new(child.id());
        let stdout = child.stdout.take().expect("stdout was piped");
        let stderr = child.stderr.take().expect("stderr was piped");

        let out_lines = Arc::new(Mutex::new(Vec::new()));
        let err_lines = Arc::new(Mutex::new(Vec::new()));
        spawn_auth_line_reader(stdout, out_lines.clone());
        spawn_auth_line_reader(stderr, err_lines.clone());

        // Wait for the login URL on the transcripts (deadline: url_timeout).
        let deadline = std::time::Instant::now() + CLAUDE_AUTH_URL_TIMEOUT;
        let url = loop {
            let all = transcript(&out_lines, &err_lines);
            if let Some(url) = extract_url(&all) {
                break url;
            }
            match child.try_wait() {
                Ok(Some(status)) => {
                    // The child exited before printing a URL: the flow was
                    // probably already authenticated or rejected.
                    return Err(EngineError::Internal(format!(
                        "claude auth login exited before printing a login URL (exit code {}):\n{}",
                        status.code().unwrap_or(-1),
                        all.join("\n")
                    )));
                }
                Ok(None) => {}
                Err(e) => {
                    return Err(EngineError::Internal(format!(
                        "Failed to poll the claude auth child: {e}"
                    )));
                }
            }
            if std::time::Instant::now() >= deadline {
                kill_child_tree(&mut child);
                return Err(EngineError::Internal(format!(
                    "claude auth login timed out waiting for the login URL ({}s). Output so far:\n{}",
                    CLAUDE_AUTH_URL_TIMEOUT.as_secs(),
                    transcript(&out_lines, &err_lines).join("\n")
                )));
            }
            std::thread::sleep(std::time::Duration::from_millis(50));
        };

        let prompt_lines = transcript(&out_lines, &err_lines);

        // Park the flow; a parallel start that won the slot first wins.
        let flow = ClaudeAuthFlow {
            child,
            pty_master,
            out_lines,
            err_lines,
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

        Ok(crate::core::auth::AuthStart::Pending {
            oauth_url: url,
            engine: ENGINE_ID.to_string(),
            code: None,
            prompt_lines,
        })
    }

    fn auth_submit_code(
        &self,
        config: &crate::core::config::Config,
        code: &str,
    ) -> Result<crate::core::auth::AuthResult, EngineError> {
        let no_flow = || {
            EngineError::AgentRun(crate::core::error::AgentRunError::not_found(
                "auth_not_in_progress",
                "no authentication is in progress on this server",
            ))
        };
        // Take the flow and release the slot right away: the exchange can
        // last up to CLAUDE_AUTH_CODE_TIMEOUT and must not hold the lock, or
        // auth_cancel and auth_start would block for its whole duration.
        let mut flow = {
            let mut slot = self.auth_slot.lock().unwrap();
            match slot.take() {
                Some(f) => f,
                None => return Err(no_flow()),
            }
        };
        // A flow is ended the moment its child exits: probe before touching
        // the PTY so a dead child bails immediately with the transcript.
        match flow.child.try_wait() {
            Ok(Some(status)) => {
                return Err(EngineError::Internal(format!(
                    "authentication flow already ended (claude exited with code {}): {}",
                    status.code().unwrap_or(-1),
                    transcript(&flow.out_lines, &flow.err_lines).join("\n")
                )));
            }
            Ok(None) => {}
            Err(e) => {
                return Err(EngineError::Internal(format!(
                    "Failed to wait on the claude auth child: {e}"
                )))
            }
        }

        // Hand the code to claude: write the line to the PTY master, which
        // delivers it to the child's stdin at the "Paste code here if
        // prompted" prompt. The master stays open afterwards.
        let pre_out = transcript(&flow.out_lines, &flow.err_lines).len();
        let code_line = format!("{code}\n");
        let mut written = 0usize;
        while written < code_line.len() {
            // SAFETY: `pty_master` is a valid, open fd and the buffer
            // outlives the call. n <= 0 (claude already hung up) breaks the
            // loop; the exit status below decides the outcome.
            let n = unsafe {
                libc::write(
                    flow.pty_master.as_raw_fd(),
                    code_line.as_ptr().add(written) as *const std::ffi::c_void,
                    code_line.len() - written,
                )
            };
            if n <= 0 {
                break;
            }
            written += n as usize;
        }

        // Wait for the exchange to finish: the child exits, or the transcript
        // shows "Login successful" (deadline: code_timeout).
        let deadline = std::time::Instant::now() + CLAUDE_AUTH_CODE_TIMEOUT;
        let child_exited = loop {
            match flow.child.try_wait() {
                Ok(Some(status)) => break Some(status),
                Ok(None) => {}
                Err(e) => {
                    return Err(EngineError::Internal(format!(
                        "Failed to wait on the claude auth child: {e}"
                    )))
                }
            }
            let done = transcript(&flow.out_lines, &flow.err_lines)
                .iter()
                .any(|l| l.to_lowercase().contains("login successful"));
            if done {
                break None;
            }
            if std::time::Instant::now() >= deadline {
                kill_child_tree(&mut flow.child);
                return Err(EngineError::Internal(format!(
                    "claude auth login timed out waiting to finish after the code was pasted ({}s)",
                    CLAUDE_AUTH_CODE_TIMEOUT.as_secs()
                )));
            }
            std::thread::sleep(std::time::Duration::from_millis(100));
        };

        let exit_code = match &child_exited {
            Some(status) => status.code().unwrap_or(-1),
            None => {
                kill_child_tree(&mut flow.child);
                -1
            }
        };
        // Give the line readers a moment to deliver the last bytes written
        // before the pipe closed.
        std::thread::sleep(std::time::Duration::from_millis(100));
        let full = transcript(&flow.out_lines, &flow.err_lines);
        // The client already printed everything before the code exchange:
        // report the tail.
        let skip_out = pre_out.min(full.len());
        let stdout_lines = full[skip_out..].to_vec();

        let success = match &child_exited {
            None => true,
            Some(status) => {
                status.code() == Some(0)
                    || full
                        .iter()
                        .any(|l| l.to_lowercase().contains("login successful"))
            }
        };

        if !success {
            let mut message = if exit_code == 0 {
                "claude exited 0 without completing the login".to_string()
            } else {
                format!("claude exited with code {exit_code} without completing the login")
            };
            if !stdout_lines.is_empty() {
                message.push_str(&format!(
                    ". Output after the code was submitted:\n{}",
                    stdout_lines.join("\n")
                ));
            }
            return Err(EngineError::Internal(message));
        }
        crate::core::run_home::hand_out_sign_in_to_all_runs(
            &config.home,
            &config.state_root,
            crate::core::run_home::CLAUDE_SIGN_IN,
        );
        forget_auth_answers();

        Ok(crate::core::auth::AuthResult {
            engine: ENGINE_ID.to_string(),
            stdout_lines,
            stderr_lines: Vec::new(),
        })
    }

    fn auth_cancel(&self, _config: &crate::core::config::Config) -> Result<(), EngineError> {
        let no_flow = || {
            EngineError::AgentRun(crate::core::error::AgentRunError::not_found(
                "auth_not_in_progress",
                "no authentication is in progress on this server",
            ))
        };
        let mut slot = self.auth_slot.lock().unwrap();
        match slot.take() {
            Some(mut flow) => {
                kill_child_tree(&mut flow.child);
                Ok(())
            }
            None => Err(no_flow()),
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
            "claude-code",
            account_key,
            &config.quota.budgets,
            now,
        ) {
            return Ok(vec![snap]);
        }
        crate::core::quota::providers::claude::refresh_claude(config, account_key)
            .map(|s| vec![s])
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
        let ev_type = obj.get("type").and_then(|v| v.as_str()).unwrap_or("");
        let entry = match ev_type {
            "system" => {
                let subtype = obj.get("subtype").and_then(|v| v.as_str()).unwrap_or("");
                if matches!(subtype, "api_retry" | "rate_limit_event") {
                    let status = obj
                        .get("status")
                        .or_else(|| obj.get("rate_limit_info").and_then(|r| r.get("status")))
                        .and_then(|v| v.as_str())
                        .map(ToString::to_string);
                    let rejected = status
                        .as_deref()
                        .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
                    if rejected || subtype == "api_retry" {
                        let kind = if has_quota_marker(trimmed) || subtype == "rate_limit_event" {
                            LogKind::Quota
                        } else {
                            LogKind::ProviderError
                        };
                        let level = if rejected {
                            LogLevel::Error
                        } else {
                            LogLevel::Warn
                        };
                        let text = if subtype == "rate_limit_event" {
                            "Rate limit event"
                        } else {
                            "API retry"
                        };
                        return vec![LogEntry::new(LogPlane::Control, kind, level, text, job_id)
                            .with_ts(ts)
                            .with_status(status)];
                    }
                }
                LogEntry::new(
                    LogPlane::Data,
                    LogKind::Status,
                    LogLevel::Info,
                    subtype,
                    job_id,
                )
                .with_ts(ts)
                .with_status(Some(subtype.to_string()))
            }
            "rate_limit_event" => {
                let status = obj
                    .get("status")
                    .or_else(|| obj.get("rate_limit_info").and_then(|r| r.get("status")))
                    .and_then(|v| v.as_str())
                    .map(ToString::to_string);
                let rejected = status
                    .as_deref()
                    .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
                if rejected {
                    LogEntry::new(
                        LogPlane::Control,
                        LogKind::Quota,
                        LogLevel::Error,
                        "Rate limit event",
                        job_id,
                    )
                    .with_ts(ts)
                    .with_status(status)
                } else {
                    LogEntry::new(
                        LogPlane::Data,
                        LogKind::Status,
                        LogLevel::Debug,
                        trimmed,
                        job_id,
                    )
                    .with_ts(ts)
                    .with_status(status)
                }
            }
            "assistant" | "user" => {
                let content = obj.get("message").and_then(|m| m.get("content"));
                let Some(blocks) = content.and_then(|c| c.as_array()) else {
                    let kind = if ev_type == "user" {
                        LogKind::Prompt
                    } else {
                        LogKind::Assistant
                    };
                    let text = content.map(value_text).unwrap_or_default();
                    return vec![
                        LogEntry::new(LogPlane::Data, kind, LogLevel::Info, text, job_id)
                            .with_ts(ts),
                    ];
                };
                return blocks
                    .iter()
                    .filter_map(|block| {
                        let field = |name: &str| block.get(name).and_then(|v| v.as_str());
                        let entry = |kind, level, text: String| {
                            LogEntry::new(LogPlane::Data, kind, level, text, job_id)
                                .with_ts(ts.clone())
                        };
                        match field("type")? {
                            "text" => {
                                let kind = if ev_type == "user" {
                                    LogKind::Prompt
                                } else {
                                    LogKind::Assistant
                                };
                                Some(entry(kind, LogLevel::Info, field("text")?.to_string()))
                            }
                            "thinking" => Some(entry(
                                LogKind::Reasoning,
                                LogLevel::Debug,
                                field("thinking")?.to_string(),
                            )),
                            "tool_use" => {
                                let input = block.get("input").cloned();
                                let text = input.as_ref().map(value_text).unwrap_or_default();
                                Some(
                                    entry(LogKind::ToolCall, LogLevel::Info, text)
                                        .with_tool(field("name").map(ToString::to_string))
                                        .with_input(input)
                                        .with_step(field("id").map(ToString::to_string)),
                                )
                            }
                            "tool_result" => {
                                let failed =
                                    block.get("is_error").and_then(|v| v.as_bool()) == Some(true);
                                let (level, status) = if failed {
                                    (LogLevel::Error, "error")
                                } else {
                                    (LogLevel::Info, "ok")
                                };
                                let text = match block.get("content") {
                                    Some(serde_json::Value::Array(parts)) => parts
                                        .iter()
                                        .filter_map(|p| p.get("text").and_then(|v| v.as_str()))
                                        .collect::<Vec<_>>()
                                        .join("\n"),
                                    Some(other) => value_text(other),
                                    None => String::new(),
                                };
                                Some(
                                    entry(LogKind::ToolResult, level, text)
                                        .with_status(Some(status.to_string()))
                                        .with_step(field("tool_use_id").map(ToString::to_string)),
                                )
                            }
                            _ => None,
                        }
                    })
                    .collect();
            }
            "result" => {
                let is_err = obj.get("is_error").and_then(|v| v.as_bool()) == Some(true);
                let subtype = obj.get("subtype").and_then(|v| v.as_str()).unwrap_or("");
                if is_err || subtype.starts_with("error") {
                    let kind = if has_quota_marker(trimmed) {
                        LogKind::Quota
                    } else {
                        LogKind::ProviderError
                    };
                    LogEntry::new(
                        LogPlane::Control,
                        kind,
                        LogLevel::Error,
                        "Run ended with an error",
                        job_id,
                    )
                    .with_ts(ts)
                    .with_status(Some(subtype.to_string()))
                } else {
                    let text = obj
                        .get("result")
                        .and_then(|v| v.as_str())
                        .unwrap_or(trimmed)
                        .to_string();
                    LogEntry::new(LogPlane::Data, LogKind::Final, LogLevel::Info, text, job_id)
                        .with_ts(ts)
                        .with_status(Some(subtype.to_string()))
                }
            }
            _ => LogEntry::unrecognized_event(Some(ev_type), job_id).with_ts(ts),
        };
        vec![entry]
    }

    fn capabilities(&self) -> CapabilityTable {
        // The claude job driver (engine-aware runner) provides the full job
        // lifecycle over the same HTTP/CLI surface as antigravity (S1 engine
        // parity): start/status/retry/events plus list/kill/result and the
        // worktree inspection endpoints, which are engine-agnostic (they
        // operate on the job row / worktree and already parse claude's
        // stream-json text). Tested end-to-end through the black-box suite
        // (tests/cli/run-tests.sh, T172+) and the job.rs/result.rs unit
        // tests.
        CapabilityTable::builder(ENGINE_ID)
            .transport(Transport::StreamJson)
            .native(&[
                "job.start",
                "job.status",
                "job.list",
                "job.kill",
                "job.retry",
                "job.events",
                "job.result",
                "workspace.*",
                "session.start",
                "session.stop",
                "session.restart",
                "session.log",
                "session.message",
                // Native compaction: an ended job is resumed with `/compact`
                // through the same sandboxed start as a retry and succeeds
                // only when the program emits `compact_boundary`; a running
                // job answers a conflict. See [ClaudeCodeEngine::compact].
                "compact",
                // Design §7.14: the harness puts queued A2A messages
                // into the model's context (mcp-a2a tool_result + the session
                // hooks); the supported channels are in `inject_channels`.
                "a2a.inject",
            ])
            .emulated(&[
                "interrupt",
                "pause",
                "fork",
                "revert",
                "todo",
                "a2a.send_message",
            ])
            .build()
    }

    fn display_name(&self) -> &str {
        "claude-code"
    }

    fn classify_status(&self, exit_code: Option<i32>, log: &str) -> JobStatus {
        crate::core::job::determine_status_from_claude(exit_code, log)
    }

    fn normalize_prompt(&self, prompt: &str, _job_id: &str, _retry_count: u32) -> String {
        prompt.to_string()
    }

    fn extract_usage(&self, log: &str) -> Option<crate::engine::JobUsage> {
        crate::core::job::extract_claude_code_usage(log)
    }

    fn configured_program(&self, config: &crate::core::config::Config) -> PathBuf {
        config.claude_code_path.clone()
    }

    fn prepare_home(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        _accept_terms: bool,
        _terms: Option<&crate::engine::setup::EngineTerms>,
    ) -> Result<crate::engine::setup::EngineSetupOutcome, String> {
        let cfg_path = home.join(".claude.json");
        let settings_path = home.join(".claude").join("settings.json");
        crate::engine::setup::prepare_claude_code_home(&cfg_path, &settings_path, workdir)
    }

    fn prepare_session(
        &self,
        session: &SessionDef,
        cfg_path: &std::path::Path,
        settings_path: &std::path::Path,
    ) -> Result<(), String> {
        crate::engine::setup::prepare_claude_code_home(cfg_path, settings_path, &session.workdir)?;
        crate::orchestrate::claude_code_config::ensure_a2a_hooks(settings_path)?;
        Ok(())
    }

    fn readiness(
        &self,
        session: &SessionDef,
        poll_interval: std::time::Duration,
        shutdown: &std::sync::atomic::AtomicBool,
        paused: &std::sync::atomic::AtomicBool,
        on_wait: &dyn Fn(&str),
    ) -> (bool, String) {
        crate::orchestrate::readiness::wait_until_ready_with_pause(
            &session.claude_code_binary,
            &session.env,
            &session.name,
            poll_interval,
            shutdown,
            paused,
            on_wait,
        )
    }

    fn session_file(
        &self,
        supervisor_config: &crate::orchestrate::config::SupervisorConfig,
        session: &SessionDef,
    ) -> PathBuf {
        supervisor_config.resolve_session_file(session)
    }

    fn has_session_transcript(&self) -> bool {
        true
    }

    fn supports_legacy_memory_file(&self) -> bool {
        true
    }

    fn materialize_instructions(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        global_text: Option<(PathBuf, String)>,
        per_session_text: Option<(PathBuf, String)>,
        log: &mut Vec<String>,
    ) -> bool {
        crate::core::instructions::materialize_claude_code(
            home,
            workdir,
            global_text,
            per_session_text,
            log,
        )
    }
}

// ---------------------------------------------------------------------------
// Native login flow helpers. The same PTY pattern the antigravity OAuth flow
// uses (`core::auth.rs`): claude's interactive browser login is driven over a
// PTY so the pasted code reaches the child's TTY.
// ---------------------------------------------------------------------------

/// Maximum lines retained per stream during an auth flow so a misbehaving
/// child cannot grow the in-memory transcript without bound.
const MAX_CLAUDE_AUTH_TRANSCRIPT_LINES: usize = 512;

/// Captures one pipe line-by-line on a detached thread, appending each ANSI-
/// stripped line to the shared transcript.
fn spawn_auth_line_reader<R>(pipe: R, lines: Arc<Mutex<Vec<String>>>)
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
                    if guard.len() < MAX_CLAUDE_AUTH_TRANSCRIPT_LINES {
                        guard.push(cleaned);
                    }
                }
                Err(_) => break,
            }
        }
    });
}

/// The combined transcript: stdout lines, then stderr lines.
fn transcript(
    out_lines: &Arc<Mutex<Vec<String>>>,
    err_lines: &Arc<Mutex<Vec<String>>>,
) -> Vec<String> {
    let mut all = out_lines.lock().unwrap().clone();
    all.extend(err_lines.lock().unwrap().clone());
    all
}

/// The login URL from the captured transcript: the first `https://` URL seen,
/// falling back to the first `http://` URL.
fn extract_url(lines: &[String]) -> Option<String> {
    let mut plain_http = None;
    for line in lines {
        let mut from = 0;
        while from < line.len() {
            let rest = &line[from..];
            let plain = rest.find("http://").map(|i| from + i);
            let secure = rest.find("https://").map(|i| from + i);
            let start = match (plain, secure) {
                (Some(a), Some(b)) => a.min(b),
                (Some(a), None) => a,
                (None, Some(b)) => b,
                (None, None) => break,
            };
            let token = &line[start..];
            let url = token
                .split_whitespace()
                .next()
                .unwrap_or("")
                .trim_end_matches(['.', ',', ';', ':', ')', ']', '"', '\'', '!', '?']);
            if !url.is_empty() {
                if url.starts_with("https://") {
                    return Some(url.to_string());
                }
                if plain_http.is_none() {
                    plain_http = Some(url.to_string());
                }
            }
            from = start + 1;
        }
    }
    plain_http
}

/// Kills the child's process group (SIGTERM, 2s grace, then SIGKILL) and
/// reaps it: the same pattern the antigravity auth flow uses (the child is a session
/// leader via `runner::detached_session`).
fn kill_child_tree(child: &mut Child) {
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

/// Reads the job's stream-json stdout line by line, records the harness
/// session id when the harness echoes one and appends the mapped engine
/// events to the handle's bounded buffer. Runs on a dedicated thread so job
/// output is captured without blocking `start_job`/`resume_job`.
fn read_job_stream(
    stdout: ChildStdout,
    events: Arc<Mutex<JobEvents>>,
    session_id: Arc<Mutex<Option<ContextId>>>,
) {
    use std::io::BufRead;
    let reader = std::io::BufReader::new(stdout);
    for line in reader.lines() {
        let Ok(line) = line else { break };
        if line.trim().is_empty() {
            continue;
        }
        if let Some(id) = parse_result_session_id(&line) {
            if let Ok(mut slot) = session_id.lock() {
                if slot.is_none() {
                    *slot = Some(id);
                }
            }
        }
        // A malformed line is skipped (the reader stays alive for the rest of
        // the stream), matching the parser's tolerant contract.
        if let Ok(message) = parse_stream_json_line(&line) {
            let mapped = stream_events(std::slice::from_ref(&message));
            if !mapped.is_empty() {
                if let Ok(mut buffer) = events.lock() {
                    for event in mapped {
                        buffer.push(event);
                    }
                }
            }
        }
    }
}

/// Derives a stable run id from a workdir (jobs have no supervisor-seeded
/// name; the path's final component is the natural id).
fn run_id_from_workdir(workdir: &std::path::Path) -> String {
    workdir
        .file_name()
        .map(|n| n.to_string_lossy().to_string())
        .unwrap_or_else(|| "claude-job".to_string())
}

/// Shared state the compaction reader thread fills from the child's
/// stream-json output.
#[derive(Default)]
struct CompactProbe {
    /// A `compact_boundary` was seen in the stream.
    boundary: bool,
    /// The token count the program reported before compacting (`None` when absent).
    tokens_before: Option<u64>,
    /// The token count the program reported after compacting (`None` when absent).
    tokens_after: Option<u64>,
    /// The program's `compact_result` (`"success"` / `"failed"`), if reported.
    compact_result: Option<String>,
    /// The program's `compact_error` reason on a failed compaction.
    compact_error: Option<String>,
    /// The last assistant (or error) text emitted, used for failure messages.
    last_text: String,
}

/// The outcome of a native compaction resume.
#[derive(Debug)]
enum CompactResult {
    /// The program confirmed the compaction with a boundary and a clean exit.
    Done {
        tokens_before: Option<u64>,
        tokens_after: Option<u64>,
    },
    /// The program reported there was nothing to compact (not enough
    /// messages); this is a valid answer, not a failure.
    Nothing,
}

/// Why a compaction did not succeed.
#[derive(Debug)]
enum CompactError {
    /// The program reported a failed compaction; `text` is its reason (or a
    /// clear generic message when it gave none).
    EngineFailure { text: String },
    /// The program exited non-zero.
    NonZero { code: Option<i32>, last: String },
    /// The program neither confirmed nor exited within [`COMPACTION_LIMIT`].
    Timeout,
    /// Probing the child failed.
    Probe(String),
}

/// The exact refusal text the claude program reports when a conversation has
/// nothing left to compact.
const NOT_ENOUGH_MESSAGES: &str = "Not enough messages to compact.";

/// Waits for a compaction resume child to EXIT (bounded by
/// [`COMPACTION_LIMIT`]), then decides the outcome from the program's own
/// reports: a `compact_boundary` followed by a clean exit is success
/// ([`CompactResult::Done`]); the program's "not enough messages" refusal is
/// [`CompactResult::Nothing`]; any other reported failure or a clean exit
/// without a boundary is an error, so a retry never starts without the
/// compaction the caller forbade. On a timeout the caller drops the
/// [`ServeProcessGuard`], whose guard kills and reaps the whole process group
/// before returning.
async fn compact_await_job(
    guard: &mut ServeProcessGuard,
    probe: &std::sync::Arc<std::sync::Mutex<CompactProbe>>,
    reader: std::thread::JoinHandle<()>,
) -> Result<CompactResult, CompactError> {
    compact_await_job_with_limit(guard, probe, reader, COMPACTION_LIMIT).await
}

/// [`compact_await_job`] with an explicit deadline (the caller-facing helper
/// uses [`COMPACTION_LIMIT`]); the parameterised form is what the unit tests
/// drive with a short limit to exercise the timeout/cleanup path.
async fn compact_await_job_with_limit(
    guard: &mut ServeProcessGuard,
    probe: &std::sync::Arc<std::sync::Mutex<CompactProbe>>,
    reader: std::thread::JoinHandle<()>,
    limit: std::time::Duration,
) -> Result<CompactResult, CompactError> {
    let deadline = std::time::Instant::now() + limit;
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
    // The child has exited; join the reader so the entire stream (including
    // its tail) is consumed before judging the outcome. The join is bounded
    // so a stuck reader cannot block the caller; a joined reader is reaped.
    let join_deadline = std::time::Instant::now() + READER_JOIN_LIMIT;
    while !reader.is_finished() && std::time::Instant::now() < join_deadline {
        tokio::time::sleep(std::time::Duration::from_millis(20)).await;
    }
    if reader.is_finished() {
        let _ = reader.join();
    }
    let p = probe.lock().unwrap_or_else(|e| e.into_inner());
    // "Not enough messages to compact." is the program's way of saying there
    // is nothing to compact: a valid answer, not a failure.
    if p.compact_error.as_deref() == Some(NOT_ENOUGH_MESSAGES) {
        return Ok(CompactResult::Nothing);
    }
    // Any other reported compaction failure carries its own reason (or a
    // clear generic message when it reported none).
    if let Some(err) = p.compact_error.as_deref() {
        return Err(CompactError::EngineFailure {
            text: err.to_string(),
        });
    }
    if p.compact_result.as_deref() == Some("failed") {
        return Err(CompactError::EngineFailure {
            text: "the engine did not confirm the compaction".to_string(),
        });
    }
    if !status.success() {
        return Err(CompactError::NonZero {
            code: status.code(),
            last: p.last_text.clone(),
        });
    }
    // Exit 0 without any confirmation (no boundary, no compact_result): the
    // engine did not compact. This is a failure, never "nothing to compact" --
    // otherwise a retry would start without the compaction the caller forbade.
    if !p.boundary {
        return Err(CompactError::EngineFailure {
            text: "the engine did not confirm the compaction".to_string(),
        });
    }
    Ok(CompactResult::Done {
        tokens_before: p.tokens_before,
        tokens_after: p.tokens_after,
    })
}

/// Reads a compaction child's stream-json output, recording a confirmed
/// boundary (with its token counts) and the last assistant/error text.
fn read_compact_stream(stdout: ChildStdout, probe: std::sync::Arc<std::sync::Mutex<CompactProbe>>) {
    use std::io::BufRead;
    let reader = std::io::BufReader::new(stdout);
    for line in reader.lines() {
        let Ok(line) = line else { break };
        if line.trim().is_empty() {
            continue;
        }
        let Ok(message) = parse_stream_json_line(&line) else {
            continue;
        };
        let mut p = probe.lock().unwrap_or_else(|e| e.into_inner());
        match message {
            StreamMessage::CompactBoundary {
                tokens_before,
                tokens_after,
            } => {
                p.boundary = true;
                p.tokens_before = tokens_before;
                p.tokens_after = tokens_after;
            }
            StreamMessage::CompactStatus { result, error } => {
                p.compact_result = result;
                p.compact_error = error;
            }
            other => {
                for ev in stream_events(std::slice::from_ref(&other)) {
                    match ev {
                        EngineEvent::MessageDelta { text, .. } => p.last_text = text,
                        EngineEvent::Error { message } => p.last_text = message,
                        _ => {}
                    }
                }
            }
        }
    }
}

/// Presents a compaction failure's last-output text, or a clear placeholder
/// when the program emitted nothing at all.
fn compact_tail(last: &str) -> String {
    if last.trim().is_empty() {
        "no assistant text was emitted".to_string()
    } else {
        last.to_string()
    }
}

/// Real compaction implementation for claude, kept in its own [`impl`]
/// block (separate from the [`Engine`] trait) so the two responsibilities stay
/// distinct: the trait dispatches a run's kind, these methods carry out the
/// job and session paths.
impl ClaudeCodeEngine {
    /// `/compact` for a job: resume the ended conversation through the same
    /// sandboxed start a retry uses and confirm the compact boundary in the
    /// program's stream output, then wait for the program itself to end.
    async fn compact_job(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        // The worker config jobs run under comes from the engine (attached at
        // construction by the registry/server); the sandboxed start needs it
        // to build the same environment, HOME and working directory as a
        // retry. An engine built without a config (a test/registry misuse)
        // answers an error rather than guessing one from the process env.
        let config = self.config.as_ref().ok_or_else(|| {
            EngineError::Internal(
                "claude compaction needs a worker config; the engine was built without one"
                    .to_string(),
            )
        })?;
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

        let plan = self.compact_job_plan(&meta, &conversation_id, instructions)?;
        // The `/compact` input travels as the piped first stdin line, the same
        // way a normal retry turn delivers its prompt; remember it before the
        // plan is consumed to build the sandboxed command.
        let first_line = match &plan.stdin {
            StdinMode::Pipe { first_line } => first_line.clone(),
            _ => None,
        };
        let (mut cmd, policy_path, _) =
            crate::core::runner::sandboxed_with_policy_tag(plan, config, &meta, Some("compact"))
                .map_err(|e| {
                    EngineError::Internal(format!("build claude compaction start: {e}"))
                })?;
        cmd.current_dir(&meta.worktree_path);
        // The compaction child must be its own process-group leader so the
        // whole group (sandbox wrapper and anything claude spawns) can be
        // killed, matching how opencode's compact serve child is started. Its
        // stdin is piped so the `/compact` line can be delivered over it.
        std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
        cmd.stdin(std::process::Stdio::piped());
        cmd.stdout(std::process::Stdio::piped());
        let mut child = cmd
            .spawn()
            .map_err(|e| EngineError::Internal(format!("start claude compaction: {e}")))?;
        // Deliver `/compact` over stdin and close it (EOF) so the compaction
        // program processes it and finishes. The write runs on a thread so a
        // large input can never deadlock against a child that has not started
        // reading yet.
        if let Some(line) = first_line {
            if let Some(mut stdin) = child.stdin.take() {
                std::thread::spawn(move || {
                    let _ = stdin.write_all(line.as_bytes());
                    let _ = stdin.flush();
                });
            }
        }
        let stdout = child.stdout.take().ok_or_else(|| {
            EngineError::Internal("claude compaction stdout not piped".to_string())
        })?;
        // The guard guarantees the process group is killed and reaped and the
        // sandbox policy file removed on every path, including a panic.
        let mut guard = ServeProcessGuard::new(child, policy_path);

        let probe = Arc::new(Mutex::new(CompactProbe::default()));
        let probe_reader = Arc::clone(&probe);
        let reader = std::thread::spawn(move || read_compact_stream(stdout, probe_reader));

        let run_id = run.id.clone();
        match compact_await_job(&mut guard, &probe, reader).await {
            Ok(CompactResult::Done {
                tokens_before,
                tokens_after,
            }) => Ok(Compaction::Done {
                tokens_before,
                tokens_after,
            }),
            Ok(CompactResult::Nothing) => Ok(Compaction::NothingToCompact),
            Err(CompactError::Timeout) => Err(EngineError::Internal(format!(
                "job '{run_id}' did not compact: the compaction did not finish within the time limit"
            ))),
            Err(CompactError::Probe(e)) => Err(EngineError::Internal(format!(
                "job '{run_id}' did not compact: {e}"
            ))),
            Err(CompactError::EngineFailure { text }) => Err(EngineError::Internal(format!(
                "job '{run_id}' did not compact: {text}"
            ))),
            Err(CompactError::NonZero { code, last }) => {
                let tail = compact_tail(&last);
                Err(EngineError::Internal(format!(
                    "job '{run_id}' did not compact: the program exited with code {}. Last output: {tail}",
                    code.map(|c| c.to_string()).unwrap_or_else(|| "?".to_string())
                )))
            }
        }
    }

    /// Builds the launch plan for a `/compact` job resume: exactly the launch a
    /// retry turn uses — the same headless claude argv, the same sandboxed
    /// start, and the same environment (sign-in key, model, permission mode) —
    /// with only the prompt replaced by `/compact[/ <instructions>]`. The
    /// compaction child must authenticate and run the same model as the job it
    /// resumes, so delegating to [`Engine::job_command`] (the single builder of
    /// a retry turn) is what makes the compaction faithful to a real retry.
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
        // A compaction resume is a retry turn in every respect: its resume
        // argv, its env (sign-in, model, effort, permission mode) and its
        // input channel, differing only in the prompt, which is `/compact`.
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

    /// `/compact` for a session: deliver it as session input and confirm a NEW
    /// compact boundary in the session transcript.
    ///
    /// The cursor is recorded BEFORE the `/compact` is sent and only events
    /// behind (after) that cursor are consulted, so a boundary left by an
    /// EARLIER compaction never counts as success — a session must be
    /// compactable again. The outcome is driven by the program's own compact
    /// boundary, or by the program's local-command answer "Not enough messages
    /// to compact." when there is nothing to compact. Both are recognised by
    /// their transcript type (the local-command output arrives as a tool-result
    /// entry, never as an assistant message), so incidental assistant text that
    /// happens to contain the same words is never mistaken for either. The
    /// `/compact` is delivered through the session's normal input path; a
    /// session that cannot take input now (stopped, paused or otherwise not
    /// ready) answers with a conflict.
    async fn compact_session(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        let adapter = self.adapter("session.compact")?;
        let input = match instructions {
            Some(text) if !text.trim().is_empty() => format!("/compact {}", text.trim()),
            _ => "/compact".to_string(),
        };
        let run_workdir = run.workdir.clone();
        let run_id = run.id.clone();
        let probe = Run::new(run_id.clone(), RunKind::Session, run_workdir);

        // Remember the cursor BEFORE sending: only events this compaction
        // produces are consulted. An old boundary from an earlier compaction
        // (still in the transcript, but before the cursor) must not count.
        let cursor = adapter.events(&probe, 0)?.len() as u64;
        adapter.send_message(&run.id, &input)?;

        let deadline = std::time::Instant::now() + COMPACTION_LIMIT;
        let mut last = String::new();
        loop {
            let events = adapter.events(&probe, cursor)?;
            if let Some(compaction) = compact_from_events(&events) {
                return Ok(compaction);
            }
            if compact_from_events_nothing(&events) {
                return Ok(Compaction::NothingToCompact);
            }
            for ev in &events {
                match ev {
                    EngineEvent::MessageDelta { text, .. } => last = text.clone(),
                    EngineEvent::Error { message } => last = message.clone(),
                    _ => {}
                }
            }
            if std::time::Instant::now() >= deadline {
                break;
            }
            tokio::time::sleep(std::time::Duration::from_millis(100)).await;
        }
        let tail = compact_tail(&last);
        Err(EngineError::Internal(format!(
            "session '{}' did not compact: no new compaction boundary was seen after the /compact. Last output: {tail}",
            probe.id
        )))
    }
}

/// The compaction a list of events confirms, if any: exactly the program's own
/// compact boundary ([`EngineEvent::Compaction`]). No other event type — in
/// particular no incidental assistant message text, whatever it happens to
/// contain — confirms a compaction, so a "Not enough messages to compact."
/// phrase in an ordinary message yields `None`, not "nothing to compact".
fn compact_from_events(events: &[EngineEvent]) -> Option<Compaction> {
    events.iter().find_map(|ev| match ev {
        EngineEvent::Compaction {
            tokens_before,
            tokens_after,
        } => Some(Compaction::Done {
            tokens_before: *tokens_before,
            tokens_after: *tokens_after,
        }),
        _ => None,
    })
}

/// Whether the events confirm there is nothing to compact: the program answers
/// a `/compact` it cannot satisfy with "Not enough messages to compact." as
/// OUTPUT OF THE LOCAL COMMAND (a tool-result entry in the transcript), never
/// as an assistant message. So only a tool-result (role [`Role::Tool`]) event
/// bearing that exact answer counts; an ordinary assistant message that
/// happens to contain the same words does not — it yields `false` and the loop
/// keeps waiting for a real boundary.
fn compact_from_events_nothing(events: &[EngineEvent]) -> bool {
    events.iter().any(|ev| {
        matches!(
            ev,
            EngineEvent::MessageDelta {
                role: Role::Tool,
                text,
            } if text.contains(NOT_ENOUGH_MESSAGES)
        )
    })
}

/// Session naming mirrors the supervisor config: `SessionConfig.name` is the
/// canonical handle for `start`/`stop`/`message`. When starting by workdir
/// alone, the final path component is the natural name.
fn session_name_from_workdir(workdir: &std::path::Path) -> String {
    run_id_from_workdir(workdir)
}

/// The Claude Code remote-control observer. Claude Code does not report its
/// remote control in the terminal: an interactive session with remote control
/// writes a state file `$CLAUDE_CONFIG_DIR/sessions/<pid>.json` (the config
/// dir falls back to `~/.claude`) with `pid`, `sessionId`, `status`
/// (`busy` or `idle`), `bridgeSessionId` (present while remote control is
/// connected), `name` and `updatedAt`, and a `bridge_status` line in the
/// transcript. The observer reads that file (the pid of the child or of its
/// descendant) and the transcript, never the terminal.
pub(crate) struct ClaudeRemoteControlObserver {
    config_dir: std::path::PathBuf,
    transcript: std::path::PathBuf,
    conversation_id: String,
    started: std::time::SystemTime,
    state: String,
    url: Option<String>,
    name: Option<String>,
    message: Option<String>,
    turn_status: Option<String>,
    ever_connected: bool,
    last_poll: std::time::Instant,
    first_poll: Option<std::time::Instant>,
    /// The last link in the transcript, and how far the transcript was read.
    link: Option<String>,
    transcript_read: u64,
}

impl ClaudeRemoteControlObserver {
    fn new(session: &crate::orchestrate::config::SessionConfig) -> Self {
        // The transcript is exactly where the engine writes it: the same
        // resolution the engine's `session_file` uses. `resolve_session_file`
        // reads only the session and the ambient HOME, so a default config
        // resolves it identically to the supervisor's own.
        let transcript =
            crate::orchestrate::config::SupervisorConfig::default().resolve_session_file(session);
        // The state-file directory is the engine's `.claude` directory as the
        // session sees it (its CLAUDE_CONFIG_DIR, else its HOME/.claude) -- not
        // the daemon's ambient CLAUDE_CONFIG_DIR.
        let home = session
            .env
            .get("HOME")
            .map(std::path::PathBuf::from)
            .or_else(|| std::env::var("HOME").ok().map(std::path::PathBuf::from))
            .unwrap_or_else(|| std::path::PathBuf::from("/root"));
        let config_dir = session
            .env
            .get("CLAUDE_CONFIG_DIR")
            .map(std::path::PathBuf::from)
            .unwrap_or_else(|| home.join(".claude"));
        Self {
            config_dir,
            transcript,
            conversation_id: session.session_id.clone(),
            // File times come from the coarse kernel clock, which runs up to
            // one tick (10 ms) behind: a file written right after this line
            // may carry a time before it.
            started: std::time::SystemTime::now() - std::time::Duration::from_millis(20),
            state: crate::orchestrate::remote_control::STATE_PENDING.to_string(),
            url: None,
            // The name of the connection as shown by the operator; the
            // state file's own `name` replaces it when present.
            name: session.remote_name.clone(),
            message: None,
            turn_status: None,
            ever_connected: false,
            last_poll: std::time::Instant::now() - std::time::Duration::from_secs(1),
            first_poll: None,
            link: None,
            transcript_read: 0,
        }
    }

    /// The state file of this session, if any is readable: the file whose
    /// `sessionId` is the session's own conversation id, written after this
    /// process started (a leftover of an earlier run must not count); of
    /// several, the newest. The file name's number is the engine's pid inside
    /// its sandbox and is never matched against.
    fn read_sessions_file(&self) -> Option<serde_json::Value> {
        let dir = self.config_dir.join("sessions");
        let mut best: Option<(std::time::SystemTime, serde_json::Value)> = None;
        for e in std::fs::read_dir(&dir).ok()?.flatten() {
            let s = e.file_name().to_string_lossy().to_string();
            if !s.ends_with(".json") {
                // A non-state file (a lock, a partial write): skip it and keep
                // scanning, do not abandon the whole directory.
                continue;
            }
            let Ok(b) = std::fs::read(e.path()) else {
                continue;
            };
            let Ok(v) = serde_json::from_slice::<serde_json::Value>(&b) else {
                continue;
            };
            let is_ours =
                v.get("sessionId").and_then(|s| s.as_str()) == Some(self.conversation_id.as_str());
            if !is_ours {
                continue;
            }
            let Ok(modified) = e.metadata().and_then(|m| m.modified()) else {
                continue;
            };
            if modified <= self.started {
                // Left over from an earlier run of this session.
                continue;
            }
            if best.as_ref().is_none_or(|(t, _)| modified > *t) {
                best = Some((modified, v));
            }
        }
        best.map(|(_, v)| v)
    }

    /// The URL of the last `bridge_status` line in the transcript. The line is
    /// written once per connection, so only what was added since the last read
    /// is searched and the link is kept.
    fn transcript_link(&mut self) -> Option<String> {
        use std::io::{BufRead, Seek, SeekFrom};
        let read = |from: u64| -> std::io::Result<(u64, Option<String>)> {
            let mut f = std::fs::File::open(&self.transcript)?;
            // A shorter file is a new one.
            let mut at = if f.metadata()?.len() < from { 0 } else { from };
            f.seek(SeekFrom::Start(at))?;
            let mut reader = std::io::BufReader::new(f);
            let mut line = Vec::new();
            let mut url = None;
            loop {
                line.clear();
                let n = reader.read_until(b'\n', &mut line)?;
                // The last line may still be written: it is read again.
                if n == 0 || line.last() != Some(&b'\n') {
                    return Ok((at, url));
                }
                at += n as u64;
                let text = String::from_utf8_lossy(&line);
                if !text.contains("\"bridge_status\"") {
                    continue;
                }
                if let Ok(v) = serde_json::from_str::<serde_json::Value>(&text) {
                    if let Some(u) = v.get("url").and_then(|u| u.as_str()) {
                        url = Some(u.to_string());
                    }
                }
            }
        };
        if let Ok((at, url)) = read(self.transcript_read) {
            if at < self.transcript_read {
                self.link = None;
            }
            self.transcript_read = at;
            self.link = url.or(self.link.take());
        }
        self.link.clone()
    }

    /// Re-read the state file and the transcript; `true` when the observed
    /// status changed.
    fn refresh(&mut self) -> bool {
        use crate::orchestrate::remote_control::STATE_ON;
        let before = (
            self.state.clone(),
            self.url.clone(),
            self.name.clone(),
            self.message.clone(),
        );
        let link = self.transcript_link();
        match self.read_sessions_file() {
            Some(v) => {
                self.turn_status = v
                    .get("status")
                    .and_then(|s| s.as_str())
                    .map(|s| s.to_string());
                let bridge = v
                    .get("bridgeSessionId")
                    .and_then(|s| s.as_str())
                    .filter(|s| !s.is_empty());
                if bridge.is_some() {
                    self.state = STATE_ON.to_string();
                    self.ever_connected = true;
                    self.message = None;
                    // A name the program made up itself does not replace the
                    // configured one.
                    let made_up = matches!(
                        v.get("nameSource").and_then(|s| s.as_str()),
                        Some("derived" | "auto")
                    );
                    if let Some(n) = v.get("name").and_then(|s| s.as_str()) {
                        if !made_up || self.name.is_none() {
                            self.name = Some(n.to_string());
                        }
                    }
                } else {
                    self.set_no_bridge_state();
                }
                self.url = link;
            }
            None => {
                self.turn_status = None;
                self.set_no_bridge_state();
            }
        }
        self.state != before.0
            || self.url != before.1
            || self.name != before.2
            || self.message != before.3
    }

    /// The state when there is no active bridge: Off only if this process was
    /// connected once; otherwise Pending until the first-connection timeout,
    /// then Unavailable. A file without a bridge right after the start is the
    /// engine still connecting, so it must not be reported as Off.
    fn set_no_bridge_state(&mut self) {
        use crate::orchestrate::remote_control::{STATE_OFF, STATE_PENDING, STATE_UNAVAILABLE};
        if self.ever_connected {
            self.state = STATE_OFF.to_string();
            self.message = None;
        } else if self
            .first_poll
            .map(|fp| fp.elapsed() >= std::time::Duration::from_secs(60))
            .unwrap_or(false)
        {
            self.state = STATE_UNAVAILABLE.to_string();
            self.message = Some("Claude Code did not connect".to_string());
        } else {
            self.state = STATE_PENDING.to_string();
            self.message = None;
        }
    }
}

impl crate::engine::RemoteControlObserver for ClaudeRemoteControlObserver {
    fn feed(
        &mut self,
        _chunk: &[u8],
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        // Claude Code does not report remote control in the terminal.
        None
    }

    fn poll(
        &mut self,
        switch_active: bool,
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        let now = std::time::Instant::now();
        // Read at most once per second while it matters (the state is not
        // settled, or a switch is in progress), otherwise every 10 s.
        let matters =
            self.state == crate::orchestrate::remote_control::STATE_PENDING || switch_active;
        let interval = if matters {
            std::time::Duration::from_secs(1)
        } else {
            std::time::Duration::from_secs(10)
        };
        if now < self.last_poll + interval {
            return None;
        }
        self.last_poll = now;
        if self.first_poll.is_none() {
            self.first_poll = Some(now);
        }
        let changed = self.refresh();
        changed.then(|| self.current())
    }

    fn current(&self) -> crate::orchestrate::remote_control::SessionRemoteControlStatus {
        crate::orchestrate::remote_control::SessionRemoteControlStatus {
            state: self.state.clone(),
            name: self.name.clone(),
            url: self.url.clone(),
            message: self.message.clone(),
        }
    }

    fn url(&self) -> Option<&str> {
        self.url.as_deref()
    }

    fn switch_command(&self, target_on: bool) -> Option<String> {
        // `/remote-control` connects (when the connection is already active it
        // opens the dialog). There is no "off" command: switching off is the
        // restart of the engine process without the option, so the off target
        // has no command and is reported as `None`.
        target_on.then(|| "/remote-control".to_string())
    }

    fn turn_busy(&self) -> Option<bool> {
        match self.turn_status.as_deref() {
            Some("busy") => Some(true),
            Some("idle") => Some(false),
            _ => None,
        }
    }

    fn refresh_now(
        &mut self,
    ) -> Option<crate::orchestrate::remote_control::SessionRemoteControlStatus> {
        let changed = self.refresh();
        changed.then(|| self.current())
    }

    fn redact(&self, line: &str) -> String {
        match &self.url {
            Some(u) if !u.is_empty() => line.replace(u.as_str(), "[remote-control-url]"),
            _ => line.to_string(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::capability::Capability;
    use crate::engine::RemoteControlObserver;
    use std::path::PathBuf;

    /// A complete, neutral session config for the observer tests; the tests
    /// override the fields they need (session id, workdir, ...).
    fn test_session() -> crate::orchestrate::config::SessionConfig {
        crate::orchestrate::config::SessionConfig {
            name: String::new(),
            workdir: PathBuf::new(),
            session_id: String::new(),
            claude_code_binary: PathBuf::from("claude"),
            claude_args: vec![],
            antigravity_binary: PathBuf::from("antigravity"),
            env: Default::default(),
            session_file: None,
            memory_file: None,
            instructions_file: None,
            readiness_poll_secs: 1.0,
            hang_timeout_secs: 0.0,
            kill_grace_secs: 1.0,
            pty_eof_grace_secs: 1.0,
            kill_wait_secs: 2.0,
            sandbox: false,
            grants: None,
            access: false,
            remote_control: None,
            remote_name: None,
            accept_terms: None,
            model: None,
            base_backoff_secs: 1.0,
            max_backoff_secs: 10.0,
            healthy_run_secs: 30.0,
            max_crashes: 3,
            crash_window_secs: 60.0,
            prefix_output: false,
            transcript_path: None,
            failed_cooldown_secs: 1.0,
            backoff_window_secs: 60.0,
            resume_fail_quarantine_after: 3,
            resume_fail_uptime_secs: 60.0,
            repository: None,
        }
    }

    /// A non-state file (a lock, a partial write) in the sessions directory
    /// must not stop the scan: the state file is still found. Regression for
    /// the `strip_suffix(".json")?` that abandoned the whole directory on the
    /// first non-`.json` entry.
    #[test]
    fn read_sessions_file_skips_files_without_the_json_suffix() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        // The observer first, so its start time precedes the state file it
        // matches by content (the file name's number is never a pid here).
        let mut session = test_session();
        session.session_id = "conv-x".to_string();
        let obs = ClaudeRemoteControlObserver::new(&session);
        // A non-`.json` file (a lock) must be skipped, not abandon the scan.
        std::fs::write(sessions.join("0.lock"), "lock\n").unwrap();
        std::fs::write(
            sessions.join("4242.json"),
            r#"{"pid":4242,"sessionId":"conv-x","status":"idle","bridgeSessionId":"bridge-x"}"#,
        )
        .unwrap();
        let v = obs
            .read_sessions_file()
            .expect("the state file must be found despite the non-json file");
        assert_eq!(
            v.get("bridgeSessionId").and_then(|b| b.as_str()),
            Some("bridge-x")
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// A state file left by an earlier run of the same session (written before
    /// this process started) must not be reported, even when the `sessionId`
    /// matches: only a file written after the start counts.
    #[test]
    fn read_sessions_file_ignores_a_leftover_of_an_earlier_run() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        // Written before the observer starts: an earlier run's leftover.
        std::fs::write(
            sessions.join("100.json"),
            r#"{"pid":100,"sessionId":"conv-y","status":"idle","bridgeSessionId":"old"}"#,
        )
        .unwrap();
        std::thread::sleep(std::time::Duration::from_millis(30));
        let mut session = test_session();
        session.session_id = "conv-y".to_string();
        let obs = ClaudeRemoteControlObserver::new(&session);
        assert!(
            obs.read_sessions_file().is_none(),
            "a leftover of an earlier run must not be reported"
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// Of several live state files of the same session (all written after the
    /// start), the one with the newest modification time is the one in use.
    #[test]
    fn read_sessions_file_prefers_the_newest_matching_file() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-z".to_string();
        let obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("1.json"),
            r#"{"pid":1,"sessionId":"conv-z","status":"idle","bridgeSessionId":"first"}"#,
        )
        .unwrap();
        std::thread::sleep(std::time::Duration::from_millis(30));
        std::fs::write(
            sessions.join("2.json"),
            r#"{"pid":2,"sessionId":"conv-z","status":"idle","bridgeSessionId":"second"}"#,
        )
        .unwrap();
        let v = obs.read_sessions_file().expect("a matching state file");
        assert_eq!(
            v.get("bridgeSessionId").and_then(|b| b.as_str()),
            Some("second")
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    #[test]
    fn transcript_link_finds_the_bridge_when_transcript_path_is_unset() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().expect("tempdir");
        let home = dir.path();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", home);

        let mut session = test_session();
        session.session_id = "conv-t".to_string();
        session.workdir = home.join("work");
        std::fs::create_dir_all(&session.workdir).expect("workdir");

        // `transcript_path` is unset: the link must still be found at the
        // engine's session file, where the engine writes the bridge url.
        let transcript =
            crate::orchestrate::config::SupervisorConfig::default().resolve_session_file(&session);
        std::fs::create_dir_all(transcript.parent().expect("parent")).expect("parent dir");
        std::fs::write(
            &transcript,
            "{\"type\":\"system\",\"subtype\":\"bridge_status\",\"url\":\"https://claude.ai/code/r/xyz987\"}\n",
        )
        .expect("transcript");

        let mut obs = ClaudeRemoteControlObserver::new(&session);
        assert_eq!(
            obs.transcript_link(),
            Some("https://claude.ai/code/r/xyz987".to_string())
        );

        // A long answer after the link does not lose it, a new link replaces
        // it, and a new transcript starts over.
        let append = |text: &str| {
            use std::io::Write;
            let mut f = std::fs::OpenOptions::new()
                .append(true)
                .open(&transcript)
                .expect("open");
            f.write_all(text.as_bytes()).expect("append");
        };
        append(&format!(
            "{{\"type\":\"x\",\"t\":\"{}\"}}\n",
            "a".repeat(200_000)
        ));
        assert_eq!(
            obs.transcript_link().as_deref(),
            Some("https://claude.ai/code/r/xyz987")
        );
        append("{\"subtype\":\"bridge_status\",\"url\":\"https://claude.ai/code/r/new1\"}\n");
        assert_eq!(
            obs.transcript_link().as_deref(),
            Some("https://claude.ai/code/r/new1")
        );
        std::fs::write(&transcript, "{\"type\":\"x\"}\n").expect("transcript");
        assert_eq!(obs.transcript_link(), None);

        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    #[test]
    fn state_file_dir_comes_from_the_session_not_the_daemon_env() {
        let _g = crate::test_env_lock();
        let daemon = tempfile::tempdir().expect("daemon cfg");
        let sess = tempfile::tempdir().expect("session home");
        let daemon_cfg = daemon.path();
        let sess_home = sess.path();

        let saved_ccd = std::env::var_os("CLAUDE_CONFIG_DIR");
        let saved_home = std::env::var_os("HOME");
        // The daemon's ambient CLAUDE_CONFIG_DIR points the wrong way: the
        // observer must use the session's directory, not it.
        std::env::set_var("CLAUDE_CONFIG_DIR", daemon_cfg);
        std::env::set_var("HOME", sess_home);

        let mut session = test_session();
        session.session_id = "conv-d".to_string();
        // The session's own CLAUDE_CONFIG_DIR wins over the daemon's.
        let sess_cfg = sess_home.join(".claude");
        session.env.insert(
            "CLAUDE_CONFIG_DIR".to_string(),
            sess_cfg.display().to_string(),
        );

        let sessions = sess_cfg.join("sessions");
        std::fs::create_dir_all(&sessions).expect("sessions dir");

        let obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("7.json"),
            r#"{"pid": 7, "sessionId": "conv-d", "status": "idle", "bridgeSessionId": "bridge-d"}"#,
        )
        .expect("state file");

        let v = obs.read_sessions_file().expect("state file found");
        assert_eq!(
            v.get("bridgeSessionId").and_then(|s| s.as_str()),
            Some("bridge-d")
        );

        match saved_ccd {
            Some(v) => std::env::set_var("CLAUDE_CONFIG_DIR", v),
            None => std::env::remove_var("CLAUDE_CONFIG_DIR"),
        }
        match saved_home {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// A state file without a bridge right after the start is the engine still
    /// connecting: it must be reported Pending, not Off.
    #[test]
    fn a_file_without_a_bridge_right_after_start_is_pending_not_off() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-p".to_string();
        let mut obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("11.json"),
            r#"{"pid":11,"sessionId":"conv-p","status":"idle"}"#,
        )
        .unwrap();
        obs.refresh();
        assert_eq!(
            obs.state,
            crate::orchestrate::remote_control::STATE_PENDING,
            "the engine is still connecting, so the state is pending"
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// A file without a bridge that never connects escalates Pending to
    /// Unavailable after the first-connection timeout, with the reason.
    #[test]
    fn a_file_without_a_bridge_escalates_to_unavailable_after_the_timeout() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-u".to_string();
        let mut obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("13.json"),
            r#"{"pid":13,"sessionId":"conv-u","status":"idle"}"#,
        )
        .unwrap();
        // First poll marks the start of the waiting window; rewind it past the
        // 60 s timeout instead of sleeping.
        obs.poll(false);
        obs.first_poll = Some(std::time::Instant::now() - std::time::Duration::from_secs(61));
        obs.refresh();
        assert_eq!(
            obs.state,
            crate::orchestrate::remote_control::STATE_UNAVAILABLE
        );
        assert_eq!(obs.message.as_deref(), Some("Claude Code did not connect"));
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// Once the process was connected, a dropped bridge is Off (the engine is
    /// reachable, the connection is not active).
    #[test]
    fn a_dropped_bridge_is_off_once_the_process_was_connected() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-o".to_string();
        session.remote_name = Some("team-session".to_string());
        let mut obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("12.json"),
            r#"{"pid":12,"sessionId":"conv-o","status":"idle","name":"conv-o-f4","nameSource":"derived","bridgeSessionId":"bridge-o"}"#,
        )
        .unwrap();
        obs.refresh();
        assert_eq!(obs.state, crate::orchestrate::remote_control::STATE_ON);
        // The name the program made up does not replace the configured one.
        assert_eq!(obs.name.as_deref(), Some("team-session"));
        std::fs::write(
            sessions.join("12.json"),
            r#"{"pid":12,"sessionId":"conv-o","status":"idle"}"#,
        )
        .unwrap();
        obs.refresh();
        assert_eq!(
            obs.state,
            crate::orchestrate::remote_control::STATE_OFF,
            "connected once in this process, so a dropped bridge is Off"
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// While a live switch is in progress, the state file is re-read every
    /// second: the turn-end decision that sends the switch command must not
    /// be made on a report that is seconds old (without a switch the poll
    /// interval would be ten seconds).
    #[test]
    fn poll_reads_the_state_file_every_second_while_a_switch_is_active() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-s".to_string();
        let mut obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("21.json"),
            r#"{"pid":21,"sessionId":"conv-s","status":"idle","bridgeSessionId":"bridge-s"}"#,
        )
        .unwrap();
        obs.poll(true);
        assert_eq!(obs.state, crate::orchestrate::remote_control::STATE_ON);
        // The engine starts a turn.
        std::fs::write(
            sessions.join("21.json"),
            r#"{"pid":21,"sessionId":"conv-s","status":"busy","bridgeSessionId":"bridge-s"}"#,
        )
        .unwrap();
        // More than one poll interval later: with a switch in progress the
        // file must have been re-read.
        std::thread::sleep(std::time::Duration::from_millis(1100));
        obs.poll(true);
        assert_eq!(
            obs.turn_busy(),
            Some(true),
            "the turn state must be the fresh one, not the one from the first read"
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// Right before the switch command is sent, the report is re-read
    /// immediately (refresh_now), even inside the poll interval: the command
    /// must not be sent on a turn state that is a second or more old.
    #[test]
    fn refresh_now_reads_the_state_file_immediately() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let cfg = dir.path();
        let sessions = cfg.join(".claude").join("sessions");
        std::fs::create_dir_all(&sessions).unwrap();
        let saved = std::env::var_os("HOME");
        std::env::set_var("HOME", cfg);
        let mut session = test_session();
        session.session_id = "conv-r".to_string();
        let mut obs = ClaudeRemoteControlObserver::new(&session);
        std::fs::write(
            sessions.join("22.json"),
            r#"{"pid":22,"sessionId":"conv-r","status":"idle","bridgeSessionId":"bridge-r"}"#,
        )
        .unwrap();
        obs.poll(true);
        assert_eq!(obs.state, crate::orchestrate::remote_control::STATE_ON);
        // The engine starts a turn right away (inside the 1 s poll interval).
        std::fs::write(
            sessions.join("22.json"),
            r#"{"pid":22,"sessionId":"conv-r","status":"busy","bridgeSessionId":"bridge-r"}"#,
        )
        .unwrap();
        obs.refresh_now();
        assert_eq!(
            obs.turn_busy(),
            Some(true),
            "the pre-send re-read must see the fresh turn state"
        );
        match saved {
            Some(v) => std::env::set_var("HOME", v),
            None => std::env::remove_var("HOME"),
        }
    }

    /// `/remote-control` connects; there is no "off" command, so the off
    /// target reports `None` (the session then restarts the engine process,
    /// resuming the same conversation without the option).
    #[test]
    fn the_switch_command_is_the_connect_command_and_off_has_none() {
        let session = test_session();
        let obs = ClaudeRemoteControlObserver::new(&session);
        assert_eq!(
            obs.switch_command(true),
            Some("/remote-control".to_string())
        );
        assert_eq!(
            obs.switch_command(false),
            None,
            "there is no off command; switching off restarts the engine process"
        );
    }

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
    fn compaction_env_maps_the_proven_claude_settings() {
        use crate::core::config::CompactionConfig;

        // Nothing set: no variables (the engine defaults apply).
        let none = compaction_env(&CompactionConfig::default());
        assert!(none.is_empty());

        // Threshold and auto off render their variables; manual /compact must
        // stay available, so DISABLE_COMPACT is never set.
        let c = CompactionConfig {
            auto: false,
            threshold_tokens: Some(120000),
            ..Default::default()
        };
        let env = compaction_env(&c);
        assert!(env.contains(&(
            "CLAUDE_CODE_AUTO_COMPACT_WINDOW".to_string(),
            "120000".to_string()
        )));
        assert!(env.contains(&("DISABLE_AUTO_COMPACT".to_string(), "1".to_string())));
        assert!(!env.iter().any(|(k, _)| k == "DISABLE_COMPACT"));

        // Auto on (default) sets no disable variable.
        let on = CompactionConfig {
            auto: true,
            threshold_tokens: Some(120000),
            ..Default::default()
        };
        assert!(!compaction_env(&on)
            .iter()
            .any(|(k, _)| k == "DISABLE_AUTO_COMPACT"));
    }

    /// Writes a fake `claude` shell script into `dir` that behaves like the
    /// stream-json harness for the (hermetic) job tests: it reads one line
    /// from stdin (the rendered text request), records its own argv and the
    /// received line into files in `dir`, then emits a `system` +
    /// `assistant` + `result` stream-json sequence carrying `session_id`
    /// `"fake-session-1"`. The script is used through the `test-hooks` sandbox
    /// passthrough seam ([`crate::sandbox::testhook`]), so no sandbox runtime
    /// is needed.
    #[cfg(feature = "test-hooks")]
    fn write_fake_claude(dir: &std::path::Path) -> std::path::PathBuf {
        let argv_log = dir.join("argv.log");
        let stdin_log = dir.join("stdin.log");
        let script = dir.join("fake-claude.sh");
        std::fs::write(
            &script,
            format!(
                r#"#!/bin/sh
echo "$@" > '{argv}'
if IFS= read -r line; then
  printf '%s\n' "$line" > '{stdin}'
fi
printf '%s\n' '{{"type":"system","subtype":"init"}}'
printf '%s\n' '{{"type":"assistant","message":{{"role":"assistant","content":[{{"type":"text","text":"hello from fake claude"}}]}},"session_id":"fake-session-1"}}'
printf '%s\n' '{{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"fake-session-1"}}'
exit 0
"#,
                argv = argv_log.display(),
                stdin = stdin_log.display(),
            ),
        )
        .unwrap();
        #[allow(unused_imports)]
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        script
    }

    /// Polls up to `timeout_ms` until `predicate` returns `true` (used to wait
    /// for the reader thread to drain the job's stream-json output).
    #[cfg(feature = "test-hooks")]
    fn wait_until(timeout_ms: u64, mut predicate: impl FnMut() -> bool) -> bool {
        let deadline = std::time::Instant::now() + std::time::Duration::from_millis(timeout_ms);
        while std::time::Instant::now() < deadline {
            if predicate() {
                return true;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        predicate()
    }

    /// Builds a `JobSpec` rooted at a temp worktree whose parent is another
    /// temp dir (the job's policy file and the run's artifacts live there).
    #[cfg(feature = "test-hooks")]
    fn job_spec(root: &std::path::Path, prompt: &str) -> JobSpec {
        let workdir = root.join("proj");
        std::fs::create_dir_all(&workdir).unwrap();
        JobSpec {
            prompt: prompt.to_string(),
            conversation_id: None,
            mode: "normal".to_string(),
            workdir,
            project: "hl91".to_string(),
            options: serde_json::Value::Null,
        }
    }

    /// Builds a `ClaudeCodeEngine` whose binary is a fake claude script written
    /// into `tmp`, with the `test-hooks` sandbox passthrough explicitly on so
    /// the child runs unwrapped.
    #[cfg(feature = "test-hooks")]
    fn job_engine_with(tmp: &tempfile::TempDir) -> ClaudeCodeEngine {
        let fake = write_fake_claude(tmp.path());
        crate::sandbox::testhook::set_sandbox_passthrough(true);
        ClaudeCodeEngine::new(fake, None)
    }

    #[test]
    fn id_is_stable() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        assert_eq!(engine.id(), "claude-code");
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
            "claude-job"
        );
    }

    #[test]
    fn session_ops_without_supervisor_answer_unsupported() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let mut ctx = crate::engine::EmptyEngineCtx;
        let spec = SessionSpec {
            workdir: std::path::PathBuf::from("/workspace/proj"),
            transport: Some(Transport::StreamJson),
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
    }

    #[test]
    fn capabilities_honest_transport_and_keys() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let table = engine.capabilities();
        assert_eq!(table.engine, "claude-code");
        assert_eq!(table.transport, Some(Transport::StreamJson));
        assert_eq!(table.capability("job.start"), Some(Capability::Native));
        assert_eq!(table.capability("job.status"), Some(Capability::Native));
        // job.events / job.retry are native (event buffer + --resume).
        assert_eq!(table.capability("job.retry"), Some(Capability::Native));
        assert_eq!(table.capability("job.events"), Some(Capability::Native));
        // S1: the claude job driver reaches the full job lifecycle and
        // the worktree endpoints over the same surface as antigravity (list/kill/
        // result are engine-agnostic; the black-box suite proves them).
        assert_eq!(table.capability("job.list"), Some(Capability::Native));
        assert_eq!(table.capability("job.kill"), Some(Capability::Native));
        assert_eq!(table.capability("job.result"), Some(Capability::Native));
        assert_eq!(table.capability("workspace.*"), Some(Capability::Native));
        assert_eq!(table.capability("session.start"), Some(Capability::Native));
        assert_eq!(table.capability("session.log"), Some(Capability::Native));
        assert_eq!(
            table.capability("session.message"),
            Some(Capability::Native)
        );
        // Control endpoints the engine implements via emulation.
        assert_eq!(table.capability("interrupt"), Some(Capability::Emulated));
        assert_eq!(table.capability("pause"), Some(Capability::Emulated));
        assert_eq!(table.capability("fork"), Some(Capability::Emulated));
        assert_eq!(table.capability("compact"), Some(Capability::Native));
        assert_eq!(table.capability("revert"), Some(Capability::Emulated));
        assert_eq!(table.capability("todo"), Some(Capability::Emulated));
        assert_eq!(
            table.capability("a2a.send_message"),
            Some(Capability::Emulated)
        );
        assert_eq!(
            table.capability("permissions"),
            Some(Capability::Unsupported)
        );
    }

    #[test]
    fn unsupported_job_resume_is_honest() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let run = Run::new("nope", RunKind::Job, "/workspace/proj");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();
        let err = rt.block_on(engine.resume_job(&run, "continue"));
        assert!(matches!(err, Err(EngineError::NotFound { .. })));
    }

    #[test]
    fn event_gap_for_unknown_job_is_not_found() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let run = Run::new("missing", RunKind::Job, "/workspace/proj");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();
        let err = rt.block_on(engine.events(&run, 0));
        assert!(matches!(err, Err(EngineError::NotFound { .. })));
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn start_job_runs_fake_claude_and_captures_status_events_session() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempfile::tempdir().unwrap();
        let engine = job_engine_with(&tmp);
        let spec = job_spec(tmp.path(), "say hi");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();

        let run_id = rt.block_on(async {
            let mut ctx = crate::engine::EmptyEngineCtx;
            engine.start_job(spec, &mut ctx).await.expect("start_job")
        });
        assert_eq!(run_id, "proj");

        // The delivered prompt must reach the fake claude as exactly one
        // newline-terminated stream-json user line.
        assert!(wait_until(5000, || {
            std::fs::read_to_string(tmp.path().join("stdin.log")).is_ok_and(|s| s.ends_with('\n'))
        }));
        let stdin_log = std::fs::read_to_string(tmp.path().join("stdin.log")).unwrap();
        let line = stdin_log.trim_end();
        let value: serde_json::Value = serde_json::from_str(line).expect("stdin line is json");
        assert_eq!(value["type"], "user");
        assert_eq!(value["message"]["content"][0]["text"], "say hi");
        // The fake claude argv carried the stream-json headless flags.
        let argv_log = std::fs::read_to_string(tmp.path().join("argv.log")).unwrap();
        assert!(argv_log.contains("--input-format"));
        assert!(argv_log.contains("stream-json"));
        assert!(argv_log.contains("--output-format"));
        // Token set of the recorded argv (the fake records `echo "$@"`,
        // space-joined). `--verbose` is last on a fresh start, so a
        // token-boundary match via split, not a substring, is used.
        let argv_tokens: Vec<&str> = argv_log.split_whitespace().collect();
        // `--output-format stream-json` with `-p` requires `--verbose` on the
        // real claude CLI.
        assert!(
            argv_tokens.contains(&"--verbose"),
            "claude job argv must carry --verbose: {argv_log}"
        );
        // The antigravity-only `--mode` flag must never reach the claude harness (the
        // real CLI rejects it with `error: unknown option '--mode'`). A token
        // match, so `--permission-mode` does not trip it.
        assert!(
            !argv_tokens.contains(&"--mode"),
            "claude job argv must not carry the antigravity-only --mode flag: {argv_log}"
        );

        let run = Run::new(run_id.clone(), RunKind::Job, tmp.path().join("proj"));

        // job_status ends Done (the fake script exits 0). The reader thread
        // and the child exit asynchronously, so poll until Done.
        assert!(wait_until(5000, || rt
            .block_on(engine.job_status(&run))
            .unwrap_or(RunStatus::Running)
            == RunStatus::Done));

        // events carry the assistant text and the result/session id is
        // captured into the handle for resume/context.
        assert!(wait_until(5000, || {
            rt.block_on(engine.events(&run, 0))
                .map(|events| {
                    events.iter().any(|ev| {
                        matches!(
                            ev,
                            EngineEvent::MessageDelta {
                                role: crate::engine::run::Role::Assistant,
                                text,
                            } if text == "hello from fake claude"
                        )
                    })
                })
                .unwrap_or(false)
        }));
        // Cursor semantics: after the first event, the assistant text is
        // still present when the cursor is 0; a cursor past the buffer tail
        // yields an empty list.
        let after_all = rt.block_on(engine.events(&run, 100)).unwrap();
        assert!(after_all.is_empty());

        // The harness session id is stored on the handle (used for resume
        // and for the run's context_id).
        let jobs = engine.jobs.lock().unwrap();
        let handle = jobs.get(&run_id).unwrap();
        assert_eq!(
            handle.session_id.lock().unwrap().as_deref(),
            Some("fake-session-1")
        );
        drop(jobs);
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn resume_job_spawns_with_resume_flag() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempfile::tempdir().unwrap();
        let engine = job_engine_with(&tmp);
        let spec = job_spec(tmp.path(), "first prompt");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();

        let run_id = rt.block_on(async {
            let mut ctx = crate::engine::EmptyEngineCtx;
            engine.start_job(spec, &mut ctx).await.expect("start_job")
        });
        let workdir = tmp.path().join("proj");
        let run = Run::new(run_id.clone(), RunKind::Job, &workdir);

        // Wait for the first child to drive its output to EOF (the handle
        // then reports Done) AND the harness session id to be captured by the
        // reader thread (resume relies on it when the run has no context_id).
        assert!(wait_until(5000, || {
            rt.block_on(engine.job_status(&run))
                .unwrap_or(RunStatus::Pending)
                == RunStatus::Done
                && engine
                    .jobs
                    .lock()
                    .unwrap()
                    .get(&run_id)
                    .and_then(|h| h.session_id.lock().unwrap().clone())
                    .is_some()
        }));

        // Resuming with the harness context id must spawn a new child whose
        // argv carries `--resume fake-session-1`.
        let resumed = rt
            .block_on(engine.resume_job(&run, "continue please"))
            .is_ok();
        assert!(resumed, "resume_job must succeed after the child exited");
        // The fake claude records its argv right at startup; wait for it to
        // be overwritten by the resumed spawn before asserting.
        assert!(wait_until(5000, || {
            std::fs::read_to_string(tmp.path().join("argv.log"))
                .map(|log| log.contains("--resume") && log.contains("fake-session-1"))
                .unwrap_or(false)
        }));
        let argv_log = std::fs::read_to_string(tmp.path().join("argv.log")).unwrap();
        assert!(
            argv_log.contains("--resume"),
            "resume must pass --resume to the harness: {argv_log}"
        );
        assert!(
            argv_log.contains("fake-session-1"),
            "resume must name the harness session id: {argv_log}"
        );

        // The resumed job is live again and eventually Done.
        assert!(wait_until(5000, || rt
            .block_on(engine.job_status(&run))
            .unwrap_or(RunStatus::Pending)
            == RunStatus::Done));
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn resume_requires_exited_child() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempfile::tempdir().unwrap();
        // A fake claude that never exits: the resume is refused while the
        // child is still running.
        let script = tmp.path().join("slow-claude.sh");
        std::fs::write(&script, "#!/bin/sh\nwhile :; do read -r l || break; done\n").unwrap();
        #[allow(unused_imports)]
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        crate::sandbox::testhook::set_sandbox_passthrough(true);
        let engine = ClaudeCodeEngine::new(script, None);
        let spec = job_spec(tmp.path(), "slow");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();
        let run_id = rt.block_on(async {
            let mut ctx = crate::engine::EmptyEngineCtx;
            engine.start_job(spec, &mut ctx).await.expect("start_job")
        });
        // Give the child a moment to be live.
        std::thread::sleep(std::time::Duration::from_millis(100));
        let mut run = Run::new(run_id.clone(), RunKind::Job, "/workspace/proj");
        run.context_id = Some("fake-session-1".to_string());
        let err = rt.block_on(engine.resume_job(&run, "go"));
        assert!(
            matches!(err, Err(EngineError::Conflict(_))),
            "resume while running must conflict, got {err:?}"
        );
        // Cleanup: kill the never-exiting child so the test does not leak it.
        let mut jobs = engine.jobs.lock().unwrap();
        if let Some(handle) = jobs.get_mut(&run_id) {
            let _ = handle.child.kill();
        }
        drop(jobs);
    }

    #[cfg(feature = "test-hooks")]
    #[test]
    fn start_job_same_workdir_conflicts() {
        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let tmp = tempfile::tempdir().unwrap();
        let engine = job_engine_with(&tmp);
        let spec = job_spec(tmp.path(), "one");
        let rt = tokio::runtime::Builder::new_current_thread()
            .build()
            .unwrap();
        let run_id = rt.block_on(async {
            let mut ctx = crate::engine::EmptyEngineCtx;
            engine
                .start_job(spec.clone(), &mut ctx)
                .await
                .expect("start")
        });
        assert_eq!(run_id, "proj");
        let err = rt.block_on(async {
            let mut ctx = crate::engine::EmptyEngineCtx;
            engine.start_job(spec, &mut ctx).await
        });
        assert!(
            matches!(err, Err(EngineError::Conflict(_))),
            "second start for the same workdir must conflict, got {err:?}"
        );
    }

    fn test_job_meta(job_id: &str, wt: &Path) -> JobMetadata {
        JobMetadata {
            job_id: job_id.to_string(),
            project: "project-a".to_string(),
            prompt: "task prompt".to_string(),
            resolved_prompt: "task prompt".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "normal".to_string(),
            add_dirs: Vec::new(),
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: wt.to_path_buf(),
            branch: "b".to_string(),
            base_ref: "HEAD".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: None,
            status: None,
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
            engine: Some("claude-code".to_string()),
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        }
    }

    #[test]
    fn test_claude_job_command_start_normal_pinned() {
        use std::path::{Path, PathBuf};
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);
        let mut meta = test_job_meta("claude-start-1", Path::new("/tmp/claude-wt"));
        meta.mode = "normal".to_string();
        meta.model = Some("claude-3-5-sonnet-20241022".to_string());
        meta.effort = Some("high".to_string());

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Start {
                    prompt: "implement feature X",
                    live: false,
                },
            )
            .expect("plan");

        assert_eq!(plan.program, PathBuf::from("/usr/local/bin/claude"));
        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "-p",
                "--input-format",
                "stream-json",
                "--output-format",
                "stream-json",
                "--verbose",
                "--model",
                "claude-3-5-sonnet-20241022",
                "--effort",
                "high",
            ]
            .into_iter()
            .map(String::from)
            .chain(mcp_config_args())
            .collect::<Vec<_>>()
        );
        assert_eq!(plan.env, Vec::<(String, String)>::new());
        let mut expected_json = render_text_request("implement feature X");
        expected_json.push('\n');
        assert_eq!(
            plan.stdin,
            StdinMode::Pipe {
                first_line: Some(expected_json),
            }
        );
        assert!(!plan.pty);
    }

    /// The `--mcp-config` argument pair the job command adds for the
    /// harness-owned `mcp-a2a` server and the Agent's npm MCP servers (only
    /// in the `a2a` build).
    fn mcp_config_args() -> Vec<String> {
        #[cfg(feature = "a2a")]
        {
            vec![
                "--mcp-config".to_string(),
                mcp_config().expect("current exe"),
            ]
        }
        #[cfg(not(feature = "a2a"))]
        {
            Vec::new()
        }
    }

    #[test]
    fn test_claude_job_command_plan_mode_pinned() {
        use std::path::{Path, PathBuf};
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);
        let mut meta = test_job_meta("claude-plan-1", Path::new("/tmp/claude-wt"));
        meta.mode = "plan".to_string();

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Start {
                    prompt: "investigate issue",
                    live: false,
                },
            )
            .expect("plan");

        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "-p",
                "--input-format",
                "stream-json",
                "--output-format",
                "stream-json",
                "--verbose",
                "--permission-mode",
                "plan",
            ]
            .into_iter()
            .map(String::from)
            .chain(mcp_config_args())
            .collect::<Vec<_>>()
        );
        let mut expected_json = render_text_request("investigate issue");
        expected_json.push('\n');
        assert_eq!(
            plan.stdin,
            StdinMode::Pipe {
                first_line: Some(expected_json),
            }
        );
    }

    #[test]
    fn test_claude_job_command_resume_pinned() {
        use std::path::{Path, PathBuf};
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);
        let meta = test_job_meta("claude-resume-1", Path::new("/tmp/claude-wt"));

        let plan = engine
            .job_command(
                &meta,
                TurnInput::Resume {
                    prompt: "continue with next step",
                    conversation: Some("sess-uuid-789"),
                    live: false,
                    synthetic: false,
                },
            )
            .expect("plan");

        assert_eq!(
            plan.args,
            vec![
                "--dangerously-skip-permissions",
                "-p",
                "--input-format",
                "stream-json",
                "--output-format",
                "stream-json",
                "--verbose",
            ]
            .into_iter()
            .map(String::from)
            .chain(mcp_config_args())
            .chain(["--resume", "sess-uuid-789"].into_iter().map(String::from))
            .collect::<Vec<_>>()
        );
        let mut expected_json = render_text_request("continue with next step");
        expected_json.push('\n');
        assert_eq!(
            plan.stdin,
            StdinMode::Pipe {
                first_line: Some(expected_json),
            }
        );
    }

    #[test]
    fn test_claude_classify_exit_and_conversation_id() {
        use std::path::{Path, PathBuf};
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);

        let exit_0 = ExitInfo {
            code: Some(0),
            signal: None,
        };
        let exit_1 = ExitInfo {
            code: Some(1),
            signal: None,
        };
        let exit_137 = ExitInfo {
            code: Some(137),
            signal: None,
        };

        assert_eq!(
            engine.classify_exit(exit_137, b""),
            JobStatus::SelfTerminated
        );

        let result_ok = b"{\"type\":\"result\",\"subtype\":\"success\",\"result\":\"done\"}\n";
        assert_eq!(engine.classify_exit(exit_0, result_ok), JobStatus::Done);

        let result_err = b"{\"type\":\"result\",\"subtype\":\"error\",\"error\":\"bad\"}\n";
        assert_eq!(engine.classify_exit(exit_1, result_err), JobStatus::Failed);

        // Also test error result line with result field (auth fail shape), quota line, etc.
        let result_authfail = b"{\"type\":\"result\",\"subtype\":\"error\",\"is_error\":true,\"result\":\"Failed to authenticate: OAuth session expired\"}\n";
        assert_eq!(
            engine.classify_exit(exit_1, result_authfail),
            JobStatus::Failed
        );

        let result_quota = b"{\"type\":\"result\",\"subtype\":\"error\",\"error\":\"upstream 429 resource_exhausted: rate limit exceeded\"}\n";
        assert_eq!(
            engine.classify_exit(exit_1, result_quota),
            JobStatus::QuotaExhausted
        );

        let mut meta = test_job_meta("meta-conv", Path::new("/tmp/wt"));
        assert_eq!(engine.conversation_id(&meta), None);

        meta.conversation_id = Some("sess-999".to_string());
        assert_eq!(engine.conversation_id(&meta).as_deref(), Some("sess-999"));
    }

    #[tokio::test]
    async fn test_claude_conversation_id_captured_while_running() {
        use std::os::unix::fs::PermissionsExt;
        let tmp = tempfile::tempdir().unwrap();
        let bin = tmp.path().join("fake-claude");
        std::fs::write(
            &bin,
            "#!/bin/sh\nprintf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"cls_live_123\"}'\nsleep 10\n",
        )
        .unwrap();
        std::fs::set_permissions(&bin, std::fs::Permissions::from_mode(0o755)).unwrap();

        let workdir = tmp.path().join("wt-live");
        std::fs::create_dir_all(&workdir).unwrap();

        let engine = ClaudeCodeEngine::new(bin, None);
        let mut ctx = crate::engine::EmptyEngineCtx;
        let spec = JobSpec {
            prompt: "hello".to_string(),
            conversation_id: None,
            mode: "normal".to_string(),
            workdir: workdir.clone(),
            project: String::new(),
            options: Default::default(),
        };
        let run_id = engine.start_job(spec, &mut ctx).await.unwrap();

        let meta = test_job_meta("meta-live", &workdir);
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        let mut captured = None;
        while std::time::Instant::now() < deadline {
            if let Some(id) = engine.conversation_id(&meta) {
                captured = Some(id);
                break;
            }
            tokio::time::sleep(std::time::Duration::from_millis(20)).await;
        }
        assert_eq!(captured.as_deref(), Some("cls_live_123"));

        let run = Run::new(run_id, RunKind::Job, &workdir);
        let _ = engine.interrupt(&run).await;
    }

    #[test]
    fn test_claude_session_command_start_and_resume() {
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);

        let mut env_map = HashMap::new();
        env_map.insert("ZZZ".to_string(), "last".to_string());
        env_map.insert("AAA".to_string(), "first".to_string());

        let session = SessionDef {
            name: "test-sess".to_string(),
            workdir: PathBuf::from("/workspace/claude-repo"),
            session_id: "session-uuid-123".to_string(),
            claude_code_binary: PathBuf::from("/opt/tools/claude"),
            claude_args: vec![
                "--dangerously-skip-permissions".to_string(),
                "--verbose".to_string(),
            ],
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
            // Remote control is explicitly off so this test focuses on the
            // session-id/resume injection (the engine otherwise appends its
            // own remote-control option by default).
            remote_control: Some(false),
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

        // Start mode: injects --session-id after --dangerously-skip-permissions
        let plan_start = engine
            .session_command(&session, ResumeMode::Start)
            .expect("session_command Start");
        assert_eq!(plan_start.program, PathBuf::from("/opt/tools/claude"));
        assert_eq!(
            plan_start.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-123",
                "--verbose",
            ]
        );
        assert!(plan_start.pty);
        assert_eq!(plan_start.stdin, StdinMode::Null);
        assert_eq!(
            plan_start.env,
            vec![
                ("AAA".to_string(), "first".to_string()),
                ("ZZZ".to_string(), "last".to_string())
            ]
        );

        // Resume mode: injects --resume after --dangerously-skip-permissions
        let plan_resume = engine
            .session_command(&session, ResumeMode::Resume)
            .expect("session_command Resume");
        assert_eq!(plan_resume.program, PathBuf::from("/opt/tools/claude"));
        assert_eq!(
            plan_resume.args,
            vec![
                "--dangerously-skip-permissions",
                "--resume",
                "session-uuid-123",
                "--verbose",
            ]
        );

        // Test fallback where --dangerously-skip-permissions is not in claude_args
        let mut session_no_dsp = session.clone();
        session_no_dsp.claude_args = vec!["--headless".to_string()];

        let plan_no_dsp = engine
            .session_command(&session_no_dsp, ResumeMode::Start)
            .expect("session_command Start no dsp");
        assert_eq!(
            plan_no_dsp.args,
            vec!["--headless", "--session-id", "session-uuid-123"]
        );
    }

    // A SessionDef with only the fields session_command reads varied; the rest
    // are inert defaults.
    fn rc_test_session(
        remote_control: Option<bool>,
        remote_name: Option<String>,
        claude_args: Vec<String>,
    ) -> SessionDef {
        SessionDef {
            name: "rc-sess".to_string(),
            workdir: PathBuf::from("/workspace/claude-repo"),
            session_id: "session-uuid-rc".to_string(),
            claude_code_binary: PathBuf::from("/opt/tools/claude"),
            claude_args,
            antigravity_binary: PathBuf::from("antigravity"),
            env: HashMap::new(),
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
            remote_control,
            remote_name,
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

    #[test]
    fn test_claude_session_command_remote_control() {
        let engine = ClaudeCodeEngine::new(PathBuf::from("/usr/local/bin/claude"), None);
        let dsp = vec!["--dangerously-skip-permissions".to_string()];

        // Default (None): the engine appends its own --remote-control (no name).
        let p = engine
            .session_command(&rc_test_session(None, None, dsp.clone()), ResumeMode::Start)
            .unwrap();
        assert_eq!(
            p.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-rc",
                "--remote-control",
            ]
        );

        // Enabled with a name: --remote-control <name>.
        let p = engine
            .session_command(
                &rc_test_session(Some(true), Some("rc-name".to_string()), dsp.clone()),
                ResumeMode::Start,
            )
            .unwrap();
        assert_eq!(
            p.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-rc",
                "--remote-control",
                "rc-name",
            ]
        );

        // The model of the session joins the arguments; a given option wins.
        let mut with_model = rc_test_session(Some(false), None, dsp.clone());
        with_model.model = Some("sonnet".to_string());
        let p = engine
            .session_command(&with_model, ResumeMode::Start)
            .unwrap();
        assert!(p
            .args
            .ends_with(&["--model".to_string(), "sonnet".to_string()]));
        with_model.claude_args.push("--model=opus".to_string());
        let p = engine
            .session_command(&with_model, ResumeMode::Start)
            .unwrap();
        assert!(!p.args.contains(&"sonnet".to_string()));

        // Enabled, claude_args already carry the option: kept once, user form
        // wins (no duplicate appended).
        let args = vec![
            "--dangerously-skip-permissions".to_string(),
            "--remote-control".to_string(),
            "user-name".to_string(),
        ];
        let p = engine
            .session_command(
                &rc_test_session(Some(true), Some("ignored".to_string()), args),
                ResumeMode::Start,
            )
            .unwrap();
        assert_eq!(
            p.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-rc",
                "--remote-control",
                "user-name",
            ]
        );

        // Disabled: the option (and its separate value) is stripped out.
        let args = vec![
            "--dangerously-skip-permissions".to_string(),
            "--remote-control".to_string(),
            "user-name".to_string(),
            "--verbose".to_string(),
        ];
        let p = engine
            .session_command(&rc_test_session(Some(false), None, args), ResumeMode::Start)
            .unwrap();
        assert_eq!(
            p.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-rc",
                "--verbose",
            ]
        );

        // Enabled, inline --remote-control=<name>: kept, no duplicate.
        let args = vec![
            "--dangerously-skip-permissions".to_string(),
            "--remote-control=inline-name".to_string(),
        ];
        let p = engine
            .session_command(&rc_test_session(Some(true), None, args), ResumeMode::Start)
            .unwrap();
        assert_eq!(
            p.args,
            vec![
                "--dangerously-skip-permissions",
                "--session-id",
                "session-uuid-rc",
                "--remote-control=inline-name",
            ]
        );
    }

    #[test]
    fn evict_terminal_jobs_keeps_map_bounded_and_spares_live() {
        // Directly exercises the map bound with tiny synthetic handles: the
        // eviction must drop terminal (exited) handles oldest-first while
        // never dropping a live handle.
        use std::process::Command as StdCommand;

        // A JobHandle whose child is a real `sleep 30` (live) or a `sleep 0`
        // that is reaped before the handle is built (terminal, Done).
        fn make_handle(live: bool) -> JobHandle {
            let mut child = if live {
                StdCommand::new("sleep")
                    .arg("30")
                    .spawn()
                    .expect("spawn live child")
            } else {
                StdCommand::new("sleep")
                    .arg("0")
                    .spawn()
                    .expect("spawn terminal child")
            };
            if !live {
                let _ = child.wait();
            }
            JobHandle {
                child,
                stdin: None,
                session_id: Arc::new(Mutex::new(None)),
                events: Arc::new(Mutex::new(JobEvents::new(8))),
                terminal: if live { None } else { Some(RunStatus::Done) },
            }
        }

        let _proc_lock = crate::core::reaper::lock_proc_child_tests();
        let mut jobs = HashMap::new();
        let mut order = VecDeque::new();

        // Oldest first: t1, t2 are terminal; "live" is running.
        jobs.insert("t1".to_string(), make_handle(false));
        order.push_back("t1".to_string());
        jobs.insert("t2".to_string(), make_handle(false));
        order.push_back("t2".to_string());
        jobs.insert("live".to_string(), make_handle(true));
        order.push_back("live".to_string());

        // Cap at 2 before a new insert: evicts the terminal handles oldest
        // first (down to max-1 = 1 to make room for the pending insert),
        // leaving the live handle untouched.
        ClaudeCodeEngine::evict_terminal_jobs(&mut jobs, &mut order, 2);
        assert!(!jobs.contains_key("t1"), "oldest terminal handle evicted");
        assert!(
            !jobs.contains_key("t2"),
            "terminal handles are evicted down to max-1 to leave room for the insert"
        );
        assert!(jobs.contains_key("live"), "live handle must not be evicted");
        assert!(jobs.len() <= 1);

        // All-live over a small cap: nothing terminal to evict, so live
        // handles are all kept (the map may exceed the cap rather than leak a
        // running child).
        let mut jobs2 = HashMap::new();
        let mut order2 = VecDeque::new();
        jobs2.insert("a".to_string(), make_handle(true));
        order2.push_back("a".to_string());
        jobs2.insert("b".to_string(), make_handle(true));
        order2.push_back("b".to_string());
        ClaudeCodeEngine::evict_terminal_jobs(&mut jobs2, &mut order2, 1);
        assert_eq!(jobs2.len(), 2, "all-live handles must never be evicted");

        // Cleanup: kill the live children so no test leaks a process group.
        for handle in jobs.values_mut() {
            let _ = handle.child.kill();
        }
        for handle in jobs2.values_mut() {
            let _ = handle.child.kill();
        }
    }

    #[cfg(unix)]
    #[test]
    fn auth_status_starts_the_program_again_only_for_a_changed_sign_in() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        std::fs::create_dir_all(home.join(".claude")).unwrap();
        let starts = home.join("starts");
        let program = dir.path().join("fake-claude");
        crate::core::spawn::write_executable_script(
            &program,
            &format!("#!/bin/sh\necho x >> '{}'\n", starts.display()),
        )
        .unwrap();
        let cfg = crate::core::config::Config {
            claude_code_path: program.clone(),
            home: home.clone(),
            state_root: dir.path().join("state"),
            ..Default::default()
        };
        let engine = ClaudeCodeEngine::new(program, None);
        let count = || std::fs::read_to_string(&starts).unwrap().lines().count();
        for _ in 0..5 {
            assert!(engine.auth_status(&cfg).unwrap());
        }
        let first = count();
        // Tests run in parallel and a login in another one clears the answers.
        assert!(first < 5, "started {first} times for 5 questions");
        std::fs::write(home.join(".claude/.credentials.json"), "{}").unwrap();
        assert!(engine.auth_status(&cfg).unwrap());
        assert!(count() > first, "a changed sign-in must be asked for again");
    }

    #[cfg(unix)]
    #[test]
    fn auth_status_mirrors_claude_auth_status_exit_code() {
        let dir = tempfile::tempdir().unwrap();
        let state = dir.path().join("state");
        std::fs::create_dir_all(&state).unwrap();

        // A fake `claude` whose `auth status` exits 0 (logged in) and whose
        // `auth login` runs the full interactive browser flow: print the login
        // URL, read the pasted code from its TTY, confirm, and exit 0.
        let authed = dir.path().join("fake-claude-authed");
        crate::core::spawn::write_executable_script(
            &authed,
            "#!/bin/sh\nif [ \"$1\" = auth ] && [ \"$2\" = status ]; then exit 0; fi\necho 'Sign in at https://claude.ai/login?session=fake123'\nread code\necho 'Login successful'\nexit 0\n",
        )
        .unwrap();

        let cfg = crate::core::config::Config {
            claude_code_path: authed,
            state_root: state.clone(),
            ..Default::default()
        };
        let engine = ClaudeCodeEngine::new(cfg.claude_code_path.clone(), None);
        assert!(
            engine.auth_status(&cfg).expect("status probe"),
            "claude auth status exit 0 must report authenticated"
        );

        // A fake `claude` whose `auth status` exits non-zero (not logged in).
        let unauth = dir.path().join("fake-claude-unauth");
        crate::core::spawn::write_executable_script(
            &unauth,
            "#!/bin/sh\nif [ \"$1\" = auth ] && [ \"$2\" = status ]; then exit 1; fi\n",
        )
        .unwrap();
        let cfg2 = crate::core::config::Config {
            claude_code_path: unauth,
            state_root: dir.path().join("state2"),
            ..Default::default()
        };
        let engine2 = ClaudeCodeEngine::new(cfg2.claude_code_path.clone(), None);
        assert!(
            !engine2.auth_status(&cfg2).expect("status probe"),
            "claude auth status non-zero must report unauthenticated"
        );

        // Native login round trip: `auth_start` parks the PTY flow and
        // returns the printed URL; `auth_submit_code` hands the pasted code to
        // the child's TTY and the flow completes with "Login successful".
        let url = match engine.auth_start(&cfg, None, None) {
            Ok(crate::core::auth::AuthStart::Pending {
                oauth_url,
                engine: eng,
                code,
                ..
            }) => {
                assert_eq!(eng, "claude-code", "engine field must name claude");
                assert!(code.is_none(), "no code line is expected from claude");
                assert!(
                    oauth_url.contains("claude.ai/login"),
                    "the URL must be the one claude printed, got {oauth_url:?}"
                );
                oauth_url
            }
            other => panic!("claude auth_start must park a pending flow, got {other:?}"),
        };
        assert!(!url.is_empty());

        match engine.auth_submit_code(&cfg, "the-pasted-code") {
            Ok(result) => {
                assert_eq!(result.engine, "claude-code");
                assert!(
                    result
                        .stdout_lines
                        .iter()
                        .any(|l| l.to_lowercase().contains("login successful")),
                    "the confirmation line must be surfaced, got {:?}",
                    result.stdout_lines
                );
            }
            Err(e) => panic!("claude auth_submit_code must complete the flow, got {e:?}"),
        }

        // The completed flow cleared the slot: submit/cancel report no-flow.
        assert!(
            engine.auth_submit_code(&cfg, "again").is_err(),
            "submit after completion must report no flow"
        );
        assert!(
            engine.auth_cancel(&cfg).is_err(),
            "cancel after completion must report no flow"
        );

        // A flow that never completes can be started and then cancelled.
        let sleeper = dir.path().join("fake-claude-sleeper");
        crate::core::spawn::write_executable_script(
            &sleeper,
            "#!/bin/sh\necho 'Sign in at https://claude.ai/login?session=sleep123'\nsleep 30\n",
        )
        .unwrap();
        let cfg3 = crate::core::config::Config {
            claude_code_path: sleeper,
            state_root: dir.path().join("state3"),
            ..Default::default()
        };
        let engine3 = ClaudeCodeEngine::new(cfg3.claude_code_path.clone(), None);
        assert!(
            matches!(
                engine3.auth_start(&cfg3, None, None),
                Ok(crate::core::auth::AuthStart::Pending { .. })
            ),
            "a URL-printing sleeper must park a pending flow"
        );
        assert!(
            engine3.auth_cancel(&cfg3).is_ok(),
            "cancel must kill the parked flow"
        );
    }

    #[test]
    fn auth_submit_code_releases_the_slot_for_the_exchange() {
        let dir = tempfile::tempdir().unwrap();
        // A fake `claude` that prints the login URL, waits for the pasted
        // code, keeps the exchange open for a few seconds, and exits non-zero
        // without completing the login.
        let slow = dir.path().join("fake-claude-slow");
        crate::core::spawn::write_executable_script(
            &slow,
            "#!/bin/sh\necho 'Sign in at https://claude.ai/login?session=slow123'\nread code\nsleep 5\nexit 1\n",
        )
        .unwrap();
        let cfg = crate::core::config::Config {
            claude_code_path: slow,
            state_root: dir.path().join("state-slow"),
            ..Default::default()
        };
        let engine = std::sync::Arc::new(ClaudeCodeEngine::new(cfg.claude_code_path.clone(), None));
        assert!(
            matches!(
                engine.auth_start(&cfg, None, None),
                Ok(crate::core::auth::AuthStart::Pending { .. })
            ),
            "auth_start must park a pending flow"
        );

        // The exchange below lasts several seconds; while it is open the slot
        // lock must be free, so auth_cancel and auth_start do not have to wait.
        let submit = {
            let engine = std::sync::Arc::clone(&engine);
            let cfg = cfg.clone();
            std::thread::spawn(move || engine.auth_submit_code(&cfg, "the-code"))
        };
        let released = {
            let started = std::time::Instant::now();
            loop {
                if engine.auth_slot.try_lock().is_ok() {
                    break true;
                }
                if started.elapsed() > std::time::Duration::from_secs(2) {
                    break false;
                }
                std::thread::sleep(std::time::Duration::from_millis(50));
            }
        };
        assert!(
            released,
            "auth_submit_code must not hold the slot lock across the code exchange"
        );
        assert!(
            submit.join().unwrap().is_err(),
            "the unfinished exchange must end in an error"
        );
        assert!(
            engine.auth_cancel(&cfg).is_err(),
            "cancel after the exchange must report no flow"
        );
    }

    #[test]
    fn extract_todos_parses_latest_todowrite_stream_json() {
        let log = concat!(
            "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"TodoWrite\",\"input\":{\"todos\":[{\"content\":\"Step 1\",\"status\":\"in_progress\"}]}}]}}\n",
            "{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"TodoWrite\",\"input\":{\"todos\":[{\"content\":\"Step 1\",\"status\":\"completed\"},{\"content\":\"Step 2\",\"status\":\"in_progress\"}]}}]}}\n"
        );
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let todos = engine.extract_todos(log);
        assert_eq!(todos.len(), 2);
        assert_eq!(todos[0].content, "Step 1");
        assert_eq!(todos[0].status.as_deref(), Some("completed"));
        assert_eq!(todos[1].content, "Step 2");
        assert_eq!(todos[1].status.as_deref(), Some("in_progress"));
    }

    #[test]
    fn list_models_returns_stable_aliases_and_configured_default() {
        let engine = ClaudeCodeEngine::new(std::path::PathBuf::from("claude"), None);
        let mut cfg = crate::core::config::Config::default();
        let models = engine.list_models(&cfg).expect("list_models");
        assert!(models.contains(&("sonnet".to_string(), "Sonnet".to_string())));
        assert!(models.contains(&("opus".to_string(), "Opus".to_string())));
        assert!(models.contains(&("haiku".to_string(), "Haiku".to_string())));

        cfg.default_model = Some("claude-custom-model".to_string());
        let models_with_default = engine.list_models(&cfg).expect("list_models with default");
        assert!(models_with_default.contains(&(
            "claude-custom-model".to_string(),
            "claude-custom-model".to_string()
        )));
    }

    #[test]
    fn claude_api_key_file_roundtrip_and_0600() {
        use std::os::unix::fs::PermissionsExt;
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(read_claude_api_key(dir.path()), None);
        write_claude_api_key(dir.path(), "sk-ant-test-key").unwrap();
        let path = claude_api_key_path(dir.path());
        let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);
        assert_eq!(
            read_claude_api_key(dir.path()).as_deref(),
            Some("sk-ant-test-key")
        );
        assert!(delete_claude_api_key(dir.path()).unwrap());
        assert_eq!(read_claude_api_key(dir.path()), None);
    }

    // --- Reactively: native `/compact` adaptation (job machine) ------------

    /// Writes a shell script that emits the given stream-json lines to stdout
    /// and exits with `code`, used as the fake `claude` compaction program.
    fn write_compact_fake(dir: &std::path::Path, lines: &[&str], code: i32) -> std::path::PathBuf {
        use std::os::unix::fs::PermissionsExt;
        let script = dir.join("fake-compact.sh");
        let mut body = String::from("#!/bin/sh\n");
        for l in lines {
            body.push_str(&format!("printf '%s\\n' '{l}'\n"));
        }
        body.push_str(&format!("exit {code}\n"));
        std::fs::write(&script, body).unwrap();
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();
        script
    }

    fn spawn_compact(fake: &std::path::Path) -> (std::process::Child, std::process::ChildStdout) {
        let mut cmd = std::process::Command::new(fake);
        std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
        cmd.stdout(std::process::Stdio::piped());
        let mut child = cmd.spawn().unwrap();
        let stdout = child.stdout.take().unwrap();
        (child, stdout)
    }

    /// Spawns the fake compaction program, runs the reader thread and waits
    /// for the outcome exactly as [`ClaudeCodeEngine::compact_job`] does
    /// (including joining the reader once the child exits).
    async fn run_compact_on(fake: &std::path::Path) -> Result<CompactResult, CompactError> {
        let (child, stdout) = spawn_compact(fake);
        let policy_path = fake.with_extension("policy.json");
        let mut guard = ServeProcessGuard::new(child, policy_path);
        let probe = Arc::new(Mutex::new(CompactProbe::default()));
        let pr = Arc::clone(&probe);
        let reader = std::thread::spawn(move || read_compact_stream(stdout, pr));
        compact_await_job(&mut guard, &probe, reader).await
    }

    /// Restores `$HOME` on drop, so a test can point the retry-turn env build
    /// at a temp claude auth home without leaking the override into other
    /// tests.
    struct HomeGuard(Option<std::ffi::OsString>);
    impl HomeGuard {
        fn set(path: &std::path::Path) -> Self {
            let prev = std::env::var_os("HOME");
            std::env::set_var("HOME", path);
            HomeGuard(prev)
        }
    }
    impl Drop for HomeGuard {
        fn drop(&mut self) {
            match &self.0 {
                Some(v) => std::env::set_var("HOME", v),
                None => std::env::remove_var("HOME"),
            }
        }
    }

    /// A minimal `JobMetadata` row for plan-building tests; only `model` and
    /// `mode` matter to the retry-turn argv/env.
    fn compact_test_job_meta(job_id: &str, model: Option<&str>) -> JobMetadata {
        JobMetadata {
            job_id: job_id.to_string(),
            project: "hl91".to_string(),
            prompt: "do something".to_string(),
            resolved_prompt: "do something".to_string(),
            model: model.map(|m| m.to_string()),
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: std::path::PathBuf::from("/workspace/wt"),
            branch: format!("job/{job_id}"),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: None,
            status: None,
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
            sandbox_info: None,
            finished_at: None,
            engine: Some("claude-code".to_string()),
            forked_from: None,
            continuation_count: 0,
            compact_before_retry: None,
            reason: None,
        }
    }

    const STATUS_COMPACTING: &str = r#"{"type":"system","subtype":"status","status":"compacting"}"#;
    const STATUS_SUCCESS: &str =
        r#"{"type":"system","subtype":"status","status":null,"compact_result":"success"}"#;
    const BOUNDARY: &str = r#"{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"manual","pre_tokens":38554,"post_tokens":7514}}"#;
    const USER_SUMMARY: &str = r#"{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[summary]"}]}}"#;
    const RESULT_OK: &str =
        r#"{"type":"result","subtype":"success","is_error":false,"result":"ok"}"#;
    const STATUS_FAILED: &str = r#"{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"Not enough messages to compact."}"#;
    const STATUS_FAILED_OTHER: &str = r#"{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"the model refused"}"#;

    /// Success: the program confirms a boundary with token counts AND exits
    /// zero.
    #[tokio::test]
    async fn compact_await_succeeds_on_boundary_and_zero_exit() {
        let dir = tempfile::tempdir().unwrap();
        let fake = write_compact_fake(
            dir.path(),
            &[
                STATUS_COMPACTING,
                STATUS_SUCCESS,
                BOUNDARY,
                USER_SUMMARY,
                RESULT_OK,
            ],
            0,
        );
        match run_compact_on(&fake).await {
            Ok(CompactResult::Done {
                tokens_before: Some(38554),
                tokens_after: Some(7514),
            }) => {}
            other => panic!("expected success with tokens, got {other:?}"),
        }
    }

    /// The program reports there was nothing to compact: that is a valid
    /// answer (`Nothing`), not a failure.
    #[tokio::test]
    async fn compact_await_returns_nothing_on_not_enough_messages() {
        let dir = tempfile::tempdir().unwrap();
        let fake = write_compact_fake(dir.path(), &[STATUS_FAILED, RESULT_OK], 0);
        match run_compact_on(&fake).await {
            Ok(CompactResult::Nothing) => {}
            other => panic!("expected Nothing, got {other:?}"),
        }
    }

    /// The program reports a failed compaction with its own reason: the
    /// reason is surfaced as the failure text.
    #[tokio::test]
    async fn compact_await_fails_on_engine_error_text() {
        let dir = tempfile::tempdir().unwrap();
        let fake = write_compact_fake(dir.path(), &[STATUS_FAILED_OTHER, RESULT_OK], 0);
        match run_compact_on(&fake).await {
            Err(CompactError::EngineFailure { text }) => {
                assert_eq!(text, "the model refused");
            }
            other => panic!("expected EngineFailure with reason, got {other:?}"),
        }
    }

    /// The program exits cleanly but never confirms the compaction: a
    /// failure (no evidence the context was compacted), never a
    /// NothingToCompact, otherwise a retry would start without compacting the
    /// context the user asked to be compacted.
    #[tokio::test]
    async fn compact_await_fails_on_exit_zero_without_confirmation() {
        let dir = tempfile::tempdir().unwrap();
        let fake = write_compact_fake(dir.path(), &[RESULT_OK], 0);
        match run_compact_on(&fake).await {
            Err(CompactError::EngineFailure { text }) => {
                assert_eq!(text, "the engine did not confirm the compaction");
            }
            other => panic!("expected EngineFailure, got {other:?}"),
        }
    }

    /// A boundary followed by a non-zero exit is a failure: the program said
    /// it compacted but did not finish cleanly.
    #[tokio::test]
    async fn compact_await_fails_on_nonzero_exit_after_boundary() {
        let dir = tempfile::tempdir().unwrap();
        let fake = write_compact_fake(dir.path(), &[STATUS_SUCCESS, BOUNDARY, RESULT_OK], 3);
        match run_compact_on(&fake).await {
            Err(CompactError::NonZero { code: Some(3), .. }) => {}
            other => panic!("expected NonZero exit 3, got {other:?}"),
        }
    }

    /// Time limit: a compaction that neither confirms nor ends within the
    /// limit reports a timeout, and the lingering child MUST be gone (killed
    /// and reaped) once the guard is dropped.
    #[tokio::test]
    async fn compact_await_timeout_requires_child_gone() {
        let dir = tempfile::tempdir().unwrap();
        let policy_path = dir.path().join("p.policy.json");
        let mut cmd = std::process::Command::new("sleep");
        cmd.args(["60"]);
        std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
        cmd.stdout(std::process::Stdio::piped());
        let mut child = cmd.spawn().unwrap();
        let pid = child.id();
        let stdout = child.stdout.take().unwrap();
        let mut guard = ServeProcessGuard::new(child, policy_path);
        let probe = Arc::new(Mutex::new(CompactProbe::default()));
        let pr = Arc::clone(&probe);
        let reader = std::thread::spawn(move || read_compact_stream(stdout, pr));
        let err = compact_await_job_with_limit(
            &mut guard,
            &probe,
            reader,
            std::time::Duration::from_millis(150),
        )
        .await
        .unwrap_err();
        assert!(matches!(err, CompactError::Timeout));
        // The child is only killed when the guard is dropped.
        assert!(guard.child.try_wait().unwrap().is_none());
        drop(guard);
        let mut gone = false;
        for _ in 0..100 {
            if !std::path::Path::new(&format!("/proc/{pid}")).exists() {
                gone = true;
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        assert!(
            gone,
            "compaction timeout child must be gone after the limit"
        );
    }

    /// A `/compact` job start is a real retry turn: it carries the agent's
    /// sign-in variable (the API key) and the job's model, exactly like any
    /// other resume the same job would do — the compaction program must
    /// authenticate and run the same model as the run it resumes. The plan is
    /// built entirely by the retry-turn builder ([`Engine::job_command`]).
    #[test]
    fn compact_job_plan_is_a_retry_turn_with_the_compact_prompt() {
        // A claude auth home with an API key present and HOME pointed at it,
        // so the retry-turn env build finds the sign-in variable to carry.
        let dir = tempfile::tempdir().unwrap();
        write_claude_api_key(dir.path(), "sk-ant-should-carry").unwrap();
        let _home = HomeGuard::set(dir.path());
        let engine = ClaudeCodeEngine::new(dir.path().join("claude"), None);
        let meta = compact_test_job_meta("job-1", Some("claude-sonnet-4-5"));
        let conv = ContextId::from("conv-1");
        let plan = engine
            .compact_job_plan(&meta, &conv, Some("notes"))
            .expect("retry-turn plan");
        // The sign-in variable is carried like any job turn.
        assert!(
            plan.env
                .iter()
                .any(|(k, v)| k == "ANTHROPIC_API_KEY" && v == "sk-ant-should-carry"),
            "compaction child env must carry the agent sign-in variable: {:?}",
            plan.env
        );
        // The job's model is carried like any retry.
        let model_idx = plan
            .args
            .iter()
            .position(|a| a == "--model")
            .expect("--model");
        assert_eq!(plan.args[model_idx + 1], "claude-sonnet-4-5");
        // The resume target and `/compact` input are piped as expected.
        let resume_idx = plan
            .args
            .iter()
            .position(|a| a == "--resume")
            .expect("compaction resume must carry --resume");
        assert_eq!(plan.args[resume_idx + 1], "conv-1");
        let input = match plan.stdin {
            StdinMode::Pipe {
                first_line: Some(line),
            } => line,
            other => panic!("expected piped prompt, got {other:?}"),
        };
        assert!(
            input.contains("/compact notes"),
            "compaction input must carry the /compact instruction: {input}"
        );
    }

    /// A session is compactable again: given events with an OLD boundary
    /// (before the cursor) and a NEW boundary (behind it), only the new one
    /// counts — the same transcript a twice-compacted session would have. If
    /// the (buggy) behaviour scanned the whole transcript from the start it
    /// would answer with the OLD boundary; with the cursor it must answer with
    /// the new one.
    #[test]
    fn compact_from_events_counts_only_the_boundary_behind_the_cursor() {
        let old = EngineEvent::Compaction {
            tokens_before: Some(100),
            tokens_after: Some(10),
        };
        let new = EngineEvent::Compaction {
            tokens_before: Some(95),
            tokens_after: Some(9),
        };
        let all = vec![
            old.clone(),
            EngineEvent::MessageDelta {
                role: crate::engine::run::Role::User,
                text: "keep going".to_string(),
            },
            new.clone(),
        ];
        // Cursor taken after the first compaction and before the second is
        // sent: only events behind it are consulted, so the confirmation is
        // the second compaction's own boundary, never the first one's.
        let behind = session_pty::events_after_cursor(all, 1);
        assert_eq!(
            compact_from_events(&behind),
            Some(Compaction::Done {
                tokens_before: Some(95),
                tokens_after: Some(9),
            })
        );
    }

    /// The program's "not enough messages" refusal is not sought in ordinary
    /// message text: an assistant message that happens to contain the phrase
    /// must not confirm a "nothing to compact" answer, so `compact_from_events`
    /// yields `None` (the loop keeps waiting for a real boundary).
    #[test]
    fn compact_from_events_ignores_message_text() {
        let events = vec![EngineEvent::MessageDelta {
            role: crate::engine::run::Role::Assistant,
            text: "Not enough messages to compact.".to_string(),
        }];
        assert_eq!(compact_from_events(&events), None);
    }

    /// The program's "not enough messages to compact." answer arrives as the
    /// OUTPUT OF THE LOCAL COMMAND (a tool-result entry, role `Tool`), so it
    /// counts as "nothing to compact" behind the cursor.
    #[test]
    fn compact_from_events_nothing_recognises_the_local_command_answer() {
        let events = vec![EngineEvent::MessageDelta {
            role: crate::engine::run::Role::Tool,
            text: "Not enough messages to compact.".to_string(),
        }];
        assert!(compact_from_events_nothing(&events));
    }

    /// Ordinary assistant message text containing the same words must NOT be
    /// mistaken for the program's "nothing to compact" answer.
    #[test]
    fn compact_from_events_nothing_ignores_assistant_text() {
        let events = vec![EngineEvent::MessageDelta {
            role: crate::engine::run::Role::Assistant,
            text: "Not enough messages to compact. Otherwise it would fail.".to_string(),
        }];
        assert!(!compact_from_events_nothing(&events));
    }

    /// A user turn that merely quotes the phrase is not the program's answer
    /// either.
    #[test]
    fn compact_from_events_nothing_ignores_user_text() {
        let events = vec![EngineEvent::MessageDelta {
            role: crate::engine::run::Role::User,
            text: "Not enough messages to compact.".to_string(),
        }];
        assert!(!compact_from_events_nothing(&events));
    }

    /// The reader must be joined (not merely given a fixed sleep) before the
    /// outcome is judged: here the fake program only emits its compact stream
    /// AFTER it has read its whole stdin to EOF, so without draining the
    /// stream the boundary would be missed. The outcome must be a successful
    /// compaction whichever way the tail races the exit.
    #[tokio::test]
    async fn compact_await_drains_stdin_and_joins_reader_for_the_boundary() {
        let dir = tempfile::tempdir().unwrap();
        // The fake reads all of stdin to EOF first, then emits the compact
        // boundary and success and exits zero.
        let content = r#"#!/bin/sh
cat > /dev/null
printf '%s\n' '{status}'
printf '%s\n' '{boundary}'
printf '%s\n' '{result}'
exit 0
"#;
        let script = dir.path().join("fake-stdin.sh");
        std::fs::write(
            &script,
            content
                .replace("{status}", STATUS_SUCCESS)
                .replace("{boundary}", BOUNDARY)
                .replace("{result}", RESULT_OK),
        )
        .unwrap();
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&script, std::fs::Permissions::from_mode(0o755)).unwrap();

        let mut cmd = std::process::Command::new(&script);
        std::os::unix::process::CommandExt::process_group(&mut cmd, 0);
        cmd.stdin(std::process::Stdio::piped());
        cmd.stdout(std::process::Stdio::piped());
        let mut child = cmd.spawn().unwrap();
        // Feed the piped stdin and close it (EOF), exactly as compact_job does.
        let mut stdin = child.stdin.take().unwrap();
        let payload = render_text_request("/compact");
        std::thread::spawn(move || {
            use std::io::Write as _;
            let _ = stdin.write_all(payload.as_bytes());
            let _ = stdin.flush();
        });
        let stdout = child.stdout.take().unwrap();
        let policy_path = script.with_extension("policy.json");
        let mut guard = ServeProcessGuard::new(child, policy_path);
        let probe = Arc::new(Mutex::new(CompactProbe::default()));
        let pr = Arc::clone(&probe);
        let reader = std::thread::spawn(move || read_compact_stream(stdout, pr));
        match compact_await_job(&mut guard, &probe, reader).await {
            Ok(CompactResult::Done {
                tokens_before: Some(38554),
                tokens_after: Some(7514),
            }) => {}
            other => panic!("expected success after stdin EOF, got {other:?}"),
        }
    }
}
